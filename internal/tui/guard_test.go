package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"bloatctl/internal/ram"
)

type guardTestPlatform struct {
	stats   ram.Stats
	process ram.Process
	paused  []ram.Process
	resumed []ram.Process
}

func (p *guardTestPlatform) ReadStats() (ram.Stats, error) { return p.stats, nil }
func (p *guardTestPlatform) FindHogs() ([]ram.Process, error) {
	return []ram.Process{p.process}, nil
}
func (p *guardTestPlatform) Pause(process ram.Process) error {
	p.paused = append(p.paused, process)
	return nil
}
func (p *guardTestPlatform) Resume(process ram.Process) error {
	p.resumed = append(p.resumed, process)
	return nil
}

func TestGuardDashboardResizesAndResumesOnExit(t *testing.T) {
	platform := &guardTestPlatform{
		stats:   ram.Stats{TotalBytes: 16 << 30, AvailableBytes: 1 << 30, UsedBytes: 15 << 30, UsedPercent: 93.75},
		process: ram.Process{PID: 1234, Name: "firefox", RSSBytes: 512 << 20},
	}
	thresholds := ram.Thresholds{HighPercent: 85, LowPercent: 70, Interval: 3 * time.Second}
	monitor, err := ram.NewMonitor(platform, thresholds, nil)
	if err != nil {
		t.Fatal(err)
	}
	model := newGuardModel(context.Background(), monitor, thresholds, nil)
	if !model.stepActive {
		t.Fatal("initial memory sample must be marked active before the first command")
	}
	stats, err := monitor.Step()
	if err != nil {
		t.Fatal(err)
	}
	if stats.UsedPercent < thresholds.HighPercent || len(monitor.Paused()) != 1 {
		t.Fatalf("monitor did not pause allowlisted process: stats=%+v paused=%v", stats, monitor.Paused())
	}

	next, _ := model.Update(guardStepMsg{
		stats: stats, paused: monitor.Paused(), eligible: []ram.Process{platform.process},
	})
	model = next.(guardModel)
	if view := model.View(); !strings.Contains(view, "MEMORY IN USE") ||
		!strings.Contains(view, "firefox") || !strings.Contains(view, "Paused by bloatctl") {
		t.Fatalf("dashboard is missing live resource or process details:\n%s", view)
	}
	for _, size := range [][2]int{{48, 12}, {48, 24}, {80, 24}, {110, 34}, {160, 40}} {
		next, _ := model.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		model = next.(guardModel)
		viewLines := strings.Split(model.View(), "\n")
		if len(viewLines) > size[1] {
			t.Errorf("guard at %dx%d renders %d rows", size[0], size[1], len(viewLines))
		}
		for lineNumber, line := range viewLines {
			if width := lipgloss.Width(line); width > size[0] {
				t.Errorf("guard at %dx%d line %d is %d columns: %q",
					size[0], size[1], lineNumber+1, width, line)
			}
		}
		if size == [2]int{160, 40} {
			view := strings.Join(viewLines, "\n")
			for _, want := range []string{"Intervention threshold", "GUARD POLICY", "Paused by bloatctl"} {
				if !strings.Contains(view, want) {
					t.Errorf("wide guard dashboard missing %q:\n%s", want, view)
				}
			}
		}
	}
	next, _ = model.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	model = next.(guardModel)
	next, _ = model.Update(runeKey('h'))
	model = next.(guardModel)
	viewLines := strings.Split(model.View(), "\n")
	if len(viewLines) > 24 {
		t.Errorf("guard help renders %d rows at 80x24", len(viewLines))
	}
	for lineNumber, line := range viewLines {
		if width := lipgloss.Width(line); width > 80 {
			t.Errorf("guard help line %d is %d columns: %q", lineNumber+1, width, line)
		}
	}
	next, _ = model.Update(runeKey('h'))
	model = next.(guardModel)
	next, _ = model.Update(tea.WindowSizeMsg{Width: 48, Height: 16})
	model = next.(guardModel)
	next, _ = model.Update(runeKey('h'))
	model = next.(guardModel)
	for lineNumber, line := range strings.Split(model.View(), "\n") {
		if width := lipgloss.Width(line); width > 48 {
			t.Errorf("compact guard help line %d is %d columns", lineNumber+1, width)
		}
	}
	next, _ = model.Update(runeKey('h'))
	model = next.(guardModel)
	next, _ = model.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	model = next.(guardModel)
	next, _ = model.Update(guardStepMsg{
		stats: stats, paused: monitor.Paused(), eligible: []ram.Process{platform.process},
		err: errors.New("memory sample unavailable"), processErr: errors.New("process scan unavailable"),
	})
	model = next.(guardModel)
	for _, want := range []string{"Memory sample failed", "Process scan failed"} {
		if !strings.Contains(model.View(), want) {
			t.Errorf("wide guard dashboard missing error %q:\n%s", want, model.View())
		}
	}
	next, cmd := model.Update(runeKey('q'))
	model = next.(guardModel)
	if cmd == nil || !model.stopping {
		t.Fatal("quit did not begin orderly guard shutdown")
	}
	result := cmd()
	resumeMsg, ok := result.(guardResumeMsg)
	if !ok {
		t.Fatalf("resume command returned %T", result)
	}
	next, _ = model.Update(resumeMsg)
	model = next.(guardModel)
	if !model.resumed || len(platform.resumed) != 1 {
		t.Fatalf("guard did not resume paused process: state=%+v resumed=%v", model, platform.resumed)
	}
}
