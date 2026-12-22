package tui

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"bloatctl/internal/cleaner"
	"bloatctl/internal/scanner"
)

type ScanFunc func(context.Context, func(scanner.Progress)) (scanner.Result, error)
type CleanFunc func(context.Context, []scanner.Candidate, cleaner.Mode, func(cleaner.Progress)) (cleaner.Report, error)

// CleanFlowOptions connects the screens to the existing scan and cleanup
// packages. The callbacks run in Bubble Tea commands, not in the UI loop.
type CleanFlowOptions struct {
	DryRun           bool
	Trash            bool
	InitialResult    *scanner.Result
	InitialGroup     int
	StartAtSelection bool
	Scan             ScanFunc
	Clean            CleanFunc
}

// CleanFlowResult reports whether cleanup reached its completion screen.
type CleanFlowResult struct {
	Report    cleaner.Report
	Completed bool
	Err       error
}

type cleanScreen int

const (
	screenWelcome cleanScreen = iota
	screenScanning
	screenOverview
	screenCategory
	screenArtifact
	screenSelect
	screenRunning
	screenReport
	screenHelp
)

type progressSnapshot struct {
	mu    sync.RWMutex
	value scanner.Progress
}

func (p *progressSnapshot) update(value scanner.Progress) {
	p.mu.Lock()
	if value.DirectoriesVisited > p.value.DirectoriesVisited {
		p.value.DirectoriesVisited = value.DirectoriesVisited
	}
	if value.CandidatesFound > p.value.CandidatesFound {
		p.value.CandidatesFound = value.CandidatesFound
	}
	if value.CandidatesMeasured > p.value.CandidatesMeasured {
		p.value.CandidatesMeasured = value.CandidatesMeasured
	}
	if value.EstimatedBytes > p.value.EstimatedBytes {
		p.value.EstimatedBytes = value.EstimatedBytes
	}
	p.mu.Unlock()
}

func (p *progressSnapshot) read() scanner.Progress {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.value
}

type cleanProgressSnapshot struct {
	mu    sync.RWMutex
	value cleaner.Progress
}

func (p *cleanProgressSnapshot) update(value cleaner.Progress) {
	p.mu.Lock()
	p.value = value
	p.mu.Unlock()
}

func (p *cleanProgressSnapshot) read() cleaner.Progress {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.value
}

type scanFinishedMsg struct {
	result scanner.Result
	err    error
}

type cleanFinishedMsg struct {
	report cleaner.Report
	err    error
}

type scanPulseMsg time.Time
type contextPulseMsg time.Time

type cleanFlowModel struct {
	ctx          context.Context
	options      CleanFlowOptions
	screen       cleanScreen
	helpBack     cleanScreen
	width        int
	height       int
	scrollOffset int

	scanCancel       context.CancelFunc
	progress         *progressSnapshot
	scanStarted      time.Time
	scanErr          error
	result           scanner.Result
	groupIndex       int
	itemIndex        int
	categoryExpanded bool

	detail        scanner.Candidate
	detailBack    cleanScreen
	picker        Model
	hasPicker     bool
	cleanCancel   context.CancelFunc
	cleanProgress *cleanProgressSnapshot
	stoppingClean bool
	report        cleaner.Report
	reportErr     error
	completed     bool
}

func newCleanFlowModel(ctx context.Context, options CleanFlowOptions) cleanFlowModel {
	if ctx == nil {
		ctx = context.Background()
	}
	model := cleanFlowModel{
		ctx:              ctx,
		options:          options,
		screen:           screenWelcome,
		width:            defaultWidth,
		height:           defaultHeight,
		categoryExpanded: true,
	}
	if options.InitialResult != nil {
		model.result = *options.InitialResult
		if options.StartAtSelection {
			model.openPicker()
		} else {
			model.screen = screenOverview
		}
	}
	return model
}

func (m cleanFlowModel) Init() tea.Cmd {
	return tea.Tick(200*time.Millisecond, func(t time.Time) tea.Msg { return contextPulseMsg(t) })
}

