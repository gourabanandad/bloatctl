package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"bloatctl/internal/cleaner"
	"bloatctl/internal/config"
	"bloatctl/internal/docker"
	"bloatctl/internal/ram"
	"bloatctl/internal/scanner"
	"bloatctl/internal/tui"
)

var version = "dev"

func main() {
	// Pass termination signals to guard so it can resume paused apps before exit.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	root := newRootCommand()
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "bloatctl: %v\n", err)
		os.Exit(1)
	}
}

func newRootCommand() *cobra.Command {
	var configPath string
	root := &cobra.Command{
		Use:   "bloatctl",
		Short: "Reclaim developer disk space safely and prevent high-RAM freezes",
		Long: "bloatctl finds stale developer caches and project artifacts, offers a " +
			"reviewed cleanup dashboard, and guards Linux desktops against high " +
			"memory pressure by briefly pausing allowlisted background apps.\n\n" +
			"Commands:\n" +
			"  scan   Find reclaimable artifacts; interactive scans can open cleanup review.\n" +
			"  clean  Select, review, and clean artifacts with explicit confirmation.\n" +
			"  guard  Monitor memory and manage eligible background processes.\n\n" +
			"Safety:\n" +
			"  Scanning never changes files. Cleanup defaults to restorable Trash; " +
			"permanent deletion requires an explicit selection and confirmation. " +
			"Memory Guard only manages allowlisted same-user apps and resumes " +
			"processes it paused when stopping.",
		Example:       "  bloatctl scan\n  bloatctl clean --dry-run\n  bloatctl guard",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&configPath, "config", "", "path to JSON config (default $XDG_CONFIG_HOME/bloatctl/config.json)")
	root.AddCommand(newScanCommand(&configPath), newCleanCommand(&configPath), newGuardCommand(&configPath))
	return root
}

// newScanCommand wires flags for a read-only scan.
func newScanCommand(configPath *string) *cobra.Command {
	var minAgeDays int
	var jsonOutput bool
	command := &cobra.Command{
		Use:   "scan",
		Short: "Preview reclaimable developer caches without changing files",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runScanCommand(cmd, *configPath, minAgeDays, jsonOutput)
		},
	}
	command.Flags().IntVar(&minAgeDays, "min-age-days", 0, "idle days before a project artifact is eligible (default: config, initially 14)")
	command.Flags().BoolVar(&jsonOutput, "json", false, "emit machine-readable JSON")
	return command
}

// runScanCommand resolves settings and presents an interactive report, JSON, or plain output.
func runScanCommand(cmd *cobra.Command, configPath string, minAgeDays int, jsonOutput bool) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	minAge, err := resolveMinAge(cmd, cfg, minAgeDays)
	if err != nil {
		return err
	}
	home, err := resolveHome()
	if err != nil {
		return err
	}
	interactive := !jsonOutput && stdinIsTerminal() && outputIsTerminal(cmd.OutOrStdout())
	var progressOut io.Writer
	if interactive {
		progressOut = cmd.OutOrStdout()
	}
	scanResult, err := scanHome(cmd.Context(), home, minAge, cfg.Ignore, progressOut)
	if err != nil {
		return err
	}
	scanResult, err = includeDockerBuildCache(cmd.Context(), scanResult)
	if err != nil {
		return err
	}
	if jsonOutput {
		encoder := json.NewEncoder(cmd.OutOrStdout())
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(scanResult); err != nil {
			return fmt.Errorf("write scan JSON: %w", err)
		}
		return nil
	}
	if interactive {
		action, err := tui.RunScanReport(scanResult, version)
		if err != nil {
			return err
		}
		if action.OpenCleanup {
			return runCleanExperience(cmd, cfg, home, minAge, cleaner.ModeTrash, &scanResult, true, action.GroupIndex)
		}
		return nil
	}
	printPlainScanResult(cmd.OutOrStdout(), cmd.ErrOrStderr(), scanResult)
	return nil
}

