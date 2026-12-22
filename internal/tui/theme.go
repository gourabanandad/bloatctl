package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var (
	brandStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#C4B5FD"))
	textStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#E2E8F0"))
	mutedText    = lipgloss.NewStyle().Foreground(lipgloss.Color("#94A3B8"))
	successText  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#34D399"))
	warningText  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FBBF24"))
	dangerText   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F87171"))
	focusText    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#67E8F9"))
	panelStyle   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("#475569")).Padding(1, 2)
	sectionStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#7DD3FC"))
)

func renderPanel(width int, content string) string {
	if width <= 0 {
		width = defaultWidth
	}
	if width < 20 {
		width = 20
	}
	innerWidth := width - 6
	if innerWidth < 8 {
		innerWidth = 8
	}
	return panelStyle.Width(innerWidth).Render(content)
}

func contentWidth(width int) int {
	if width <= 0 {
		width = defaultWidth
	}
	if width < 20 {
		width = 20
	}
	return width - 10
}

func wrapText(value string, width int) string {
	if width < 1 {
		return value
	}
	words := strings.Fields(value)
	if len(words) == 0 {
		return value
	}
	var lines []string
	line := words[0]
	for _, word := range words[1:] {
		if lipgloss.Width(line)+1+lipgloss.Width(word) > width {
			lines = append(lines, line)
			line = word
		} else {
			line += " " + word
		}
	}
	lines = append(lines, line)
	return strings.Join(lines, "\n")
}

func wrapPath(value string, width int) string {
	if width < 1 || lipgloss.Width(value) <= width {
		return value
	}
	runes := []rune(value)
	var lines []string
	for len(runes) > width {
		lines = append(lines, string(runes[:width]))
		runes = runes[width:]
	}
	if len(runes) > 0 {
		lines = append(lines, string(runes))
	}
	return strings.Join(lines, "\n")
}
