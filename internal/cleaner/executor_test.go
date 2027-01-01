package cleaner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDryRunTrashAndPermanent(t *testing.T) {
	home := t.TempDir()
	trashDir := filepath.Join(home, ".local", "share", "Trash")
	now := time.Date(2026, 6, 1, 14, 3, 5, 0, time.UTC)

	sourceA := filepath.Join(home, "projects", "alpha", "node_modules")
	writeFiles(t, sourceA, map[string]string{"a.js": strings.Repeat("a", 120), "nested/b.js": strings.Repeat("b", 80)})
	sourceB := filepath.Join(home, "projects", "beta", ".venv")
	writeFiles(t, sourceB, map[string]string{"lib.py": strings.Repeat("p", 70)})

	items := []Item{
		{Path: sourceA, DisplayPath: "~/projects/alpha/node_modules", SizeBytes: 200},
		{Path: sourceB, DisplayPath: "~/projects/beta/.venv", SizeBytes: 70},
	}

	dry, err := New(Options{Root: home, Mode: ModeDryRun, TrashDir: trashDir, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	report, err := dry.Execute(context.Background(), items)
	if err != nil {
		t.Fatalf("dry Execute: %v", err)
	}
	if report.Mode != ModeDryRun || report.Succeeded != 2 || report.Failed != 0 || report.Bytes != 270 {
		t.Fatalf("unexpected dry report: %+v", report)
	}
	for _, result := range report.Results {
		if result.Action != "would clean" || result.Err != nil {
			t.Errorf("unexpected dry result: %+v", result)
		}
	}
	mustExist(t, sourceA)
	mustExist(t, sourceB)
	mustNotExist(t, trashDir)

	sourceAInfo, err := os.Lstat(sourceA)
	if err != nil {
		t.Fatal(err)
	}
	trash, err := New(Options{Root: home, Mode: ModeTrash, TrashDir: trashDir, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	report, err = trash.Execute(context.Background(), items)
	if err != nil {
		t.Fatalf("trash Execute: %v", err)
	}
	if report.Mode != ModeTrash || report.Succeeded != 2 || report.Failed != 0 || report.Bytes != 270 {
		t.Fatalf("unexpected trash report: %+v", report)
	}
	mustNotExist(t, sourceA)
	mustNotExist(t, sourceB)

	destA := filepath.Join(trashDir, "files", "node_modules")
	destB := filepath.Join(trashDir, "files", ".venv")
	mustExist(t, destA)
	mustExist(t, destB)
	destAInfo, err := os.Lstat(destA)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(sourceAInfo, destAInfo) {
		t.Errorf("same-filesystem trash move copied %s instead of renaming it", sourceA)
	}
	mustExist(t, filepath.Join(destA, "nested", "b.js"))
	mustExist(t, filepath.Join(destB, "lib.py"))

	infoA := readFile(t, filepath.Join(trashDir, "info", "node_modules.trashinfo"))
	if !strings.Contains(infoA, "[Trash Info]\n") {
		t.Errorf("trash info missing header: %q", infoA)
	}
	if !strings.Contains(infoA, "Path="+sourceA+"\n") {
		t.Errorf("trash info missing Path: %q", infoA)
	}
	if !strings.Contains(infoA, "DeletionDate=2026-06-01T14:03:05\n") {
		t.Errorf("trash info has wrong DeletionDate: %q", infoA)
	}
	if info, err := os.Stat(filepath.Join(trashDir, "info", "node_modules.trashinfo")); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm() != 0o600 {
		t.Errorf("trash info permissions = %o, want 600", info.Mode().Perm())
	}

	permanentSource := filepath.Join(home, "projects", "gamma", "target")
	writeFiles(t, permanentSource, map[string]string{"bin": "binary"})
	permanent, err := New(Options{Root: home, Mode: ModePermanent})
	if err != nil {
		t.Fatal(err)
	}
	report, err = permanent.Execute(context.Background(), []Item{{Path: permanentSource, SizeBytes: 6}})
	if err != nil {
		t.Fatalf("permanent Execute: %v", err)
	}
	if report.Succeeded != 1 || report.Bytes != 6 || report.Results[0].Action != "deleted" {
		t.Fatalf("unexpected permanent report: %+v", report)
	}
	mustNotExist(t, permanentSource)
}

func TestExecuteWithProgressReportsCurrentItemAndEstimates(t *testing.T) {
	home := t.TempDir()
	firstPath := filepath.Join(home, "project", "node_modules")
	secondPath := filepath.Join(home, "project", ".venv")
	writeFiles(t, firstPath, map[string]string{"package.js": "package"})
	writeFiles(t, secondPath, map[string]string{"module.py": "module"})

	executor, err := New(Options{Root: home, Mode: ModeDryRun})
	if err != nil {
		t.Fatal(err)
	}
	items := []Item{
		{Path: firstPath, DisplayPath: "~/project/node_modules", SizeBytes: 120},
		{Path: secondPath, DisplayPath: "~/project/.venv", SizeBytes: 80},
	}
	var updates []Progress
	report, err := executor.ExecuteWithProgress(context.Background(), items, func(progress Progress) {
		updates = append(updates, progress)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 4 {
		t.Fatalf("progress updates = %d, want before/after each of 2 items", len(updates))
	}
	if updates[0].Current.Path != firstPath || updates[0].CurrentDone || updates[0].Completed != 0 {
		t.Errorf("first start progress = %+v", updates[0])
	}
	if updates[1].Current.Path != firstPath || !updates[1].CurrentDone ||
		updates[1].Completed != 1 || updates[1].Succeeded != 1 || updates[1].EstimatedBytes != 120 {
		t.Errorf("first completion progress = %+v", updates[1])
	}
	if updates[2].Current.Path != secondPath || updates[2].Completed != 1 {
		t.Errorf("second start progress = %+v", updates[2])
	}
	if updates[3].Completed != 2 || updates[3].Succeeded != 2 || updates[3].EstimatedBytes != 200 {
		t.Errorf("final progress = %+v", updates[3])
	}
	if report.Succeeded != 2 || report.Bytes != 200 {
		t.Fatalf("report = %+v", report)
	}
}

func TestExecuteWithProgressReportsFailures(t *testing.T) {
	home := t.TempDir()
	validPath := filepath.Join(home, "project", "node_modules")
	writeFiles(t, validPath, map[string]string{"package.js": "package"})

	executor, err := New(Options{Root: home, Mode: ModeDryRun})
	if err != nil {
		t.Fatal(err)
	}
	items := []Item{
		{Path: filepath.Join(home, "missing"), DisplayPath: "~/missing", SizeBytes: 120},
		{Path: validPath, DisplayPath: "~/project/node_modules", SizeBytes: 80},
	}
	var updates []Progress
	report, err := executor.ExecuteWithProgress(context.Background(), items, func(progress Progress) {
		updates = append(updates, progress)
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Failed != 1 || report.Succeeded != 1 || report.Bytes != 80 {
		t.Fatalf("report = %+v", report)
	}
	if len(updates) != 4 || !updates[1].CurrentDone || updates[1].CurrentErr == nil ||
		updates[1].Failed != 1 || updates[1].Completed != 1 {
		t.Fatalf("failure progress = %+v", updates)
	}
	if !updates[3].CurrentDone || updates[3].Failed != 1 ||
		updates[3].Succeeded != 1 || updates[3].EstimatedBytes != 80 {
		t.Fatalf("final progress = %+v", updates[3])
	}
}

func TestDockerBuildCacheCleanupIsPermanentEvenInTrashMode(t *testing.T) {
	home := t.TempDir()
	pruneCalls := 0
	executor, err := New(Options{
		Root: home, Mode: ModeTrash,
		PruneDockerBuildCache: func(context.Context) error {
			pruneCalls++
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	report, err := executor.Execute(context.Background(), []Item{{
		Path: "docker://buildx-cache", DisplayPath: "Docker Buildx build cache",
		Operation: "docker-build-cache", SizeBytes: 1024,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if pruneCalls != 1 || report.Succeeded != 1 || report.Bytes != 1024 ||
		report.Results[0].Action != "pruned Docker Buildx cache" {
		t.Fatalf("unexpected Docker prune report: calls=%d report=%+v", pruneCalls, report)
	}
}

func TestDockerBuildCacheDryRunDoesNotPrune(t *testing.T) {
	pruneCalls := 0
	executor, err := New(Options{
		Root: t.TempDir(), Mode: ModeDryRun,
		PruneDockerBuildCache: func(context.Context) error {
			pruneCalls++
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	report, err := executor.Execute(context.Background(), []Item{{
		Path: "docker://buildx-cache", Operation: "docker-build-cache",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if pruneCalls != 0 || report.Results[0].Action != "would prune Docker Buildx cache" {
		t.Fatalf("dry run invoked prune or reported wrong action: calls=%d report=%+v", pruneCalls, report)
	}
}

func TestDockerBuildCachePruneFailureIsReported(t *testing.T) {
	wantErr := errors.New("builder unavailable")
	executor, err := New(Options{
		Root: t.TempDir(), Mode: ModePermanent,
		PruneDockerBuildCache: func(context.Context) error { return wantErr },
	})
	if err != nil {
		t.Fatal(err)
	}
	report, err := executor.Execute(context.Background(), []Item{{
		Path: "docker://buildx-cache", Operation: "docker-build-cache",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if report.Failed != 1 || !errors.Is(report.Results[0].Err, wantErr) {
		t.Fatalf("prune failure was not reported: %+v", report)
	}
}

func TestTrashNameCollisionAndEscapedPath(t *testing.T) {
	home := t.TempDir()
	trashDir := filepath.Join(home, "xdg-trash")
	now := time.Date(2026, 6, 1, 14, 3, 5, 0, time.UTC)

	first := filepath.Join(home, "one", "node_modules")
	second := filepath.Join(home, "two", "node_modules")
	third := filepath.Join(home, "work space", "c#d%", "node_modules")
	writeFiles(t, first, map[string]string{"f": "1"})
	writeFiles(t, second, map[string]string{"f": "2"})
	writeFiles(t, third, map[string]string{"f": "3"})

	executor, err := New(Options{Root: home, Mode: ModeTrash, TrashDir: trashDir, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	items := []Item{
		{Path: first, SizeBytes: 1},
		{Path: second, SizeBytes: 1},
		{Path: third, SizeBytes: 1},
	}
	report, err := executor.Execute(context.Background(), items)
	if err != nil || report.Failed != 0 {
		t.Fatalf("Execute: report=%+v err=%v", report, err)
	}
	if report.Results[0].TrashPath != filepath.Join(trashDir, "files", "node_modules") {
		t.Errorf("first trash path = %q", report.Results[0].TrashPath)
	}
	if report.Results[1].TrashPath != filepath.Join(trashDir, "files", "node_modules.1") {
		t.Errorf("second trash path = %q", report.Results[1].TrashPath)
	}
	if report.Results[2].TrashPath != filepath.Join(trashDir, "files", "node_modules.2") {
		t.Errorf("third trash path = %q", report.Results[2].TrashPath)
	}
	for _, name := range []string{"node_modules", "node_modules.1", "node_modules.2"} {
		mustExist(t, filepath.Join(trashDir, "files", name))
		mustExist(t, filepath.Join(trashDir, "info", name+".trashinfo"))
	}
	infoData := readFile(t, filepath.Join(trashDir, "info", "node_modules.2.trashinfo"))
	parts := strings.Split(filepath.ToSlash(third), "/")
	for i, part := range parts {
		if i == 0 {
			continue
		}
		parts[i] = strings.NewReplacer(" ", "%20", "#", "%23", "%", "%25").Replace(part)
	}
	wantEscaped := strings.Join(parts, "/")
	if !strings.Contains(infoData, "Path="+wantEscaped+"\n") {
		t.Errorf("escaped Path mismatch\ninfo: %q\nwant path: %q", infoData, wantEscaped)
	}
}

func TestExecuteValidationAndFailures(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	writeFiles(t, filepath.Join(home, "project", "node_modules"), map[string]string{"f": "x"})
	writeFiles(t, filepath.Join(home, "project", ".git", "hooks"), map[string]string{"f": "x"})
	if err := os.MkdirAll(filepath.Join(home, "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "project", "file.txt"), []byte("not a folder"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, filepath.Join(home, ".local", "share", "Trash", "files", "junk"), map[string]string{"f": "x"})
	writeFiles(t, filepath.Join(outside, "important"), map[string]string{"f": "keep"})
	link := filepath.Join(home, "project", "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	executor, err := New(Options{Root: home, Mode: ModePermanent})
	if err != nil {
		t.Fatal(err)
	}
	targets := []string{
		home,
		"/",
		outside,
		filepath.Join(outside, "important"),
		filepath.Join(home, "missing"),
		filepath.Join(home, "project", "file.txt"),
		filepath.Join(home, "project", ".git"),
		filepath.Join(home, ".local", "share", "Trash", "files", "junk"),
		link,
		filepath.Join(link, "important"),
	}
	for _, target := range targets {
		report, err := executor.Execute(context.Background(), []Item{{Path: target, SizeBytes: 100}})
		if err != nil {
			t.Fatalf("Execute(%q) transport error: %v", target, err)
		}
		if report.Failed != 1 || report.Succeeded != 0 || report.Bytes != 0 {
			t.Errorf("Execute(%q) = %+v, want one failed item", target, report)
		}
		if len(report.Results) != 1 || report.Results[0].Err == nil {
			t.Errorf("Execute(%q) did not record an error", target)
		}
	}
	// None of the refused targets may be modified.
	mustExist(t, home)
	mustExist(t, outside)
	mustExist(t, filepath.Join(outside, "important"))
	mustExist(t, filepath.Join(home, "project", "file.txt"))
	mustExist(t, filepath.Join(home, "project", ".git", "hooks"))
	mustExist(t, filepath.Join(home, ".local", "share", "Trash", "files", "junk"))
	mustExist(t, filepath.Join(home, "project", "node_modules"))

	// Per-item failures do not stop later items.
	valid := filepath.Join(home, "project", "node_modules")
	report, err := executor.Execute(context.Background(), []Item{
		{Path: filepath.Join(home, "missing"), SizeBytes: 1},
		{Path: valid, SizeBytes: 1},
	})
	if err != nil {
		t.Fatalf("Execute mixed: %v", err)
	}
	if report.Failed != 1 || report.Succeeded != 1 || report.Bytes != 1 {
		t.Fatalf("mixed report = %+v", report)
	}
	mustNotExist(t, valid)

	// Canceled contexts perform no work and return the cancellation.
	canceledHome := t.TempDir()
	cancelTarget := filepath.Join(canceledHome, "project", "node_modules")
	writeFiles(t, cancelTarget, map[string]string{"f": "x"})
	cancelExecutor, err := New(Options{Root: canceledHome, Mode: ModePermanent})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	report, err = cancelExecutor.Execute(ctx, []Item{{Path: cancelTarget, SizeBytes: 1}})
	if !errors.Is(err, context.Canceled) || report.Succeeded != 0 || report.Failed != 0 {
		t.Fatalf("canceled Execute: report=%+v err=%v", report, err)
	}
	mustExist(t, cancelTarget)

	if _, err := New(Options{Root: home, Mode: Mode(99)}); err == nil {
		t.Error("invalid mode should fail")
	}
	if _, err := New(Options{Root: "/", Mode: ModePermanent}); err == nil {
		t.Error("filesystem root as home should fail")
	}
	if _, err := New(Options{Root: filepath.Join(home, "project", "file.txt"), Mode: ModePermanent}); err == nil {
		t.Error("non-directory home should fail")
	}
}

func TestRefusesCleaningInsideConfiguredTrash(t *testing.T) {
	home := t.TempDir()
	trashDir := filepath.Join(home, "my-trash")
	target := filepath.Join(trashDir, "files", "node_modules")
	writeFiles(t, target, map[string]string{"keep": "x"})

	executor, err := New(Options{Root: home, Mode: ModeTrash, TrashDir: trashDir})
	if err != nil {
		t.Fatal(err)
	}
	report, err := executor.Execute(context.Background(), []Item{{Path: target, SizeBytes: 1}})
	if err != nil {
		t.Fatalf("Execute transport error: %v", err)
	}
	if report.Failed != 1 || report.Succeeded != 0 || report.Results[0].Err == nil {
		t.Fatalf("cleaning inside configured trash should fail: %+v", report)
	}
	mustExist(t, filepath.Join(target, "keep"))
}

func TestCrossFilesystemTrashCopyFallback(t *testing.T) {
	home := t.TempDir()
	shmDir, err := os.MkdirTemp("/dev/shm", "bloatctl-cleaner-test-*")
	if err != nil {
		t.Skipf("/dev/shm unavailable: %v", err)
	}
	t.Cleanup(func() { _ = removeAllWritable(context.Background(), shmDir) })
	trashDir := filepath.Join(shmDir, "Trash")

	homeInfo, err := os.Stat(home)
	if err != nil {
		t.Fatal(err)
	}
	shmInfo, err := os.Stat(shmDir)
	if err != nil {
		t.Fatal(err)
	}
	homeStat, ok1 := homeInfo.Sys().(*syscall.Stat_t)
	shmStat, ok2 := shmInfo.Sys().(*syscall.Stat_t)
	if ok1 && ok2 && homeStat.Dev == shmStat.Dev {
		t.Skip("/dev/shm and temp dir are on the same filesystem")
	}

	source := filepath.Join(home, "project", "node_modules")
	writeFiles(t, source, map[string]string{
		"a.js":     strings.Repeat("a", 100),
		"sub/b.js": strings.Repeat("b", 50),
	})
	if err := os.Symlink("a.js", filepath.Join(source, "link.js")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	// A read-only directory inside the tree must still copy correctly.
	readOnlyDir := filepath.Join(source, "readonly")
	if err := os.Mkdir(readOnlyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(readOnlyDir, "file.txt"), []byte("ro"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(readOnlyDir, 0o755) })
	if err := os.Chmod(readOnlyDir, 0o555); err != nil {
		t.Fatal(err)
	}

	executor, err := New(Options{Root: home, Mode: ModeTrash, TrashDir: trashDir})
	if err != nil {
		t.Fatal(err)
	}
	report, err := executor.Execute(context.Background(), []Item{{Path: source, DisplayPath: "~/project/node_modules", SizeBytes: 154}})
	if err != nil || report.Failed != 0 {
		t.Fatalf("cross-fs Execute: report=%+v err=%v", report, err)
	}
	mustNotExist(t, source)
	dest := filepath.Join(trashDir, "files", "node_modules")
	if got := readFile(t, filepath.Join(dest, "a.js")); len(got) != 100 {
		t.Errorf("copied a.js length = %d", len(got))
	}
	if got := readFile(t, filepath.Join(dest, "sub", "b.js")); len(got) != 50 {
		t.Errorf("copied b.js length = %d", len(got))
	}
	if got := readFile(t, filepath.Join(dest, "readonly", "file.txt")); got != "ro" {
		t.Errorf("copied readonly file = %q", got)
	}
	if target, err := os.Readlink(filepath.Join(dest, "link.js")); err != nil || target != "a.js" {
		t.Errorf("symlink copied as %q, err=%v", target, err)
	}
	mustExist(t, filepath.Join(trashDir, "info", "node_modules.trashinfo"))
}

func TestPermanentDeleteHandlesReadOnlyTree(t *testing.T) {
	home := t.TempDir()
	source := filepath.Join(home, "project", "node_modules", "readonly")
	writeFiles(t, source, map[string]string{"pkg.js": "data"})
	if err := os.Chmod(source, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(source, 0o755)
		_ = removeAllWritable(context.Background(), filepath.Join(home, "project", "node_modules"))
	})

	executor, err := New(Options{Root: home, Mode: ModePermanent})
	if err != nil {
		t.Fatal(err)
	}
	report, err := executor.Execute(context.Background(), []Item{{Path: filepath.Join(home, "project", "node_modules"), SizeBytes: 4}})
	if err != nil || report.Failed != 0 || report.Succeeded != 1 {
		t.Fatalf("permanent read-only Execute: report=%+v err=%v", report, err)
	}
	mustNotExist(t, filepath.Join(home, "project", "node_modules"))
}

func TestDefaultTrashDir(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/tmp/xdg-data")
	got, err := DefaultTrashDir()
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join("/tmp/xdg-data", "Trash") {
		t.Errorf("DefaultTrashDir with XDG = %q", got)
	}

	t.Setenv("XDG_DATA_HOME", "relative/path")
	home := t.TempDir()
	t.Setenv("HOME", home)
	got, err = DefaultTrashDir()
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(home, ".local", "share", "Trash") {
		t.Errorf("DefaultTrashDir fallback = %q", got)
	}
}

func TestEscapeTrashPath(t *testing.T) {
	got := escapeTrashPath("/home/u/my project/#1/100%")
	want := "/home/u/my%20project/%231/100%25"
	if got != want {
		t.Errorf("escapeTrashPath = %q, want %q", got, want)
	}
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readFile(t *testing.T, filePath string) string {
	t.Helper()
	data, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read %s: %v", filePath, err)
	}
	return string(data)
}

func mustExist(t *testing.T, filePath string) {
	t.Helper()
	if _, err := os.Lstat(filePath); err != nil {
		t.Errorf("expected %s to exist: %v", filePath, err)
	}
}

func mustNotExist(t *testing.T, filePath string) {
	t.Helper()
	if _, err := os.Lstat(filePath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected %s not to exist, err=%v", filePath, err)
	}
}