// newCleanCommand wires the interactive cleanup flags. Trash is the default.
func newCleanCommand(configPath *string) *cobra.Command {
	var minAgeDays int
	var dryRun bool
	var trash bool
	var permanent bool
	command := &cobra.Command{
		Use:   "clean",
		Short: "Review reclaimable developer files in a guided terminal dashboard",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runCleanCommand(cmd, *configPath, minAgeDays, dryRun, trash, permanent)
		},
	}
	command.Flags().IntVar(&minAgeDays, "min-age-days", 0, "idle days before a project artifact is eligible (default: config, initially 14)")
	command.Flags().BoolVar(&dryRun, "dry-run", false, "review the dashboard and simulate cleanup without changing files")
	command.Flags().BoolVar(&trash, "trash", true, "move selected folders to the XDG Trash (default; use --trash=false for permanent deletion)")
	command.Flags().BoolVar(&permanent, "permanent", false, "permanently delete selected folders instead of moving them to Trash")
	return command
}

// runCleanCommand scans, asks for confirmation, then executes the selected mode.
func runCleanCommand(cmd *cobra.Command, configPath string, minAgeDays int, dryRun, trash, permanent bool) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	minAge, err := resolveMinAge(cmd, cfg, minAgeDays)
	if err != nil {
		return err
	}

	// --dry-run takes precedence; permanent deletion requires explicit intent.
	if permanent && cmd.Flags().Changed("trash") && trash {
		return errors.New("--permanent and --trash cannot both be set")
	}
	mode := cleaner.ModeTrash
	switch {
	case dryRun:
		mode = cleaner.ModeDryRun
	case permanent || !trash:
		mode = cleaner.ModePermanent
	}

	home, err := resolveHome()
	if err != nil {
		return err
	}
	if !stdinIsTerminal() {
		return errors.New("clean requires an interactive terminal; use 'bloatctl scan' to preview without changes")
	}

	return runCleanExperience(cmd, cfg, home, minAge, mode, nil, false, 0)
}

func runCleanExperience(
	cmd *cobra.Command,
	cfg config.Config,
	home string,
	minAge time.Duration,
	mode cleaner.Mode,
	initialResult *scanner.Result,
	startAtSelection bool,
	initialGroup int,
) error {
	flow, err := tui.RunClean(cmd.Context(), tui.CleanFlowOptions{
		DryRun:           mode == cleaner.ModeDryRun,
		Trash:            mode != cleaner.ModePermanent,
		InitialResult:    initialResult,
		InitialGroup:     initialGroup,
		StartAtSelection: startAtSelection,
		Scan: func(ctx context.Context, progress func(scanner.Progress)) (scanner.Result, error) {
			scan, err := scanner.New(scanner.Options{
				Root:           home,
				MinAge:         minAge,
				IgnorePatterns: cfg.Ignore,
				OnProgress:     progress,
			})
			if err != nil {
				return scanner.Result{}, err
			}
			result, err := scan.Scan(ctx)
			if err != nil {
				return scanner.Result{}, err
			}
			return includeDockerBuildCache(ctx, result)
		},
		Clean: func(ctx context.Context, candidates []scanner.Candidate, mode cleaner.Mode, progress func(cleaner.Progress)) (cleaner.Report, error) {
			executor, err := cleaner.New(cleaner.Options{
				Root: home, Mode: mode,
				PruneDockerBuildCache: func(ctx context.Context) error {
					client, err := docker.New()
					if err != nil {
						return err
					}
					return client.Prune(ctx)
				},
			})
			if err != nil {
				return cleaner.Report{}, err
			}
			items := make([]cleaner.Item, 0, len(candidates))
			for _, candidate := range candidates {
				items = append(items, cleaner.Item{
					Path:        candidate.Path,
					DisplayPath: candidate.DisplayPath,
					Toolchain:   candidate.Toolchain,
					Operation:   candidate.Operation,
					SizeBytes:   candidate.SizeBytes,
				})
			}
			return executor.ExecuteWithProgress(ctx, items, progress)
		},
	})
	if err != nil {
		return err
	}
	if !flow.Completed {
		fmt.Fprintln(cmd.OutOrStdout(), "Cleanup cancelled.")
		return nil
	}
	printCleanReport(cmd, flow.Report)
	if flow.Err != nil {
		return flow.Err
	}
	if flow.Report.Failed > 0 {
		return fmt.Errorf("%d of %d cleanup item(s) failed", flow.Report.Failed, len(flow.Report.Results))
	}
	return nil
}

