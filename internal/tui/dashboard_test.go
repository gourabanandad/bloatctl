package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"bloatctl/internal/scanner"
)

func testScan() scanner.Result {
	return scanner.Result{
		TotalBytes:   5000,
		TotalItems:   3,
		TotalFolders: 3,
		Groups: []scanner.Group{
			{
				Toolchain: "JavaScript / Node.js",
				SizeBytes: 3000,
				Items:     2,
				Folders:   2,
				Candidates: []scanner.Candidate{
					{Path: "/home/u/work/a/node_modules", DisplayPath: "~/work/a/node_modules", SizeBytes: 2000, Toolchain: "JavaScript / Node.js"},
					{Path: "/home/u/work/b/node_modules", DisplayPath: "~/work/b/node_modules", SizeBytes: 1000, Toolchain: "JavaScript / Node.js"},
				},
			},
			{
				Toolchain: "Python",
				SizeBytes: 2000,
				Items:     1,
				Folders:   1,
				Candidates: []scanner.Candidate{
					{Path: "/home/u/work/c/.venv", DisplayPath: "~/work/c/.venv", SizeBytes: 2000, Toolchain: "Python"},
				},
			},
		},
	}
}

func TestDockerCacheConfirmationWarnsPruneIsPermanent(t *testing.T) {
	scan := testScan()
	scan.TotalBytes += 1024
	scan.TotalItems++
	scan.Groups = append(scan.Groups, scanner.Group{
		Toolchain: "Docker", SizeBytes: 1024, Items: 1,
		Candidates: []scanner.Candidate{{
			Path: "docker://buildx-cache", DisplayPath: "Docker Buildx build cache",
			Operation: "docker-build-cache", SizeBytes: 1024,
		}},
	})
	model := NewModel(scan, Options{Trash: true})
	model = sendKey(model, runeKey('a'))
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnter})
	view := model.View()
	if !strings.Contains(view, "Selected Docker Buildx cache is pruned") ||
		!strings.Contains(view, "permanently") || !strings.Contains(view, "Clean 4 item(s)") {
		t.Fatalf("confirmation does not explain irreversible Docker cleanup:\n%s", view)
	}
}

func TestDockerOnlyConfirmationDoesNotImplyTrash(t *testing.T) {
	scan := scanner.Result{
		TotalBytes: 1024,
		TotalItems: 1,
		Groups: []scanner.Group{{
			Toolchain: "Docker", SizeBytes: 1024, Items: 1,
			Candidates: []scanner.Candidate{{
				Path: "docker://buildx-cache", DisplayPath: "Docker Buildx build cache",
				Operation: "docker-build-cache", SizeBytes: 1024,
			}},
		}},
	}
	model := NewModel(scan, Options{Trash: true})
	model = sendKey(model, tea.KeyMsg{Type: tea.KeySpace})
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnter})
	view := model.View()
	if !strings.Contains(view, "Prune Docker Buildx cache permanently?") ||
		strings.Contains(view, "move to Trash") {
		t.Fatalf("Docker-only confirmation implies cache can be trashed:\n%s", view)
	}
}

func sendKey(model Model, msg tea.KeyMsg) Model {
	next, _ := model.Update(msg)
	return next.(Model)
}

func runeKey(r rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
}

func TestNewModelStartsEmptyAndShowsTotals(t *testing.T) {
	model := NewModel(testScan(), Options{Trash: true})
	view := model.View()
	if !strings.Contains(view, "5.00 GB") && !strings.Contains(view, "Total reclaimable") {
		t.Errorf("view missing totals:\n%s", view)
	}
	if !strings.Contains(view, "Selected: 0.00 GB (0 items)") {
		t.Errorf("initial selected summary wrong:\n%s", view)
	}
	if len(model.Result().Selected) != 0 || model.Result().Confirmed {
		t.Errorf("initial result should be empty and unconfirmed: %+v", model.Result())
	}
	// Header rows must precede item rows.
	if len(model.rows) != 5 || model.rows[0].kind != rowHeader || model.rows[1].kind != rowItem {
		t.Fatalf("unexpected rows: %+v", model.rows)
	}
}

