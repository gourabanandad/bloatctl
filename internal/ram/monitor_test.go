package ram

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseMeminfo(t *testing.T) {
	stats, err := ParseMeminfo(strings.NewReader(`MemTotal:       16384000 kB
MemFree:         1000000 kB
MemAvailable:    4096000 kB
Buffers:          200000 kB
Cached:          2000000 kB
SReclaimable:     300000 kB
HugePages_Total:       0
`))
	if err != nil {
		t.Fatalf("ParseMeminfo: %v", err)
	}
	if stats.TotalBytes != 16384000*1024 || stats.AvailableBytes != 4096000*1024 || stats.UsedBytes != 12288000*1024 {
		t.Fatalf("unexpected byte counts: %+v", stats)
	}
	if stats.UsedPercent != 75 {
		t.Fatalf("UsedPercent = %v, want 75", stats.UsedPercent)
	}

	fallback, err := ParseMeminfo(strings.NewReader(`MemTotal: 1000 kB
MemFree: 200 kB
Buffers: 50 kB
Cached: 100 kB
SReclaimable: 25 kB
`))
	if err != nil {
		t.Fatalf("fallback ParseMeminfo: %v", err)
	}
	if fallback.AvailableBytes != 375*1024 || fallback.UsedBytes != 625*1024 || fallback.UsedPercent != 62.5 {
		t.Fatalf("unexpected fallback stats: %+v", fallback)
	}

	clamped, err := ParseMeminfo(strings.NewReader("MemTotal: 100 kB\nMemAvailable: 200 kB\n"))
	if err != nil || clamped.AvailableBytes != clamped.TotalBytes || clamped.UsedPercent != 0 {
		t.Fatalf("clamped stats=%+v err=%v", clamped, err)
	}

	for name, body := range map[string]string{
		"missing total": "MemFree: 10 kB\n",
		"zero total":    "MemTotal: 0 kB\nMemAvailable: 0 kB\n",
		"bad number":    "MemTotal: lots kB\n",
		"empty":         "",
	} {
		if _, err := ParseMeminfo(strings.NewReader(body)); err == nil {
			t.Errorf("ParseMeminfo(%s) succeeded, want error", name)
		}
	}
}

func TestThresholdsValidate(t *testing.T) {
	if err := DefaultThresholds().Validate(); err != nil {
		t.Fatalf("default thresholds invalid: %v", err)
	}
	bad := []Thresholds{
		{HighPercent: 0, LowPercent: 10, Interval: time.Second},
		{HighPercent: 101, LowPercent: 10, Interval: time.Second},
		{HighPercent: 85, LowPercent: 0, Interval: time.Second},
		{HighPercent: 85, LowPercent: 85, Interval: time.Second},
		{HighPercent: 85, LowPercent: 70, Interval: 0},
	}
	for _, thresholds := range bad {
		if err := thresholds.Validate(); err == nil {
			t.Errorf("Validate(%+v) succeeded, want error", thresholds)
		}
	}
	if _, err := NewMonitor(nil, DefaultThresholds(), nil); err == nil {
		t.Error("NewMonitor(nil) should fail")
	}
}

func TestMonitorHysteresis(t *testing.T) {
	platform := newFakePlatform()
	platform.stats = statsWithUsage(84.9)
	platform.hogs = []Process{{PID: 2001, Name: "chrome"}}
	logs := &logBuffer{}
	monitor, err := NewMonitor(platform, Thresholds{HighPercent: 85, LowPercent: 70, Interval: time.Second}, logs.logf)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := monitor.Step(); err != nil {
		t.Fatal(err)
	}
	if len(platform.pauseCalls) != 0 || len(monitor.Paused()) != 0 {
		t.Fatalf("paused below high threshold: calls=%v paused=%v", platform.pauseCalls, monitor.Paused())
	}

	platform.stats = statsWithUsage(85.0)
	if _, err := monitor.Step(); err != nil {
		t.Fatal(err)
	}
	if len(platform.pauseCalls) != 1 || platform.pauseCalls[0] != 2001 {
		t.Fatalf("pauseCalls = %v, want [2001]", platform.pauseCalls)
	}
	if paused := monitor.Paused(); len(paused) != 1 || paused[0].PID != 2001 {
		t.Fatalf("Paused = %+v", paused)
	}

	// Between the thresholds the process stays paused (hysteresis).
	for _, usage := range []float64{84.9, 70.0} {
		platform.stats = statsWithUsage(usage)
		if _, err := monitor.Step(); err != nil {
			t.Fatal(err)
		}
		if len(platform.resumeCalls) != 0 || len(monitor.Paused()) != 1 {
			t.Fatalf("usage %.1f: resumeCalls=%v paused=%v", usage, platform.resumeCalls, monitor.Paused())
		}
	}

	// Strictly below the low threshold resumes everything.
	platform.stats = statsWithUsage(69.99)
	if _, err := monitor.Step(); err != nil {
		t.Fatal(err)
	}
	if len(platform.resumeCalls) != 1 || platform.resumeCalls[0] != 2001 {
		t.Fatalf("resumeCalls = %v, want [2001]", platform.resumeCalls)
	}
	if len(monitor.Paused()) != 0 {
		t.Fatalf("still paused after recovery: %v", monitor.Paused())
	}

	text := logs.String()
	if !strings.Contains(text, "high memory") || !strings.Contains(text, "memory recovered") {
		t.Errorf("expected transition logs, got:\n%s", text)
	}
}

