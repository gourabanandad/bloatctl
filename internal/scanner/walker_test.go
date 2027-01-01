package scanner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRegistryCoverageAndPrecedence(t *testing.T) {
	registry := NewRegistry()
	rules := registry.Rules()
	if len(rules) < 25 {
		t.Fatalf("registry has %d rules, want at least 25", len(rules))
	}
	projectPatterns := make(map[string]bool)
	globalPatterns := make(map[string]bool)
	ids := make(map[string]bool)
	for _, rule := range rules {
		if ids[rule.ID] {
			t.Errorf("duplicate rule ID %q", rule.ID)
		}
		ids[rule.ID] = true
		if rule.Toolchain == "" || rule.Description == "" || rule.Pattern() == "" {
			t.Errorf("incomplete rule: %+v", rule)
		}
		if rule.Kind == ProjectArtifact {
			if !rule.AgeSensitive {
				t.Errorf("project rule %q is not age sensitive", rule.ID)
			}
			projectPatterns[rule.Pattern()] = true
		} else {
			if rule.AgeSensitive {
				t.Errorf("global rule %q must not be age sensitive", rule.ID)
			}
			globalPatterns[rule.Pattern()] = true
		}
	}
	for _, name := range []string{
		"node_modules", ".venv", "venv", "__pycache__", ".gradle", "target", ".dart_tool",
		"vendor", ".next", ".nuxt", "dist", "build",
	} {
		if !projectPatterns[name] {
			t.Errorf("missing required project rule %q", name)
		}
	}
	for _, pattern := range []string{
		".cache/pip", ".npm", ".cargo/registry", ".cache/go-build", "go/pkg/mod", ".gradle/caches",
		".m2/repository", ".pub-cache", ".cache/JetBrains/*",
	} {
		if !globalPatterns[pattern] {
			t.Errorf("missing required global rule %q", pattern)
		}
	}

	cases := []struct {
		rel   string
		base  string
		depth int
		want  bool
	}{
		{"node_modules", "node_modules", 1, false},
		{"project/node_modules", "node_modules", 2, true},
		{"a/b/node_modules", "node_modules", 3, true},
		{".gradle", ".gradle", 1, false},
		{".gradle/caches", "caches", 2, true},
		{"project/.gradle", ".gradle", 2, true},
		{".cache/pip", "pip", 2, true},
		{".cache/JetBrains/IdeaIC2025.1", "IdeaIC2025.1", 3, true},
		{".cache/JetBrains/IdeaIC2025.1/deep", "deep", 4, false},
	}
	for _, tc := range cases {
		rule, ok := registry.Match(tc.rel, tc.base, tc.depth)
		if ok != tc.want {
			t.Errorf("Match(%q, depth=%d) matched=%v (%s), want %v", tc.rel, tc.depth, ok, rule.ID, tc.want)
		}
	}
}

