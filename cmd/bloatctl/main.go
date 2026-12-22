package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"bloatctl/internal/cleaner"
	"bloatctl/internal/config"
	"bloatctl/internal/ram"
	"bloatctl/internal/scanner"
	"bloatctl/internal/tui"
)

const version = "0.1.0"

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
			"memory pressure by briefly pausing allowlisted background apps.",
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

// runScanCommand resolves settings and presents either JSON or grouped output.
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
	scanResult, err := scanHome(cmd.Context(), home, minAge, cfg.Ignore)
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
	printScanResult(cmd, scanResult)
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
		Short: "Select and safely trash stale developer caches in an interactive dashboard",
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

	fmt.Fprintf(cmd.ErrOrStderr(), "Scanning %s...\n", home)
	scanResult, err := scanHome(cmd.Context(), home, minAge, cfg.Ignore)
	if err != nil {
		return err
	}
	if scanResult.TotalFolders == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "Nothing to clean.")
		return nil
	}

	selection, err := tui.Run(scanResult, tui.Options{
		DryRun: mode == cleaner.ModeDryRun,
		Trash:  mode == cleaner.ModeTrash,
	})
	if err != nil {
		return err
	}
	if !selection.Confirmed {
		fmt.Fprintln(cmd.OutOrStdout(), "Cleanup cancelled.")
		return nil
	}

	items := make([]cleaner.Item, 0, len(selection.Selected))
	for _, candidate := range selection.Selected {
		items = append(items, cleaner.Item{
			Path:        candidate.Path,
			DisplayPath: candidate.DisplayPath,
			Toolchain:   candidate.Toolchain,
			SizeBytes:   candidate.SizeBytes,
		})
	}
	executor, err := cleaner.New(cleaner.Options{Root: home, Mode: mode})
	if err != nil {
		return err
	}
	report, executeErr := executor.Execute(cmd.Context(), items)
	printCleanReport(cmd, report)
	if executeErr != nil {
		return executeErr
	}
	if report.Failed > 0 {
		return fmt.Errorf("%d of %d cleanup item(s) failed", report.Failed, len(report.Results))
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
		Short: "Pause allowlisted background apps during high Linux RAM pressure",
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
	logf := func(format string, args ...any) {
		fmt.Fprintf(out, "[guard %s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
	}
	monitor, err := ram.NewMonitor(platform, thresholds, logf)
	if err != nil {
		return err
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

// scanHome shares scan settings between preview and cleanup.
func scanHome(ctx context.Context, home string, minAge time.Duration, ignorePatterns []string) (scanner.Result, error) {
	scan, err := scanner.New(scanner.Options{
		Root:           home,
		MinAge:         minAge,
		IgnorePatterns: ignorePatterns,
	})
	if err != nil {
		return scanner.Result{}, err
	}
	return scan.Scan(ctx)
}

// printScanResult displays grouped totals and sends partial-scan warnings to stderr.
func printScanResult(cmd *cobra.Command, result scanner.Result) {
	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()

	fmt.Fprintf(out, "Scanned %s in %s\n", result.Home, formatDuration(result.DurationMS))
	fmt.Fprintf(out, "Total reclaimable: %s across %d folders (%d files)\n",
		scanner.FormatGB(result.TotalBytes), result.TotalFolders, result.TotalFiles)

	if len(result.Groups) == 0 {
		fmt.Fprintln(out, "No reclaimable developer junk found.")
	} else {
		for _, group := range result.Groups {
			fmt.Fprintf(out, "\n%s - %s (%d folders, %d files)\n",
				group.Toolchain, scanner.FormatBytes(group.SizeBytes), group.Folders, group.Files)
			for _, candidate := range group.Candidates {
				fmt.Fprintf(out, "  %10s  %s\n", scanner.FormatBytes(candidate.SizeBytes), candidate.DisplayPath)
			}
		}
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(errOut, "warning: %s\n", warning)
	}
}

// printCleanReport summarizes successful actions and reports each failed path.
func printCleanReport(cmd *cobra.Command, report cleaner.Report) {
	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()
	for _, result := range report.Results {
		display := result.Item.DisplayPath
		if display == "" {
			display = result.Item.Path
		}
		size := scanner.FormatBytes(result.Item.SizeBytes)
		if result.Err != nil {
			fmt.Fprintf(errOut, "failed: %s (%s): %v\n", display, size, result.Err)
			continue
		}
		switch result.Action {
		case "moved to trash":
			fmt.Fprintf(out, "moved to trash: %s (%s) -> %s\n", display, size, result.TrashPath)
		default:
			fmt.Fprintf(out, "%s: %s (%s)\n", result.Action, display, size)
		}
	}
	switch report.Mode {
	case cleaner.ModeDryRun:
		fmt.Fprintf(out, "Dry run: would clean %d folder(s) (%s). No files were changed.\n",
			report.Succeeded, scanner.FormatGB(report.Bytes))
	case cleaner.ModeTrash:
		fmt.Fprintf(out, "Moved %d folder(s) (%s) to Trash. Empty the Trash to reclaim the space.\n",
			report.Succeeded, scanner.FormatGB(report.Bytes))
	default:
		fmt.Fprintf(out, "Permanently deleted %d folder(s) (%s).\n",
			report.Succeeded, scanner.FormatGB(report.Bytes))
	}
	if report.Failed > 0 {
		fmt.Fprintf(errOut, "%d item(s) failed.\n", report.Failed)
	}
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
