//go:build linux

package ram

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFindHogsAllowlistUIDAndState(t *testing.T) {
	procRoot := t.TempDir()
	uid := os.Getuid()
	otherUID := uid + 1

	writeFakeProc(t, procRoot, 1001, 'S', uid, "chrome", "/opt/google/chrome/chrome", 3000, 111)
	writeFakeProc(t, procRoot, 1002, 'S', uid, "code", "/usr/share/code/code", 9000, 112)                      // IDE
	writeFakeProc(t, procRoot, 1003, 'S', uid, "idea", "/opt/idea/bin/idea", 9000, 113)                        // IDE
	writeFakeProc(t, procRoot, 1004, 'S', uid, "gnome-terminal-", "/usr/bin/gnome-terminal-server", 9000, 114) // terminal
	writeFakeProc(t, procRoot, 1005, 'S', uid, "systemd", "/usr/lib/systemd/systemd", 9000, 115)               // system daemon
	writeFakeProc(t, procRoot, 1006, 'S', otherUID, "slack", "/usr/lib/slack/slack", 9000, 116)                // other user
	writeFakeProc(t, procRoot, 1007, 'T', uid, "discord", "/usr/share/discord/Discord", 9000, 117)             // already stopped
	writeFakeProc(t, procRoot, 1008, 'S', uid, "Discord", "/usr/share/discord/Discord", 1000, 118)
	writeFakeProc(t, procRoot, 1009, 'S', uid, "brave", "/opt/brave.com/brave/brave", 2000, 119)
	writeFakeProc(t, procRoot, 500, 'S', uid, "chrome", "/opt/google/chrome/chrome", 9000, 120) // PID too low
	writeFakeProc(t, procRoot, 1010, 'Z', uid, "chrome", "/opt/google/chrome/chrome", 0, 121)   // zombie
	writeFakeProc(t, procRoot, 1011, 'S', uid, "firefox", "/usr/lib/firefox/firefox", 4000, 122)
	if err := os.MkdirAll(filepath.Join(procRoot, "self"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(procRoot, "meminfo"), []byte("MemTotal: 100 kB\nMemAvailable: 50 kB\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	platform := &linuxPlatform{procRoot: procRoot, uid: uid}
	hogs, err := platform.FindHogs()
	if err != nil {
		t.Fatalf("FindHogs: %v", err)
	}
	wantPIDs := []int{1011, 1001, 1009, 1008} // descending RSS
	wantNames := []string{"firefox", "chrome", "brave", "discord"}
	if len(hogs) != len(wantPIDs) {
		t.Fatalf("FindHogs = %+v, want %d hogs", hogs, len(wantPIDs))
	}
	for i := range wantPIDs {
		if hogs[i].PID != wantPIDs[i] || hogs[i].Name != wantNames[i] {
			t.Errorf("hog[%d] = %+v, want pid %d name %s", i, hogs[i], wantPIDs[i], wantNames[i])
		}
	}

	stats, err := platform.ReadStats()
	if err != nil || stats.UsedPercent != 50 {
		t.Fatalf("ReadStats = %+v, %v", stats, err)
	}
}

func TestCanonicalHogNameAllowlist(t *testing.T) {
	allowed := map[string]string{
		"chrome":                    "chrome",
		"Chrome":                    "chrome",
		"/opt/google/chrome/chrome": "chrome",
		"google-chrome":             "chrome",
		"brave-browser":             "brave",
		"firefox-esr":               "firefox",
		"/usr/lib/firefox/firefox":  "firefox",
		"slack":                     "slack",
		"Discord":                   "discord",
		"spotify":                   "spotify",
	}
	for input, want := range allowed {
		got, ok := canonicalHogName([]string{input})
		if !ok || got != want {
			t.Errorf("canonicalHogName(%q) = %q, %v; want %q, true", input, got, ok, want)
		}
	}
	for _, input := range []string{
		"", ".", "code", "idea", "idea64", "gnome-terminal", "gnome-terminal-server",
		"systemd", "bash", "zsh", "bloatctl", "chrome_crashpad_handler", "chromium",
		"telegram", "zoom", "nautilus", "Xorg", "gnome-shell", "dbus-daemon", "sshd",
	} {
		if got, ok := canonicalHogName([]string{input}); ok {
			t.Errorf("canonicalHogName(%q) = %q, true; want rejected", input, got)
		}
	}
}

func TestParseProcStatHandlesParensInComm(t *testing.T) {
	rest := []string{"S", "1", "1", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "20", "0", "1", "0", "987654321"}
	line := "4321 (my (weird) app) " + strings.Join(rest, " ") + "\n"
	state, start, err := parseProcStat([]byte(line))
	if err != nil {
		t.Fatalf("parseProcStat: %v", err)
	}
	if state != 'S' || start != 987654321 {
		t.Fatalf("state=%q start=%d", state, start)
	}
	if _, _, err := parseProcStat([]byte("123 (no end")); err == nil {
		t.Error("malformed stat without ')' should fail")
	}
	if _, _, err := parseProcStat([]byte("123 (short) S 1 2")); err == nil {
		t.Error("short stat should fail")
	}
}

func TestVerifyRejectsWithoutSignaling(t *testing.T) {
	procRoot := t.TempDir()
	uid := os.Getuid()
	writeFakeProc(t, procRoot, 1500, 'S', uid, "chrome", "/opt/google/chrome/chrome", 100, 10)
	writeFakeProc(t, procRoot, 1501, 'S', uid, "code", "/usr/share/code/code", 100, 11)

	platform := &linuxPlatform{procRoot: procRoot, uid: uid}
	if err := platform.Pause(Process{PID: 1000, Name: "chrome", StartTime: 10}); err == nil {
		t.Error("Pause should reject PID <= 1000")
	}
	if err := platform.Resume(Process{PID: 1000, Name: "chrome", StartTime: 10}); err == nil {
		t.Error("Resume should reject PID <= 1000")
	}
	if err := platform.Pause(Process{PID: 1500, Name: "chrome", StartTime: 999}); !errors.Is(err, ErrProcessGone) {
		t.Errorf("Pause reused PID error = %v, want ErrProcessGone", err)
	}
	if err := platform.Resume(Process{PID: 1500, Name: "chrome", StartTime: 999}); !errors.Is(err, ErrProcessGone) {
		t.Errorf("Resume reused PID error = %v, want ErrProcessGone", err)
	}
	if err := platform.Pause(Process{PID: 1501, Name: "code", StartTime: 11}); !errors.Is(err, ErrProcessGone) {
		t.Errorf("Pause non-allowlisted error = %v, want ErrProcessGone", err)
	}
	state, _, err := readProcStat(filepath.Join(procRoot, "1500"))
	if err != nil || state != 'S' {
		t.Errorf("refused target state changed: state=%q err=%v", state, err)
	}

	writeFakeProc(t, procRoot, 1502, 'T', uid, "chrome", "/opt/google/chrome/chrome", 100, 12)
	if err := platform.Pause(Process{PID: 1502, Name: "chrome", StartTime: 12}); !errors.Is(err, ErrProcessGone) {
		t.Errorf("Pause already-stopped error = %v, want ErrProcessGone", err)
	}
	writeFakeProc(t, procRoot, 1503, 'Z', uid, "chrome", "/opt/google/chrome/chrome", 0, 13)
	if err := platform.Resume(Process{PID: 1503, Name: "chrome", StartTime: 13}); !errors.Is(err, ErrProcessGone) {
		t.Errorf("Resume zombie error = %v, want ErrProcessGone", err)
	}
}

func TestNewPlatform(t *testing.T) {
	platform, err := NewPlatform()
	if err != nil {
		t.Fatalf("NewPlatform: %v", err)
	}
	if platform == nil {
		t.Fatal("NewPlatform returned nil platform")
	}
}

// TestPauseResumeRealProcess exercises SIGSTOP/SIGCONT against a private child
// process copied to a file named "chrome", so no real browser is touched.
func TestPauseResumeRealProcess(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Skipf("cannot locate test executable: %v", err)
	}
	helperPath := filepath.Join(t.TempDir(), "chrome")
	if err := copyExecutable(executable, helperPath); err != nil {
		t.Skipf("cannot create helper executable: %v", err)
	}

	cmd := exec.Command(helperPath, "-test.run=^TestGuardHelperProcess$")
	cmd.Env = append(os.Environ(), "GO_WANT_BLOATCTL_GUARD_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start helper process: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	pid := cmd.Process.Pid
	if pid <= minHogPID {
		t.Skipf("helper pid %d is not above %d", pid, minHogPID)
	}

	procPath := filepath.Join("/proc", strconv.Itoa(pid))
	deadline := time.Now().Add(3 * time.Second)
	for {
		commData, err := os.ReadFile(filepath.Join(procPath, "comm"))
		if err == nil && strings.TrimSpace(string(commData)) == "chrome" {
			break
		}
		if time.Now().After(deadline) {
			t.Skipf("helper comm is not 'chrome': %q err=%v", strings.TrimSpace(string(commData)), err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	state, startTime, err := readProcStat(procPath)
	if err != nil {
		t.Fatalf("read helper stat: %v", err)
	}
	if state == 'T' {
		t.Fatalf("helper unexpectedly already stopped")
	}
	uid, _, err := readProcStatus(procPath)
	if err != nil {
		t.Fatalf("read helper status: %v", err)
	}
	platform := &linuxPlatform{procRoot: "/proc", uid: uid}
	process := Process{PID: pid, Name: "chrome", StartTime: startTime}

	if err := platform.Pause(process); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	waitForState(t, procPath, true, 2*time.Second)
	if err := platform.Resume(process); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitForState(t, procPath, false, 2*time.Second)
}

func TestGuardHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_BLOATCTL_GUARD_HELPER") != "1" {
		return
	}
	for {
		time.Sleep(time.Second)
	}
}

func waitForState(t *testing.T, procPath string, stopped bool, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		state, _, err := readProcStat(procPath)
		if err == nil {
			isStopped := state == 'T' || state == 't'
			if isStopped == stopped {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("process did not reach stopped=%v (last state=%q err=%v)", stopped, state, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func copyExecutable(source, destination string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	return os.WriteFile(destination, data, 0o755)
}

func writeFakeProc(t *testing.T, procRoot string, pid int, state byte, uid int, comm, argv0 string, rssKiB, startTime uint64) {
	t.Helper()
	dir := filepath.Join(procRoot, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rest := []string{
		string(state), "1", "1", "0", "0", "0", "0", "0", "0", "0",
		"0", "0", "0", "0", "0", "20", "0", "1", "0", strconv.FormatUint(startTime, 10),
	}
	stat := fmt.Sprintf("%d (%s) %s\n", pid, comm, strings.Join(rest, " "))
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	status := fmt.Sprintf("Name:\t%s\nState:\tS (sleeping)\nUid:\t%d\t%d\t%d\t%d\nVmRSS:\t  %d kB\n",
		comm, uid, uid, uid, uid, rssKiB)
	if err := os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "comm"), []byte(comm+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(argv0+"\x00--flag\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
}
