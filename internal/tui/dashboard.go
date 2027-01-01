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
	scan      scanner.Result
	opts      Options
	rows      []row
	collapsed map[int]bool
	selected  map[string]bool

	cursor    int
	offset    int
	width     int
	height    int
	mode      viewMode
	status    string
	confirmed bool
}

var (
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F8FAFC")).Background(lipgloss.Color("#6D28D9")).Padding(0, 1)
	headerStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#7DD3FC"))
	selectedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#34D399"))
	partialStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#FBBF24"))
	summaryStyle  = lipgloss.NewStyle().Bold(true)
	mutedStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#94A3B8"))
	warningStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FBBF24"))
	dangerStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F87171"))
	boxStyle      = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("#475569")).Padding(1, 2)
)

// NewModel builds a dashboard model with no items selected.
func NewModel(scan scanner.Result, opts Options) Model {
	model := Model{
		scan:      scan,
		opts:      opts,
		collapsed: make(map[int]bool),
		selected:  make(map[string]bool),
		width:     defaultWidth,
		height:    defaultHeight,
	}
	model.rebuildRows()
	return model
}

func (m *Model) rebuildRows() {
	m.rows = nil
	for groupIndex, group := range m.scan.Groups {
		m.rows = append(m.rows, row{
			kind: rowHeader, group: groupIndex, size: group.SizeBytes,
			label: fmt.Sprintf("%s (%d items)", group.Toolchain, group.Items),
		})
		if m.collapsed[groupIndex] {
			continue
		}
		for itemIndex, candidate := range group.Candidates {
			m.rows = append(m.rows, row{
				kind: rowItem, group: groupIndex, item: itemIndex,
				path: candidate.Path, size: candidate.SizeBytes, label: candidate.DisplayPath,
			})
		}
	}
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
		case "left":
			m.setCurrentGroupCollapsed(true)
		case "right":
			m.setCurrentGroupCollapsed(false)
		case "x", "X":
			m.toggleCurrentGroupCollapsed()
		case "e", "E":
			m.setAllGroupsCollapsed(false)
		case "c", "C":
			m.setAllGroupsCollapsed(true)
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
		case "m", "M":
			if !m.opts.DryRun {
				m.opts.Trash = !m.opts.Trash
				if m.opts.Trash {
					m.status = "Removal mode: folders move to Trash; Docker cache pruning stays permanent."
				} else {
					m.status = "Removal mode: permanently delete selected folders."
				}
			}
		case "enter":
			if m.selectedCount() == 0 {
				m.status = "Select at least one item first."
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

func (m *Model) currentRow() (row, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return row{}, false
	}
	return m.rows[m.cursor], true
}

func (m *Model) setCurrentGroupCollapsed(collapsed bool) {
	current, ok := m.currentRow()
	if !ok {
		return
	}
	m.setGroupCollapsed(current.group, collapsed)
}

func (m *Model) toggleCurrentGroupCollapsed() {
	current, ok := m.currentRow()
	if !ok || current.group < 0 || current.group >= len(m.scan.Groups) {
		return
	}
	m.setGroupCollapsed(current.group, !m.collapsed[current.group])
}

func (m *Model) setGroupCollapsed(group int, collapsed bool) {
	if group < 0 || group >= len(m.scan.Groups) || m.collapsed[group] == collapsed {
		return
	}
	target, hasTarget := m.currentRow()
	m.collapsed[group] = collapsed
	m.rebuildRows()
	m.restoreCursor(target, hasTarget)
	m.status = ""
	m.clampOffset()
}

func (m *Model) setAllGroupsCollapsed(collapsed bool) {
	target, hasTarget := m.currentRow()
	for group := range m.scan.Groups {
		m.collapsed[group] = collapsed
	}
	m.rebuildRows()
	m.restoreCursor(target, hasTarget)
	m.status = ""
	m.clampOffset()
}

func (m *Model) restoreCursor(target row, hasTarget bool) {
	if hasTarget && target.kind == rowItem && m.collapsed[target.group] {
		target = row{kind: rowHeader, group: target.group}
	}
	if hasTarget {
		for index, candidate := range m.rows {
			if candidate.kind == target.kind && candidate.group == target.group && candidate.item == target.item {
				m.cursor = index
				return
			}
		}
	}
	if len(m.rows) == 0 {
		m.cursor = 0
		return
	}
	m.cursor = min(target.group, len(m.rows)-1)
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
	return width
}

func (m Model) listHeight() int {
	height := m.height
	if height <= 0 {
		height = defaultHeight
	}
	width := m.renderWidth()
	title := lipgloss.Width(titleStyle.Render("bloatctl clean"))
	mode := "TRASH  " + m.modeDescription()
	if m.opts.DryRun {
		mode = "DRY RUN  no files will be changed"
	} else if !m.opts.Trash {
		mode = "PERMANENT  selected items are cleaned permanently"
	}
	titleLines := 1
	if title+lipgloss.Width(mode)+2 > width {
		titleLines = 2
	}
	selectedCount, selectedBytes := m.selectedStats()
	summary := fmt.Sprintf("Total reclaimable: %s across %d items   |   Selected: %s (%d items)",
		scanner.FormatGB(m.scan.TotalBytes), m.scan.TotalItems,
		scanner.FormatGB(selectedBytes), selectedCount)
	summaryLines := len(strings.Split(wrapText(summary, width), "\n"))
	footer := "Space select · ←/→ fold · e expand · c collapse · a all · n none · Enter review · q quit"
	if !m.opts.DryRun {
		footer = "Space select · ←/→ fold · e expand · c collapse · a all · n none · m mode · Enter review · q quit"
	}
	if len(m.rows) > 0 {
		footer += fmt.Sprintf("   [rows 1-%d of %d]", len(m.rows), len(m.rows))
	}
	footerLines := len(strings.Split(wrapText(footer, width), "\n"))
	visible := height - titleLines - summaryLines - 3 - footerLines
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
	var modeLabel, modeDetail string
	var modeStyle lipgloss.Style
	switch {
	case m.opts.DryRun:
		modeLabel, modeDetail, modeStyle = "DRY RUN", "no files will be changed", warningStyle
	case m.opts.Trash:
		modeLabel, modeDetail, modeStyle = "TRASH", m.modeDescription(), selectedStyle
	default:
		modeLabel, modeDetail, modeStyle = "PERMANENT", "selected items are cleaned permanently", dangerStyle
	}
	modeLine := modeStyle.Render(modeLabel + "  " + modeDetail)
	if lipgloss.Width(title)+lipgloss.Width(modeLine)+2 <= width {
		lines = append(lines, title+"  "+modeLine)
	} else {
		lines = append(lines, title, modeStyle.Render(wrapText(modeLabel+"  "+modeDetail, width)))
	}
	summary := fmt.Sprintf("Total reclaimable: %s across %d items   |   Selected: %s (%d items)",
		scanner.FormatGB(m.scan.TotalBytes), m.scan.TotalItems,
		scanner.FormatGB(selectedBytes), selectedCount)
	lines = append(lines, summaryStyle.Render(wrapText(summary, width)), "")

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
		lines = append(lines, warningStyle.Render(wrapText(m.status, width)))
	} else {
		lines = append(lines, "")
	}
	footer := "Space select · ←/→ fold · e expand · c collapse · a all · n none · Enter review · q quit"
	if !m.opts.DryRun {
		footer = "Space select · ←/→ fold · e expand · c collapse · a all · n none · m mode · Enter review · q quit"
	}
	if len(m.rows) > visible {
		footer += fmt.Sprintf("   [rows %d-%d of %d]", m.offset+1, min(m.offset+visible, len(m.rows)), len(m.rows))
	}
	lines = append(lines, mutedStyle.Render(wrapText(footer, width)))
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
		indicator := "▾"
		if m.collapsed[r.group] {
			indicator = "▸"
		}
		left = fmt.Sprintf("%s %s %s", checkbox, indicator, r.label)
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
		style = style.Foreground(lipgloss.Color("#34D399"))
	case "partial":
		style = style.Foreground(lipgloss.Color("#FBBF24"))
	default:
		if r.kind == rowHeader {
			style = style.Foreground(lipgloss.Color("#7DD3FC")).Bold(true)
		}
	}
	if r.kind == rowHeader && state == "all" {
		style = style.Bold(true)
	}
	if isCursor {
		style = style.Background(lipgloss.Color("#1E293B")).Bold(true)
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
		action = fmt.Sprintf("Validate and simulate cleaning %d item(s) (%s)?", len(selected), scanner.FormatGB(totalBytes))
		detail = "No files will be moved or deleted."
		actionStyle = warningStyle
	case m.opts.Trash:
		if selectedHasDockerBuildCache(selected) {
			if selectedFolderCount(selected) > 0 {
				action = fmt.Sprintf("Clean %d item(s) (%s)?", len(selected), scanner.FormatGB(totalBytes))
				detail = "Selected folders move to Trash. Selected Docker Buildx cache is pruned permanently."
				actionStyle = selectedStyle
			} else {
				title = "Confirm permanent cleanup"
				action = "Prune Docker Buildx cache permanently?"
				detail = "This cannot be undone."
				actionStyle = dangerStyle
			}
		} else {
			action = fmt.Sprintf("Move %d folder(s) (%s) to Trash?", len(selected), scanner.FormatGB(totalBytes))
			detail = "Folders can be restored from Trash until it is emptied."
			actionStyle = selectedStyle
		}
	default:
		title = "Confirm permanent delete"
		action = fmt.Sprintf("Permanently clean %d item(s) (%s)?", len(selected), scanner.FormatGB(totalBytes))
		detail = "This cannot be undone."
		actionStyle = dangerStyle
	}

	boxWidth := m.renderWidth() - 6
	if boxWidth < 20 {
		boxWidth = 20
	}
	if boxWidth > 86 {
		boxWidth = 86
	}

	var lines []string
	lines = append(lines, headerStyle.Render(title), "")
	lines = append(lines, actionStyle.Render(wrapText(action, boxWidth-4)))
	if detail != "" {
		lines = append(lines, mutedStyle.Render(wrapText(detail, boxWidth-4)))
	}
	if !m.opts.DryRun {
		lines = append(lines, mutedStyle.Render(wrapText("Listed sizes are estimates; actual disk-space recovery can differ.", boxWidth-4)))
	}
	lines = append(lines, "", summaryStyle.Render("Selected items:"))
	maxShown := len(selected)
	if visible := (m.height - 15) / 2; visible < maxShown {
		maxShown = visible
	}

	if maxShown < 1 && len(selected) > 0 {
		maxShown = 1
	}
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
	lines = append(lines, "", warningStyle.Render(wrapText("Press y to confirm, n or esc to go back, q to cancel.", boxWidth-4)))
	return "\n" + boxStyle.Render(strings.Join(lines, "\n")) + "\n"
}

func (m Model) modeDescription() string {
	if m.hasDockerBuildCache() {
		if !m.opts.Trash {
			return "folders and Docker cache are cleaned permanently"
		}
		return "folders move to Trash; Docker cache pruning is permanent"
	}
	return "selected folders move to XDG Trash"
}

func (m Model) hasDockerBuildCache() bool {
	return selectedHasDockerBuildCache(m.scan.AllCandidates())
}

func selectedHasDockerBuildCache(candidates []scanner.Candidate) bool {
	for _, candidate := range candidates {
		if candidate.Operation == "docker-build-cache" {
			return true
		}
	}
	return false
}

func selectedFolderCount(candidates []scanner.Candidate) int {
	count := 0
	for _, candidate := range candidates {
		if candidate.Operation == "" {
			count++
		}
	}
	return count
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
