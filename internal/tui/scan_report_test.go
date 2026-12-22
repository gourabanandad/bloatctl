package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"bloatctl/internal/scanner"
)

func updateScanReport(model scanReportModel, message tea.Msg) scanReportModel {
	next, _ := model.Update(message)
	return next.(scanReportModel)
}

func TestScanReportCollapsesAndExpandsCategories(t *testing.T) {
	model := newScanReportModel(testScan())
	model = updateScanReport(model, tea.WindowSizeMsg{Width: 160, Height: 40})
	view := model.View()
	if !strings.Contains(view, "~/work/a/node_modules") {
		t.Fatalf("expanded report is missing artifact paths:\n%s", view)
	}

	model = updateScanReport(model, runeKey('x'))
	view = model.View()
	if strings.Contains(view, "~/work/a/node_modules") || !strings.Contains(view, "▸ JS JavaScript / Node.js") {
		t.Fatalf("category did not collapse:\n%s", view)
	}

	model = updateScanReport(model, tea.KeyMsg{Type: tea.KeyRight})
	view = model.View()
	if !strings.Contains(view, "~/work/a/node_modules") {
		t.Fatalf("category did not expand:\n%s", view)
	}

	model = updateScanReport(model, runeKey('c'))
	view = model.View()
	if strings.Contains(view, "~/work/a/node_modules") || strings.Contains(view, "~/work/c/.venv") {
		t.Fatalf("collapse-all left artifacts visible:\n%s", view)
	}
	model = updateScanReport(model, runeKey('e'))
	view = model.View()
	if !strings.Contains(view, "~/work/a/node_modules") || !strings.Contains(view, "▾ Py Python") {
		t.Fatalf("expand-all did not restore artifact lists:\n%s", view)
	}
}

func TestScanReportSortPreservesFocusedCategoryAndOpensCleanup(t *testing.T) {
	model := newScanReportModel(testScan())
	model = updateScanReport(model, tea.WindowSizeMsg{Width: 160, Height: 40})
	model = updateScanReport(model, tea.KeyMsg{Type: tea.KeyDown})
	focused := model.currentGroupIndex()
	model = updateScanReport(model, runeKey('s'))
	if model.currentGroupIndex() != focused {
		t.Fatal("sorting changed the focused category")
	}
	if !model.sortAscending || model.groupOrder[0] != 1 {
		t.Fatalf("ascending sort order = %v, want Python first", model.groupOrder)
	}

	model.cursor = 0
	model = updateScanReport(model, runeKey('C'))
	if !model.cleanRequested {
		t.Fatal("C did not request cleanup review")
	}
	if model.currentGroupIndex() != 1 {
		t.Fatalf("cleanup target group = %d, want Python group 1", model.currentGroupIndex())
	}
}

func TestScanReportResizesAndQuits(t *testing.T) {
	model := newScanReportModel(testScan())
	for _, size := range [][2]int{{48, 24}, {110, 34}, {160, 30}, {160, 40}, {40, 16}} {
		model = updateScanReport(model, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		view := model.View()
		lines := strings.Split(view, "\n")
		if len(lines) > size[1] {
			t.Errorf("scan report renders %d lines at height %d:\n%s", len(lines), size[1], view)
		}
		for index, line := range lines {
			if width := lipgloss.Width(line); width > size[0] {
				t.Errorf("line %d is %d columns at width %d: %q", index+1, width, size[0], line)
			}
		}
		maxWidth := 0
		for _, line := range lines {
			maxWidth = maxInt(maxWidth, lipgloss.Width(line))
		}
		if maxWidth < size[0] {
			t.Errorf("dashboard width = %d, want it to use terminal width %d", maxWidth, size[0])
		}
	}

	_, command := model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if command == nil {
		t.Fatal("Esc did not close the scan report")
	}
	if _, ok := command().(tea.QuitMsg); !ok {
		t.Fatal("Esc did not issue a quit message")
	}
}

func TestScanReportDetailsAndContextualHelp(t *testing.T) {
	model := newScanReportModel(testScan())
	model = updateScanReport(model, tea.WindowSizeMsg{Width: 160, Height: 40})
	model = updateScanReport(model, tea.KeyMsg{Type: tea.KeyEnter})
	view := model.View()
	if !strings.Contains(view, "WHAT IS THIS?") || !strings.Contains(view, "~/work/a/node_modules") {
		t.Fatalf("category details are missing explanation or candidate path:\n%s", view)
	}

	model = updateScanReport(model, runeKey('?'))
	if !strings.Contains(model.View(), "Scanning only reads paths") {
		t.Fatalf("help view is missing read-only guidance:\n%s", model.View())
	}
	model = updateScanReport(model, tea.WindowSizeMsg{Width: 40, Height: 16})
	for lineNumber, line := range strings.Split(model.View(), "\n") {
		if width := lipgloss.Width(line); width > 40 {
			t.Errorf("help line %d is %d columns at width 40", lineNumber+1, width)
		}
	}
	model = updateScanReport(model, tea.KeyMsg{Type: tea.KeyEsc})
	if !model.details || model.help {
		t.Fatalf("Esc should return from help to category details: %+v", model)
	}
	for lineNumber, line := range strings.Split(model.View(), "\n") {
		if width := lipgloss.Width(line); width > 40 {
			t.Errorf("details line %d is %d columns at width 40", lineNumber+1, width)
		}
	}
	model = updateScanReport(model, tea.KeyMsg{Type: tea.KeyEsc})
	if model.details {
		t.Fatal("Esc should return from details to the dashboard")
	}
}

func TestEmptyScanReportExplainsNoCandidates(t *testing.T) {
	view := newScanReportModel(scanner.Result{}).View()
	if !strings.Contains(view, "No eligible developer folders found.") {
		t.Fatalf("empty report is unclear:\n%s", view)
	}
}
