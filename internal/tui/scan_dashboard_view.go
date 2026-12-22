package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"bloatctl/internal/scanner"
)

const (
	compactScanFooter = "↑/↓ move · s sort · Enter details · Space fold · C clean · ? help · q quit"
	detailScanFooter  = "↑/↓ scroll · Space fold/show · C clean · esc back · ? help · q quit"
)

func (m scanReportModel) View() string {
	width, height := m.renderWidth(), m.renderHeight()
	if width < 40 || height < 16 {
		return wrapText("Resize terminal to at least 40 columns and 16 rows.", maxInt(1, width))
	}
	if m.help {
		return m.helpView()
	}
	if m.details {
		return m.categoryDetailsView()
	}
	if width >= 110 && height >= 34 {
		return m.wideDashboardView()
	}
	return m.compactDashboardView()
}

func (m scanReportModel) wideDashboardView() string {
	width, height := m.renderWidth(), m.renderHeight()
	header := m.dashboardHeader(width)
	footer := scanReportFooter
	footerRows := len(strings.Split(wrapText(footer, width-4), "\n"))
	panelHeight := maxInt(8, height-lipgloss.Height(header)-footerRows-2)
	leftWidth := (width - 2) * 62 / 100
	rightWidth := width - leftWidth - 2
	left := fixedPanel(leftWidth, panelHeight, strings.Join(m.categoryPanelLines(leftWidth-12, panelHeight-4), "\n"))
	right := fixedPanel(rightWidth, panelHeight, strings.Join(m.selectedCategoryPanelLines(rightWidth-12, panelHeight-4), "\n"))
	content := header + "\n" + lipgloss.JoinHorizontal(lipgloss.Top, left, "  ", right) +
		"\n" + mutedText.Render(wrapText(footer, width-4))
	return lipgloss.Place(width, height, lipgloss.Left, lipgloss.Top, content)
}

func (m scanReportModel) compactDashboardView() string {
	width, height := m.renderWidth(), m.renderHeight()
	header := m.compactHeader(width)
	footer := compactScanFooter
	footerRows := len(strings.Split(wrapText(footer, width-4), "\n"))
	panelHeight := maxInt(6, height-lipgloss.Height(header)-footerRows-2)
	panel := fixedPanel(width, panelHeight, strings.Join(m.categoryPanelLines(width-12, panelHeight-4), "\n"))
	content := header + "\n" + panel + "\n" + mutedText.Render(wrapText(footer, width-4))
	return lipgloss.Place(width, height, lipgloss.Left, lipgloss.Top, content)
}

func (m scanReportModel) categoryDetailsView() string {
	width, height := m.renderWidth(), m.renderHeight()
	header := m.compactHeader(width)
	if width >= 100 {
		header = m.dashboardHeader(width)
	}
	footer := detailScanFooter
	footerRows := len(strings.Split(wrapText(footer, width-4), "\n"))
	panelHeight := maxInt(6, height-lipgloss.Height(header)-footerRows-2)
	innerHeight := maxInt(1, panelHeight-4)
	lines := m.allCandidateLines(width - 12)
	maxOffset := maxInt(0, len(lines)-innerHeight)
	offset := minInt(maxInt(0, m.detailOffset), maxOffset)
	end := minInt(len(lines), offset+innerHeight)
	panel := fixedPanel(width, panelHeight, strings.Join(lines[offset:end], "\n"))
	content := header + "\n" + panel + "\n" + mutedText.Render(wrapText(footer, width-4))
	return lipgloss.Place(width, height, lipgloss.Left, lipgloss.Top, content)
}

