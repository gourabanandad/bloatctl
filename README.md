# bloatctl

`bloatctl` is a Go 1.22+ CLI/TUI for reclaiming stale developer disk space and
preventing high-memory Linux desktop freezes.

It has three commands:

- `scan` performs a read-only, concurrent scan of developer artifacts and
  global caches, groups results by toolchain, and estimates reclaimable space.
- `clean` opens a guided Bubble Tea interface with scan progress, category
  summaries, plain-language artifact details, and an explicit cleanup review.
  Selected folders move to the XDG Trash by default.
- `guard` opens a live memory dashboard, polls `/proc/meminfo` every 3 seconds,
  pauses only allowlisted background apps at or above 85% memory usage,
  resumes them below 70%, and
  resumes them when the guard stops.

## Dependencies and build

```sh
go get github.com/charmbracelet/bubbletea@v1.3.4 \
  github.com/charmbracelet/bubbles@v0.20.0 \
  github.com/charmbracelet/lipgloss@v1.1.0 \
  github.com/spf13/cobra@v1.10.2 \
  github.com/mattn/go-isatty@v0.0.20
go mod tidy
go build -o bloatctl ./cmd/bloatctl
```

## Install release packages

Pushing a version tag runs the release workflow. It publishes Linux `amd64` and
`arm64` archives, `.deb` packages, and SHA-256 checksums on the
[GitHub Releases page](https://github.com/gourabanandad/bloatctl/releases).

Create a release:

```sh
git tag v0.1.1
git push origin v0.1.1
```

Install the latest Linux binary to `~/.local/bin`:

```sh
curl -fsSLO https://raw.githubusercontent.com/gourabanandad/bloatctl/main/scripts/install.sh
less install.sh
sh install.sh
```

Pass a version tag to install that release instead:

```sh
sh install.sh v0.1.1
```

### Install with `apt install bloatctl`

Add the signed APT repository once. Inspect the published key and compare its
fingerprint with the value reported by the release workflow:

```sh
curl -fsSLO https://gourabanandad.github.io/bloatctl/apt/archive-keyring.asc
curl -fsSL https://gourabanandad.github.io/bloatctl/apt/KEY_FINGERPRINT
gpg --show-keys --with-fingerprint archive-keyring.asc
```

After confirming the fingerprint, trust the key and add the repository:

```sh
sudo install -d -m 0755 /etc/apt/keyrings
sudo gpg --dearmor --yes -o /etc/apt/keyrings/bloatctl.gpg archive-keyring.asc
echo "deb [arch=amd64,arm64 signed-by=/etc/apt/keyrings/bloatctl.gpg] https://gourabanandad.github.io/bloatctl/apt stable main" \
  | sudo tee /etc/apt/sources.list.d/bloatctl.list >/dev/null
sudo apt update
```

Then install or upgrade it normally:

```sh
sudo apt install bloatctl
```

The release workflow publishes the docs and signed APT repository to GitHub
Pages. Enable **Settings → Pages → Source: GitHub Actions**. Before the first
release, add repository Actions secrets named `APT_SIGNING_PRIVATE_KEY` (ASCII
armored private key) and `APT_SIGNING_PASSPHRASE`. Keep the private key only in
GitHub Secrets; the workflow publishes its public key with the repository.

Create a dedicated signing key with
`gpg --quick-generate-key "bloatctl APT signing" rsa4096 sign 0`. Export its
armored private key with `gpg --armor --export-secret-keys <fingerprint>`.
In **Settings → Secrets and variables → Actions**, add the exported key as
`APT_SIGNING_PRIVATE_KEY` and its creation passphrase as
`APT_SIGNING_PASSPHRASE`. Never commit the private key.

After configuration, push a new version tag to publish the first package.
The existing `v0.1.0` tag predates this workflow, so use a newer tag such as
`v0.1.1`.

Cross-platform compile checks:

```sh
GOOS=darwin GOARCH=amd64 go build ./...
GOOS=windows GOARCH=amd64 go build ./...
```

The Linux RAM backend lives in `internal/ram/rescue_linux.go`. Stubs for
`darwin` and `windows` return `ErrUnsupportedPlatform`, so new OS backends can
be added without changing the monitor state machine or CLI.

## Commands

```sh
./bloatctl scan
./bloatctl scan --min-age-days 30 --json

./bloatctl clean
./bloatctl clean --dry-run
./bloatctl clean --permanent
./bloatctl clean --trash=false

./bloatctl guard
./bloatctl guard --high 85 --low 70 --interval 3s
```

### Scan report preview

Interactive terminals get a full-screen report after the scan. Use `↑`/`↓` to
focus categories, `Space` or `←`/`→` to fold or show a category, `e` to expand
all, `c` to collapse all, and `s` to change the category sort order. Press `C`
to continue to cleanup selection using the same scan results; nothing is
selected automatically, and the scan itself remains read-only. The report
includes category size bars, artifact paths, and descriptions. Redirected
output stays plain; `--json` stays machine-readable.

![bloatctl scan report preview](docs/scan-report-preview.svg)

Example data shown; actual sizes and categories depend on the scan.

### Clean TUI preview

The interface explains what each folder contains, why it is using space, and
what may need to be rebuilt or downloaded after removal.

![bloatctl resource overview TUI preview](docs/tui-preview.svg)

Example data shown; actual sizes and categories depend on the scan.

```text
╭──────────────────────────────────────────────────────────╮
│ bloatctl                                                  │
│                                                          │
│ Make room for work.                                      │
│ Find old project outputs and developer download caches.  │
│ Review every folder before cleanup. Nothing changes      │
│ during a scan.                                            │
│                                                          │
│ By default, cleanup moves selected folders to Trash.     │
│ Trash can be restored until you empty it.                 │
╰──────────────────────────────────────────────────────────╯
          enter scan  ·  h help  ·  q quit
```

### Clean navigation

- Press `Enter` to scan. The progress screen shows folders visited, matches
  found, measurements completed, and estimated reclaimable size so far. It
  does not invent a percentage.
- Use `↑`/`↓` or `j`/`k` to browse categories and folders. Press `Enter` or `d`
  to read artifact details. Press `c` to open cleanup selection.
- In category details, `Space` folds or shows the folder list.
- In selection, `Space` toggles a folder or category, `←`/`→` folds or shows
  the focused category, `e` expands all categories, and `c` collapses all.
  `a` selects all, `n` selects none, and `d` opens the focused folder's
  explanation. Press `m` to switch between restorable Trash and permanent
  deletion; both choices still require the safety review and explicit `y`.
- Press `Enter` to review the selected action. Only `y` confirms. Press `n` or
  `Esc` to return; press `q` to cancel.
- Cleanup progress shows the current path, completed/failed item counts, and
  estimated size handled. The progress bar tracks processed items, not bytes.
  Actual disk-space recovery is not measured.
- Sizes are estimates measured during the scan. Moving folders to Trash does
  not free disk space until Trash is emptied. Permanent-delete results also
  report estimates, not measured filesystem recovery.
- Press `h` or `?` for contextual help. `Esc` goes back where available.
- The dashboard adapts to terminal width and height. Resize to at least 40
  columns and 16 rows for the full layout; use `PgUp`/`PgDn` to scroll long
  details and help.

### Scan behavior

- In an interactive terminal, `scan` shows a live spinner with directories
  visited, candidates found, and estimated reclaimable bytes. It does not
  guess a percentage; redirected and JSON output remain clean.
- Uses `filepath.WalkDir` and skips matched junk directories immediately with
  `filepath.SkipDir`.
- Never traverses `.git`, `.ssh`, `proc`, `sys`, or Trash directories.
- Reports project artifacts such as `node_modules`, `.venv`, `target`, and
  `build` only when their newest entry is at least `min_age_days` old (default
  14). Global caches such as `~/.npm`, `~/.cache/pip`, `~/.gradle/caches`, and
  `~/.cargo/registry` are always eligible.
- Never follows symlinks while walking.
- If the Docker CLI and Buildx are available, the scan queries the currently
  selected builder and reports Docker's reclaimable cache estimate. It does not
  inspect Docker cache by walking files under the home directory.
- Respects `.bloatignore` files in any directory and the `ignore` list in the
  JSON config. An invalid ignore rule fails closed by skipping that subtree; an
  invalid `.bloatignore` at the scan root aborts the scan.

### Clean safety

- The guided dashboard groups results by toolchain. It shows technical paths
  alongside plain-language descriptions and removal consequences.
- Confirming a Docker Buildx cache item runs `docker buildx prune --force` on
  the currently selected builder. This is permanent, even when folder cleanup
  uses Trash. The scan size comes from Docker and is an estimate, not measured
  recovery. `--dry-run` does not prune Docker cache.
- `Space` toggles a folder or an entire group, `a` selects all, `n` selects
  none, and `Enter` opens the safety review. Only `y` confirms. `n`/`esc` goes
  back and `q`/`Ctrl+C` cancels.
- Dry-run validates targets and says what would happen without changing files.
- Trash mode defaults to `$XDG_DATA_HOME/Trash` when `XDG_DATA_HOME` is
  absolute, otherwise `~/.local/share/Trash`. It writes XDG `.trashinfo`
  metadata, handles filename collisions, and falls back to copy-and-remove when
  the Trash is on another filesystem. Restore items from Trash until it is
  emptied; moving items there does not immediately reclaim disk space.
- Targets must be real directories strictly inside the user's home directory.
  The cleaner rejects files, symlinks (including symlinked parent directories),
  protected components, and the Trash directory. Per-item failures are reported
  without stopping later items. The report distinguishes estimated item sizes
  from actual disk space; filesystem recovery is not measured.

### Guard behavior

- Polls `/proc/meminfo` every 3 seconds by default (configurable).
- At `>= 85%` used memory (configurable), pauses only `chrome`, `brave`,
  `firefox`, `slack`, `discord`, and `spotify` processes with PID `> 1000`,
  the same real UID as the guard, a non-zombie/non-stopped state, and a
  rechecked process start time and owner immediately before signaling.
- Uses `SIGSTOP` and `SIGCONT` directly.
- Does not target IDEs, terminals, shells, or system daemons: selection uses an
  exact executable allowlist.
- Resumes all processes paused by the guard when usage drops below the low
  threshold (70% by default). `SIGINT` and `SIGTERM` cancel polling and the
  monitor resumes every process it paused before exiting.
- In a terminal, `guard` shows live memory use, configured thresholds,
  allowlisted process snapshots, paused-process state, and recent activity.
  The dashboard does not expose direct process controls or change guard policy.
  Press `q` or `Esc` to stop; bloatctl resumes processes it paused before
  closing the dashboard.

## Configuration

Optional JSON config lives at `--config <path>`, or
`$XDG_CONFIG_HOME/bloatctl/config.json`, or
`~/.config/bloatctl/config.json` when `XDG_CONFIG_HOME` is unset. Missing config
uses defaults; unknown fields and invalid values are errors.

```json
{
  "min_age_days": 14,
  "guard": {
    "high_percent": 85,
    "low_percent": 70,
    "poll_interval_seconds": 3
  },
  "ignore": ["~/work/keep-this", "generated"]
}
```

Ignore patterns support comments, blank lines, `!` negation, trailing `/` for
directory-only rules, patterns anchored by `/`, `**` path segments, and
base-name patterns that match at any depth below the ignore file.
