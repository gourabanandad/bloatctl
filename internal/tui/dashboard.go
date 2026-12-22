// Package tui implements the interactive Bubble Tea cleanup dashboard.
package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"bloatctl/internal/scanner"
)

const (
	defaultWidth  = 100
	defaultHeight = 30
)

// Options controls cleanup wording and confirmation behavior.
type Options struct {
	DryRun bool
	// Trash means selected folders are moved to the XDG Trash. When Trash is
	// false and DryRun is false, the confirmation warns about permanent delete.
	Trash bool
}

// Result is returned after the dashboard exits.
type Result struct {
	Confirmed bool
	Selected  []scanner.Candidate
}

type rowKind int

const (
	rowHeader rowKind = iota
	rowItem
)

type row struct {
	kind  rowKind
	group int
	item  int
	path  string
	size  int64
	label string
}

type viewMode int

const (
	viewList viewMode = iota
	viewConfirm
)

// Model is the Bubble Tea model for selecting cleanup candidates.
type Model struct {
	scan     scanner.Result
	opts     Options
	rows     []row
	selected map[string]bool

	cursor    int
	offset    int
	width     int
	height    int
	mode      viewMode
	status    string
	confirmed bool
}

var (
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("62")).Padding(0, 1)
	headerStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("39"))
	selectedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	partialStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	summaryStyle  = lipgloss.NewStyle().Bold(true)
	mutedStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	warningStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214"))
	dangerStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("196"))
	boxStyle      = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("62")).Padding(1, 2)
)

// NewModel builds a dashboard model with no folders selected.
func NewModel(scan scanner.Result, opts Options) Model {
	model := Model{
		scan:     scan,
		opts:     opts,
		selected: make(map[string]bool),
		width:    defaultWidth,
		height:   defaultHeight,
	}
	for groupIndex, group := range scan.Groups {
		model.rows = append(model.rows, row{
			kind: rowHeader, group: groupIndex, size: group.SizeBytes,
			label: fmt.Sprintf("%s (%d folders)", group.Toolchain, len(group.Candidates)),
		})
		for itemIndex, candidate := range group.Candidates {
			model.rows = append(model.rows, row{
				kind: rowItem, group: groupIndex, item: itemIndex,
				path: candidate.Path, size: candidate.SizeBytes, label: candidate.DisplayPath,
			})
		}
	}
	return model
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m Model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.clampOffset()
		return m, nil
	case tea.KeyMsg:
		key := msg.String()
		if key == "ctrl+c" {
			return m, tea.Quit
		}
		if m.mode == viewConfirm {
			switch key {
			case "y", "Y":
				m.confirmed = true
				return m, tea.Quit
			case "n", "N", "esc", "backspace":
				m.mode = viewList
				m.status = ""
			case "q", "Q":
				return m, tea.Quit
			}
			// Deliberately ignore Enter here: opening the confirmation with
			// Enter must not confirm it through key repeat or a double press.
			return m, nil
		}

		switch key {
		case "q", "Q", "esc":
			return m, tea.Quit
		case "up", "k":
			m.moveCursor(-1)
		case "down", "j":
			m.moveCursor(1)
		case "pgup", "ctrl+b":
			m.moveCursor(-m.listHeight())
		case "pgdown", "ctrl+f":
			m.moveCursor(m.listHeight())
		case "home", "g":
			m.setCursor(0)
		case "end", "G":
			m.setCursor(len(m.rows) - 1)
		case " ", "space":
			if len(m.rows) > 0 && m.cursor >= 0 && m.cursor < len(m.rows) {
				m.toggleRow(m.rows[m.cursor])
				m.status = ""
			}
		case "a", "A":
			m.selectAll(true)
			m.status = ""
		case "n", "N":
			m.selectAll(false)
			m.status = ""
		case "enter":
			if m.selectedCount() == 0 {
				m.status = "Select at least one folder first."
			} else {
				m.mode = viewConfirm
				m.status = ""
			}
		}
	}
	return m, nil
}

func (m *Model) moveCursor(delta int) {
	if len(m.rows) == 0 {
		return
	}
	m.setCursor(m.cursor + delta)
}

func (m *Model) setCursor(position int) {
	if len(m.rows) == 0 {
		m.cursor = 0
		m.offset = 0
		return
	}
	if position < 0 {
		position = 0
	}
	if position >= len(m.rows) {
		position = len(m.rows) - 1
	}
	m.cursor = position
	m.status = ""
	m.clampOffset()
}

func (m *Model) clampOffset() {
	if len(m.rows) == 0 {
		m.cursor, m.offset = 0, 0
		return
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.rows) {
		m.cursor = len(m.rows) - 1
	}
	visible := m.listHeight()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+visible {
		m.offset = m.cursor - visible + 1
	}
	maxOffset := len(m.rows) - visible
	if maxOffset < 0 {
		maxOffset = 0
	}
	if m.offset > maxOffset {
		m.offset = maxOffset
	}
	if m.offset < 0 {
		m.offset = 0
	}
}