func (m scanReportModel) helpView() string {
	width, height := m.renderWidth(), m.renderHeight()
	lines := []string{brandStyle.Render("Scan dashboard help"), ""}
	if width < 80 {
		lines = append(lines,
			mutedText.Render("Read-only scan; no changes."),
			"↑/↓ choose · Enter details",
			"Space folds · e/c expand/collapse",
			"bloatctl clean reviews cleanup",
			"Sizes are estimates",
			"Paths may still be in use")
	} else {
		lines = append(lines,
			mutedText.Render("Scanning only reads paths and measures candidate sizes. It never changes files."),
			"Use ↑/↓ to focus, s to sort, and Space to fold the focused category. e expands all; c folds all.",
			"Enter opens category details. C opens cleanup selection; only the clean flow can change files.",
			"",
			"To review cleanup, run bloatctl clean. It has a separate review and explicit confirmation.",
			"Trash is the default cleanup action and can be restored until emptied.",
			"",
			mutedText.Render("Sizes are estimates. A scan cannot tell whether a folder is still in use."))
	}
	panel := fixedPanel(width, minInt(height-5, len(lines)+4), strings.Join(lines, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center,
		panel+"\n\n"+mutedText.Render("esc back · q quit"))
}

func (m scanReportModel) dashboardHeader(width int) string {
	title := brandStyle.Render("› bloatctl") + mutedText.Render("  │  Developer Resource Manager")
	version := mutedText.Render(m.version)
	title = lipgloss.JoinHorizontal(lipgloss.Top, title,
		strings.Repeat(" ", maxInt(1, width-lipgloss.Width(title)-lipgloss.Width(version))), version)
	scanStatus := successText.Render("● Scan complete")
	details := fmt.Sprintf("Scanned: %s  ·  Duration: %s", m.result.Home, formatReportDuration(m.result.DurationMS))
	statusWidth := width - lipgloss.Width(scanStatus) - 3
	status := mutedText.Render("  " + truncateRunes(details, maxInt(4, statusWidth)))
	return strings.Join([]string{
		title,
		mutedText.Render(strings.Repeat("─", width)),
		scanStatus + status,
		m.metricCards(width),
	}, "\n")
}

func (m scanReportModel) compactHeader(width int) string {
	title := "› bloatctl"
	if width >= 55 {
		title += "  │  Developer Resource Manager"
	}
	estimated := fmt.Sprintf("Estimated recovery: %s · %d categories",
		scanner.FormatGB(m.result.TotalBytes), len(m.result.Groups))
	lines := []string{
		brandStyle.Render(title),
		mutedText.Render(strings.Repeat("─", width)),
		successText.Render("● Scan complete") + mutedText.Render(" · "+truncateRunes(m.result.Home, maxInt(4, width-30))),
		textStyle.Render(truncateRunes(estimated, width)),
		mutedText.Render(fmt.Sprintf("%d folders · %d files · %s",
			m.result.TotalFolders, m.result.TotalFiles, formatReportDuration(m.result.DurationMS))),
	}
	return strings.Join(lines, "\n")
}

func (m scanReportModel) metricCards(width int) string {
	type metric struct {
		icon  string
		value string
		label string
		color lipgloss.Color
	}
	metrics := []metric{
		{"▱", scanner.FormatGB(m.result.TotalBytes), "Potential recovery", lipgloss.Color("#34D399")},
		{"▰", fmt.Sprint(len(m.result.Groups)), "Categories", lipgloss.Color("#60A5FA")},
		{"▱", fmt.Sprint(m.result.TotalFolders), "Folders", lipgloss.Color("#38BDF8")},
		{"▤", fmt.Sprint(m.result.TotalFiles), "Files", lipgloss.Color("#A78BFA")},
	}
	gap := 1
	cardWidth := (width - gap*(len(metrics)-1)) / len(metrics)
	cards := make([]string, 0, len(metrics)*2-1)
	for index, item := range metrics {
		innerWidth := maxInt(8, cardWidth-4)
		icon := lipgloss.NewStyle().Bold(true).Foreground(item.color).Render(item.icon)
		value := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F8FAFC")).Render(item.value)
		label := mutedText.Render(truncateRunes(item.label, innerWidth))
		card := lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(item.color).
			Padding(0, 1).
			Width(innerWidth).
			Height(2).
			Render(icon + "  " + value + "\n" + label)
		cards = append(cards, card)
		if index < len(metrics)-1 {
			cards = append(cards, " ")
		}
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, cards...)
}

func (m scanReportModel) categoryPanelLines(innerWidth, innerHeight int) []string {
	title := "Disk Usage by Category"
	total := "Total: " + scanner.FormatGB(m.result.TotalBytes)
	totalText := textStyle.Render(total)
	titleText := sectionStyle.Render(truncateRunes(title, maxInt(1, innerWidth-lipgloss.Width(totalText)-1)))
	lines := []string{titleText + strings.Repeat(" ", maxInt(1, innerWidth-lipgloss.Width(titleText)-lipgloss.Width(totalText))) + totalText}
	if len(m.result.Groups) == 0 {
		return append(lines, successText.Render("No eligible developer folders found."))
	}
	if !m.wideDashboard() {
		visible := maxInt(1, innerHeight-len(lines)-1)
		offset := minInt(maxInt(0, m.categoryOffset), maxInt(0, len(m.result.Groups)-visible))
		end := minInt(len(m.result.Groups), offset+visible)
		for index := offset; index < end; index++ {
			groupIndex := m.groupOrder[index]
			group := m.result.Groups[groupIndex]
			marker := "  "
			fold := "▾"
			if !m.expanded[groupIndex] {
				fold = "▸"
			}
			label := fold + " " + categoryIcon(group.Toolchain) + " " + displayCategoryName(group.Toolchain)
			labelStyle := textStyle
			if index == m.cursor {
				marker = "› "
				labelStyle = focusText
			}
			lines = append(lines, categorySizeLine(marker, label, scanner.FormatBytes(group.SizeBytes),
				labelStyle, metricStyleForCategory(group.Toolchain), innerWidth))
		}
		if innerHeight >= 3 && (offset > 0 || end < len(m.result.Groups)) {
			lines = append(lines, mutedText.Render(fmt.Sprintf("categories %d–%d of %d",
				offset+1, end, len(m.result.Groups))))
		}
		return lines
	}
	visible := maxInt(1, (innerHeight-len(lines)-1)/3)
	offset := minInt(maxInt(0, m.categoryOffset), maxInt(0, len(m.result.Groups)-visible))
	end := minInt(len(m.result.Groups), offset+visible)
	for index := offset; index < end; index++ {
		groupIndex := m.groupOrder[index]
		group := m.result.Groups[groupIndex]
		fold := "▾"
		if !m.expanded[groupIndex] {
			fold = "▸"
		}
		label := fmt.Sprintf("%s %s %s", fold, categoryIcon(group.Toolchain), displayCategoryName(group.Toolchain))
		size := scanner.FormatBytes(group.SizeBytes)
		marker := "  "
		labelStyle := textStyle
		if index == m.cursor {
			marker = "› "
			labelStyle = focusText
		}
		lines = append(lines, categorySizeLine(marker, label, size, labelStyle,
			metricStyleForCategory(group.Toolchain), innerWidth))
		description := truncateRunes(categoryExplanation(group.Toolchain), innerWidth-2)
		lines = append(lines, mutedText.Render("  "+description))
		percent := 0.0
		if m.result.TotalBytes > 0 {
			percent = float64(group.SizeBytes) / float64(m.result.TotalBytes) * 100
		}
		barWidth := maxInt(6, minInt(20, innerWidth/4))
		bar := scanReportSizeBar(group.SizeBytes, maxCategorySize(m.result.Groups), barWidth)
		lines = append(lines, bar+mutedText.Render(fmt.Sprintf("  %.1f%%", percent)))
	}
	if offset > 0 || end < len(m.result.Groups) {
		lines = append(lines, mutedText.Render(fmt.Sprintf("  categories %d–%d of %d", offset+1, end, len(m.result.Groups))))
	}
	return lines[:minInt(len(lines), innerHeight)]
}

func (m scanReportModel) selectedCategoryPanelLines(innerWidth, innerHeight int) []string {
	groupIndex := m.currentGroupIndex()
	if groupIndex < 0 {
		return []string{mutedText.Render("Select a category to see details.")}
	}
	group := m.result.Groups[groupIndex]
	title := displayCategoryName(group.Toolchain)
	sizeText := metricStyleForCategory(group.Toolchain).Render(scanner.FormatBytes(group.SizeBytes))
	prefix := categoryIcon(group.Toolchain) + "  "
	title = truncateRunes(title, maxInt(1, innerWidth-lipgloss.Width(prefix)-lipgloss.Width(sizeText)-1))
	leftTitle := focusText.Render(prefix + title)
	titleLine := leftTitle + strings.Repeat(" ",
		maxInt(1, innerWidth-lipgloss.Width(leftTitle)-lipgloss.Width(sizeText))) + sizeText
	lines := []string{
		titleLine,
		mutedText.Render(fmt.Sprintf("%d folders  ·  %s files", group.Folders, commaNumber(group.Files))),
		sectionStyle.Render("WHAT IS THIS?"),
	}
	lines = append(lines, wrapStyled(categoryExplanation(group.Toolchain), innerWidth, mutedText)...)
	lines = append(lines, warningText.Render("IF YOU REMOVE IT"))
	lines = append(lines, wrapStyled(removalExplanation(group.Toolchain), innerWidth, textStyle)...)
	lines = append(lines, successText.Render("SAFETY GUIDANCE"))
	lines = append(lines, wrapStyled(categorySafety(group.Toolchain), innerWidth, mutedText)...)
	lines = append(lines, mutedText.Render("Trash can restore items until emptied; permanent deletion cannot."))
	lines = append(lines, "", sectionStyle.Render("TOP CANDIDATES BY SIZE"))
	candidateSlots := maxInt(0, innerHeight-len(lines)-3)
	if !m.expanded[groupIndex] {
		if candidateSlots > 0 {
			lines = append(lines, mutedText.Render(fmt.Sprintf("%d candidates hidden · Space to show", len(group.Candidates))))
		}
	} else if len(group.Candidates) == 0 {
		if candidateSlots > 0 {
			lines = append(lines, mutedText.Render("No candidates in this category."))
		}
	} else {
		candidates := largestCandidates(group.Candidates)
		showCount := minInt(minInt(candidateSlots, 5), len(candidates))
		if len(candidates) > showCount && candidateSlots > showCount {
			showCount--
		}
		for _, candidate := range candidates[:showCount] {
			lines = append(lines, categorySizeLine("  ", candidate.DisplayPath,
				scanner.FormatBytes(candidate.SizeBytes), textStyle, metricStyleForCategory(group.Toolchain), innerWidth))
		}
		if len(candidates) > showCount && candidateSlots > showCount {
			lines = append(lines, mutedText.Render(fmt.Sprintf("  and %d more · Enter to view all", len(candidates)-showCount)))
		}
	}
	lines = append(lines, "",
		successText.Render("Press C to review cleanup"),
		mutedText.Render("Nothing is selected or changed automatically."))
	return lines[:minInt(len(lines), innerHeight)]
}

func (m scanReportModel) allCandidateLines(innerWidth int) []string {
	groupIndex := m.currentGroupIndex()
	if groupIndex < 0 {
		return []string{mutedText.Render("No category selected.")}
	}
	group := m.result.Groups[groupIndex]
	lines := []string{
		focusText.Render(categoryIcon(group.Toolchain) + "  " + displayCategoryName(group.Toolchain)),
		mutedText.Render(fmt.Sprintf("%d folders · %d files · estimated %s",
			group.Folders, group.Files, scanner.FormatBytes(group.SizeBytes))),
		"",
		sectionStyle.Render("WHAT IS THIS?"),
	}
	lines = append(lines, wrapStyled(categoryExplanation(group.Toolchain), innerWidth, mutedText)...)
	lines = append(lines, "", warningText.Render("IF YOU REMOVE IT"))
	lines = append(lines, wrapStyled(removalExplanation(group.Toolchain), innerWidth, textStyle)...)
	lines = append(lines, "", mutedText.Render("A matching path does not prove that a folder is unused."),
		"", sectionStyle.Render("CANDIDATES"))
	if !m.expanded[groupIndex] {
		return append(lines, mutedText.Render(fmt.Sprintf("%d candidates hidden · press Space to expand", len(group.Candidates))))
	}
	candidates := largestCandidates(group.Candidates)
	for _, candidate := range candidates {
		size := scanner.FormatBytes(candidate.SizeBytes)
		lines = append(lines, categorySizeLine("", candidate.DisplayPath, size, textStyle,
			metricStyleForCategory(group.Toolchain), innerWidth))
		lines = append(lines, mutedText.Render(fmt.Sprintf("  %d files · changed %s ago",
			candidate.Files, ageDescription(candidate.AgeDays))))
		if candidate.Description != "" {
			lines = append(lines, wrapStyled(candidate.Description, innerWidth, mutedText)...)
		}
	}
	return lines
}

func fixedPanel(width, height int, content string) string {
	width = maxInt(20, width)
	height = maxInt(5, height)
	return panelStyle.Width(width - 6).Height(height - 4).Render(content)
}

func joinLeftRight(left, right string, width int) string {
	if lipgloss.Width(left)+lipgloss.Width(right) >= width {
		left = truncateRunes(left, maxInt(4, width-lipgloss.Width(right)-1))
	}
	gap := maxInt(1, width-lipgloss.Width(left)-lipgloss.Width(right))
	return left + strings.Repeat(" ", gap) + right
}

func wrapStyled(value string, width int, style lipgloss.Style) []string {
	var lines []string
	for _, line := range strings.Split(wrapText(value, width), "\n") {
		lines = append(lines, style.Render(line))
	}
	return lines
}

func categoryIcon(toolchain string) string {
	switch toolchain {
	case "Go":
		return "◉"
	case "JVM (Java / Kotlin / Scala)":
		return "☕"
	case "JavaScript / Node.js":
		return "JS"
	case "JetBrains IDEs":
		return "IJ"
	case "Python":
		return "Py"
	case "Rust", "Rust / JVM":
		return "R"
	case "Browser automation":
		return "▣"
	case "Dart / Flutter":
		return "◆"
	default:
		return "•"
	}
}

func displayCategoryName(toolchain string) string {
	switch toolchain {
	case "JVM (Java / Kotlin / Scala)":
		return "Java / Kotlin (JVM)"
	default:
		return toolchain
	}
}

func categoryExplanation(toolchain string) string {
	switch toolchain {
	case "Go":
		return "Go stores downloaded modules and compiled build files so projects can build faster."
	case "JVM (Java / Kotlin / Scala)":
		return "Java and Kotlin tools keep downloaded dependencies and generated build files for future builds."
	case "JavaScript / Node.js":
		return "JavaScript projects keep installed packages and build caches used to run and compile the app."
	case "JetBrains IDEs":
		return "JetBrains IDEs store indexes and caches to make code search and editing faster."
	case "Python":
		return "Python tools keep package downloads, bytecode, test data, and project environments."
	case "Rust":
		return "Cargo keeps downloaded Rust crates and compiled build output for reuse."
	case "Rust / JVM":
		return "Build tools store generated output and dependencies to speed up future builds."
	case "Browser automation":
		return "Browser testing tools download browsers and drivers so automated tests can run."
	case "Dart / Flutter":
		return "Dart and Flutter store generated files and package data used by app builds."
	default:
		return "Developer tools keep generated output or reusable downloads in this location."
	}
}

func categorySafety(toolchain string) string {
	switch toolchain {
	case "JetBrains IDEs":
		return "Close the IDE first; it may be rebuilding indexes while open."
	case "Python":
		return "Check whether a project still uses this virtual environment."
	case "Browser automation":
		return "Check that no test run currently depends on these browsers."
	case "Rust", "JVM (Java / Kotlin / Scala)", "Dart / Flutter":
		return "Check that no build is using these files before cleanup."
	default:
		return "Review each path and check for active project or tool use."
	}
}

func removalExplanation(toolchain string) string {
	switch toolchain {
	case "Go", "Rust", "Rust / JVM", "Build outputs":
		return "A later build may take longer while generated files are recreated."
	case "JetBrains IDEs":
		return "The IDE may rebuild indexes and caches the next time it starts."
	default:
		return "A future build or install may recreate files or download dependencies again."
	}
}

func metricStyleForCategory(toolchain string) lipgloss.Style {
	switch toolchain {
	case "Python":
		return successText
	case "JVM (Java / Kotlin / Scala)", "JavaScript / Node.js":
		return focusText
	case "JetBrains IDEs":
		return brandStyle
	default:
		return textStyle
	}
}

func categorySizeLine(marker, label, size string, labelStyle, sizeStyle lipgloss.Style, width int) string {
	sizeText := sizeStyle.Render(size)
	labelWidth := maxInt(1, width-lipgloss.Width(sizeText)-lipgloss.Width(marker)-1)
	label = truncateRunes(label, labelWidth)
	left := marker + labelStyle.Render(label)
	return left + strings.Repeat(" ", maxInt(1, width-lipgloss.Width(left)-lipgloss.Width(sizeText))) + sizeText
}

func largestCandidates(candidates []scanner.Candidate) []scanner.Candidate {
	sorted := append([]scanner.Candidate(nil), candidates...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].SizeBytes > sorted[j].SizeBytes
	})
	return sorted
}

