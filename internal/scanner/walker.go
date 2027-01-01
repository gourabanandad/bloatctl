// Package scanner discovers stale project artifacts and shared developer
// caches without modifying the filesystem.
package scanner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"bloatctl/internal/config"
)

const maxRecordedWarnings = 50

// Options configures a Scanner.
type Options struct {
	// Root is the directory to scan. It defaults to the user's home directory.
	Root string
	// MinAge is how long a project artifact must have been idle before it is
	// reported. Global caches are reported regardless of age.
	MinAge time.Duration
	// Now is the clock used for staleness checks. It defaults to time.Now().
	Now time.Time
	// IgnorePatterns are extra home-relative ignore rules from the config file.
	IgnorePatterns []string
	// Workers bounds concurrent directory-size calculations.
	Workers int
	// OnProgress receives scan counters as the walk and measurements advance.
	// Calls can happen concurrently and must return quickly.
	OnProgress func(Progress)
}

// Progress reports work completed during a scan. Counts are cumulative; the
// total number of directories is unknown until the walk finishes.
type Progress struct {
	DirectoriesVisited int
	CandidatesFound    int
	CandidatesMeasured int
	// EstimatedBytes sums measured sizes for candidates that passed eligibility checks.
	EstimatedBytes int64
}

// Candidate is one cleanup target discovered by a scan.
type Candidate struct {
	Path          string    `json:"path"`
	DisplayPath   string    `json:"display_path"`
	Toolchain     string    `json:"toolchain"`
	RuleID        string    `json:"rule_id"`
	Operation     string    `json:"operation,omitempty"`
	Description   string    `json:"description"`
	Kind          RuleKind  `json:"kind"`
	SizeBytes     int64     `json:"size_bytes"`
	Files         int       `json:"files"`
	NewestModTime time.Time `json:"newest_mod_time"`
	AgeDays       float64   `json:"age_days"`
}

// Group aggregates candidates by toolchain. Folders excludes non-filesystem items.
type Group struct {
	Toolchain  string      `json:"toolchain"`
	SizeBytes  int64       `json:"size_bytes"`
	Items      int         `json:"items"`
	Folders    int         `json:"folders"`
	Files      int         `json:"files"`
	Candidates []Candidate `json:"candidates"`
}

// Result is the complete output of a read-only scan.
type Result struct {
	Home         string    `json:"home"`
	MinAgeDays   float64   `json:"min_age_days"`
	ScannedAt    time.Time `json:"scanned_at"`
	DurationMS   int64     `json:"duration_ms"`
	TotalBytes   int64     `json:"total_bytes"`
	TotalItems   int       `json:"total_items"`
	TotalFolders int       `json:"total_folders"`
	TotalFiles   int       `json:"total_files"`
	Groups       []Group   `json:"groups"`
	Warnings     []string  `json:"warnings,omitempty"`
}

// AllCandidates returns every candidate in group display order.
func (r Result) AllCandidates() []Candidate {
	candidates := make([]Candidate, 0, r.TotalItems)
	for _, group := range r.Groups {
		candidates = append(candidates, group.Candidates...)
	}
	return candidates
}

// Scanner performs one read-only scan.
type Scanner struct {
	root       string
	minAge     time.Duration
	now        time.Time
	ignore     []string
	workers    int
	registry   *Registry
	warnLimit  int
	onProgress func(Progress)
}

// New validates options and creates a Scanner.
func New(opts Options) (*Scanner, error) {
	root := opts.Root
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("find home directory: %w", err)
		}
		root = home
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve scan root %q: %w", root, err)
	}
	absRoot = filepath.Clean(absRoot)
	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("inspect scan root %q: %w", absRoot, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("scan root %q is not a directory", absRoot)
	}
	if opts.MinAge < 0 {
		return nil, errors.New("minimum artifact age cannot be negative")
	}
	if opts.Workers < 0 {
		return nil, errors.New("worker count cannot be negative")
	}
	workers := opts.Workers
	if workers == 0 {
		workers = runtime.GOMAXPROCS(0) * 2
		if workers < 4 {
			workers = 4
		}
		if workers > 32 {
			workers = 32
		}
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	return &Scanner{
		root:       absRoot,
		minAge:     opts.MinAge,
		now:        now,
		ignore:     append([]string(nil), opts.IgnorePatterns...),
		workers:    workers,
		registry:   NewRegistry(),
		warnLimit:  maxRecordedWarnings,
		onProgress: opts.OnProgress,
	}, nil
}

type treeStats struct {
	size   int64
	files  int
	newest time.Time
}

type warningCollector struct {
	mu    sync.Mutex
	items []string
	total int
	limit int
}

