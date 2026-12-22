package tui

import (
	"fmt"
	"sort"
	"strings"

	bubblesprogress "github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/lipgloss"

	"bloatctl/internal/ram"
)

func (m guardModel) dashboardView() string {
	if m.renderWidth() >= 110 && m.renderHeight() >= 34 {
		return m.wideDashboardView()
	}
	return m.compactDashboardView()
}

func (m guardModel) wideDashboardView() string {
	width, height := m.renderWidth(), m.renderHeight()
	header := m.guardHeader()
	cards := m.resourceCards(width)
	footer := mutedText.Render("q or esc stop · h help · stopping resumes processes managed by bloatctl")
	footerRows := len(strings.Split(wrapText(footer, width-4), "\n"))
	bodyHeight := maxInt(8, height-lipgloss.Height(header)-lipgloss.Height(cards)-footerRows-4)
	leftWidth := (width - 2) * 62 / 100
	rightWidth := width - leftWidth - 2
	left := guardPanel(leftWidth, strings.Join(m.processPanelLines(leftWidth-10, bodyHeight-10), "\n"))
	right := guardPanel(rightWidth, strings.Join(m.policyPanelLines(rightWidth-10), "\n"))
	body := lipgloss.JoinHorizontal(lipgloss.Top, left, "  ", right)
	errors := m.errorLines(maxInt(8, width-12))
	var activity []string
	if height >= 36 {
		activity = m.activityLines(maxInt(8, width-12), 2)
	}
	content := header + "\n" + cards + "\n\n" + body
	if len(errors) > 0 {
		content += "\n\n" + strings.Join(errors, "\n")
	}
	if len(activity) > 0 {
		content += "\n\n" + strings.Join(activity, "\n")
	}
	content += "\n\n" + footer
	return fitGuardView(content, width, height)
}

func (m guardModel) compactDashboardView() string {
	width, height := m.renderWidth(), m.renderHeight()
	contentWidth := maxInt(8, width-12)
	lines := []string{
		brandStyle.Render("bloatctl  /  MEMORY GUARD"),
		m.statusLine(),
		"",
		sectionStyle.Render("MEMORY IN USE"),
		fmt.Sprintf("%s / %s  ·  %.1f%%",
			formatRAMBytes(m.stats.UsedBytes), formatRAMBytes(m.stats.TotalBytes), clampPercent(m.stats.UsedPercent)),
		guardProgressBar(m.stats.UsedPercent, maxInt(8, contentWidth-4)),
		fmt.Sprintf("Available: %s", formatRAMBytes(m.stats.AvailableBytes)),
		fmt.Sprintf("Pause at %.0f%% · resume below %.0f%% · every %s",
			m.thresholds.HighPercent, m.thresholds.LowPercent, m.thresholds.Interval),
		"",
		sectionStyle.Render("ALLOWLISTED BACKGROUND PROCESSES"),
	}
	processes := m.displayProcesses()
	visibleProcesses := minInt(len(processes), maxInt(1, (height-17)/2))
	if visibleProcesses == 0 {
		lines = append(lines, mutedText.Render("No eligible apps detected."))
	}
	for _, process := range processes[:visibleProcesses] {
		lines = append(lines, m.processLine(process, contentWidth))
	}
	if len(processes) > visibleProcesses {
		lines = append(lines, mutedText.Render(fmt.Sprintf("and %d more eligible process(es)", len(processes)-visibleProcesses)))
	}
	lines = append(lines, "",
		mutedText.Render("Allowlist and process identity checks are enabled."),
		mutedText.Render("Only browser, chat, and music apps may be paused."),
	)
	lines = append(lines, m.errorLines(contentWidth)...)
	lines = append(lines, m.activityLines(contentWidth, 2)...)
	content := renderPanel(width, strings.Join(lines, "\n"))
	footer := mutedText.Render(wrapText("q or esc stop · h help", width-4))
	return fitGuardView(content+"\n\n"+footer, width, height)
}