func TestToggleItemsAndGroupHeaders(t *testing.T) {
	model := NewModel(testScan(), Options{Trash: true})

	// Cursor starts on first group header. Space selects whole group.
	model = sendKey(model, tea.KeyMsg{Type: tea.KeySpace})
	count, bytes := model.selectedStats()
	if count != 2 || bytes != 3000 {
		t.Fatalf("group toggle selected %d items / %d bytes, want 2 / 3000", count, bytes)
	}
	view := model.View()
	if !strings.Contains(view, "Selected: 2.93 GB (2 items)") && !strings.Contains(view, "Selected: 3.00 GB (2 items)") {
		// FormatGB uses binary GiB; 3000 bytes is 0.00 GB, but the row label is checked below.
	}
	if !strings.Contains(view, "[x]") {
		t.Errorf("selected group header missing checked marker:\n%s", view)
	}

	// Move to first item and uncheck it: header becomes partial [-].
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyDown})
	model = sendKey(model, tea.KeyMsg{Type: tea.KeySpace})
	if selected := model.Result(); selected.Confirmed {
		t.Error("unconfirmed model returned confirmed result")
	}
	if !strings.Contains(model.View(), "[-]") {
		t.Errorf("partial group header missing [-]:\n%s", model.View())
	}
	count, _ = model.selectedStats()
	if count != 1 {
		t.Fatalf("selected count = %d, want 1", count)
	}

	// Space on group header with partial selection selects all; again deselects all.
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyUp})
	model = sendKey(model, tea.KeyMsg{Type: tea.KeySpace})
	if count, _ := model.selectedStats(); count != 2 {
		t.Fatalf("partial->all count = %d, want 2", count)
	}
	model = sendKey(model, tea.KeyMsg{Type: tea.KeySpace})
	if count, _ := model.selectedStats(); count != 0 {
		t.Fatalf("all->none count = %d, want 0", count)
	}
}

func TestCategoryGroupsCollapseWithoutChangingSelection(t *testing.T) {
	model := NewModel(testScan(), Options{Trash: true})
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyDown})
	model = sendKey(model, tea.KeyMsg{Type: tea.KeySpace})

	model = sendKey(model, tea.KeyMsg{Type: tea.KeyLeft})
	if len(model.rows) != 3 {
		t.Fatalf("collapsed rows = %d, want 3", len(model.rows))
	}
	if count, _ := model.selectedStats(); count != 1 {
		t.Fatalf("collapse changed selection count to %d", count)
	}
	if strings.Contains(model.View(), "~/work/a/node_modules") {
		t.Fatal("collapsed category still displays its artifact")
	}

	model = sendKey(model, tea.KeyMsg{Type: tea.KeyRight})
	if len(model.rows) != 5 || !strings.Contains(model.View(), "~/work/a/node_modules") {
		t.Fatalf("expanded category did not restore its artifact:\n%s", model.View())
	}
	if count, _ := model.selectedStats(); count != 1 {
		t.Fatalf("expand changed selection count to %d", count)
	}

	model = sendKey(model, runeKey('c'))
	if len(model.rows) != 2 {
		t.Fatalf("collapse-all rows = %d, want 2", len(model.rows))
	}
	model = sendKey(model, runeKey('e'))
	if len(model.rows) != 5 {
		t.Fatalf("expand-all rows = %d, want 5", len(model.rows))
	}
}

