//go:build linux

package ram

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

const (
	defaultProcRoot = "/proc"
	minHogPID       = 1000
	maxProcFileSize = 128 * 1024
)

// NewPlatform returns the Linux /proc-backed guard backend.
func NewPlatform() (Platform, error) {
	if _, err := os.Stat(filepath.Join(defaultProcRoot, "meminfo")); err != nil {
		return nil, fmt.Errorf("linux RAM guard requires /proc/meminfo: %w", err)
	}
	return &linuxPlatform{procRoot: defaultProcRoot, uid: os.Getuid()}, nil
}

type linuxPlatform struct {
	procRoot string
	uid      int
}

func (p *linuxPlatform) root() string {
	if p.procRoot == "" {
		return defaultProcRoot
	}
	return p.procRoot
}

func (p *linuxPlatform) ReadStats() (Stats, error) {
	file, err := os.Open(filepath.Join(p.root(), "meminfo"))
	if err != nil {
		return Stats{}, fmt.Errorf("open /proc/meminfo: %w", err)
	}
	defer file.Close()
	stats, err := ParseMeminfo(file)
	if err != nil {
		return Stats{}, fmt.Errorf("read /proc/meminfo: %w", err)
	}
	return stats, nil
}

// FindHogs scans /proc for same-UID, allowlisted browser/chat/music processes.
// It deliberately uses an allowlist so IDEs, terminals, and system daemons can
// never be selected.
func (p *linuxPlatform) FindHogs() ([]Process, error) {
	entries, err := os.ReadDir(p.root())
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p.root(), err)
	}
	hogs := make([]Process, 0, 16)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= minHogPID || pid == os.Getpid() {
			continue
		}
		if process, ok := p.inspect(pid); ok {
			hogs = append(hogs, process)
		}
	}
	sort.Slice(hogs, func(i, j int) bool {
		if hogs[i].RSSBytes != hogs[j].RSSBytes {
			return hogs[i].RSSBytes > hogs[j].RSSBytes
		}
		return hogs[i].PID < hogs[j].PID
	})
	return hogs, nil
}

func (p *linuxPlatform) inspect(pid int) (Process, bool) {
	procPath := filepath.Join(p.root(), strconv.Itoa(pid))
	state, startTime, err := readProcStat(procPath)
	if err != nil {
		return Process{}, false
	}
	// Never take ownership of an already stopped/traced or dead process.
	if state == 'T' || state == 't' || state == 'Z' || state == 'X' || state == 'x' {
		return Process{}, false
	}
	uid, rssBytes, err := readProcStatus(procPath)
	if err != nil || uid != p.uid {
		return Process{}, false
	}
	names, err := readProcessNames(procPath)
	if err != nil {
		return Process{}, false
	}
	name, ok := canonicalHogName(names)
	if !ok {
		return Process{}, false
	}
	return Process{PID: pid, Name: name, RSSBytes: rssBytes, StartTime: startTime}, true
}

func (p *linuxPlatform) Pause(process Process) error {
	if process.PID <= minHogPID {
		return fmt.Errorf("refusing to pause pid %d (must be greater than %d)", process.PID, minHogPID)
	}
	if err := p.verify(process, true); err != nil {
		return err
	}
	if err := syscall.Kill(process.PID, syscall.SIGSTOP); err != nil {
		return signalError("SIGSTOP", process.PID, err)
	}
	return nil
}

func (p *linuxPlatform) Resume(process Process) error {
	if process.PID <= minHogPID {
		return fmt.Errorf("refusing to resume pid %d (must be greater than %d)", process.PID, minHogPID)
	}
	if err := p.verify(process, false); err != nil {
		return err
	}
	if err := syscall.Kill(process.PID, syscall.SIGCONT); err != nil {
		return signalError("SIGCONT", process.PID, err)
	}
	return nil
}

// verify re-checks identity immediately before signaling: start time catches
// PID reuse, UID catches ownership changes, and Pause additionally re-checks
// that the process is still a running allowlisted app.
func (p *linuxPlatform) verify(process Process, checkHog bool) error {
	procPath := filepath.Join(p.root(), strconv.Itoa(process.PID))
	state, startTime, err := readProcStat(procPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: pid %d", ErrProcessGone, process.PID)
		}
		return fmt.Errorf("inspect pid %d: %w", process.PID, err)
	}
	if startTime != process.StartTime {
		return fmt.Errorf("%w: pid %d was reused", ErrProcessGone, process.PID)
	}
	if state == 'Z' || state == 'X' || state == 'x' {
		return fmt.Errorf("%w: pid %d is a zombie", ErrProcessGone, process.PID)
	}
	if checkHog && (state == 'T' || state == 't') {
		return fmt.Errorf("%w: pid %d was already stopped by another process", ErrProcessGone, process.PID)
	}

	uid, _, err := readProcStatus(procPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: pid %d", ErrProcessGone, process.PID)
		}
		return fmt.Errorf("inspect owner of pid %d: %w", process.PID, err)
	}
	if uid != p.uid {
		return fmt.Errorf("%w: pid %d owner changed", ErrProcessGone, process.PID)
	}
	if checkHog {
		names, err := readProcessNames(procPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%w: pid %d", ErrProcessGone, process.PID)
			}
			return fmt.Errorf("inspect name of pid %d: %w", process.PID, err)
		}
		if _, ok := canonicalHogName(names); !ok {
			return fmt.Errorf("%w: pid %d is no longer an allowlisted application", ErrProcessGone, process.PID)
		}
	}
	return nil
}