func (m guardModel) guardHeader() string {
	return strings.Join([]string{
		brandStyle.Render("bloatctl  /  MEMORY GUARD"),
		mutedText.Render(strings.Repeat("─", m.renderWidth())),
		m.statusLine(),
	}, "\n")
}

func (m guardModel) statusLine() string {
	if m.stopping {
		return warningText.Render("● Stopping · resuming managed processes")
	}
	if m.lastErr != nil {
		return dangerText.Render("● Memory sample failed")
	}
	switch {
	case m.stats.UsedPercent >= m.thresholds.HighPercent:
		return warningText.Render("● High pressure · guard intervention active")
	case m.stats.UsedPercent >= m.thresholds.LowPercent:
		return warningText.Render("● Elevated pressure · below intervention threshold")
	default:
		return successText.Render("● Normal pressure · Memory Guard monitoring")
	}
}

func (m guardModel) resourceCards(width int) string {
	metrics := []struct {
		label   string
		value   string
		foot    string
		percent float64
	}{
		{
			label:   "Memory in use",
			value:   fmt.Sprintf("%s / %s", formatRAMBytes(m.stats.UsedBytes), formatRAMBytes(m.stats.TotalBytes)),
			foot:    fmt.Sprintf("%.1f%% of physical memory", clampPercent(m.stats.UsedPercent)),
			percent: m.stats.UsedPercent,
		},
		{
			label:   "Available memory",
			value:   formatRAMBytes(m.stats.AvailableBytes),
			foot:    "Available to applications",
			percent: percentOf(m.stats.AvailableBytes, m.stats.TotalBytes),
		},
		{
			label:   "Intervention threshold",
			value:   fmt.Sprintf("%.0f%%", m.thresholds.HighPercent),
			foot:    fmt.Sprintf("Resume below %.0f%%", m.thresholds.LowPercent),
			percent: m.thresholds.HighPercent,
		},
	}
	gap := 1
	cardWidth := (width - gap*(len(metrics)-1)) / len(metrics)
	cards := make([]string, 0, len(metrics)*2-1)
	for index, metric := range metrics {
		cards = append(cards, guardResourceCard(cardWidth, metric.label, metric.value, metric.foot, metric.percent))
		if index < len(metrics)-1 {
			cards = append(cards, " ")
		}
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, cards...)
}

func guardResourceCard(width int, label, value, foot string, percent float64) string {
	innerWidth := maxInt(8, width-10)
	bar := guardProgressBar(percent, innerWidth)
	content := strings.Join([]string{
		mutedText.Render(label),
		"",
		focusText.Render(value),
		bar,
		mutedText.Render(truncateRunes(foot, innerWidth)),
	}, "\n")
	border := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("#334155")).
		Padding(0, 1).
		Width(maxInt(8, width-6))
	return border.Render(content)
}

func guardProgressBar(percent float64, width int) string {
	bar := bubblesprogress.New(
		bubblesprogress.WithWidth(maxInt(4, width)),
		bubblesprogress.WithDefaultGradient(),
	)
	return bar.ViewAs(clampPercent(percent) / 100)
}

func (m guardModel) processPanelLines(width, maxRows int) []string {
	lines := []string{
		sectionStyle.Render("RESOURCE-HEAVY PROCESSES"),
		mutedText.Render("Live, same-user processes from the configured allowlist."),
	}
	processes := m.displayProcesses()
	if len(processes) == 0 {
		lines = append(lines, mutedText.Render("No eligible background apps detected."))
		return lines
	}
	maxRows = maxInt(1, minInt(5, maxRows))
	for _, process := range processes[:minInt(len(processes), maxInt(1, maxRows))] {
		lines = append(lines, m.processLine(process, width))
	}
	if len(processes) > maxRows {
		lines = append(lines, mutedText.Render(fmt.Sprintf("and %d more", len(processes)-maxRows)))
	}
	return lines
}

