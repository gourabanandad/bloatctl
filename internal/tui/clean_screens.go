package tui

import (
	"fmt"
	"strings"
	"time"

	bubblesprogress "github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/lipgloss"

	"bloatctl/internal/cleaner"
	"bloatctl/internal/scanner"
)

func (m cleanFlowModel) View() string {
	if m.width > 0 && m.width < 40 || m.height > 0 && m.height < 16 {
		return wrapText("Resize terminal to at least 40 columns and 16 rows.", maxInt(1, m.width))
	}
	switch m.screen {
	case screenWelcome:
		return m.welcomeView()
	case screenScanning:
		return m.scanningView()
	case screenOverview:
		return m.overviewView()
	case screenCategory:
		return m.categoryView()
	case screenArtifact:
		return m.artifactView()
	case screenSelect:
		return brandStyle.Render("bloatctl  /  CLEANUP SELECTION") + "\n\n" + m.picker.View()
	case screenRunning:
		return m.runningView()
	case screenReport:
		return m.reportView()
	case screenHelp:
		return m.helpView()
	default:
		return ""
	}
}

func (m cleanFlowModel) welcomeView() string {
	lines := []string{
		brandStyle.Render("bloatctl"),
		"",
		sectionStyle.Render("Make room for work."),
		textStyle.Render("Find old project outputs and developer download caches."),
		textStyle.Render("Review every item before cleanup. Nothing changes during a scan."),
		"",
	}
	if m.options.DryRun {
		lines = append(lines,
			warningText.Render("DRY RUN — cleanup will validate, not change files."),
		)
	} else if m.options.Trash {
		lines = append(lines,
			mutedText.Render("Selected folders move to Trash by default. Docker cache pruning is permanent."),
			mutedText.Render("Restore them until you empty Trash."),
		)
	} else {
		lines = append(lines,
			dangerText.Render("Permanent deletion is enabled."),
			mutedText.Render("Deleted folders and pruned Docker cache cannot be restored."),
		)
	}
	if m.scanErr != nil {
		lines = append(lines, "", dangerText.Render(wrapText("Scan failed: "+m.scanErr.Error(), contentWidth(m.width))))
	}
	return m.frame(strings.Join(lines, "\n"), "enter scan  ·  h help  ·  q quit")
}

func (m cleanFlowModel) scanningView() string {
	progress := scanner.Progress{}
	if m.progress != nil {
		progress = m.progress.read()
	}
	elapsed := time.Since(m.scanStarted).Round(time.Second)
	frame := []string{"", sectionStyle.Render("Looking for reclaimable files"), ""}
	frame = append(frame,
		fmt.Sprintf("%s Walking home folders", spinnerFrame(elapsed)),
		fmt.Sprintf("  %d folders visited", progress.DirectoriesVisited),
		fmt.Sprintf("  %d matches found · %d measured", progress.CandidatesFound, progress.CandidatesMeasured),
		fmt.Sprintf("  Estimated reclaimable so far: %s", scanner.FormatBytes(progress.EstimatedBytes)),
		"",
		mutedText.Render("Scan reads files only. It does not remove anything."),
	)
	return m.frame(strings.Join(frame, "\n"), "esc cancel scan  ·  h help")
}