func TestEligibleProcessesIsReadOnly(t *testing.T) {
	platform := newFakePlatform()
	platform.hogs = []Process{
		{PID: 2001, Name: "chrome", RSSBytes: 512 << 20},
		{PID: 2002, Name: "slack", RSSBytes: 256 << 20},
	}
	monitor, err := NewMonitor(platform, DefaultThresholds(), nil)
	if err != nil {
		t.Fatal(err)
	}
	processes, err := monitor.EligibleProcesses()
	if err != nil {
		t.Fatal(err)
	}
	if len(processes) != 2 || processes[0].PID != 2001 || processes[0].RSSBytes != 512<<20 {
		t.Fatalf("EligibleProcesses() = %+v, want current process snapshots", processes)
	}
	if len(platform.pauseCalls) != 0 || len(monitor.Paused()) != 0 {
		t.Fatalf("read-only process query changed process state: calls=%v paused=%v",
			platform.pauseCalls, monitor.Paused())
	}
}

func TestMonitorPauseSelectionAndResumeErrors(t *testing.T) {
	platform := newFakePlatform()
	platform.stats = statsWithUsage(90)
	platform.hogs = []Process{
		{PID: 500, Name: "system-ish"},
		{PID: 1000, Name: "boundary"},
		{PID: 2002, Name: "slack", RSSBytes: 100},
		{PID: 2001, Name: "chrome", RSSBytes: 900},
	}
	monitor, err := NewMonitor(platform, DefaultThresholds(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := monitor.Step(); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(platform.pauseCalls) != "[2001 2002]" {
		t.Fatalf("pauseCalls = %v, want highest RSS first and low PIDs skipped", platform.pauseCalls)
	}

	// A new eligible process is paused on the next high-memory tick; already
	// paused PIDs are never signaled twice.
	platform.hogs = append(platform.hogs, Process{PID: 2003, Name: "firefox"})
	if _, err := monitor.Step(); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(platform.pauseCalls) != "[2001 2002 2003]" {
		t.Fatalf("pauseCalls after new hog = %v", platform.pauseCalls)
	}

	// 2001 exited, 2002 fails to resume, 2003 resumes. The failed one stays
	// tracked for retry.
	platform.resumeErrs[2001] = fmt.Errorf("wrapped: %w", ErrProcessGone)
	platform.resumeErrs[2002] = errors.New("operation not permitted")
	platform.stats = statsWithUsage(50)
	if _, err := monitor.Step(); err != nil {
		t.Fatal(err)
	}
	paused := monitor.Paused()
	if len(paused) != 1 || paused[0].PID != 2002 {
		t.Fatalf("Paused after partial resume = %+v, want only 2002", paused)
	}
	if errs := monitor.ResumeAll(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "operation not permitted") {
		t.Fatalf("ResumeAll errors = %v", errs)
	}
	delete(platform.resumeErrs, 2002)
	if errs := monitor.ResumeAll(); len(errs) != 0 {
		t.Fatalf("second ResumeAll errors = %v", errs)
	}
	if len(monitor.Paused()) != 0 {
		t.Fatalf("Paused after retry = %+v", monitor.Paused())
	}
}

func TestRunResumesOnCancel(t *testing.T) {
	platform := newFakePlatform()
	platform.stats = statsWithUsage(91)
	platform.hogs = []Process{
		{PID: 3001, Name: "chrome", RSSBytes: 1000},
		{PID: 3002, Name: "slack", RSSBytes: 500},
	}
	platform.pausedCh = make(chan int, 4)
	monitor, err := NewMonitor(platform, Thresholds{HighPercent: 85, LowPercent: 70, Interval: 5 * time.Millisecond}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- monitor.Run(ctx) }()

	for i := 0; i < 2; i++ {
		select {
		case <-platform.pausedCh:
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatal("timed out waiting for Pause")
		}
	}
	// Let at least one more polling tick happen to ensure no duplicate pause.
	time.Sleep(15 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
	paused, resumeCalls := platform.snapshot()
	if len(paused) != 0 {
		t.Errorf("platform still has paused processes: %v", paused)
	}
	if len(resumeCalls) != 2 {
		t.Errorf("resumeCalls = %v, want two distinct resumes", resumeCalls)
	}
	if len(monitor.Paused()) != 0 {
		t.Errorf("monitor still tracks paused processes: %v", monitor.Paused())
	}
}

func TestRunReturnsCleanupErrorsAfterCancel(t *testing.T) {
	platform := newFakePlatform()
	platform.stats = statsWithUsage(95)
	platform.hogs = []Process{{PID: 4001, Name: "spotify"}}
	platform.pausedCh = make(chan int, 1)
	platform.resumeErrs[4001] = errors.New("cannot resume")
	monitor, err := NewMonitor(platform, Thresholds{HighPercent: 85, LowPercent: 70, Interval: 5 * time.Millisecond}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- monitor.Run(ctx) }()
	select {
	case <-platform.pausedCh:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("timed out waiting for Pause")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "cannot resume") {
			t.Fatalf("Run error = %v, want cleanup error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
	if paused := monitor.Paused(); len(paused) != 1 || paused[0].PID != 4001 {
		t.Errorf("failed resume should stay tracked, got %v", paused)
	}
}

func TestStepReadError(t *testing.T) {
	platform := newFakePlatform()
	platform.readErr = errors.New("meminfo exploded")
	monitor, err := NewMonitor(platform, DefaultThresholds(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := monitor.Step(); err == nil {
		t.Fatal("Step should return ReadStats error")
	}
}

func statsWithUsage(percent float64) Stats {
	const total = uint64(1000)
	used := uint64(float64(total) * percent / 100)
	return Stats{TotalBytes: total, AvailableBytes: total - used, UsedBytes: used, UsedPercent: percent}
}

type logBuffer struct {
	mu    sync.Mutex
	lines []string
}

func (l *logBuffer) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

type fakePlatform struct {
	mu          sync.Mutex
	stats       Stats
	readErr     error
	hogs        []Process
	paused      map[int]Process
	pauseCalls  []int
	resumeCalls []int
	pauseErrs   map[int]error
	resumeErrs  map[int]error
	pausedCh    chan int
}

func newFakePlatform() *fakePlatform {
	return &fakePlatform{
		paused:     make(map[int]Process),
		pauseErrs:  make(map[int]error),
		resumeErrs: make(map[int]error),
	}
}

func (f *fakePlatform) ReadStats() (Stats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return Stats{}, f.readErr
	}
	return f.stats, nil
}

func (f *fakePlatform) FindHogs() ([]Process, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Process(nil), f.hogs...), nil
}

func (f *fakePlatform) Pause(process Process) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.pauseErrs[process.PID]; err != nil {
		return err
	}
	f.paused[process.PID] = process
	f.pauseCalls = append(f.pauseCalls, process.PID)
	if f.pausedCh != nil {
		select {
		case f.pausedCh <- process.PID:
		default:
		}
	}
	return nil
}

func (f *fakePlatform) Resume(process Process) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resumeCalls = append(f.resumeCalls, process.PID)
	if err := f.resumeErrs[process.PID]; err != nil {
		return err
	}
	delete(f.paused, process.PID)
	return nil
}

func (f *fakePlatform) snapshot() (map[int]Process, []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	paused := make(map[int]Process, len(f.paused))
	for pid, process := range f.paused {
		paused[pid] = process
	}
	return paused, append([]int(nil), f.resumeCalls...)
}