// newGuardCommand wires the memory-rescue thresholds and polling interval.
func newGuardCommand(configPath *string) *cobra.Command {
	var highPercent float64
	var lowPercent float64
	var interval time.Duration
	command := &cobra.Command{
		Use:   "guard",
		Short: "Monitor memory and manage allowlisted background apps safely",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runGuardCommand(cmd, *configPath, highPercent, lowPercent, interval)
		},
	}
	command.Flags().Float64Var(&highPercent, "high", 0, "memory usage percentage that triggers pausing (default: config, initially 85)")
	command.Flags().Float64Var(&lowPercent, "low", 0, "memory usage percentage below which paused apps resume (default: config, initially 70)")
	command.Flags().DurationVar(&interval, "interval", 0, "memory poll interval (default: config, initially 3s)")
	return command
}

// runGuardCommand applies explicitly set flags over config defaults.
func runGuardCommand(cmd *cobra.Command, configPath string, highPercent, lowPercent float64, interval time.Duration) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	high := cfg.Guard.HighPercent
	low := cfg.Guard.LowPercent
	pollInterval := cfg.GuardPollInterval()
	if cmd.Flags().Changed("high") {
		high = highPercent
	}
	if cmd.Flags().Changed("low") {
		low = lowPercent
	}
	if cmd.Flags().Changed("interval") {
		pollInterval = interval
	}

	thresholds := ram.Thresholds{HighPercent: high, LowPercent: low, Interval: pollInterval}
	if err := thresholds.Validate(); err != nil {
		return fmt.Errorf("invalid guard flags: %w", err)
	}
	platform, err := ram.NewPlatform()
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	interactive := stdinIsTerminal()
	var logsMu sync.Mutex
	var logs []string
	logf := func(format string, args ...any) {
		message := fmt.Sprintf(format, args...)
		logsMu.Lock()
		logs = append(logs, message)
		if len(logs) > 40 {
			logs = append([]string(nil), logs[len(logs)-40:]...)
		}
		logsMu.Unlock()
		if !interactive {
			fmt.Fprintf(out, "[guard %s] %s\n", time.Now().Format("15:04:05"), message)
		}
	}
	monitor, err := ram.NewMonitor(platform, thresholds, logf)
	if err != nil {
		return err
	}
	if interactive {
		snapshotLogs := func() []string {
			logsMu.Lock()
			defer logsMu.Unlock()
			return append([]string(nil), logs...)
		}
		return tui.RunGuard(cmd.Context(), monitor, thresholds, snapshotLogs)
	}
	fmt.Fprintf(out, "bloatctl guard: polling every %s; pause allowlisted apps at >= %.1f%% used; resume below %.1f%% used. Press Ctrl+C to stop and thaw paused apps.\n",
		pollInterval, high, low)
	return monitor.Run(cmd.Context())
}

// resolveMinAge uses the flag only when the user explicitly supplied it.
func resolveMinAge(cmd *cobra.Command, cfg config.Config, flagValue int) (time.Duration, error) {
	days := cfg.MinAgeDays
	if cmd.Flags().Changed("min-age-days") {
		days = flagValue
	}
	if days < 0 {
		return 0, errors.New("--min-age-days must be non-negative")
	}
	return time.Duration(days) * 24 * time.Hour, nil
}

// resolveHome returns an absolute, cleaned path for consistent scan boundaries.
func resolveHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	absHome, err := filepath.Abs(home)
	if err != nil {
		return "", fmt.Errorf("resolve home directory %q: %w", home, err)
	}
	return filepath.Clean(absHome), nil
}