func (w *warningCollector) add(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.total++
	if len(w.items) < w.limit {
		w.items = append(w.items, fmt.Sprintf(format, args...))
	}
}

func (w *warningCollector) finish() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	items := append([]string(nil), w.items...)
	if w.total > len(items) {
		items = append(items, fmt.Sprintf("... and %d more warning(s) were not recorded", w.total-len(items)))
	}
	return items
}

// Scan walks the root, discovers matching directories, and measures candidates
// concurrently. It never descends into a matched directory during discovery,
// and never descends into .git, .ssh, proc, sys, or the XDG Trash.
func (s *Scanner) Scan(ctx context.Context) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	root := s.root

	ignoreStack, err := config.NewIgnoreStack(root, s.ignore)
	if err != nil {
		return Result{}, fmt.Errorf("load ignore rules: %w", err)
	}
	customTrash := configuredTrashRel(root)

	warnings := &warningCollector{limit: s.warnLimit}
	semaphore := make(chan struct{}, s.workers)
	var workers sync.WaitGroup
	var mu sync.Mutex
	var candidates []Candidate
	var progressMu sync.Mutex
	progress := Progress{}
	reportProgress := func(update func(*Progress)) {
		if s.onProgress == nil {
			return
		}
		progressMu.Lock()
		update(&progress)
		snapshot := progress
		progressMu.Unlock()
		s.onProgress(snapshot)
	}

	launchMeasure := func(dirPath string, rule Rule) error {
		select {
		case semaphore <- struct{}{}:
		case <-ctx.Done():
			return fs.SkipAll
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer func() { <-semaphore }()
			defer reportProgress(func(progress *Progress) {
				progress.CandidatesMeasured++
			})

			stats, err := measureTree(ctx, dirPath)
			if err != nil {
				if ctx.Err() == nil {
					warnings.add("cannot measure %s: %v", dirPath, err)
				}
				return
			}
			if rule.AgeSensitive && !s.isStale(stats.newest) {
				return
			}
			reportProgress(func(progress *Progress) {
				progress.EstimatedBytes += stats.size
			})
			ageDays := 0.0
			if !stats.newest.IsZero() && s.now.After(stats.newest) {
				ageDays = s.now.Sub(stats.newest).Hours() / 24
			}
			candidate := Candidate{
				Path:          dirPath,
				DisplayPath:   DisplayPath(root, dirPath),
				Toolchain:     rule.Toolchain,
				RuleID:        rule.ID,
				Description:   rule.Description,
				Kind:          rule.Kind,
				SizeBytes:     stats.size,
				Files:         stats.files,
				NewestModTime: stats.newest,
				AgeDays:       ageDays,
			}
			mu.Lock()
			candidates = append(candidates, candidate)
			mu.Unlock()
		}()
		return nil
	}

	walkErr := filepath.WalkDir(root, func(current string, entry fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return fs.SkipAll
		}
		if walkErr != nil {
			if current == root {
				return walkErr
			}
			warnings.add("cannot access %s: %v", current, walkErr)
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.IsDir() {
			return nil
		}
		reportProgress(func(progress *Progress) {
			progress.DirectoriesVisited++
		})

		ignoreStack.Prune(current)

		rel, relErr := filepath.Rel(root, current)
		if relErr != nil {
			return fmt.Errorf("resolve path %q relative to %q: %w", current, root, relErr)
		}
		relSlash := filepath.ToSlash(rel)

		if current != root {
			if isProtectedDirName(entry.Name()) || isTrashPath(relSlash) || isConfiguredTrash(relSlash, customTrash) {
				return filepath.SkipDir
			}
		}

		// Load this directory's .bloatignore before classifying or ignoring it.
		// A read/parse failure is fail-closed: skip the whole subtree.
		rules, exists, err := config.LoadIgnoreFile(filepath.Join(current, config.IgnoreFileName))
		if err != nil {
			warnings.add("%v; skipping %s", err, current)
			if current == root {
				return fmt.Errorf("load ignore rules from %q: %w", root, err)
			}
			return filepath.SkipDir
		}
		if exists {
			ignoreStack.Push(current, rules)
		}
		if current == root {
			return nil
		}
		if ignoreStack.Match(current, true) {
			return filepath.SkipDir
		}

		depth := pathDepth(relSlash)
		rule, matched := s.registry.Match(relSlash, entry.Name(), depth)
		if !matched {
			return nil
		}
		reportProgress(func(progress *Progress) {
			progress.CandidatesFound++
		})

		// Schedule measurement without descending further. This guarantees a
		// matched junk directory is never searched for nested candidates.
		if err := launchMeasure(current, rule); err != nil {
			return err
		}
		return filepath.SkipDir
	})

	workers.Wait()
	if walkErr != nil {
		return Result{}, fmt.Errorf("scan %q: %w", root, walkErr)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	result := buildResult(root, s.now, s.minAge, candidates, warnings.finish())
	result.DurationMS = time.Since(started).Milliseconds()
	return result, nil
}