func TestScanGroupsExactSizesAndStaleness(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	old := now.Add(-30 * 24 * time.Hour)
	fresh := now.Add(-5 * 24 * time.Hour)
	home := t.TempDir()

	writeTree(t, filepath.Join(home, "work", "app", "node_modules"), old, map[string]string{
		"a.js":     strings.Repeat("a", 100),
		"sub/b.js": strings.Repeat("b", 250),
	})
	writeTree(t, filepath.Join(home, "work", "fresh", "node_modules"), fresh, map[string]string{"fresh.js": "fresh"})
	writeTree(t, filepath.Join(home, "work", "deep", "node_modules"), old, map[string]string{"old.js": "old"})
	// A recent deep file makes the artifact recent even if intermediate directories were old.
	if err := os.WriteFile(filepath.Join(home, "work", "deep", "node_modules", "new.js"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	touchDirs(t, filepath.Join(home, "work", "deep"), old)

	writeTree(t, filepath.Join(home, "work", "python"), old, map[string]string{
		".venv/lib.pyc": strings.Repeat("p", 40),
		"__pycache__/x": strings.Repeat("p", 60),
	})
	writeTree(t, filepath.Join(home, ".npm", "_cacache"), fresh, map[string]string{"blob": strings.Repeat("n", 500)})
	writeTree(t, filepath.Join(home, ".cache", "pip", "http"), fresh, map[string]string{"wheel": strings.Repeat("w", 300)})
	writeTree(t, filepath.Join(home, ".cache", "JetBrains", "IdeaIC2025.1", "index"), fresh, map[string]string{"idx": strings.Repeat("j", 200)})
	writeTree(t, filepath.Join(home, ".gradle", "caches", "modules-2"), fresh, map[string]string{"jar": strings.Repeat("g", 400)})
	writeTree(t, filepath.Join(home, ".gradle", "wrapper"), fresh, map[string]string{"dist": "not a cache rule"})
	writeTree(t, filepath.Join(home, "work", "app", ".next"), old, map[string]string{"bundle.js": strings.Repeat("x", 50)})
	writeTree(t, filepath.Join(home, "home-level-build"), old, map[string]string{"file": "x"})
	// A directory at home level named like a project artifact must not be flagged.
	writeTree(t, filepath.Join(home, "build"), old, map[string]string{"keep.txt": "not project junk"})

	// Protected paths and Trash must never be traversed.
	writeTree(t, filepath.Join(home, ".git", "node_modules"), old, map[string]string{"x": "x"})
	writeTree(t, filepath.Join(home, ".ssh", "node_modules"), old, map[string]string{"x": "x"})
	writeTree(t, filepath.Join(home, "proc", "node_modules"), old, map[string]string{"x": "x"})
	writeTree(t, filepath.Join(home, "sys", "node_modules"), old, map[string]string{"x": "x"})
	writeTree(t, filepath.Join(home, ".local", "share", "Trash", "files", "node_modules"), old, map[string]string{"x": "x"})
	writeTree(t, filepath.Join(home, ".Trash-1000", "node_modules"), old, map[string]string{"x": "x"})

	scan, err := New(Options{Root: home, MinAge: 14 * 24 * time.Hour, Now: now, Workers: 4})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	result, err := scan.Scan(context.Background())
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	byPath := make(map[string]Candidate)
	for _, candidate := range result.AllCandidates() {
		byPath[candidate.Path] = candidate
	}
	expect := func(rel string, size int64, toolchain string, kind RuleKind) {
		t.Helper()
		path := filepath.Join(home, filepath.FromSlash(rel))
		candidate, ok := byPath[path]
		if !ok {
			t.Errorf("missing candidate %s", rel)
			return
		}
		if candidate.SizeBytes != size {
			t.Errorf("%s size = %d, want %d", rel, candidate.SizeBytes, size)
		}
		if toolchain != "" && candidate.Toolchain != toolchain {
			t.Errorf("%s toolchain = %q, want %q", rel, candidate.Toolchain, toolchain)
		}
		if candidate.Kind != kind {
			t.Errorf("%s kind = %q, want %q", rel, candidate.Kind, kind)
		}
		if candidate.DisplayPath != filepath.Join("~", filepath.FromSlash(rel)) {
			t.Errorf("%s display = %q", rel, candidate.DisplayPath)
		}
	}
	expect("work/app/node_modules", 350, "JavaScript / Node.js", ProjectArtifact)
	expect("work/python/.venv", 40, "Python", ProjectArtifact)
	expect("work/python/__pycache__", 60, "Python", ProjectArtifact)
	expect(".npm", 500, "JavaScript / Node.js", GlobalCache)
	expect(".cache/pip", 300, "Python", GlobalCache)
	expect(".cache/JetBrains/IdeaIC2025.1", 200, "JetBrains IDEs", GlobalCache)
	expect(".gradle/caches", 400, "JVM (Java / Kotlin / Scala)", GlobalCache)
	expect("work/app/.next", 50, "JavaScript / Node.js", ProjectArtifact)

	if got := result.TotalFolders; got != 8 {
		t.Errorf("TotalFolders = %d, want 8; candidates=%v", got, keys(byPath))
	}
	if got := result.TotalItems; got != 8 {
		t.Errorf("TotalItems = %d, want 8", got)
	}
	if got := result.TotalBytes; got != 350+40+60+500+300+200+400+50 {
		t.Errorf("TotalBytes = %d, want %d", got, 350+40+60+500+300+200+400+50)
	}
	if got := result.TotalFiles; got != 9 {
		t.Errorf("TotalFiles = %d, want 9", got)
	}

	for _, rel := range []string{
		"work/fresh/node_modules", "work/deep/node_modules", ".gradle", ".gradle/wrapper",
		"build", ".git/node_modules", ".ssh/node_modules", "proc/node_modules",
		"sys/node_modules", ".local/share/Trash/files/node_modules", ".Trash-1000/node_modules",
		".cache/JetBrains",
	} {
		if _, ok := byPath[filepath.Join(home, filepath.FromSlash(rel))]; ok {
			t.Errorf("unexpected candidate %s", rel)
		}
	}

	// Groups must be sorted by descending size and agree with totals.
	if len(result.Groups) != 4 {
		t.Errorf("groups = %d, want 4", len(result.Groups))
	}
	for i := 1; i < len(result.Groups); i++ {
		if result.Groups[i-1].SizeBytes < result.Groups[i].SizeBytes {
			t.Errorf("groups not sorted by size: %+v", result.Groups)
		}
	}
	var groupTotal int64
	for _, group := range result.Groups {
		groupTotal += group.SizeBytes
		if group.Folders != len(group.Candidates) {
			t.Errorf("group %s folders mismatch", group.Toolchain)
		}
	}
	if groupTotal != result.TotalBytes {
		t.Errorf("group sum = %d, total = %d", groupTotal, result.TotalBytes)
	}
}

func TestScanIgnoreRulesAndFailClosed(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	old := now.Add(-40 * 24 * time.Hour)
	home := t.TempDir()

	writeTree(t, filepath.Join(home, "work", "keep", "node_modules"), old, map[string]string{"x": "kept by home ignore"})
	writeTree(t, filepath.Join(home, "work", "ignored-project", ".venv"), old, map[string]string{"x": "ignored by project ignore"})
	writeTree(t, filepath.Join(home, "work", "custom", "target"), old, map[string]string{"x": "ignored by config"})
	writeTree(t, filepath.Join(home, "work", "bad", ".venv"), old, map[string]string{"x": "invalid ignore fails closed"})
	writeTree(t, filepath.Join(home, "work", "ok", "target"), old, map[string]string{"x": "clean me"})
	writeTree(t, filepath.Join(home, "work", "app", ".next"), old, map[string]string{"x": "ignored anchored"})
	writeTree(t, filepath.Join(home, "work", "app", "build"), old, map[string]string{"x": "still eligible"})

	writeFile(t, filepath.Join(home, ".bloatignore"), "# home rules\nwork/keep/\nwork/app/.next\n")
	writeFile(t, filepath.Join(home, "work", "ignored-project", ".bloatignore"), "node_modules\n.venv\n")
	writeFile(t, filepath.Join(home, "work", "bad", ".bloatignore"), "bad[\n")

	scan, err := New(Options{
		Root: home, MinAge: 14 * 24 * time.Hour, Now: now,
		IgnorePatterns: []string{"~/work/custom"},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	result, err := scan.Scan(context.Background())
	if err != nil {
		t.Fatalf("Scan should tolerate subtree ignore errors: %v", err)
	}
	got := make(map[string]Candidate)
	for _, candidate := range result.AllCandidates() {
		got[candidate.Path] = candidate
	}
	for _, rel := range []string{"work/keep/node_modules", "work/ignored-project/.venv", "work/custom/target", "work/bad/.venv", "work/app/.next"} {
		if _, ok := got[filepath.Join(home, filepath.FromSlash(rel))]; ok {
			t.Errorf("ignored path was flagged: %s", rel)
		}
	}
	for _, rel := range []string{"work/ok/target", "work/app/build"} {
		if _, ok := got[filepath.Join(home, filepath.FromSlash(rel))]; !ok {
			t.Errorf("eligible path missing: %s", rel)
		}
	}
	if len(result.Warnings) == 0 || !strings.Contains(strings.Join(result.Warnings, "\n"), "invalid ignore pattern") {
		t.Errorf("expected invalid-ignore warning, got %v", result.Warnings)
	}

	// A broken ignore file at the scan root is fatal (fail closed).
	badRoot := t.TempDir()
	writeFile(t, filepath.Join(badRoot, ".bloatignore"), "bad[\n")
	writeTree(t, filepath.Join(badRoot, "project", "node_modules"), old, map[string]string{"x": "x"})
	badScan, err := New(Options{Root: badRoot, MinAge: 14 * 24 * time.Hour, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badScan.Scan(context.Background()); err == nil {
		t.Fatal("invalid root .bloatignore should fail the scan")
	}
}

func TestScanBoundaryMinAgeAndSymlinks(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	home := t.TempDir()

	exact := now.Add(-14 * 24 * time.Hour)
	writeTree(t, filepath.Join(home, "exact", "node_modules"), exact, map[string]string{"x": "1"})
	justFresh := now.Add(-14*24*time.Hour + time.Second)
	writeTree(t, filepath.Join(home, "fresh", "node_modules"), justFresh, map[string]string{"x": "1"})
	writeTree(t, filepath.Join(home, "recent", "node_modules"), now.Add(-time.Hour), map[string]string{"x": "1"})

	external := filepath.Join(t.TempDir(), "external")
	writeTree(t, filepath.Join(external, "node_modules"), now.Add(-100*24*time.Hour), map[string]string{"x": "external"})
	if err := os.MkdirAll(filepath.Join(home, "linked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(home, "linked", "project")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	scan, err := New(Options{Root: home, MinAge: 14 * 24 * time.Hour, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	result, err := scan.Scan(context.Background())
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	got := make(map[string]bool)
	for _, candidate := range result.AllCandidates() {
		got[candidate.Path] = true
	}
	if !got[filepath.Join(home, "exact", "node_modules")] {
		t.Error("artifact exactly at the threshold should be stale")
	}
	if got[filepath.Join(home, "fresh", "node_modules")] {
		t.Error("artifact one second newer than the threshold should not be stale")
	}
	if got[filepath.Join(home, "recent", "node_modules")] {
		t.Error("recent artifact should not be stale")
	}
	for path := range got {
		if strings.Contains(path, "external") {
			t.Errorf("scanner followed a symlink to %s", path)
		}
	}

	// MinAge == 0 flags fresh project artifacts but still never traverses junk twice.
	scanAll, err := New(Options{Root: home, MinAge: 0, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	resultAll, err := scanAll.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if resultAll.TotalFolders != 3 {
		t.Errorf("MinAge=0 folders = %d, want 3 (exact, fresh, recent)", resultAll.TotalFolders)
	}
}

func TestScanCanceledContext(t *testing.T) {
	home := t.TempDir()
	writeTree(t, filepath.Join(home, "project", "node_modules"), time.Now().Add(-30*24*time.Hour), map[string]string{"x": "x"})
	scan, err := New(Options{Root: home, MinAge: 0})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scan.Scan(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Scan error = %v, want context.Canceled", err)
	}
}

func TestScanReportsProgressCounters(t *testing.T) {
	home := t.TempDir()
	writeTree(t, filepath.Join(home, "work", "app", "node_modules"), time.Now().Add(-30*24*time.Hour), map[string]string{"x": "x"})

	var mu sync.Mutex
	var latest Progress
	scan, err := New(Options{
		Root:   home,
		MinAge: 0,
		OnProgress: func(progress Progress) {
			mu.Lock()
			defer mu.Unlock()
			if progress.DirectoriesVisited > latest.DirectoriesVisited {
				latest.DirectoriesVisited = progress.DirectoriesVisited
			}
			if progress.CandidatesFound > latest.CandidatesFound {
				latest.CandidatesFound = progress.CandidatesFound
			}
			if progress.CandidatesMeasured > latest.CandidatesMeasured {
				latest.CandidatesMeasured = progress.CandidatesMeasured
			}
			if progress.EstimatedBytes > latest.EstimatedBytes {
				latest.EstimatedBytes = progress.EstimatedBytes
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := scan.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if latest.DirectoriesVisited < 3 || latest.CandidatesFound != 1 || latest.CandidatesMeasured != 1 {
		t.Fatalf("progress = %+v, want at least 3 directories and 1 found/measured candidate", latest)
	}
	if result.TotalFolders != latest.CandidatesMeasured {
		t.Fatalf("measured count = %d, result folders = %d", latest.CandidatesMeasured, result.TotalFolders)
	}
	if result.TotalBytes != latest.EstimatedBytes {
		t.Fatalf("estimated bytes = %d, result bytes = %d", latest.EstimatedBytes, result.TotalBytes)
	}
}

func TestFormatAndDisplayHelpers(t *testing.T) {
	if got := FormatGB(3 * 1024 * 1024 * 1024); got != "3.00 GB" {
		t.Errorf("FormatGB = %q", got)
	}
	if got := FormatGB(-1); got != "0.00 GB" {
		t.Errorf("FormatGB negative = %q", got)
	}
	if got := FormatBytes(1536); got != "1.50 KB" {
		t.Errorf("FormatBytes = %q", got)
	}
	if got := FormatBytes(0); got != "0 B" {
		t.Errorf("FormatBytes zero = %q", got)
	}
	if got := DisplayPath("/home/u", "/tmp/x"); got != "/tmp/x" {
		t.Errorf("DisplayPath outside = %q", got)
	}
	if got := DisplayPath("/home/u", "/home/u/a/b"); got != filepath.Join("~", "a", "b") {
		t.Errorf("DisplayPath inside = %q", got)
	}
}

func writeTree(t *testing.T, root string, modified time.Time, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, full, content)
		dirs = append(dirs, filepath.Dir(full))
	}
	dirs = append(dirs, root)
	for filePath := range files {
		full := filepath.Join(root, filepath.FromSlash(filePath))
		if err := os.Chtimes(full, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	sort.SliceStable(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, dir := range dirs {
		if err := os.Chtimes(dir, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
}

func writeFile(t *testing.T, filePath, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func touchDirs(t *testing.T, root string, modified time.Time) {
	t.Helper()
	var dirs []string
	if err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.SliceStable(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, dir := range dirs {
		if err := os.Chtimes(dir, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
}

func keys(m map[string]Candidate) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