func (m cleanFlowModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.hasPicker {
			updated, _ := m.picker.Update(msg)
			m.picker = updated.(Model)
		}
	case scanFinishedMsg:
		scanVisible := m.screen == screenScanning
		scanInHelp := m.screen == screenHelp && m.helpBack == screenScanning
		if !scanVisible && !scanInHelp {
			return m, nil
		}
		if m.scanCancel != nil {
			m.scanCancel()
			m.scanCancel = nil
		}
		if msg.err != nil {
			m.scanErr = msg.err
			if scanInHelp {
				m.helpBack = screenWelcome
				return m, nil
			}
			m.screen = screenWelcome
			return m, nil
		}
		m.result = msg.result
		m.groupIndex, m.itemIndex = 0, 0
		m.categoryExpanded = true
		if scanInHelp {
			m.helpBack = screenOverview
			return m, nil
		}
		m.screen = screenOverview
		return m, nil
	case cleanFinishedMsg:
		if m.cleanCancel != nil {
			m.cleanCancel()
			m.cleanCancel = nil
		}
		m.report = msg.report
		m.reportErr = msg.err
		m.completed = true
		m.screen = screenReport
		return m, nil
	case contextPulseMsg:
		if m.ctx.Err() != nil {
			activeScreen := m.screen
			if activeScreen == screenHelp {
				activeScreen = m.helpBack
			}
			if activeScreen == screenRunning {
				m.screen = screenRunning
				m.stopCleanup()
				return m, tea.Tick(200*time.Millisecond, func(t time.Time) tea.Msg { return contextPulseMsg(t) })
			}
			if m.scanCancel != nil {
				m.scanCancel()
			}
			return m, tea.Quit
		}
		return m, tea.Tick(200*time.Millisecond, func(t time.Time) tea.Msg { return contextPulseMsg(t) })
	case scanPulseMsg:
		if m.screen == screenScanning || m.screen == screenRunning {
			return m, tea.Tick(120*time.Millisecond, func(t time.Time) tea.Msg { return scanPulseMsg(t) })
		}
	case tea.KeyMsg:
		return m.updateKey(msg)
	}
	return m, nil
}

