package tui

import (
	"fmt"
	"sort"

	tea "github.com/charmbracelet/bubbletea"

	"bloatctl/internal/scanner"
)

const scanReportFooter = "↑/↓ categories · Enter details · s sort · Space fold · e expand all · c collapse all · C cleanup · ? help · q quit"

type ScanReportAction struct {
	OpenCleanup bool
	GroupIndex  int
}

type scanReportModel struct {
	result         scanner.Result
	groupOrder     []int
	version        string
	expanded       map[int]bool
	cursor         int
	categoryOffset int
	detailOffset   int
	width          int
	height         int
	details        bool
	help           bool
	sortAscending  bool
	cleanRequested bool
}

func newScanReportModel(result scanner.Result) scanReportModel {
	return newScanReportModelWithVersion(result, "dev")
}

func newScanReportModelWithVersion(result scanner.Result, version string) scanReportModel {
	expanded := make(map[int]bool, len(result.Groups))
	order := make([]int, len(result.Groups))
	for index := range result.Groups {
		order[index] = index
		expanded[index] = true
	}
	return scanReportModel{
		result:     result,
		groupOrder: order,
		version:    version,
		expanded:   expanded,
		width:      defaultWidth,
		height:     defaultHeight,
	}
}

func (m scanReportModel) Init() tea.Cmd { return nil }

func (m scanReportModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clampCategoryOffset()
		m.clampDetailOffset()
	case tea.KeyMsg:
		key := msg.String()
		if key == "q" || key == "Q" || key == "ctrl+c" {
			return m, tea.Quit
		}
		if m.help {
			if key == "esc" || key == "h" || key == "?" || key == "enter" {
				m.help = false
			}
			return m, nil
		}
		if key == "?" || key == "h" || key == "f1" {
			m.help = true
			return m, nil
		}
		if m.details {
			switch key {
			case "esc", "left", "b":
				m.details = false
			case "C":
				if m.requestCleanup() {
					return m, tea.Quit
				}
			case "up", "k":
				m.detailOffset--
			case "down", "j":
				m.detailOffset++
			case "pgup", "ctrl+b":
				m.detailOffset -= m.detailPageSize()
			case "pgdown", "ctrl+f":
				m.detailOffset += m.detailPageSize()
			case " ", "x", "X":
				m.toggleCurrentGroup()
			}
			m.clampDetailOffset()
			return m, nil
		}
		switch key {
		case "esc":
			return m, tea.Quit
		case "up", "k":
			m.moveCategory(-1)
		case "down", "j":
			m.moveCategory(1)
		case "home", "g":
			m.cursor = 0
			m.ensureCategoryVisible()
		case "end", "G":
			m.cursor = len(m.result.Groups) - 1
			m.ensureCategoryVisible()
		case " ", "x", "X":
			m.toggleCurrentGroup()
		case "left":
			m.setCurrentGroupExpanded(false)
		case "right":
			m.setCurrentGroupExpanded(true)
		case "e", "E":
			m.setAllGroupsExpanded(true)
		case "c", "C":
			if key == "C" {
				if m.requestCleanup() {
					return m, tea.Quit
				}
				return m, nil
			}
			m.setAllGroupsExpanded(false)
		case "s", "S":
			m.toggleSort()
		case "enter":
			if len(m.result.Groups) > 0 {
				m.details = true
				m.detailOffset = 0
			}
		case "pgup", "ctrl+b":
			m.categoryOffset -= m.categoryPageSize()
			m.clampCategoryOffset()
		case "pgdown", "ctrl+f":
			m.categoryOffset += m.categoryPageSize()
			m.clampCategoryOffset()
		}
	}
	return m, nil
}

func (m *scanReportModel) moveCategory(delta int) {
	if len(m.result.Groups) == 0 {
		m.cursor = 0
		return
	}
	m.cursor += delta
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.result.Groups) {
		m.cursor = len(m.result.Groups) - 1
	}
	m.ensureCategoryVisible()
}

func (m *scanReportModel) toggleCurrentGroup() {
	group := m.currentGroupIndex()
	if group < 0 {
		return
	}
	m.expanded[group] = !m.expanded[group]
	m.clampDetailOffset()
}

func (m *scanReportModel) setCurrentGroupExpanded(expanded bool) {
	group := m.currentGroupIndex()
	if group < 0 {
		return
	}
	m.expanded[group] = expanded
	m.clampDetailOffset()
}

func (m *scanReportModel) setAllGroupsExpanded(expanded bool) {
	for index := range m.result.Groups {
		m.expanded[index] = expanded
	}
	m.clampDetailOffset()
}

func (m *scanReportModel) toggleSort() {
	selected := m.currentGroupIndex()
	m.sortAscending = !m.sortAscending
	sort.SliceStable(m.groupOrder, func(i, j int) bool {
		left, right := m.result.Groups[m.groupOrder[i]], m.result.Groups[m.groupOrder[j]]
		if left.SizeBytes == right.SizeBytes {
			return left.Toolchain < right.Toolchain
		}
		if m.sortAscending {
			return left.SizeBytes < right.SizeBytes
		}
		return left.SizeBytes > right.SizeBytes
	})
	for position, index := range m.groupOrder {
		if index == selected {
			m.cursor = position
			break
		}
	}
	m.ensureCategoryVisible()
}

func (m *scanReportModel) requestCleanup() bool {
	if m.currentGroupIndex() >= 0 {
		m.cleanRequested = true
		return true
	}
	return false
}

func (m scanReportModel) currentGroupIndex() int {
	if m.cursor < 0 || m.cursor >= len(m.groupOrder) {
		return -1
	}
	return m.groupOrder[m.cursor]
}

func (m scanReportModel) detailPageSize() int {
	return m.detailVisibleLines()
}

func (m *scanReportModel) ensureCategoryVisible() {
	visible := m.visibleCategoryRows()
	if m.cursor < m.categoryOffset {
		m.categoryOffset = m.cursor
	}
	if m.cursor >= m.categoryOffset+visible {
		m.categoryOffset = m.cursor - visible + 1
	}
	m.clampCategoryOffset()
}

func (m *scanReportModel) clampCategoryOffset() {
	maxOffset := maxInt(0, len(m.result.Groups)-m.visibleCategoryRows())
	if m.categoryOffset < 0 {
		m.categoryOffset = 0
	}
	if m.categoryOffset > maxOffset {
		m.categoryOffset = maxOffset
	}
}

func (m *scanReportModel) clampDetailOffset() {
	maxOffset := maxInt(0, len(m.detailLines())-m.detailVisibleLines())
	if m.detailOffset < 0 {
		m.detailOffset = 0
	}
	if m.detailOffset > maxOffset {
		m.detailOffset = maxOffset
	}
}

func (m scanReportModel) renderWidth() int {
	if m.width <= 0 {
		return defaultWidth
	}
	return m.width
}

func (m scanReportModel) renderHeight() int {
	if m.height <= 0 {
		return defaultHeight
	}
	return m.height
}

func RunScanReport(result scanner.Result, version string) (ScanReportAction, error) {
	program := tea.NewProgram(newScanReportModelWithVersion(result, version), tea.WithAltScreen())
	finalModel, err := program.Run()
	if err != nil {
		return ScanReportAction{}, fmt.Errorf("run scan report: %w", err)
	}
	finished, ok := finalModel.(scanReportModel)
	if !ok {
		return ScanReportAction{}, fmt.Errorf("scan report returned unexpected model %T", finalModel)
	}
	return ScanReportAction{
		OpenCleanup: finished.cleanRequested,
		GroupIndex:  finished.currentGroupIndex(),
	}, nil
}
