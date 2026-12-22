package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"bloatctl/internal/cleaner"
	"bloatctl/internal/scanner"
)

func updateCleanFlow(model cleanFlowModel, message tea.Msg) cleanFlowModel {
	next, _ := model.Update(message)
	return next.(cleanFlowModel)
}

func TestCleanFlowNavigationAndCleanupStates(t *testing.T) {
	model := newCleanFlowModel(nil, CleanFlowOptions{
		Trash: true,
		Scan: func(_ context.Context, _ func(scanner.Progress)) (scanner.Result, error) {
			return testScan(), nil
		},
		Clean: func(_ context.Context, _ []scanner.Candidate, mode cleaner.Mode, _ func(cleaner.Progress)) (cleaner.Report, error) {
			return cleaner.Report{Mode: mode, Succeeded: 3}, nil
		},
	})
	model = updateCleanFlow(model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.screen != screenScanning {
		t.Fatalf("screen = %v, want scanning", model.screen)
	}
	model = updateCleanFlow(model, runeKey('h'))
	if model.screen != screenHelp {
		t.Fatalf("screen = %v, want help during scan", model.screen)
	}
	model = updateCleanFlow(model, scanFinishedMsg{result: testScan()})
	if model.screen != screenHelp || model.helpBack != screenOverview {
		t.Fatal("scan completion while help is open did not preserve the overview destination")
	}
	model = updateCleanFlow(model, tea.KeyMsg{Type: tea.KeyEsc})
	if model.screen != screenOverview {
		t.Fatalf("screen = %v, want overview", model.screen)
	}
	model = updateCleanFlow(model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.screen != screenCategory {
		t.Fatalf("screen = %v, want category", model.screen)
	}
	model = updateCleanFlow(model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.screen != screenArtifact || !strings.Contains(model.View(), "WHAT WAS FOUND") {
		t.Fatalf("artifact details not shown:\n%s", model.View())
	}
	model = updateCleanFlow(model, runeKey('c'))
	if model.screen != screenSelect {
		t.Fatalf("screen = %v, want selection", model.screen)
	}
	model = updateCleanFlow(model, runeKey('a'))
	model = updateCleanFlow(model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.picker.mode != viewConfirm || model.picker.Result().Confirmed {
		t.Fatal("review screen must not confirm cleanup")
	}
	model = updateCleanFlow(model, runeKey('y'))
	if model.screen != screenRunning {
		t.Fatalf("screen = %v, want running", model.screen)
	}
	model = updateCleanFlow(model, cleanFinishedMsg{report: cleaner.Report{Mode: cleaner.ModeTrash, Succeeded: 3}})
	if model.screen != screenReport || !model.Result().Completed {
		t.Fatalf("cleanup completion state = %+v", model.Result())
	}
	if !strings.Contains(model.View(), "Estimated size handled") ||
		!strings.Contains(model.View(), "disk space returns only when Trash is emptied") {
		t.Fatalf("cleanup report missing estimate or Trash explanation:\n%s", model.View())
	}
}

func TestCleanFlowShowsScanFailure(t *testing.T) {
	model := newCleanFlowModel(nil, CleanFlowOptions{
		Trash: true,
		Scan: func(_ context.Context, _ func(scanner.Progress)) (scanner.Result, error) {
			return scanner.Result{}, errors.New("test scan failure")
		},
	})
	model = updateCleanFlow(model, tea.KeyMsg{Type: tea.KeyEnter})
	model = updateCleanFlow(model, scanFinishedMsg{err: errors.New("test scan failure")})
	if model.screen != screenWelcome || !strings.Contains(model.View(), "Scan failed: test scan failure") {
		t.Fatalf("scan failure was not presented on welcome screen:\n%s", model.View())
	}
}

func TestCleanFlowCanStartFromScanAndKeepsModeUnselected(t *testing.T) {
	result := testScan()
	model := newCleanFlowModel(nil, CleanFlowOptions{
		Trash:            true,
		InitialResult:    &result,
		InitialGroup:     1,
		StartAtSelection: true,
		Clean: func(_ context.Context, _ []scanner.Candidate, mode cleaner.Mode, _ func(cleaner.Progress)) (cleaner.Report, error) {
			return cleaner.Report{Mode: mode}, nil
		},
	})
	if model.screen != screenSelect || model.picker.selectedCount() != 0 {
		t.Fatalf("scan handoff should open unselected cleanup selection: screen=%v selected=%d",
			model.screen, model.picker.selectedCount())
	}
	row, ok := model.picker.currentRow()
	if !ok || row.kind != rowHeader || row.group != 1 {
		t.Fatalf("cleanup selection did not focus the originating category: %+v", row)
	}

	model = updateCleanFlow(model, runeKey('m'))
	if model.picker.opts.Trash || model.options.Trash {
		t.Fatal("removal mode change was not retained by the cleanup flow")
	}
}

func TestCleanFlowHelpAndTerminalResizing(t *testing.T) {
	model := newCleanFlowModel(nil, CleanFlowOptions{Trash: true})
	model.result = testScan()
	model.screen = screenOverview
	model = updateCleanFlow(model, runeKey('h'))
	if model.screen != screenHelp {
		t.Fatalf("screen = %v, want help", model.screen)
	}

	model = updateCleanFlow(model, tea.KeyMsg{Type: tea.KeyEsc})
	if model.screen != screenOverview {
		t.Fatalf("help back screen = %v, want overview", model.screen)
	}

	for _, screen := range []cleanScreen{screenOverview, screenCategory, screenArtifact, screenHelp} {
		model.screen = screen
		model.groupIndex = 0
		model.itemIndex = 0
		model.detail = testScan().Groups[0].Candidates[0]
		for _, size := range [][2]int{{48, 12}, {48, 24}, {80, 24}, {160, 40}} {
			model = updateCleanFlow(model, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			viewLines := strings.Split(model.View(), "\n")
			if len(viewLines) > size[1] {
				t.Errorf("screen %v at %dx%d renders %d rows", screen, size[0], size[1], len(viewLines))
			}
			for lineNumber, line := range viewLines {
				if width := lipgloss.Width(line); width > size[0] {
					t.Errorf("screen %v at %dx%d line %d is %d columns: %q",
						screen, size[0], size[1], lineNumber+1, width, line)
				}
			}

		}
	}
	model.screen = screenSelect
	model.picker = NewModel(testScan(), Options{Trash: true})
	model.hasPicker = true
	model = updateCleanFlow(model, tea.WindowSizeMsg{Width: 48, Height: 24})
	assertFits := func(screen string) {
		t.Helper()
		viewLines := strings.Split(model.View(), "\n")
		if len(viewLines) > 24 {
			t.Errorf("%s renders %d rows at 48x24", screen, len(viewLines))
		}
		for lineNumber, line := range viewLines {
			if width := lipgloss.Width(line); width > 48 {
				t.Errorf("%s line %d is %d columns: %q", screen, lineNumber+1, width, line)
			}
		}
	}
	assertFits("selection")
	model = updateCleanFlow(model, runeKey('a'))
	model = updateCleanFlow(model, tea.KeyMsg{Type: tea.KeyEnter})
	assertFits("confirmation")

	model.screen = screenHelp
	model = updateCleanFlow(model, tea.WindowSizeMsg{Width: 48, Height: 24})
	firstPage := model.View()
	model = updateCleanFlow(model, tea.KeyMsg{Type: tea.KeyPgDown})
	if model.View() == firstPage {
		t.Error("PgDn did not reveal the rest of the contextual help")
	}
}

func TestCategoryDetailsCanFoldAndShowFolderList(t *testing.T) {
	model := newCleanFlowModel(nil, CleanFlowOptions{Trash: true})
	model.result = testScan()
	model.screen = screenCategory

	model = updateCleanFlow(model, tea.KeyMsg{Type: tea.KeySpace})
	view := model.View()
	if !strings.Contains(view, "2 folders hidden") || strings.Contains(view, "~/work/a/node_modules") {
		t.Fatalf("folder list did not fold:\n%s", view)
	}

	model = updateCleanFlow(model, tea.KeyMsg{Type: tea.KeySpace})
	view = model.View()
	if !strings.Contains(view, "~/work/a/node_modules") {
		t.Fatalf("folder list did not expand:\n%s", view)
	}
}

func TestScanningViewShowsEstimatedReclaimableProgress(t *testing.T) {
	model := newCleanFlowModel(nil, CleanFlowOptions{Trash: true})
	model.screen = screenScanning
	model.progress = &progressSnapshot{}
	model.progress.update(scanner.Progress{
		DirectoriesVisited: 4,
		CandidatesFound:    2,
		CandidatesMeasured: 1,
		EstimatedBytes:     1536,
	})

	view := model.View()
	for _, want := range []string{
		"4 folders visited",
		"2 matches found · 1 measured",
		"Estimated reclaimable so far: 1.50 KB",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("scan progress missing %q:\n%s", want, view)
		}
	}
}

func TestCleanupProgressShowsCurrentItemAndEstimate(t *testing.T) {
	model := newCleanFlowModel(nil, CleanFlowOptions{Trash: true})
	model.screen = screenRunning
	model.cleanProgress = &cleanProgressSnapshot{}
	model.cleanProgress.update(cleaner.Progress{
		Current: cleaner.Item{DisplayPath: "~/work/app/node_modules"},
		Total:   4, Completed: 1, Succeeded: 1, Failed: 0, EstimatedBytes: 1536,
	})

	view := model.View()
	for _, want := range []string{
		"Processing item 2 of 4",
		"~/work/app/node_modules",
		"Estimated size handled: 1.50 KB",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("cleanup progress missing %q:\n%s", want, view)
		}
	}
}

func TestCleanFlowExitsWhenParentContextIsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	model := newCleanFlowModel(ctx, CleanFlowOptions{})
	cancel()
	next, cmd := model.Update(contextPulseMsg(time.Now()))
	if cmd == nil {
		t.Fatal("canceled parent context did not stop the TUI")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("canceled parent context did not issue a quit message")
	}
	if _, ok := next.(cleanFlowModel); !ok {
		t.Fatalf("unexpected model after cancellation: %T", next)
	}
}

func TestCleanFlowWaitsForCleanupWhenCanceledFromHelp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	operationCtx, cancelOperation := context.WithCancel(ctx)
	model := newCleanFlowModel(ctx, CleanFlowOptions{})
	model.screen = screenHelp
	model.helpBack = screenRunning
	model.cleanCancel = cancelOperation
	cancel()
	next, cmd := model.Update(contextPulseMsg(time.Now()))
	model = next.(cleanFlowModel)
	if cmd == nil || model.screen != screenRunning || !model.stoppingClean {
		t.Fatal("cancellation from help did not wait for cleanup to stop")
	}
	if operationCtx.Err() != context.Canceled {
		t.Fatalf("cleanup context error = %v, want canceled", operationCtx.Err())
	}
}
