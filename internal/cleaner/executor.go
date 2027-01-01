// Package cleaner safely removes selected filesystem targets and explicitly
// confirmed external cleanup operations.
package cleaner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Mode selects the cleanup strategy.
type Mode int

const (
	// ModeTrash moves each target into the XDG Trash.
	ModeTrash Mode = iota + 1
	// ModePermanent removes each target with os.RemoveAll.
	ModePermanent
	// ModeDryRun validates targets and reports actions without changing files.
	ModeDryRun
)

// String returns a human-readable mode name.
func (m Mode) String() string {
	switch m {
	case ModeTrash:
		return "trash"
	case ModePermanent:
		return "permanent"
	case ModeDryRun:
		return "dry-run"
	default:
		return "unknown"
	}
}

// Item is one cleanup target.
type Item struct {
	Path        string
	DisplayPath string
	Toolchain   string
	Operation   string
	SizeBytes   int64
}

// ItemResult is the outcome for one Item.
type ItemResult struct {
	Item      Item
	Action    string
	TrashPath string
	Err       error
}

// Report summarizes an Execute call.
type Report struct {
	Mode      Mode
	Results   []ItemResult
	Bytes     int64
	Succeeded int
	Failed    int
}

// Progress is a point-in-time update from an ExecuteWithProgress call.
type Progress struct {
	Current        Item
	CurrentDone    bool
	CurrentErr     error
	Total          int
	Completed      int
	Succeeded      int
	Failed         int
	EstimatedBytes int64
}

// HasErrors reports whether any item failed.
func (r Report) HasErrors() bool { return r.Failed > 0 }

// Options configures an Executor.
type Options struct {
	// Root is the home directory. Filesystem targets must be strictly inside it.
	Root string
	// Mode selects trash, permanent deletion, or dry-run behavior.
	Mode Mode
	// TrashDir overrides the XDG Trash root. Empty uses DefaultTrashDir.
	TrashDir string
	// Now is the clock used for trash DeletionDate. Empty uses time.Now.
	Now func() time.Time
	// PruneDockerBuildCache executes the confirmed Docker Buildx cache action.
	PruneDockerBuildCache func(context.Context) error
}

// Executor performs validated cleanup operations.
type Executor struct {
	root                  string
	mode                  Mode
	trashRoot             string
	now                   func() time.Time
	pruneDockerBuildCache func(context.Context) error
}

// DefaultTrashDir returns the XDG Trash root:
// $XDG_DATA_HOME/Trash when XDG_DATA_HOME is absolute, otherwise
// ~/.local/share/Trash.
func DefaultTrashDir() (string, error) {
	if base := os.Getenv("XDG_DATA_HOME"); base != "" && filepath.IsAbs(base) {
		return filepath.Join(base, "Trash"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".local", "share", "Trash"), nil
}

// New validates options and creates an Executor.
func New(opts Options) (*Executor, error) {
	if opts.Mode != ModeTrash && opts.Mode != ModePermanent && opts.Mode != ModeDryRun {
		return nil, fmt.Errorf("invalid cleanup mode %d", opts.Mode)
	}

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
		return nil, fmt.Errorf("resolve home directory %q: %w", root, err)
	}
	absRoot = filepath.Clean(absRoot)
	if filepath.Dir(absRoot) == absRoot {
		return nil, fmt.Errorf("refusing filesystem root %q as cleanup home", absRoot)
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("inspect home directory %q: %w", absRoot, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("cleanup home %q is not a directory", absRoot)
	}

	executor := &Executor{
		root: absRoot, mode: opts.Mode, now: opts.Now,
		pruneDockerBuildCache: opts.PruneDockerBuildCache,
	}
	if executor.now == nil {
		executor.now = time.Now
	}
	if opts.Mode == ModeTrash {
		trashRoot := opts.TrashDir
		if trashRoot == "" {
			trashRoot, err = DefaultTrashDir()
			if err != nil {
				return nil, err
			}
		}
		absTrash, err := filepath.Abs(trashRoot)
		if err != nil {
			return nil, fmt.Errorf("resolve trash directory %q: %w", trashRoot, err)
		}
		executor.trashRoot = filepath.Clean(absTrash)
	}
	return executor, nil
}

// Execute processes items in order. Per-item failures are recorded in the
// report and do not stop later items. A canceled context stops the run and is
// returned as the second value.
func (e *Executor) Execute(ctx context.Context, items []Item) (Report, error) {
	return e.ExecuteWithProgress(ctx, items, nil)
}

// ExecuteWithProgress processes items in order and reports the current item
// before and after each operation. Callback updates are synchronous and should
// return quickly.
func (e *Executor) ExecuteWithProgress(ctx context.Context, items []Item, onProgress func(Progress)) (Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	report := Report{Mode: e.mode}
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if onProgress != nil {
			onProgress(Progress{
				Current: item, Total: len(items), Completed: len(report.Results),
				Succeeded: report.Succeeded, Failed: report.Failed,
				EstimatedBytes: report.Bytes,
			})
		}
		result := e.executeOne(ctx, item)
		report.Results = append(report.Results, result)
		if result.Err != nil {
			report.Failed++
		} else {
			report.Succeeded++
			report.Bytes += item.SizeBytes
		}
		if onProgress != nil {
			onProgress(Progress{
				Current: item, CurrentDone: true, CurrentErr: result.Err,
				Total: len(items), Completed: len(report.Results),
				Succeeded: report.Succeeded, Failed: report.Failed,
				EstimatedBytes: report.Bytes,
			})
		}
	}
	return report, nil
}

