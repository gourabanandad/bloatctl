# bloatctl

`bloatctl` is a Go 1.22+ CLI/TUI for reclaiming stale developer disk space and
preventing high-memory Linux desktop freezes.

It has three commands:

- `scan` performs a read-only, concurrent scan of developer artifacts and
  global caches, groups results by toolchain, and reports total reclaimable GB.
- `clean` opens a Bubble Tea and Lipgloss checkbox dashboard, requires an
  explicit confirmation before any deletion, and moves selected folders to the
  XDG Trash by default.
- `guard` polls `/proc/meminfo` every 3 seconds, pauses only allowlisted
  background apps at or above 85% memory usage, resumes them below 70%, and
  always resumes them on `SIGINT` or `SIGTERM`.

## Dependencies and build

```sh
go get github.com/charmbracelet/bubbletea@v1.3.4 \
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

### Scan behavior

- Uses `filepath.WalkDir` and skips matched junk directories immediately with
  `filepath.SkipDir`.
- Never traverses `.git`, `.ssh`, `proc`, `sys`, or Trash directories.
- Reports project artifacts such as `node_modules`, `.venv`, `target`, and
  `build` only when their newest entry is at least `min_age_days` old (default
  14). Global caches such as `~/.npm`, `~/.cache/pip`, `~/.gradle/caches`, and
  `~/.cargo/registry` are always eligible.
- Never follows symlinks while walking.
- Respects `.bloatignore` files in any directory and the `ignore` list in the
  JSON config. An invalid ignore rule fails closed by skipping that subtree; an
  invalid `.bloatignore` at the scan root aborts the scan.

### Clean safety

- The dashboard groups rows by toolchain. `Space` toggles a folder or an entire
  group, `a` selects all, `n` selects none, `Enter` opens the review screen,
  and only `y` confirms. `n`/`esc` goes back and `q`/`Ctrl+C` cancels.
- Dry-run validates targets and says what would happen without changing files.
- Trash mode defaults to `$XDG_DATA_HOME/Trash` when `XDG_DATA_HOME` is
  absolute, otherwise `~/.local/share/Trash`. It writes XDG `.trashinfo`
  metadata, handles filename collisions, and falls back to copy-and-remove when
  the Trash is on another filesystem.
- Targets must be real directories strictly inside the user's home directory.
  The cleaner rejects files, symlinks (including symlinked parent directories),
  protected components, and the Trash directory. Per-item failures are reported
  without stopping later items.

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