func (m cleanFlowModel) overviewView() string {
	lines := []string{
		brandStyle.Render("Resource overview"),
		"",
		wrapText(fmt.Sprintf("Estimated reclaimable: %s  ·  %d items  ·  %d files",
			scanner.FormatBytes(m.result.TotalBytes), m.result.TotalItems, m.result.TotalFiles), contentWidth(m.width)),
	}
	if m.result.DurationMS > 0 {
		lines = append(lines, mutedText.Render(wrapText(fmt.Sprintf("Scanned in %s · project outputs must be at least %.0f days old",
			(time.Duration(m.result.DurationMS)*time.Millisecond).String(), m.result.MinAgeDays), contentWidth(m.width))))
	}
	lines = append(lines, "")
	if len(m.result.Groups) == 0 {
		lines = append(lines, successText.Render("No eligible items found."), mutedText.Render("Your files were not changed."))
	} else {
		lines = append(lines, sectionStyle.Render("CATEGORIES"))
		visible := m.visibleRows(8)
		start := maxInt(0, m.groupIndex-visible+1)
		end := minInt(len(m.result.Groups), start+visible)
		labelWidth := contentWidth(m.width) - 2
		if labelWidth < 4 {
			labelWidth = 4
		}
		for i := start; i < end; i++ {
			group := m.result.Groups[i]
			marker := "  "
			if i == m.groupIndex {
				marker = "› "
			}
			lines = append(lines, focusedLine(marker+truncateRunes(group.Toolchain, labelWidth), i == m.groupIndex))
			lines = append(lines, mutedText.Render(wrapText(
				fmt.Sprintf("  %d items · %s", group.Items, scanner.FormatBytes(group.SizeBytes)),
				contentWidth(m.width),
			)))
		}
		if len(m.result.Groups) > visible {
			lines = append(lines, mutedText.Render(fmt.Sprintf("  categories %d–%d of %d", start+1, end, len(m.result.Groups))))
		}
	}
	if len(m.result.Warnings) > 0 {
		lines = append(lines, "", warningText.Render(fmt.Sprintf("%d scan warning(s); press h for context", len(m.result.Warnings))))
	}
	return m.frame(strings.Join(lines, "\n"), "↑/↓ categories  ·  enter details  ·  c choose cleanup  ·  r rescan  ·  h help")
}

func (m cleanFlowModel) categoryView() string {
	if m.groupIndex < 0 || m.groupIndex >= len(m.result.Groups) {
		return m.frame("No category selected.", "esc back  ·  h help")
	}
	group := m.result.Groups[m.groupIndex]
	lines := []string{
		brandStyle.Render(group.Toolchain),
		"",
		wrapText(fmt.Sprintf("%d items · estimated %s", group.Items, scanner.FormatBytes(group.SizeBytes)), contentWidth(m.width)),
		"",
		sectionStyle.Render("FOUND FOLDERS"),
	}
	if !m.categoryExpanded {
		lines = append(lines, mutedText.Render(fmt.Sprintf("%d items hidden · press Space to expand", len(group.Candidates))))
	} else {
		visible := m.visibleRows(8)
		start := maxInt(0, m.itemIndex-visible+1)
		end := minInt(len(group.Candidates), start+visible)
		for i := start; i < end; i++ {
			candidate := group.Candidates[i]
			marker := "  "
			if i == m.itemIndex {
				marker = "› "
			}
			pathWidth := contentWidth(m.width) - 2
			if pathWidth < 4 {
				pathWidth = 4
			}
			lines = append(lines, focusedLine(marker+truncateRunes(candidate.DisplayPath, pathWidth), i == m.itemIndex))
			lines = append(lines, mutedText.Render("  "+scanner.FormatBytes(candidate.SizeBytes)))
		}
		if len(group.Candidates) == 0 {
			lines = append(lines, mutedText.Render("No items in this category."))
		}
		if len(group.Candidates) > visible {
			lines = append(lines, mutedText.Render(fmt.Sprintf("  items %d–%d of %d", start+1, end, len(group.Candidates))))
		}
	}
	footer := "Space fold/show items  ·  ↑/↓ browse  ·  enter details  ·  c cleanup  ·  esc back"
	if !m.categoryExpanded {
		footer = "Space show items  ·  c cleanup  ·  esc back"
	}
	return m.frame(strings.Join(lines, "\n"), footer)
}