// scanHome shares scan settings between preview and cleanup. A non-nil progress
// writer enables a terminal spinner while the scanner runs asynchronously.
func scanHome(ctx context.Context, home string, minAge time.Duration, ignorePatterns []string, progressOut io.Writer) (scanner.Result, error) {
	var progress scanner.Progress
	var progressMu sync.Mutex
	var onProgress func(scanner.Progress)
	if progressOut != nil {
		onProgress = func(update scanner.Progress) {
			progressMu.Lock()
			if update.DirectoriesVisited > progress.DirectoriesVisited {
				progress.DirectoriesVisited = update.DirectoriesVisited
			}
			if update.CandidatesFound > progress.CandidatesFound {
				progress.CandidatesFound = update.CandidatesFound
			}
			if update.CandidatesMeasured > progress.CandidatesMeasured {
				progress.CandidatesMeasured = update.CandidatesMeasured
			}
			if update.EstimatedBytes > progress.EstimatedBytes {
				progress.EstimatedBytes = update.EstimatedBytes
			}
			progressMu.Unlock()
		}
	}
	scan, err := scanner.New(scanner.Options{
		Root:           home,
		MinAge:         minAge,
		IgnorePatterns: ignorePatterns,
		OnProgress:     onProgress,
	})
	if err != nil {
		return scanner.Result{}, err
	}
	if progressOut == nil {
		return scan.Scan(ctx)
	}

	type scanOutcome struct {
		result scanner.Result
		err    error
	}
	done := make(chan scanOutcome, 1)
	go func() {
		result, err := scan.Scan(ctx)
		done <- scanOutcome{result: result, err: err}
	}()

	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	renderer := lipgloss.NewRenderer(progressOut)
	spinnerStyle := renderer.NewStyle().Bold(true).Foreground(lipgloss.Color("#34D399"))
	render := func(frame int) {
		progressMu.Lock()
		current := progress
		progressMu.Unlock()
		fmt.Fprintf(progressOut, "\r\033[2K%s Scanning… %d dirs · %d found · ~%s reclaimable",
			spinnerStyle.Render(frames[frame]), current.DirectoriesVisited,
			current.CandidatesFound, scanner.FormatBytes(current.EstimatedBytes))
	}

	frame := 0
	render(frame)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			frame = (frame + 1) % len(frames)
			render(frame)
		case outcome := <-done:
			render(frame)
			fmt.Fprint(progressOut, "\r\033[2K")
			if outcome.err != nil {
				fmt.Fprintln(progressOut)
			}
			return outcome.result, outcome.err
		}
	}
}

func printPlainScanResult(out, errOut io.Writer, result scanner.Result) {
	fmt.Fprintf(out, "Scanned %s in %s\n", result.Home, formatDuration(result.DurationMS))
	fmt.Fprintf(out, "Estimated reclaimable: %s across %d items (%d files)\n",
		scanner.FormatGB(result.TotalBytes), result.TotalItems, result.TotalFiles)

	if len(result.Groups) == 0 {
		fmt.Fprintln(out, "No reclaimable developer junk found.")
	} else {
		for _, group := range result.Groups {
			fmt.Fprintf(out, "\n%s - %s (%d items, %d files)\n",
				group.Toolchain, scanner.FormatBytes(group.SizeBytes), group.Items, group.Files)
			for _, candidate := range group.Candidates {
				fmt.Fprintf(out, "  %10s  %s\n", scanner.FormatBytes(candidate.SizeBytes), candidate.DisplayPath)
			}
		}
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(errOut, "warning: %s\n", warning)
	}
}

