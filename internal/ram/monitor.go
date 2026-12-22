// Package ram implements the high-memory rescue state machine and its
// platform-specific process controls.
package ram

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrProcessGone means a process disappeared or its PID was reused before the
// operation completed. It is safe to forget such a process.
var ErrProcessGone = errors.New("process no longer exists or was replaced")

// ErrUnsupportedPlatform is returned by platforms without a guard backend.
var ErrUnsupportedPlatform = errors.New("RAM guard is not implemented on this platform")

// Stats is a snapshot of system memory.
type Stats struct {
	TotalBytes     uint64
	AvailableBytes uint64
	UsedBytes      uint64
	UsedPercent    float64
}

// Thresholds controls the guard hysteresis and polling cadence.
type Thresholds struct {
	HighPercent float64
	LowPercent  float64
	Interval    time.Duration
}

// DefaultThresholds matches the documented guard behavior.
func DefaultThresholds() Thresholds {
	return Thresholds{HighPercent: 85, LowPercent: 70, Interval: 3 * time.Second}
}

// Validate checks threshold invariants.
func (t Thresholds) Validate() error {
	if t.HighPercent <= 0 || t.HighPercent > 100 {
		return errors.New("high memory threshold must be greater than 0 and at most 100")
	}
	if t.LowPercent <= 0 || t.LowPercent >= t.HighPercent {
		return errors.New("low memory threshold must be greater than 0 and lower than the high threshold")
	}
	if t.Interval <= 0 {
		return errors.New("poll interval must be positive")
	}
	return nil
}

// Process identifies one pausable background application process.
type Process struct {
	PID       int
	Name      string
	RSSBytes  uint64
	StartTime uint64
}

// Platform is the OS-specific half of the guard. Linux implements it in
// rescue_linux.go; other operating systems provide stubs until implemented.
type Platform interface {
	ReadStats() (Stats, error)
	FindHogs() ([]Process, error)
	Pause(Process) error
	Resume(Process) error
}

// ParseMeminfo parses Linux /proc/meminfo content. Memory usage is
// (MemTotal - MemAvailable) / MemTotal. Older kernels without MemAvailable
// fall back to MemFree + Buffers + Cached + SReclaimable.
func ParseMeminfo(reader io.Reader) (Stats, error) {
	scanner := bufio.NewScanner(reader)
	values := make(map[string]uint64)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := line[:colon]
		switch key {
		case "MemTotal", "MemFree", "MemAvailable", "Buffers", "Cached", "SReclaimable":
		default:
			continue
		}
		fields := strings.Fields(line[colon+1:])
		if len(fields) == 0 {
			continue
		}
		kib, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return Stats{}, fmt.Errorf("parse %s in meminfo: %w", key, err)
		}
		if kib > (^uint64(0))/1024 {
			return Stats{}, fmt.Errorf("%s value overflows bytes", key)
		}
		values[key] = kib * 1024
	}
	if err := scanner.Err(); err != nil {
		return Stats{}, fmt.Errorf("read meminfo: %w", err)
	}

	total, ok := values["MemTotal"]
	if !ok || total == 0 {
		return Stats{}, errors.New("meminfo does not contain a valid MemTotal")
	}
	available, ok := values["MemAvailable"]
	if !ok {
		available = values["MemFree"] + values["Buffers"] + values["Cached"] + values["SReclaimable"]
		if available < values["MemFree"] { // Guard against overflow on malformed input.
			available = total
		}
	}
	if available > total {
		available = total
	}
	used := total - available
	return Stats{
		TotalBytes:     total,
		AvailableBytes: available,
		UsedBytes:      used,
		UsedPercent:    float64(used) * 100 / float64(total),
	}, nil
}

// Monitor is the platform-independent hysteresis state machine.
type Monitor struct {
	platform   Platform
	thresholds Thresholds
	logf       func(format string, args ...any)

	mu           sync.Mutex
	paused       map[int]Process
	rescue       bool
	noHogsLogged bool
}