func (m cleanFlowModel) artifactView() string {
	candidate := m.detail
	what, reason, removal := explainArtifact(candidate)
	inner := contentWidth(m.width)
	lines := []string{
		brandStyle.Render("Artifact details"),
		"",
		sectionStyle.Render("WHAT WAS FOUND"),
		wrapText(what, inner),
		"",
		sectionStyle.Render("WHY IT USES SPACE"),
		wrapText(reason, inner),
		"",
		sectionStyle.Render("WHY CONSIDER REMOVING IT"),
		wrapText(fmt.Sprintf("Removing this item could free about %s.", scanner.FormatBytes(candidate.SizeBytes)), inner),
	}
	if candidate.Operation == "docker-build-cache" {
		lines = append(lines,
			"",
			sectionStyle.Render("IF YOU REMOVE IT"),
			wrapText(removal, inner),
			"",
			sectionStyle.Render("TARGET"),
			wrapText("Currently selected Docker Buildx builder", inner),
			mutedText.Render(wrapText("Docker reports the reclaimable size. Pruning is permanent, even in Trash mode.", inner)),
		)
	} else {
		lines = append(lines,
			mutedText.Render(wrapText("A matching path does not prove that this folder is unused.", inner)),
			"",
			sectionStyle.Render("IF YOU REMOVE IT"),
			wrapText(removal, inner),
			"",
			sectionStyle.Render("PATH"),
			wrapPath(candidate.DisplayPath, inner),
			mutedText.Render(wrapPath(candidate.Path, inner)),
			"",
			wrapText(fmt.Sprintf("%s · %d files · latest change %s",
				scanner.FormatBytes(candidate.SizeBytes), candidate.Files, ageDescription(candidate.AgeDays)), inner),
		)
	}
	if candidate.Kind == scanner.GlobalCache && candidate.Operation == "" {
		lines = append(lines, mutedText.Render(wrapText("Shared cache — may be used again by other projects.", inner)))
	}
	switch {
	case m.options.DryRun:
		lines = append(lines, warningText.Render(wrapText("Dry run: no files will be moved or deleted.", inner)))
	case m.options.Trash:
		if candidate.Operation == "docker-build-cache" {
			lines = append(lines, dangerText.Render(wrapText("Docker cache pruning is permanent and cannot be restored.", inner)))
		} else {
			lines = append(lines, successText.Render(wrapText("Restore is possible from Trash until it is emptied.", inner)))
		}
	default:
		lines = append(lines, dangerText.Render(wrapText("Permanent deletion cannot be restored.", inner)))
	}
	footer := "↑/↓ next item  ·  c choose cleanup  ·  esc back  ·  h help"
	if m.detailBack == screenSelect {
		footer = "c choose cleanup  ·  esc back  ·  h help"
	}
	return m.frame(strings.Join(lines, "\n"), footer)
}

func (m cleanFlowModel) runningView() string {
	progress := cleaner.Progress{}
	if m.cleanProgress != nil {
		progress = m.cleanProgress.read()
	}
	label := "Preparing cleanup."
	if m.stoppingClean {
		label = "Stopping cleanup and collecting completed-item results."
	}
	lines := []string{
		brandStyle.Render("Cleanup in progress"),
		"",
		spinnerFrame(time.Since(m.scanStarted)),
		textStyle.Render(label),
	}
	if progress.Total > 0 {
		percent := float64(progress.Completed) / float64(progress.Total)
		progressWidth := maxInt(10, minInt(54, contentWidth(m.width)))
		bar := bubblesprogress.New(bubblesprogress.WithWidth(progressWidth), bubblesprogress.WithDefaultGradient())
		current := progress.Current.DisplayPath
		if current == "" {
			current = progress.Current.Path
		}
		status := "Processing"
		position := progress.Completed + 1
		if progress.CurrentDone {
			status = "Processed"
			position = progress.Completed
		}
		lines = append(lines,
			"",
			wrapText(fmt.Sprintf("%s item %d of %d: %s", status, position, progress.Total, current), contentWidth(m.width)),
			bar.ViewAs(percent),
			fmt.Sprintf("%d of %d items processed", progress.Completed, progress.Total),
			fmt.Sprintf("%d completed · %d succeeded · %d failed", progress.Completed, progress.Succeeded, progress.Failed),
			fmt.Sprintf("Estimated size handled: %s", scanner.FormatBytes(progress.EstimatedBytes)),
		)
		if progress.CurrentErr != nil {
			lines = append(lines, dangerText.Render(wrapText("Item failed: "+progress.CurrentErr.Error(), contentWidth(m.width))))
		}
	}
	lines = append(lines, "", mutedText.Render("The cleaner validates each target before acting. Recovered disk space is not measured."))
	return m.frame(strings.Join(lines, "\n"), "esc cancel remaining items")
}