func outputIsTerminal(output io.Writer) bool {
	file, ok := output.(*os.File)
	if !ok {
		return false
	}
	fd := file.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

// printCleanReport summarizes successful actions and reports each failed path.
func printCleanReport(cmd *cobra.Command, report cleaner.Report) {
	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()
	trashed := 0
	var trashedBytes int64
	prunedDocker := 0
	var prunedDockerBytes int64
	for _, result := range report.Results {
		display := result.Item.DisplayPath
		if display == "" {
			display = result.Item.Path
		}
		size := "estimated " + scanner.FormatBytes(result.Item.SizeBytes)
		if result.Err != nil {
			fmt.Fprintf(errOut, "failed: %s (%s): %v\n", display, size, result.Err)
			continue
		}
		switch result.Action {
		case "moved to trash":
			trashed++
			trashedBytes += result.Item.SizeBytes
			fmt.Fprintf(out, "moved to trash: %s (%s) -> %s\n", display, size, result.TrashPath)
		case "pruned Docker Buildx cache":
			prunedDocker++
			prunedDockerBytes += result.Item.SizeBytes
			fmt.Fprintf(out, "pruned Docker Buildx cache: %s (%s)\n", display, size)
		case "would prune Docker Buildx cache":
			fmt.Fprintf(out, "would prune Docker Buildx cache: %s (%s)\n", display, size)
		default:
			fmt.Fprintf(out, "%s: %s (%s)\n", result.Action, display, size)
		}
	}
	switch report.Mode {
	case cleaner.ModeDryRun:
		fmt.Fprintf(out, "Dry run: would clean %d item(s) (estimated %s). No files were changed.\n",
			report.Succeeded, scanner.FormatBytes(report.Bytes))
	case cleaner.ModeTrash:
		if trashed > 0 || prunedDocker == 0 {
			fmt.Fprintf(out, "Moved %d folder(s) to Trash (estimated %s). Empty the Trash to reclaim disk space.\n",
				trashed, scanner.FormatBytes(trashedBytes))
		}
		if prunedDocker > 0 {
			fmt.Fprintf(out, "Pruned Docker Buildx cache for %d item(s) (estimated %s); this action cannot be undone.\n",
				prunedDocker, scanner.FormatBytes(prunedDockerBytes))
		}
	default:
		fmt.Fprintf(out, "Permanently cleaned %d item(s) (estimated %s; actual recovery is not measured).\n",
			report.Succeeded, scanner.FormatBytes(report.Bytes))
	}
	if report.Failed > 0 {
		fmt.Fprintf(errOut, "%d item(s) failed.\n", report.Failed)
	}
}

func includeDockerBuildCache(ctx context.Context, result scanner.Result) (scanner.Result, error) {
	client, err := docker.New()
	if errors.Is(err, docker.ErrNotInstalled) {
		return result, nil
	}
	if err != nil {
		result.Warnings = append(result.Warnings, "cannot inspect Docker Buildx cache: "+err.Error())
		return result, nil
	}
	size, err := client.ReclaimableBytes(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return scanner.Result{}, ctx.Err()
		}
		result.Warnings = append(result.Warnings, "cannot inspect Docker Buildx cache: "+err.Error())
		return result, nil
	}
	if size <= 0 {
		return result, nil
	}

	return addDockerBuildCacheCandidate(result, size), nil
}

func addDockerBuildCacheCandidate(result scanner.Result, size int64) scanner.Result {
	candidate := scanner.Candidate{
		Path:        "docker://buildx-cache",
		DisplayPath: "Docker Buildx build cache",
		Toolchain:   "Docker",
		RuleID:      "docker-build-cache",
		Operation:   "docker-build-cache",
		Description: "Reclaimable cache on the currently selected Docker Buildx builder",
		Kind:        scanner.GlobalCache,
		SizeBytes:   size,
	}
	result.Groups = append(result.Groups, scanner.Group{
		Toolchain: "Docker",
		SizeBytes: size,
		Items:     1,
		Candidates: []scanner.Candidate{
			candidate,
		},
	})
	result.TotalBytes += size
	result.TotalItems++
	sort.Slice(result.Groups, func(i, j int) bool {
		if result.Groups[i].SizeBytes != result.Groups[j].SizeBytes {
			return result.Groups[i].SizeBytes > result.Groups[j].SizeBytes
		}
		return result.Groups[i].Toolchain < result.Groups[j].Toolchain
	})
	return result
}

// formatDuration keeps short scans compact and shows longer scans in seconds.
func formatDuration(milliseconds int64) string {
	if milliseconds < 1000 {
		return fmt.Sprintf("%dms", milliseconds)
	}
	return fmt.Sprintf("%.2fs", float64(milliseconds)/1000)
}

// stdinIsTerminal guards the destructive workflow's interactive requirement.
func stdinIsTerminal() bool {
	fd := os.Stdin.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}