func (s *Scanner) isStale(newest time.Time) bool {
	if s.minAge <= 0 {
		return true
	}
	if newest.IsZero() {
		return false
	}
	cutoff := s.now.Add(-s.minAge)
	return !newest.After(cutoff)
}

func measureTree(ctx context.Context, root string) (treeStats, error) {
	var stats treeStats
	err := filepath.WalkDir(root, func(current string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if stats.newest.IsZero() || info.ModTime().After(stats.newest) {
			stats.newest = info.ModTime()
		}
		if !entry.IsDir() {
			stats.size += info.Size()
			stats.files++
		}
		return nil
	})
	if err != nil {
		return treeStats{}, err
	}
	return stats, nil
}

func buildResult(root string, now time.Time, minAge time.Duration, candidates []Candidate, warnings []string) Result {
	byToolchain := make(map[string][]Candidate)
	for _, candidate := range candidates {
		byToolchain[candidate.Toolchain] = append(byToolchain[candidate.Toolchain], candidate)
	}

	groups := make([]Group, 0, len(byToolchain))
	for toolchain, items := range byToolchain {
		sort.Slice(items, func(i, j int) bool {
			if items[i].SizeBytes != items[j].SizeBytes {
				return items[i].SizeBytes > items[j].SizeBytes
			}
			return items[i].Path < items[j].Path
		})
		group := Group{Toolchain: toolchain, Candidates: items, Items: len(items)}
		for _, item := range items {
			group.SizeBytes += item.SizeBytes
			group.Files += item.Files
			if item.Operation == "" {
				group.Folders++
			}
		}
		groups = append(groups, group)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].SizeBytes != groups[j].SizeBytes {
			return groups[i].SizeBytes > groups[j].SizeBytes
		}
		return groups[i].Toolchain < groups[j].Toolchain
	})

	result := Result{
		Home:       root,
		MinAgeDays: minAge.Hours() / 24,
		ScannedAt:  now,
		Groups:     groups,
		Warnings:   warnings,
		TotalItems: len(candidates),
	}
	for _, group := range groups {
		result.TotalBytes += group.SizeBytes
		result.TotalFiles += group.Files
		result.TotalFolders += group.Folders
	}
	return result
}

func isProtectedDirName(name string) bool {
	switch name {
	case ".git", ".ssh", "proc", "sys":
		return true
	default:
		return false
	}
}

func configuredTrashRel(root string) string {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" || !filepath.IsAbs(base) {
		return ""
	}
	trash := filepath.Clean(filepath.Join(base, "Trash"))
	rel, err := filepath.Rel(root, trash)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.ToSlash(rel)
}

func isConfiguredTrash(relSlash, trashRel string) bool {
	if trashRel == "" {
		return false
	}
	return relSlash == trashRel || strings.HasPrefix(relSlash, trashRel+"/")
}

func isTrashPath(relSlash string) bool {
	if relSlash == ".local/share/Trash" || strings.HasPrefix(relSlash, ".local/share/Trash/") {
		return true
	}
	if relSlash == ".Trash" {
		return true
	}
	// Desktop-environment trash directories such as ~/.Trash-1000.
	return !strings.Contains(relSlash, "/") && strings.HasPrefix(relSlash, ".Trash-")
}

func pathDepth(relSlash string) int {
	if relSlash == "" || relSlash == "." {
		return 0
	}
	return strings.Count(relSlash, "/") + 1
}

// DisplayPath abbreviates a path below home with "~/". Paths outside home are
// returned unchanged.
func DisplayPath(home, target string) string {
	rel, err := filepath.Rel(home, target)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return target
	}
	return filepath.Join("~", rel)
}

// FormatGB always formats a byte count in gibibytes with two decimals.
func FormatGB(bytes int64) string {
	if bytes < 0 {
		bytes = 0
	}
	return fmt.Sprintf("%.2f GB", float64(bytes)/(1024*1024*1024))
}

// FormatBytes formats a byte count using binary units and two decimals.
func FormatBytes(bytes int64) string {
	if bytes < 0 {
		bytes = 0
	}
	const unit = int64(1024)
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	value := float64(bytes)
	index := -1
	for value >= float64(unit) && index < len(units)-1 {
		value /= float64(unit)
		index++
	}
	return fmt.Sprintf("%.2f %s", value, units[index])
}