func (m cleanFlowModel) reportView() string {
	lines := []string{
		brandStyle.Render("Cleanup report"),
		"",
		fmt.Sprintf("%d succeeded · %d failed", m.report.Succeeded, m.report.Failed),
		fmt.Sprintf("Estimated size handled: %s", scanner.FormatBytes(m.report.Bytes)),
	}
	switch m.report.Mode {
	case cleaner.ModeTrash:
		if reportHasDockerPrune(m.report) {
			if reportHasTrashMove(m.report) {
				lines = append(lines, warningText.Render(wrapText("Folders moved to Trash; Docker cache pruning is permanent.", contentWidth(m.width))))
			} else {
				lines = append(lines, warningText.Render(wrapText("Docker cache pruning is permanent and cannot be restored.", contentWidth(m.width))))
			}
		} else {
			lines = append(lines, successText.Render(wrapText("Items moved to Trash; disk space returns only when Trash is emptied.", contentWidth(m.width))))
		}
	case cleaner.ModePermanent:
		lines = append(lines, warningText.Render(wrapText("Permanent deletion completed. Actual freed bytes are not measured.", contentWidth(m.width))))
	case cleaner.ModeDryRun:
		lines = append(lines, warningText.Render(wrapText("Dry run complete; no files were changed.", contentWidth(m.width))))
	}
	if m.reportErr != nil {
		lines = append(lines, "", dangerText.Render(wrapText("Cleanup stopped: "+m.reportErr.Error(), contentWidth(m.width))))
	}
	for _, result := range m.report.Results {
		if result.Err != nil {
			lines = append(lines, dangerText.Render(wrapText("Failed: "+result.Item.DisplayPath+" — "+result.Err.Error(), contentWidth(m.width))))
		}
	}
	lines = append(lines, "", mutedText.Render(wrapText("Sizes are scan estimates, not measured disk-space recovery.", contentWidth(m.width))))
	return m.frame(strings.Join(lines, "\n"), "enter close  ·  q close")
}

func (m cleanFlowModel) helpView() string {
	lines := []string{
		brandStyle.Render("Contextual help"),
		"",
		sectionStyle.Render("Scan"),
		wrapText("Reads folder names and file sizes. It never changes files.", contentWidth(m.width)),
		wrapText("Project outputs are included only after the configured idle period.", contentWidth(m.width)),
		"",
		sectionStyle.Render("Cleanup"),
		wrapText("Select only items you recognize. Space toggles an item or category. In cleanup selection, Left/Right folds the focused category; e expands all and c collapses all.", contentWidth(m.width)),
		wrapText("In category details, Space folds or shows the item list.", contentWidth(m.width)),
		wrapText("Trash is reversible until emptied. Docker cache pruning and permanent delete cannot be undone.", contentWidth(m.width)),
		wrapText("Enter opens a review. Only y confirms the selected action.", contentWidth(m.width)),
		"",
		sectionStyle.Render("Space estimates"),
		wrapText("Displayed sizes are measured before cleanup. Files may change meanwhile.", contentWidth(m.width)),
		wrapText("Moving items to Trash does not free disk space until Trash is emptied.", contentWidth(m.width)),
		"",
		sectionStyle.Render("Keys"),
		wrapText("↑/↓ or j/k move · enter opens · esc goes back · c cleanup · q quit", contentWidth(m.width)),
	}
	if len(m.result.Warnings) > 0 {
		lines = append(lines, "", sectionStyle.Render("Scan warnings"))
		for _, warning := range m.result.Warnings[:minInt(3, len(m.result.Warnings))] {
			lines = append(lines, wrapText(warning, contentWidth(m.width)))
		}
	}
	return m.frame(strings.Join(lines, "\n"), "esc back")
}