func (m *Model) toggleRow(r row) {
	group := m.scan.Groups[r.group]
	switch r.kind {
	case rowHeader:
		selected, total := m.groupSelection(r.group)
		if selected == total && total > 0 {
			for _, candidate := range group.Candidates {
				delete(m.selected, candidate.Path)
			}
		} else {
			for _, candidate := range group.Candidates {
				m.selected[candidate.Path] = true
			}
		}
	case rowItem:
		if m.selected[r.path] {
			delete(m.selected, r.path)
		} else {
			m.selected[r.path] = true
		}
	}
}

func (m *Model) selectAll(selected bool) {
	if selected {
		for _, group := range m.scan.Groups {
			for _, candidate := range group.Candidates {
				m.selected[candidate.Path] = true
			}
		}
		return
	}
	m.selected = make(map[string]bool)
}

func (m Model) groupSelection(groupIndex int) (selected, total int) {
	group := m.scan.Groups[groupIndex]
	total = len(group.Candidates)
	for _, candidate := range group.Candidates {
		if m.selected[candidate.Path] {
			selected++
		}
	}
	return selected, total
}

func (m Model) selectedCount() int {
	count, _ := m.selectedStats()
	return count
}

func (m Model) selectedStats() (count int, bytes int64) {
	for _, group := range m.scan.Groups {
		for _, candidate := range group.Candidates {
			if m.selected[candidate.Path] {
				count++
				bytes += candidate.SizeBytes
			}
		}
	}
	return count, bytes
}

func (m Model) selectedCandidates() []scanner.Candidate {
	var selected []scanner.Candidate
	for _, group := range m.scan.Groups {
		for _, candidate := range group.Candidates {
			if m.selected[candidate.Path] {
				selected = append(selected, candidate)
			}
		}
	}
	return selected
}

// Result returns the confirmed selection. A cancelled dashboard returns the
// zero Result.
func (m Model) Result() Result {
	if !m.confirmed {
		return Result{}
	}
	return Result{Confirmed: true, Selected: m.selectedCandidates()}
}

func (m Model) renderWidth() int {
	width := m.width
	if width <= 0 {
		width = defaultWidth
	}
	if width < 20 {
		width = 20
	}
	if width > 200 {
		width = 200
	}
	return width
}

func (m Model) listHeight() int {
	height := m.height
	if height <= 0 {
		height = defaultHeight
	}
	visible := height - 6 // title, summary, blank, blank, status, footer
	if visible < 3 {
		visible = 3
	}
	return visible
}

// View implements tea.Model.
func (m Model) View() string {
	if m.mode == viewConfirm {
		return m.confirmView()
	}
	return m.listView()
}

func (m Model) listView() string {
	width := m.renderWidth()
	selectedCount, selectedBytes := m.selectedStats()

	var lines []string
	title := titleStyle.Render("bloatctl clean")
	switch {
	case m.opts.DryRun:
		title += "  " + warningStyle.Render("DRY RUN") + " " + mutedStyle.Render("no files will be changed")
	case m.opts.Trash:
		title += "  " + selectedStyle.Render("TRASH") + " " + mutedStyle.Render("selected folders move to XDG Trash")
	default:
		title += "  " + dangerStyle.Render("PERMANENT") + " " + mutedStyle.Render("selected folders are deleted")
	}
	lines = append(lines, title)
	summary := fmt.Sprintf("Total reclaimable: %s across %d folders   |   Selected: %s (%d folders)",
		scanner.FormatGB(m.scan.TotalBytes), m.scan.TotalFolders,
		scanner.FormatGB(selectedBytes), selectedCount)
	lines = append(lines, summaryStyle.Render(summary), "")

	visible := m.listHeight()
	if len(m.rows) == 0 {
		lines = append(lines, mutedStyle.Render("No reclaimable developer junk found."))
	} else {
		end := m.offset + visible
		if end > len(m.rows) {
			end = len(m.rows)
		}
		for index := m.offset; index < end; index++ {
			lines = append(lines, m.renderRow(index, width))
		}
	}
	lines = append(lines, "")
	if m.status != "" {
		lines = append(lines, warningStyle.Render(m.status))
	} else {
		lines = append(lines, "")
	}
	footer := "Space: toggle | a: all | n: none | Enter: review | q: quit"
	if len(m.rows) > visible {
		footer += fmt.Sprintf("   [rows %d-%d of %d]", m.offset+1, min(m.offset+visible, len(m.rows)), len(m.rows))
	}
	lines = append(lines, mutedStyle.Render(footer))
	return strings.Join(lines, "\n")
}