func (e *Executor) executeOne(ctx context.Context, item Item) ItemResult {
	result := ItemResult{Item: item}
	if item.Operation != "" {
		return e.executeOperation(ctx, result)
	}
	target, err := e.validate(item.Path)
	if err != nil {
		result.Action = "failed"
		result.Err = err
		return result
	}
	result.Item.Path = target

	switch e.mode {
	case ModeDryRun:
		result.Action = "would clean"
		return result
	case ModePermanent:
		if err := removeAllWritable(ctx, target); err != nil {
			result.Action = "failed"
			result.Err = fmt.Errorf("delete %q: %w", target, err)
			return result
		}
		result.Action = "deleted"
		return result
	case ModeTrash:
		trashPath, err := e.moveToTrash(ctx, target)
		if err != nil {
			result.Action = "failed"
			result.Err = err
			return result
		}
		result.Action = "moved to trash"
		result.TrashPath = trashPath
		return result
	default:
		result.Action = "failed"
		result.Err = fmt.Errorf("unsupported cleanup mode %d", e.mode)
		return result
	}
}

func (e *Executor) executeOperation(ctx context.Context, result ItemResult) ItemResult {
	if result.Item.Operation != "docker-build-cache" {
		result.Action = "failed"
		result.Err = fmt.Errorf("unsupported cleanup operation %q", result.Item.Operation)
		return result
	}
	switch e.mode {
	case ModeDryRun:
		result.Action = "would prune Docker Buildx cache"
	case ModeTrash, ModePermanent:
		if e.pruneDockerBuildCache == nil {
			result.Action = "failed"
			result.Err = errors.New("Docker Buildx cache cleanup is not configured")
			return result
		}
		if err := e.pruneDockerBuildCache(ctx); err != nil {
			result.Action = "failed"
			result.Err = err
			return result
		}
		result.Action = "pruned Docker Buildx cache"
	default:
		result.Action = "failed"
		result.Err = fmt.Errorf("unsupported cleanup mode %d", e.mode)
	}
	return result
}