func maxCategorySize(groups []scanner.Group) int64 {
	var maximum int64
	for _, group := range groups {
		if group.SizeBytes > maximum {
			maximum = group.SizeBytes
		}
	}
	return maximum
}

func commaNumber(value int) string {
	if value < 1000 {
		return fmt.Sprint(value)
	}
	raw := fmt.Sprint(value)
	first := len(raw) % 3
	if first == 0 {
		first = 3
	}
	parts := []string{raw[:first]}
	for index := first; index < len(raw); index += 3 {
		parts = append(parts, raw[index:index+3])
	}
	return strings.Join(parts, ",")
}

func (m scanReportModel) visibleCategoryRows() int {
	width := m.renderWidth()
	header := m.compactHeader(width)
	footer := compactScanFooter
	if m.wideDashboard() {
		header = m.dashboardHeader(width)
		footer = scanReportFooter
	}
	footerRows := len(strings.Split(wrapText(footer, width-4), "\n"))
	panelHeight := maxInt(6, m.renderHeight()-lipgloss.Height(header)-footerRows-2)
	innerHeight := maxInt(1, panelHeight-4)
	if m.wideDashboard() {
		return maxInt(1, (innerHeight-2)/3)
	}
	return maxInt(1, innerHeight-2)
}

func (m scanReportModel) categoryPageSize() int {
	return m.visibleCategoryRows()
}