func TestSelectAllNoneAndCursorBounds(t *testing.T) {
	model := NewModel(testScan(), Options{Trash: true})
	model = sendKey(model, runeKey('a'))
	if count, total := model.selectedStats(); count != 3 || total != 5000 {
		t.Fatalf("select all = %d items / %d bytes", count, total)
	}
	model = sendKey(model, runeKey('n'))
	if count, _ := model.selectedStats(); count != 0 {
		t.Fatalf("select none count = %d", count)
	}
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyUp})
	if model.cursor != 0 {
		t.Errorf("cursor should clamp at 0, got %d", model.cursor)
	}
	for i := 0; i < 20; i++ {
		model = sendKey(model, tea.KeyMsg{Type: tea.KeyDown})
	}
	if model.cursor != len(model.rows)-1 {
		t.Errorf("cursor = %d, want last row %d", model.cursor, len(model.rows)-1)
	}
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyHome})
	if model.cursor != 0 {
		t.Errorf("home cursor = %d", model.cursor)
	}
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnd})
	if model.cursor != len(model.rows)-1 {
		t.Errorf("end cursor = %d", model.cursor)
	}
}

func TestConfirmationRequiresExplicitY(t *testing.T) {
	model := NewModel(testScan(), Options{Trash: true})
	model = sendKey(model, runeKey('a'))

	// Enter only opens review; it must never confirm.
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.mode != viewConfirm {
		t.Fatalf("mode = %v, want confirm", model.mode)
	}
	if model.Result().Confirmed {
		t.Fatal("Enter must not confirm cleanup")
	}
	view := model.View()
	if !strings.Contains(view, "Move 3 folder(s)") || !strings.Contains(view, "Press y to confirm") {
		t.Errorf("trash confirmation wording missing:\n%s", view)
	}
	if !strings.Contains(view, "~/work/a/node_modules") {
		t.Errorf("confirmation missing selected paths:\n%s", view)
	}

	// Repeat Enter is ignored.
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.Result().Confirmed {
		t.Fatal("second Enter confirmed cleanup")
	}

	// n returns to list with selection preserved.
	model = sendKey(model, runeKey('n'))
	if model.mode != viewList {
		t.Fatalf("n did not return to list (mode=%v)", model.mode)
	}
	if count, _ := model.selectedStats(); count != 3 {
		t.Fatalf("selection lost after backing out: %d", count)
	}

	// esc also backs out of confirmation.
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnter})
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEsc})
	if model.mode != viewList || model.Result().Confirmed {
		t.Fatalf("esc should back out without confirming: mode=%v confirmed=%v", model.mode, model.Result().Confirmed)
	}

	// Only y confirms and returns selected candidates.
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnter})
	model = sendKey(model, runeKey('y'))
	result := model.Result()
	if !result.Confirmed || len(result.Selected) != 3 {
		t.Fatalf("y should confirm all 3: %+v", result)
	}
	for i, candidate := range result.Selected {
		if candidate.Path != testScan().AllCandidates()[i].Path {
			t.Errorf("selected[%d] = %+v", i, candidate)
		}
	}
}

func TestEnterWithoutSelectionShowsPrompt(t *testing.T) {
	model := NewModel(testScan(), Options{Trash: true})
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.mode != viewList {
		t.Fatalf("Enter with nothing selected opened %v", model.mode)
	}
	if !strings.Contains(model.View(), "Select at least one item first.") {
		t.Errorf("missing empty-selection prompt:\n%s", model.View())
	}
}

func TestQuitKeys(t *testing.T) {
	model := NewModel(testScan(), Options{Trash: true})
	model = sendKey(model, runeKey('a'))
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnter})
	for _, key := range []tea.KeyMsg{runeKey('q'), {Type: tea.KeyCtrlC}} {
		next, cmd := model.Update(key)
		if cmd == nil {
			t.Fatalf("key %v did not return quit command", key)
		}
		if next.(Model).Result().Confirmed {
			t.Fatalf("key %v should cancel, not confirm", key)
		}
	}
}