func (m cleanFlowModel) frame(content, footer string) string {
	contentLines := strings.Split(content, "\n")
	footerLines := len(strings.Split(wrapText(footer, m.width-4), "\n"))
	visibleRows := m.height - 6 - footerLines
	if visibleRows < 1 {
		visibleRows = 1
	}
	maxOffset := len(contentLines) - visibleRows
	if maxOffset < 0 {
		maxOffset = 0
	}
	if maxOffset > 0 {
		footer = "PgUp/PgDn scroll  ·  " + footer
		footerLines = len(strings.Split(wrapText(footer, m.width-4), "\n"))
		visibleRows = m.height - 6 - footerLines
		if visibleRows < 1 {
			visibleRows = 1
		}
		maxOffset = len(contentLines) - visibleRows
		if maxOffset < 0 {
			maxOffset = 0
		}
	}
	offset := m.scrollOffset
	if offset < 0 {
		offset = 0
	}
	if offset > maxOffset {
		offset = maxOffset
	}
	end := minInt(len(contentLines), offset+visibleRows)
	panel := renderPanel(m.width, strings.Join(contentLines[offset:end], "\n"))
	footerStyle := mutedText.Render(wrapText(footer, m.width-4))
	return lipgloss.Place(m.width, 0, lipgloss.Center, lipgloss.Top, panel+"\n\n"+footerStyle)
}

func (m cleanFlowModel) visibleRows(maximum int) int {
	visible := (m.height - 16) / 2
	if visible < 1 {
		visible = 1
	}
	if visible > maximum {
		visible = maximum
	}
	return visible
}

func focusedLine(line string, focused bool) string {
	if focused {
		return focusText.Render(line)
	}
	return textStyle.Render(line)
}

func spinnerFrame(elapsed time.Duration) string {
	frames := [...]string{"◐", "◓", "◑", "◒"}
	return frames[int(elapsed/(120*time.Millisecond))%len(frames)]
}

func ageDescription(days float64) string {
	if days < 1 {
		return "changed less than a day ago"
	}
	return fmt.Sprintf("changed %.0f days ago", days)
}

func explainArtifact(candidate scanner.Candidate) (what, reason, removal string) {
	what = candidate.Description
	if candidate.Operation == "docker-build-cache" {
		return "Reclaimable build cache on the currently selected Docker Buildx builder.",
			"BuildKit stores layers from previous builds so later builds can reuse them.",
			"Pruning removes reclaimable cache permanently. Future builds may need to recreate it."
	}
	switch candidate.RuleID {
	case "node-modules":
		what = "Installed JavaScript packages kept beside this project."
		reason = "Package managers download these dependencies so the project can build and run."
		removal = "The project may need npm, Yarn, or pnpm to download dependencies again."
	case "dot-venv", "venv":
		what = "A Python virtual environment with this project's installed packages."
		reason = "Python keeps project dependencies separate from system Python."
		removal = "Recreate the environment and reinstall its packages before running the project."
	case "target":
		what = "Compiled build output and dependency artifacts for a Rust or JVM project."
		reason = "Build tools create these files so later builds can reuse completed work."
		removal = "The next build may take longer while generated files are recreated."
	case "npm-cache", "pip-cache", "cargo-registry", "gradle-caches":
		what = candidate.Description + "."
		reason = "This shared cache keeps downloaded packages so other projects can reuse them."
		removal = "A future install may download packages again and take longer."
	default:
		if what == "" {
			what = "Generated files or a reusable cache recognized by bloatctl."
		}
		if candidate.Kind == scanner.GlobalCache {
			reason = "Developer tools keep reusable downloads or build data here."
			removal = "A later build or install may recreate the data or download it again."
		} else {
			reason = "This project folder contains generated files or installed dependencies."
			removal = "The project may need to rebuild these files or reinstall dependencies."
		}
	}
	return what, reason, removal
}

func reportHasDockerPrune(report cleaner.Report) bool {
	for _, result := range report.Results {
		if result.Action == "pruned Docker Buildx cache" {
			return true
		}
	}
	return false
}

func reportHasTrashMove(report cleaner.Report) bool {
	for _, result := range report.Results {
		if result.Action == "moved to trash" {
			return true
		}
	}
	return false
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