// NewMonitor validates its inputs and creates a Monitor.
func NewMonitor(platform Platform, thresholds Thresholds, logf func(format string, args ...any)) (*Monitor, error) {
	if platform == nil {
		return nil, errors.New("RAM platform is nil")
	}
	if err := thresholds.Validate(); err != nil {
		return nil, fmt.Errorf("invalid guard thresholds: %w", err)
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Monitor{
		platform:   platform,
		thresholds: thresholds,
		logf:       logf,
		paused:     make(map[int]Process),
	}, nil
}

// Paused returns a snapshot of processes currently paused by this monitor.
func (m *Monitor) Paused() []Process {
	m.mu.Lock()
	defer m.mu.Unlock()
	processes := make([]Process, 0, len(m.paused))
	for _, process := range m.paused {
		processes = append(processes, process)
	}
	sort.Slice(processes, func(i, j int) bool { return processes[i].PID < processes[j].PID })
	return processes
}

// EligibleProcesses returns the platform's current same-user allowlisted
// background processes. It does not change their state.
func (m *Monitor) EligibleProcesses() ([]Process, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	processes, err := m.platform.FindHogs()
	if err != nil {
		return nil, fmt.Errorf("find eligible background processes: %w", err)
	}
	return processes, nil
}

// Step performs one sample and any resulting pause or resume action.
func (m *Monitor) Step() (Stats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	stats, err := m.platform.ReadStats()
	if err != nil {
		return Stats{}, err
	}

	switch {
	case stats.UsedPercent >= m.thresholds.HighPercent:
		if !m.rescue {
			m.rescue = true
			m.noHogsLogged = false
			m.logf("high memory: %.1f%% used (threshold %.1f%%); scanning for background hogs", stats.UsedPercent, m.thresholds.HighPercent)
		}
		m.pauseHogsLocked()
	case stats.UsedPercent < m.thresholds.LowPercent && (m.rescue || len(m.paused) > 0):
		if len(m.paused) > 0 {
			m.logf("memory recovered: %.1f%% used (below %.1f%%); resuming %d process(es)", stats.UsedPercent, m.thresholds.LowPercent, len(m.paused))
		}
		for _, resumeErr := range m.resumeAllLocked() {
			m.logf("%v", resumeErr)
		}
		if len(m.paused) == 0 {
			m.rescue = false
			m.noHogsLogged = false
		}
	}
	return stats, nil
}

func (m *Monitor) pauseHogsLocked() {
	hogs, err := m.platform.FindHogs()
	if err != nil {
		m.logf("scan for background hogs failed: %v", err)
		return
	}
	sort.SliceStable(hogs, func(i, j int) bool {
		if hogs[i].RSSBytes != hogs[j].RSSBytes {
			return hogs[i].RSSBytes > hogs[j].RSSBytes
		}
		return hogs[i].PID < hogs[j].PID
	})

	pausedNew := false
	for _, process := range hogs {
		// Defense in depth: the platform also enforces the allowlist, PID,
		// owner, and PID-reuse checks.
		if process.PID <= 1000 {
			continue
		}
		if _, alreadyPaused := m.paused[process.PID]; alreadyPaused {
			continue
		}
		if err := m.platform.Pause(process); err != nil {
			if errors.Is(err, ErrProcessGone) {
				continue
			}
			m.logf("could not pause %s (pid %d): %v", process.Name, process.PID, err)
			continue
		}
		m.paused[process.PID] = process
		pausedNew = true
		m.noHogsLogged = false
		m.logf("paused %s (pid %d, %s RSS) while memory is high", process.Name, process.PID, formatBytes(process.RSSBytes))
	}
	if !pausedNew && len(m.paused) == 0 && !m.noHogsLogged {
		m.noHogsLogged = true
		m.logf("no eligible background processes to pause")
	}
}

// ResumeAll resumes every process paused by this monitor. It returns one error
// per process that could not be continued; those processes stay tracked so a
// later retry is possible.
func (m *Monitor) ResumeAll() []error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.paused) == 0 {
		return nil
	}
	m.logf("resuming all paused processes")
	errs := m.resumeAllLocked()
	if len(m.paused) == 0 {
		m.rescue = false
		m.noHogsLogged = false
	}
	return errs
}

func (m *Monitor) resumeAllLocked() []error {
	if len(m.paused) == 0 {
		return nil
	}
	pids := make([]int, 0, len(m.paused))
	for pid := range m.paused {
		pids = append(pids, pid)
	}
	sort.Ints(pids)

	var errs []error
	for _, pid := range pids {
		process := m.paused[pid]
		err := m.platform.Resume(process)
		switch {
		case err == nil:
			delete(m.paused, pid)
			m.logf("resumed %s (pid %d)", process.Name, process.PID)
		case errors.Is(err, ErrProcessGone):
			delete(m.paused, pid)
			m.logf("%s (pid %d) exited before it could be resumed", process.Name, process.PID)
		default:
			errs = append(errs, fmt.Errorf("resume %s (pid %d): %w", process.Name, process.PID, err))
		}
	}
	return errs
}

// Run polls until ctx is canceled, then always resumes every paused process
// before returning. Cleanup errors are returned joined with any existing error.
func (m *Monitor) Run(ctx context.Context) (runErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.logf("watching memory every %s (pause at >= %.1f%% used, resume below %.1f%%)",
		m.thresholds.Interval, m.thresholds.HighPercent, m.thresholds.LowPercent)

	ticker := time.NewTicker(m.thresholds.Interval)
	defer ticker.Stop()
	defer func() {
		pausedCount := len(m.Paused())
		if pausedCount > 0 {
			m.logf("stopping guard; resuming %d paused process(es)", pausedCount)
		}
		resumeErrs := m.ResumeAll()
		if len(resumeErrs) > 0 {
			runErr = errors.Join(runErr, fmt.Errorf("resume paused processes during shutdown: %w", errors.Join(resumeErrs...)))
			return
		}
		if pausedCount > 0 {
			m.logf("all paused processes resumed")
		}
	}()

	for {
		if ctx.Err() != nil {
			return nil
		}
		stats, err := m.Step()
		if err != nil {
			m.logf("memory check failed: %v", err)
		} else {
			m.logf("memory: %.1f%% used (%s available / %s total)",
				stats.UsedPercent, formatBytes(stats.AvailableBytes), formatBytes(stats.TotalBytes))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func formatBytes(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	value := float64(bytes)
	index := -1
	for value >= unit && index < len(units)-1 {
		value /= unit
		index++
	}
	return fmt.Sprintf("%.1f %s", value, units[index])
}