func (e *Executor) validate(target string) (string, error) {
	if strings.TrimSpace(target) == "" {
		return "", errors.New("refusing empty cleanup target")
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("resolve cleanup target %q: %w", target, err)
	}
	clean := filepath.Clean(abs)
	if filepath.Dir(clean) == clean {
		return "", fmt.Errorf("refusing to clean filesystem root %q", clean)
	}

	rel, err := filepath.Rel(e.root, clean)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("refusing cleanup target outside home directory: %q", target)
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, part := range parts {
		switch part {
		case ".git", ".ssh", "proc", "sys":
			return "", fmt.Errorf("refusing cleanup target with protected path component %q: %q", part, target)
		}
	}
	if len(parts) >= 3 && parts[0] == ".local" && parts[1] == "share" && parts[2] == "Trash" {
		return "", fmt.Errorf("refusing to clean inside the Trash directory: %q", target)
	}
	if e.trashRoot != "" && pathWithin(e.trashRoot, clean) {
		return "", fmt.Errorf("refusing to clean inside the configured Trash directory: %q", target)
	}

	// Reject symlinked parent directories below home. Lstat of the final path
	// alone would miss a parent symlink that redirects the cleanup outside
	// home. The home directory itself may be a symlink.
	component := e.root
	for _, part := range parts[:len(parts)-1] {
		component = filepath.Join(component, part)
		parentInfo, err := os.Lstat(component)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("cleanup target no longer exists: %q", clean)
			}
			return "", fmt.Errorf("inspect parent of cleanup target %q: %w", clean, err)
		}
		if parentInfo.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("refusing cleanup target with symlinked parent directory %q: %q", component, clean)
		}
		if !parentInfo.IsDir() {
			return "", fmt.Errorf("cleanup target parent is not a directory: %q", component)
		}
	}

	info, err := os.Lstat(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("cleanup target no longer exists: %q", clean)
		}
		return "", fmt.Errorf("inspect cleanup target %q: %w", clean, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("refusing to clean symlink: %q", clean)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("refusing to clean non-directory: %q", clean)
	}
	return clean, nil
}

func pathWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func (e *Executor) moveToTrash(ctx context.Context, source string) (string, error) {
	filesDir := filepath.Join(e.trashRoot, "files")
	infoDir := filepath.Join(e.trashRoot, "info")
	if err := os.MkdirAll(filesDir, 0o700); err != nil {
		return "", fmt.Errorf("create trash files directory: %w", err)
	}
	if err := os.MkdirAll(infoDir, 0o700); err != nil {
		return "", fmt.Errorf("create trash info directory: %w", err)
	}

	name, err := uniqueTrashName(filesDir, infoDir, filepath.Base(source))
	if err != nil {
		return "", err
	}
	destination := filepath.Join(filesDir, name)
	infoPath := filepath.Join(infoDir, name+".trashinfo")

	infoFile, err := os.OpenFile(infoPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("create trash metadata: %w", err)
	}
	infoContent := fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n",
		escapeTrashPath(source), e.now().Format("2006-01-02T15:04:05"))
	keepInfo := false
	if _, err := io.WriteString(infoFile, infoContent); err != nil {
		infoFile.Close()
		_ = os.Remove(infoPath)
		return "", fmt.Errorf("write trash metadata: %w", err)
	}
	if err := infoFile.Sync(); err != nil {
		infoFile.Close()
		_ = os.Remove(infoPath)
		return "", fmt.Errorf("sync trash metadata: %w", err)
	}
	if err := infoFile.Close(); err != nil {
		_ = os.Remove(infoPath)
		return "", fmt.Errorf("close trash metadata: %w", err)
	}
	defer func() {
		if !keepInfo {
			_ = os.Remove(infoPath)
		}
	}()

	if err := os.Rename(source, destination); err == nil {
		keepInfo = true
		return destination, nil
	} else if !errors.Is(err, syscall.EXDEV) {
		return "", fmt.Errorf("move %q into trash: %w", source, err)
	}

	// Cross-filesystem fallback: copy everything, then remove the original.
	// The copy and its metadata are kept together if removing the original
	// fails, so the data is never lost.
	if err := copyTree(ctx, source, destination); err != nil {
		_ = removeAllWritable(context.Background(), destination)
		return "", fmt.Errorf("copy %q into trash: %w", source, err)
	}
	if err := removeAllWritable(ctx, source); err != nil {
		keepInfo = true
		return "", fmt.Errorf("remove original %q after copying it to trash at %q: %w", source, destination, err)
	}
	keepInfo = true
	return destination, nil
}