func (m Model) renderRow(index, width int) string {
	r := m.rows[index]
	isCursor := index == m.cursor

	var checkbox, left string
	state := "none"
	switch r.kind {
	case rowHeader:
		selected, total := m.groupSelection(r.group)
		checkbox, state = checkboxFor(selected, total)
		left = fmt.Sprintf("%s %s", checkbox, r.label)
	case rowItem:
		if m.selected[r.path] {
			checkbox, state = "[x]", "all"
		} else {
			checkbox, state = "[ ]", "none"
		}
		left = fmt.Sprintf("    %s %s", checkbox, r.label)
	}

	marker := "  "
	if isCursor {
		marker = "> "
	}
	left = marker + left
	right := scanner.FormatBytes(r.size)
	if runeLen(left)+runeLen(right)+1 > width {
		left = truncateRunes(left, max(4, width-runeLen(right)-1))
	}
	gap := width - runeLen(left) - runeLen(right)
	if gap < 1 {
		gap = 1
	}
	line := left + strings.Repeat(" ", gap) + right
	if runeLen(line) < width {
		line += strings.Repeat(" ", width-runeLen(line))
	}

	style := lipgloss.NewStyle()
	switch state {
	case "all":
		style = style.Foreground(lipgloss.Color("42"))
	case "partial":
		style = style.Foreground(lipgloss.Color("214"))
	default:
		if r.kind == rowHeader {
			style = style.Foreground(lipgloss.Color("39")).Bold(true)
		}
	}
	if r.kind == rowHeader && state == "all" {
		style = style.Bold(true)
	}
	if isCursor {
		style = style.Background(lipgloss.Color("237")).Bold(true)
	}
	return style.Render(line)
}

func (m Model) confirmView() string {
	selected := m.selectedCandidates()
	var totalBytes int64
	for _, candidate := range selected {
		totalBytes += candidate.SizeBytes
	}

	title := "Confirm cleanup"
	var action, detail string
	var actionStyle lipgloss.Style
	switch {
	case m.opts.DryRun:
		title = "Confirm dry run"
		action = fmt.Sprintf("Validate and simulate cleaning %d folder(s) (%s)?", len(selected), scanner.FormatGB(totalBytes))
		detail = "No files will be moved or deleted."
		actionStyle = warningStyle
	case m.opts.Trash:
		action = fmt.Sprintf("Move %d folder(s) (%s) to Trash?", len(selected), scanner.FormatGB(totalBytes))
		detail = "Folders can be restored from Trash until it is emptied."
		actionStyle = selectedStyle
	default:
		title = "Confirm permanent delete"
		action = fmt.Sprintf("Permanently delete %d folder(s) (%s)?", len(selected), scanner.FormatGB(totalBytes))
		detail = "This cannot be undone."
		actionStyle = dangerStyle
	}

	boxWidth := m.renderWidth() - 6
	if boxWidth < 44 {
		boxWidth = 44
	}
	if boxWidth > 86 {
		boxWidth = 86
	}

	var lines []string
	lines = append(lines, headerStyle.Render(title), "")
	lines = append(lines, actionStyle.Render(truncateRunes(action, boxWidth-4)))
	if detail != "" {
		lines = append(lines, mutedStyle.Render(truncateRunes(detail, boxWidth-4)))
	}
	lines = append(lines, "", summaryStyle.Render("Selected folders:"))
	maxShown := len(selected)
	if maxShown > 10 {
		maxShown = 10
	}
	for _, candidate := range selected[:maxShown] {
		entry := fmt.Sprintf("  %s  (%s)", candidate.DisplayPath, scanner.FormatBytes(candidate.SizeBytes))
		lines = append(lines, truncateRunes(entry, boxWidth-4))
	}
	if len(selected) > maxShown {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("  ... and %d more", len(selected)-maxShown)))
	}
	lines = append(lines, "", warningStyle.Render("Press y to confirm, n or esc to go back, q to cancel."))
	return "\n" + boxStyle.Render(strings.Join(lines, "\n")) + "\n"
}

func checkboxFor(selected, total int) (string, string) {
	switch {
	case total > 0 && selected == total:
		return "[x]", "all"
	case selected > 0:
		return "[-]", "partial"
	default:
		return "[ ]", "none"
	}
}

func runeLen(s string) int {
	return len([]rune(s))
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	if limit <= 3 {
		return string(runes[:limit])
	}
	return string(runes[:limit-3]) + "..."
}

// Run starts the full-screen cleanup dashboard and returns the confirmed
// selection. It does not perform any filesystem changes itself.
func Run(scan scanner.Result, opts Options) (Result, error) {
	model := NewModel(scan, opts)
	program := tea.NewProgram(model, tea.WithAltScreen())
	finalModel, err := program.Run()
	if err != nil {
		return Result{}, fmt.Errorf("run cleanup dashboard: %w", err)
	}
	finished, ok := finalModel.(Model)
	if !ok {
		return Result{}, fmt.Errorf("cleanup dashboard returned unexpected model %T", finalModel)
	}
	return finished.Result(), nil
}