func (m guardModel) displayProcesses() []ram.Process {
	processes := make(map[int]ram.Process, len(m.eligible)+len(m.paused))
	for _, process := range m.eligible {
		processes[process.PID] = process
	}
	for _, process := range m.paused {
		processes[process.PID] = process
	}
	result := make([]ram.Process, 0, len(processes))
	for _, process := range processes {
		result = append(result, process)
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].RSSBytes != result[j].RSSBytes {
			return result[i].RSSBytes > result[j].RSSBytes
		}
		return result[i].PID < result[j].PID
	})
	return result
}

func (m guardModel) processLine(process ram.Process, width int) string {
	state := "Running"
	stateStyle := successText
	for _, paused := range m.paused {
		if paused.PID == process.PID {
			state, stateStyle = "Paused by bloatctl", warningText
			break
		}
	}
	prefix := fmt.Sprintf("%-12s  pid %-7d  %s RSS", process.Name, process.PID, formatRAMBytes(process.RSSBytes))
	stateWidth := lipgloss.Width(state)
	prefix = truncateRunes(prefix, maxInt(1, width-stateWidth-2))
	return textStyle.Render(prefix) + "  " + stateStyle.Render(truncateRunes(state, maxInt(1, width-lipgloss.Width(prefix)-2)))
}

func (m guardModel) policyPanelLines(width int) []string {
	return []string{
		sectionStyle.Render("GUARD POLICY"),
		"",
		joinLeftRight(mutedText.Render("High memory threshold"), textStyle.Render(fmt.Sprintf("%.0f%%", m.thresholds.HighPercent)), width),
		joinLeftRight(mutedText.Render("Resume threshold"), textStyle.Render(fmt.Sprintf("%.0f%%", m.thresholds.LowPercent)), width),
		joinLeftRight(mutedText.Render("Sample interval"), textStyle.Render(m.thresholds.Interval.String()), width),
		joinLeftRight(mutedText.Render("Process allowlist"), successText.Render("Enabled"), width),
		joinLeftRight(mutedText.Render("Identity checks"), successText.Render("Enabled"), width),
		"",
		wrapText("Only allowlisted browser, chat, and music apps owned by you may be paused.", width),
		wrapText("IDE, terminal, shell, and system processes are not eligible.", width),
	}
}

func (m guardModel) errorLines(width int) []string {
	var lines []string
	if m.lastErr != nil {
		lines = append(lines, dangerText.Render(wrapText("Memory sample failed: "+m.lastErr.Error(), width)))
	}
	if m.processErr != nil {
		lines = append(lines, dangerText.Render(wrapText("Process scan failed: "+m.processErr.Error(), width)))
	}
	return lines
}

func (m guardModel) activityLines(width, maxRows int) []string {
	logs := m.logs()
	if len(logs) == 0 {
		return nil
	}
	start := maxInt(0, len(logs)-maxRows)
	lines := []string{sectionStyle.Render("RECENT ACTIVITY")}
	for _, line := range logs[start:] {
		lines = append(lines, mutedText.Render(wrapText(line, width)))
	}
	return lines
}

func percentOf(part, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return clampPercent(float64(part) * 100 / float64(total))
}

func clampPercent(percent float64) float64 {
	if percent < 0 {
		return 0
	}
	if percent > 100 {
		return 100
	}
	return percent
}

func guardPanel(width int, content string) string {
	style := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("#334155")).
		Padding(1, 2).
		Width(maxInt(8, width-6))
	return style.Render(content)
}

func fitGuardView(content string, width, height int) string {
	view := lipgloss.Place(width, height, lipgloss.Left, lipgloss.Top, content)
	lines := strings.Split(view, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	return strings.Join(lines, "\n")
}

func (m guardModel) renderWidth() int {
	if m.width <= 0 {
		return defaultWidth
	}
	return m.width
}

func (m guardModel) renderHeight() int {
	if m.height <= 0 {
		return defaultHeight
	}
	return m.height
}