// removeAllWritable removes target even when its tree contains read-only
// directories or files (common in Go module caches and some package managers).
// The first attempt is a plain os.RemoveAll. Only on failure does it add owner
// permissions and retry; symlinks are never chmodded (which would follow them
// outside the tree).
func removeAllWritable(ctx context.Context, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	firstErr := os.RemoveAll(target)
	if firstErr == nil || errors.Is(firstErr, os.ErrNotExist) {
		return nil
	}

	walkErr := filepath.WalkDir(target, func(current string, entry fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		mode := info.Mode().Perm() | 0o600
		if entry.IsDir() {
			mode |= 0o700
		}
		if err := os.Chmod(current, mode); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
	if walkErr != nil && ctx.Err() == nil && !errors.Is(walkErr, os.ErrNotExist) {
		return errors.Join(firstErr, fmt.Errorf("make %q writable for removal: %w", target, walkErr))
	}
	if retryErr := os.RemoveAll(target); retryErr != nil && !errors.Is(retryErr, os.ErrNotExist) {
		return fmt.Errorf("remove %q: %w (initial attempt: %v)", target, retryErr, firstErr)
	}
	return nil
}

func uniqueTrashName(filesDir, infoDir, base string) (string, error) {
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base, `/\`) {
		base = "trashed"
	}
	for suffix := 0; suffix < 100000; suffix++ {
		name := base
		if suffix > 0 {
			name = fmt.Sprintf("%s.%d", base, suffix)
		}
		fileTaken, err := pathExists(filepath.Join(filesDir, name))
		if err != nil {
			return "", fmt.Errorf("check trash destination: %w", err)
		}
		infoTaken, err := pathExists(filepath.Join(infoDir, name+".trashinfo"))
		if err != nil {
			return "", fmt.Errorf("check trash metadata destination: %w", err)
		}
		if !fileTaken && !infoTaken {
			return name, nil
		}
	}
	return "", fmt.Errorf("could not allocate a unique trash name for %q", base)
}

func pathExists(filePath string) (bool, error) {
	_, err := os.Lstat(filePath)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// escapeTrashPath percent-encodes a path for the Path= field of a .trashinfo
// file. Unreserved characters and '/' remain literal.
func escapeTrashPath(p string) string {
	const hex = "0123456789ABCDEF"
	var builder strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '.' || c == '_' || c == '~' || c == '/' {
			builder.WriteByte(c)
			continue
		}
		builder.WriteByte('%')
		builder.WriteByte(hex[c>>4])
		builder.WriteByte(hex[c&0x0f])
	}
	return builder.String()
}

func copyTree(ctx context.Context, source, destination string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		link, err := os.Readlink(source)
		if err != nil {
			return err
		}
		return os.Symlink(link, destination)
	}
	if info.IsDir() {
		if err := os.Mkdir(destination, 0o700); err != nil {
			return err
		}
		entries, err := os.ReadDir(source)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := copyTree(ctx, filepath.Join(source, entry.Name()), filepath.Join(destination, entry.Name())); err != nil {
				return err
			}
		}
		// Best effort: restore directory permissions and timestamps only after
		// children exist, since a read-only source directory may be 0500.
		_ = os.Chmod(destination, info.Mode().Perm())
		_ = os.Chtimes(destination, info.ModTime(), info.ModTime())
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("cannot safely copy special file %q", source)
	}

	input, err := os.Open(source)
	if err != nil {
		return err
	}
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		input.Close()
		return err
	}

	_, copyErr := io.Copy(output, contextReader{ctx: ctx, reader: input})
	closeErr := output.Close()
	inputErr := input.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if inputErr != nil {
		return inputErr
	}
	_ = os.Chtimes(destination, info.ModTime(), info.ModTime())
	return nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
