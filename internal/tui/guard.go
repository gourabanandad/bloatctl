package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"bloatctl/internal/ram"
)

type guardStepMsg struct {
	stats      ram.Stats
	paused     []ram.Process
	eligible   []ram.Process
	processErr error
	err        error
}

type guardTickMsg time.Time
type guardPulseMsg time.Time

type guardResumeMsg struct {
	errors []error
}

type guardModel struct {
	ctx          context.Context
	monitor      *ram.Monitor
	thresholds   ram.Thresholds
	logs         func() []string
	width        int
	height       int
	stats        ram.Stats
	paused       []ram.Process
	eligible     []ram.Process
	lastErr      error
	processErr   error
	stepActive   bool
	stopping     bool
	resumeActive bool
	resumed      bool
	help         bool
	stopErr      error
}

func newGuardModel(ctx context.Context, monitor *ram.Monitor, thresholds ram.Thresholds, logs func() []string) guardModel {
	if ctx == nil {
		ctx = context.Background()
	}
	if logs == nil {
		logs = func() []string { return nil }
	}
	return guardModel{
		ctx:        ctx,
		monitor:    monitor,
		thresholds: thresholds,
		logs:       logs,
		width:      defaultWidth,
		height:     defaultHeight,
		stepActive: true,
	}
}

func (m guardModel) Init() tea.Cmd {
	return tea.Batch(m.stepCommand(), guardPulseCommand())
}

func (m guardModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case guardStepMsg:
		m.stepActive = false
		m.stats, m.paused, m.eligible = msg.stats, msg.paused, msg.eligible
		m.lastErr, m.processErr = msg.err, msg.processErr
		if m.stopping || m.ctx.Err() != nil {
			m.stopping = true
			return m.beginResume()
		}
		return m, tea.Tick(m.thresholds.Interval, func(t time.Time) tea.Msg { return guardTickMsg(t) })
	case guardTickMsg:
		if m.stopping || m.ctx.Err() != nil {
			m.stopping = true
			if !m.stepActive {
				return m.beginResume()
			}
			return m, nil
		}
		m.stepActive = true
		return m, m.stepCommand()
	case guardPulseMsg:
		if m.resumed {
			return m, nil
		}
		if m.stopping || m.ctx.Err() != nil {
			m.stopping = true
			if !m.stepActive {
				return m.beginResume()
			}
		}
		return m, guardPulseCommand()
	case guardResumeMsg:
		m.resumeActive = false
		m.resumed = true
		m.stopErr = errors.Join(msg.errors...)
		return m, tea.Quit
	case tea.KeyMsg:
		switch message.(tea.KeyMsg).String() {
		case "h", "?":
			m.help = !m.help
		case "esc":
			if m.help {
				m.help = false
			} else {
				m.stopping = true
				if !m.stepActive {
					return m.beginResume()
				}
			}
		case "q", "ctrl+c":
			m.stopping = true
			if !m.stepActive {
				return m.beginResume()
			}
		}
	}
	return m, nil
}

func (m guardModel) stepCommand() tea.Cmd {
	monitor := m.monitor
	return func() tea.Msg {
		stats, err := monitor.Step()
		eligible, processErr := monitor.EligibleProcesses()
		return guardStepMsg{
			stats: stats, paused: monitor.Paused(), eligible: eligible,
			processErr: processErr, err: err,
		}
	}
}

func (m guardModel) resumeCommand() tea.Cmd {
	monitor := m.monitor
	return func() tea.Msg {
		return guardResumeMsg{errors: monitor.ResumeAll()}
	}
}

func (m guardModel) beginResume() (tea.Model, tea.Cmd) {
	if m.resumeActive || m.resumed {
		return m, nil
	}
	m.resumeActive = true
	return m, m.resumeCommand()
}

func guardPulseCommand() tea.Cmd {
	return tea.Tick(200*time.Millisecond, func(t time.Time) tea.Msg { return guardPulseMsg(t) })
}

func (m guardModel) View() string {
	if m.width > 0 && m.width < 40 || m.height > 0 && m.height < 16 {
		return wrapText("Resize terminal to at least 40 columns and 16 rows.", maxInt(1, m.width))
	}
	if m.help {
		return m.helpView()
	}
	return m.dashboardView()
}

func (m guardModel) helpView() string {
	width, height := m.renderWidth(), m.renderHeight()
	body := []string{
		brandStyle.Render("Memory Guard help"),
		"",
		"Guard monitors available system memory at the configured interval.",
		"Only same-user, allowlisted browser, chat, and music apps may be paused.",
		"Paused apps resume when usage falls below the low threshold.",
		"IDE, terminal, shell, and system processes are never eligible.",
		"Stopping guard resumes every process it paused before exit.",
		fmt.Sprintf("Current thresholds: pause at %.0f%%, resume below %.0f%%.",
			m.thresholds.HighPercent, m.thresholds.LowPercent),
	}
	contentWidth := maxInt(8, width-12)
	var wrapped []string
	for _, line := range body {
		if line == "" {
			wrapped = append(wrapped, "")
		} else {
			wrapped = append(wrapped, wrapText(line, contentWidth))
		}
	}
	panel := renderPanel(width, strings.Join(wrapped, "\n"))
	footer := mutedText.Render(wrapText("esc or h back", width-4))
	return fitGuardView(panel+"\n\n"+footer, width, height)
}

func formatRAMBytes(bytes uint64) string {
	value := float64(bytes)
	units := []string{"B", "KB", "MB", "GB", "TB"}
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}

// RunGuard displays monitor samples and always resumes managed processes
// before returning, including when the terminal closes or context is canceled.
func RunGuard(ctx context.Context, monitor *ram.Monitor, thresholds ram.Thresholds, logs func() []string) error {
	if monitor == nil {
		return errors.New("RAM monitor is required")
	}
	model := newGuardModel(ctx, monitor, thresholds, logs)
	program := tea.NewProgram(model, tea.WithAltScreen())
	finalModel, err := program.Run()
	if err != nil {
		resumeErrs := monitor.ResumeAll()
		return errors.Join(fmt.Errorf("run memory guard dashboard: %w", err), errors.Join(resumeErrs...))
	}
	finished, ok := finalModel.(guardModel)
	if !ok {
		resumeErrs := monitor.ResumeAll()
		return errors.Join(fmt.Errorf("memory guard returned unexpected model %T", finalModel), errors.Join(resumeErrs...))
	}
	return finished.stopErr
}