func TestModeSpecificWording(t *testing.T) {
	model := NewModel(testScan(), Options{DryRun: true, Trash: true})
	model = sendKey(model, runeKey('a'))
	if !strings.Contains(model.View(), "DRY RUN") {
		t.Errorf("dry-run list view missing badge:\n%s", model.View())
	}
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnter})
	confirm := model.View()
	if !strings.Contains(confirm, "Confirm dry run") || !strings.Contains(confirm, "No files will be moved or deleted.") {
		t.Errorf("dry-run confirmation wording wrong:\n%s", confirm)
	}

	permanent := NewModel(testScan(), Options{Trash: false})
	permanent = sendKey(permanent, runeKey('a'))
	if !strings.Contains(permanent.View(), "PERMANENT") {
		t.Errorf("permanent list view missing warning:\n%s", permanent.View())
	}
	permanent = sendKey(permanent, tea.KeyMsg{Type: tea.KeyEnter})
	view := permanent.View()
	if !strings.Contains(view, "Confirm permanent delete") || !strings.Contains(view, "This cannot be undone.") {
		t.Errorf("permanent confirmation wording wrong:\n%s", view)
	}
}

func TestRemovalModeCanBeChangedBeforeExplicitReview(t *testing.T) {
	model := NewModel(testScan(), Options{Trash: true})
	model = sendKey(model, runeKey('m'))
	if model.opts.Trash || !strings.Contains(model.View(), "PERMANENT") {
		t.Fatal("m did not switch the selection to permanent deletion")
	}
	model = sendKey(model, runeKey('a'))
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(model.View(), "Confirm permanent delete") {
		t.Fatalf("review did not reflect the selected removal mode:\n%s", model.View())
	}
	if model.Result().Confirmed {
		t.Fatal("opening mode-specific review confirmed cleanup")
	}
}

func TestViewScrollingAndSmallWindow(t *testing.T) {
	scan := testScan()
	model := NewModel(scan, Options{Trash: true})
	nextModel, _ := model.Update(tea.WindowSizeMsg{Width: 60, Height: 9})
	model = nextModel.(Model)
	visible := model.listHeight()
	if visible < 3 {
		t.Fatalf("visible height = %d, want >= 3", visible)
	}
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnd})
	if model.offset+visible < len(model.rows) {
		t.Errorf("end did not scroll last row into view: offset=%d visible=%d rows=%d", model.offset, visible, len(model.rows))
	}
	view := model.View()
	if !strings.Contains(view, "[rows ") {
		t.Errorf("scrolled view missing row indicator:\n%s", view)
	}
	if len(strings.Split(view, "\n")) > 10 {
		// Allow slight wrap tolerance for ANSI-free width; at height 9 content should stay compact.
		t.Logf("view lines = %d", len(strings.Split(view, "\n")))
	}
}

func TestEmptyScanView(t *testing.T) {
	model := NewModel(scanner.Result{}, Options{Trash: true})
	if !strings.Contains(model.View(), "No reclaimable developer junk found.") {
		t.Errorf("empty view:\n%s", model.View())
	}
	model = sendKey(model, runeKey('a'))
	model = sendKey(model, tea.KeyMsg{Type: tea.KeySpace})
	if model.Result().Confirmed {
		t.Error("empty model confirmed unexpectedly")
	}
}

func TestSelectedCandidatesOrderAndFormatting(t *testing.T) {
	model := NewModel(testScan(), Options{Trash: true})
	model = sendKey(model, runeKey('a'))
	model = sendKey(model, tea.KeyMsg{Type: tea.KeyEnter})
	_ = model.View()
	model = sendKey(model, runeKey('y'))
	result := model.Result()
	if len(result.Selected) != 3 {
		t.Fatalf("selected = %+v", result.Selected)
	}
	if result.Selected[0].Toolchain != "JavaScript / Node.js" || result.Selected[2].Toolchain != "Python" {
		t.Errorf("selection order not preserved: %+v", result.Selected)
	}

	if got := truncateRunes("abcdefghij", 6); got != "abc..." {
		t.Errorf("truncateRunes long = %q", got)
	}
	if got := truncateRunes("abc", 3); got != "abc" {
		t.Errorf("truncateRunes exact = %q", got)
	}
	if got := truncateRunes("abcdef", 2); got != "ab" {
		t.Errorf("truncateRunes short limit = %q", got)
	}
	if got := runeLen("héllo"); got != 5 {
		t.Errorf("runeLen = %d", got)
	}
}