func (m scanReportModel) wideDashboard() bool {
	return m.renderWidth() >= 110 && m.renderHeight() >= 34
}

func (m scanReportModel) detailLines() []string {
	return m.allCandidateLines(maxInt(8, m.renderWidth()-12))
}

func (m scanReportModel) detailVisibleLines() int {
	width := m.renderWidth()
	header := m.compactHeader(width)
	if width >= 100 {
		header = m.dashboardHeader(width)
	}
	footerRows := len(strings.Split(wrapText(detailScanFooter, width-4), "\n"))
	panelHeight := maxInt(6, m.renderHeight()-lipgloss.Height(header)-footerRows-2)
	return maxInt(1, panelHeight-4)
}

func scanReportSizeBar(size, maximum int64, width int) string {
	filled := 0
	if size > 0 && maximum > 0 {
		filled = int(float64(size) / float64(maximum) * float64(width))
		if filled == 0 {
			filled = 1
		}
	}
	return successText.Render(strings.Repeat("━", filled)) +
		mutedText.Render(strings.Repeat("─", maxInt(0, width-filled)))
}

func formatReportDuration(milliseconds int64) string {
	duration := time.Duration(milliseconds) * time.Millisecond
	if duration < time.Second {
		return fmt.Sprintf("%dms", milliseconds)
	}
	return fmt.Sprintf("%.2fs", duration.Seconds())
}