func signalError(signalName string, pid int, err error) error {
	if errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("%w: pid %d", ErrProcessGone, pid)
	}
	return fmt.Errorf("send %s to pid %d: %w", signalName, pid, err)
}

func readProcStat(procPath string) (state byte, startTime uint64, err error) {
	data, err := readSmallFile(filepath.Join(procPath, "stat"))
	if err != nil {
		return 0, 0, err
	}
	return parseProcStat(data)
}

// parseProcStat extracts state (field 3) and starttime (field 22) from Linux
// /proc/<pid>/stat. The comm field (field 2) may contain spaces and ')' so the
// parser anchors on the last ')'.
func parseProcStat(data []byte) (state byte, startTime uint64, err error) {
	closeParen := bytes.LastIndexByte(data, ')')
	if closeParen < 0 || closeParen+1 >= len(data) {
		return 0, 0, errors.New("malformed /proc stat: missing comm terminator")
	}
	fields := strings.Fields(string(data[closeParen+1:]))
	// fields[0] is field 3 (state); field 22 (starttime) is fields[19].
	if len(fields) < 20 || len(fields[0]) == 0 {
		return 0, 0, errors.New("malformed /proc stat: too few fields")
	}
	startTime, err = strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("malformed /proc stat starttime: %w", err)
	}
	return fields[0][0], startTime, nil
}

// readProcStatus returns the real UID and resident set size in bytes.
func readProcStatus(procPath string) (uid int, rssBytes uint64, err error) {
	data, err := readSmallFile(filepath.Join(procPath, "status"))
	if err != nil {
		return 0, 0, err
	}
	uidFound := false
	for _, line := range strings.Split(string(data), "\n") {
		switch {
		case strings.HasPrefix(line, "Uid:"):
			fields := strings.Fields(strings.TrimPrefix(line, "Uid:"))
			if len(fields) == 0 {
				return 0, 0, errors.New("malformed Uid line in /proc status")
			}
			uid, err = strconv.Atoi(fields[0])
			if err != nil {
				return 0, 0, fmt.Errorf("parse process UID: %w", err)
			}
			uidFound = true
		case strings.HasPrefix(line, "VmRSS:"):
			fields := strings.Fields(strings.TrimPrefix(line, "VmRSS:"))
			if len(fields) == 0 {
				continue
			}
			kib, parseErr := strconv.ParseUint(fields[0], 10, 64)
			if parseErr == nil && kib <= (^uint64(0))/1024 {
				rssBytes = kib * 1024
			}
		}
	}
	if !uidFound {
		return 0, 0, errors.New("process status is missing Uid")
	}
	return uid, rssBytes, nil
}

func readProcessNames(procPath string) ([]string, error) {
	commData, err := readSmallFile(filepath.Join(procPath, "comm"))
	if err != nil {
		return nil, err
	}
	names := []string{strings.TrimSpace(string(commData))}

	if exe, err := os.Readlink(filepath.Join(procPath, "exe")); err == nil {
		exe = strings.TrimSuffix(exe, " (deleted)")
		names = append(names, filepath.Base(exe))
	}
	if cmdline, err := readSmallFile(filepath.Join(procPath, "cmdline")); err == nil && len(cmdline) > 0 {
		argv0 := string(cmdline)
		if nul := strings.IndexByte(argv0, 0); nul >= 0 {
			argv0 = argv0[:nul]
		}
		if argv0 != "" {
			names = append(names, filepath.Base(argv0))
		}
	}
	return names, nil
}

func readSmallFile(filePath string) ([]byte, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, maxProcFileSize))
}

// canonicalHogName maps an allowlisted executable/process name to a stable
// display name. Anything not in this exact allowlist is rejected; in
// particular IDEs (idea, code, etc.), terminals, shells, and system daemons
// never match.
func canonicalHogName(candidates []string) (string, bool) {
	for _, raw := range candidates {
		name := strings.ToLower(filepath.Base(strings.TrimSpace(raw)))
		switch name {
		case "chrome", "google-chrome", "google-chrome-stable":
			return "chrome", true
		case "brave", "brave-browser", "brave-browser-stable":
			return "brave", true
		case "firefox", "firefox-bin", "firefox-esr":
			return "firefox", true
		case "slack":
			return "slack", true
		case "discord":
			return "discord", true
		case "spotify":
			return "spotify", true
		}
	}
	return "", false
}