func (m cleanFlowModel) updateKey(message tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := message.String()
	if key != "pgup" && key != "pgdown" && key != "?" && key != "h" && m.screen != screenSelect {
		m.scrollOffset = 0
	}
	if m.screen != screenSelect {
		switch key {
		case "pgup":
			m.scrollOffset -= maxInt(1, m.height/2)
			return m, nil
		case "pgdown":
			m.scrollOffset += maxInt(1, m.height/2)
			return m, nil
		}
	}
	if m.screen == screenHelp {
		if key == "q" {
			m.screen = m.helpBack
			m.scrollOffset = 0
			return m, nil
		}
		if key == "ctrl+c" {
			m.screen = m.helpBack
			return m.updateKey(message)
		}
		if key == "esc" || key == "enter" || key == "?" || key == "h" {
			m.screen = m.helpBack
			m.scrollOffset = 0
		}
		return m, nil
	}
	if key == "?" || key == "h" || key == "f1" {
		m.helpBack = m.screen
		m.screen = screenHelp
		m.scrollOffset = 0
		return m, nil
	}
	if key == "ctrl+c" || key == "q" {
		switch m.screen {
		case screenScanning:
			if m.scanCancel != nil {
				m.scanCancel()
			}
			return m, tea.Quit
		case screenRunning:
			m.stopCleanup()
			return m, nil
		case screenReport:
			return m, tea.Quit
		case screenArtifact, screenCategory:
			return m, tea.Quit
		case screenSelect:
			return m, tea.Quit
		default:
			return m, tea.Quit
		}
	}

	switch m.screen {
	case screenWelcome:
		if key == "enter" || key == "s" {
			return m.beginScan()
		}
	case screenScanning:
		if key == "esc" {
			if m.scanCancel != nil {
				m.scanCancel()
			}
			m.screen = screenWelcome
			return m, nil
		}
	case screenOverview:
		switch key {
		case "up", "k":
			m.moveGroup(-1)
		case "down", "j":
			m.moveGroup(1)
		case "enter", "right":
			if len(m.result.Groups) > 0 {
				m.itemIndex = 0
				m.categoryExpanded = true
				m.screen = screenCategory
			}
		case "c":
			m.openPicker()
		case "r":
			return m.beginScan()
		}
	case screenCategory:
		switch key {
		case "up", "k":
			if m.categoryExpanded {
				m.moveItem(-1)
			}
		case "down", "j":
			if m.categoryExpanded {
				m.moveItem(1)
			}
		case " ":
			m.categoryExpanded = !m.categoryExpanded
		case "enter", "d", "right":
			if candidate, ok := m.currentCandidate(); ok && m.categoryExpanded {
				m.detail = candidate
				m.detailBack = screenCategory
				m.screen = screenArtifact
			}
		case "c":
			m.openPicker()
		case "esc", "left", "b":
			m.screen = screenOverview
		}
	case screenArtifact:
		switch key {
		case "esc", "left", "b":
			m.screen = m.detailBack
		case "up", "k":
			if m.detailBack == screenCategory {
				m.moveItem(-1)
				if candidate, ok := m.currentCandidate(); ok {
					m.detail = candidate
				}
			}
		case "down", "j":
			if m.detailBack == screenCategory {
				m.moveItem(1)
				if candidate, ok := m.currentCandidate(); ok {
					m.detail = candidate
				}
			}
		case "c":
			m.openPicker()
		}
	case screenSelect:
		if key == "esc" || key == "b" {
			if m.picker.mode == viewConfirm {
				next, cmd := m.picker.Update(message)
				m.picker = next.(Model)
				return m, cmd
			}
			m.screen = screenOverview
			return m, nil
		}
		if key == "d" {
			if candidate, ok := m.pickerCandidate(); ok {
				m.detail = candidate
				m.detailBack = screenSelect
				m.screen = screenArtifact
			}
			return m, nil
		}
		next, cmd := m.picker.Update(message)
		m.picker = next.(Model)
		if key == "m" || key == "M" {
			m.options.Trash = m.picker.opts.Trash
		}
		if m.picker.Result().Confirmed {
			return m.beginCleanup()
		}
		return m, cmd
	case screenRunning:
		if key == "esc" {
			m.stopCleanup()
		}
	case screenReport:
		if key == "enter" || key == "esc" || key == " " {
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m cleanFlowModel) beginScan() (tea.Model, tea.Cmd) {
	if m.options.Scan == nil {
		m.scanErr = errors.New("scan operation is not configured")
		m.screen = screenWelcome
		return m, nil
	}
	if m.scanCancel != nil {
		m.scanCancel()
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.scanCancel = cancel
	m.progress = &progressSnapshot{}
	m.scanErr = nil
	m.scanStarted = time.Now()
	m.screen = screenScanning
	scan := m.options.Scan
	progress := m.progress
	scanCmd := func() tea.Msg {
		result, err := scan(ctx, progress.update)
		return scanFinishedMsg{result: result, err: err}
	}
	tickCmd := tea.Tick(120*time.Millisecond, func(t time.Time) tea.Msg { return scanPulseMsg(t) })
	return m, tea.Batch(scanCmd, tickCmd)
}

func (m cleanFlowModel) beginCleanup() (tea.Model, tea.Cmd) {
	if m.options.Clean == nil {
		m.reportErr = errors.New("cleanup operation is not configured")
		m.screen = screenReport
		m.completed = true
		return m, nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.cleanCancel = cancel
	m.cleanProgress = &cleanProgressSnapshot{}
	m.stoppingClean = false
	m.scanStarted = time.Now()
	selected := m.picker.Result().Selected
	m.screen = screenRunning
	clean := m.options.Clean
	progress := m.cleanProgress
	mode := cleaner.ModePermanent
	if m.options.DryRun {
		mode = cleaner.ModeDryRun
	} else if m.picker.opts.Trash {
		mode = cleaner.ModeTrash
	}
	cleanCmd := func() tea.Msg {
		report, err := clean(ctx, selected, mode, progress.update)
		return cleanFinishedMsg{report: report, err: err}
	}
	tickCmd := tea.Tick(120*time.Millisecond, func(t time.Time) tea.Msg { return scanPulseMsg(t) })
	return m, tea.Batch(cleanCmd, tickCmd)
}

func (m *cleanFlowModel) stopCleanup() {
	if m.cleanCancel != nil {
		m.stoppingClean = true
		m.cleanCancel()
	}
}

func (m *cleanFlowModel) openPicker() {
	if !m.hasPicker {
		m.picker = NewModel(m.result, Options{DryRun: m.options.DryRun, Trash: m.options.Trash})
		if m.options.InitialGroup >= 0 && m.options.InitialGroup < len(m.result.Groups) {
			for index, row := range m.picker.rows {
				if row.kind == rowHeader && row.group == m.options.InitialGroup {
					m.picker.setCursor(index)
					break
				}
			}
		}
		m.hasPicker = true
	}
	m.screen = screenSelect
}

func (m *cleanFlowModel) moveGroup(delta int) {
	if len(m.result.Groups) == 0 {
		m.groupIndex = 0
		return
	}
	m.groupIndex += delta
	if m.groupIndex < 0 {
		m.groupIndex = 0
	}
	if m.groupIndex >= len(m.result.Groups) {
		m.groupIndex = len(m.result.Groups) - 1
	}
	m.itemIndex = 0
}

func (m *cleanFlowModel) moveItem(delta int) {
	if m.groupIndex < 0 || m.groupIndex >= len(m.result.Groups) {
		m.itemIndex = 0
		return
	}
	items := m.result.Groups[m.groupIndex].Candidates
	if len(items) == 0 {
		m.itemIndex = 0
		return
	}
	m.itemIndex += delta
	if m.itemIndex < 0 {
		m.itemIndex = 0
	}
	if m.itemIndex >= len(items) {
		m.itemIndex = len(items) - 1
	}
}

func (m cleanFlowModel) currentCandidate() (scanner.Candidate, bool) {
	if m.groupIndex < 0 || m.groupIndex >= len(m.result.Groups) {
		return scanner.Candidate{}, false
	}
	items := m.result.Groups[m.groupIndex].Candidates
	if m.itemIndex < 0 || m.itemIndex >= len(items) {
		return scanner.Candidate{}, false
	}
	return items[m.itemIndex], true
}

func (m cleanFlowModel) pickerCandidate() (scanner.Candidate, bool) {
	if m.picker.cursor < 0 || m.picker.cursor >= len(m.picker.rows) {
		return scanner.Candidate{}, false
	}
	row := m.picker.rows[m.picker.cursor]
	if row.kind != rowItem || row.group < 0 || row.group >= len(m.result.Groups) {
		return scanner.Candidate{}, false
	}
	items := m.result.Groups[row.group].Candidates
	if row.item < 0 || row.item >= len(items) {
		return scanner.Candidate{}, false
	}
	return items[row.item], true
}

func (m cleanFlowModel) Result() CleanFlowResult {
	return CleanFlowResult{Report: m.report, Completed: m.completed, Err: m.reportErr}
}

// RunClean owns the interactive scan, review, and cleanup lifecycle.
func RunClean(ctx context.Context, options CleanFlowOptions) (CleanFlowResult, error) {
	if options.Scan == nil && options.InitialResult == nil {
		return CleanFlowResult{}, errors.New("scan operation is required")
	}
	if options.Clean == nil {
		return CleanFlowResult{}, errors.New("cleanup operation is required")
	}
	model := newCleanFlowModel(ctx, options)
	program := tea.NewProgram(model, tea.WithAltScreen())
	finalModel, err := program.Run()
	if err != nil {
		return CleanFlowResult{}, fmt.Errorf("run cleanup experience: %w", err)
	}
	finished, ok := finalModel.(cleanFlowModel)
	if !ok {
		return CleanFlowResult{}, fmt.Errorf("cleanup experience returned unexpected model %T", finalModel)
	}
	return finished.Result(), nil
}
