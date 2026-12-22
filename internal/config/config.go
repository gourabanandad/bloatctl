// Package config loads bloatctl settings and implements .bloatignore rule
// parsing and matching.
package config

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultMinAgeDays          = 14
	DefaultGuardHighPercent    = 85.0
	DefaultGuardLowPercent     = 70.0
	DefaultGuardPollSeconds    = 3
	IgnoreFileName             = ".bloatignore"
	maxIgnorePatternLineLength = 64 * 1024
)

// GuardConfig controls the RAM rescue daemon.
type GuardConfig struct {
	HighPercent         float64 `json:"high_percent"`
	LowPercent          float64 `json:"low_percent"`
	PollIntervalSeconds int     `json:"poll_interval_seconds"`
}

// Config is the on-disk JSON configuration for bloatctl.
//
// Unknown JSON fields are rejected so a typo in a safety-related setting does
// not silently fall back to a default.
type Config struct {
	MinAgeDays int         `json:"min_age_days"`
	Ignore     []string    `json:"ignore,omitempty"`
	Guard      GuardConfig `json:"guard"`
}

// Default returns the built-in configuration.
func Default() Config {
	return Config{
		MinAgeDays: DefaultMinAgeDays,
		Guard: GuardConfig{
			HighPercent:         DefaultGuardHighPercent,
			LowPercent:          DefaultGuardLowPercent,
			PollIntervalSeconds: DefaultGuardPollSeconds,
		},
	}
}

// DefaultPath returns the per-user configuration file path. It follows
// os.UserConfigDir, so it uses XDG_CONFIG_HOME on Linux.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find user config directory: %w", err)
	}
	return filepath.Join(dir, "bloatctl", "config.json"), nil
}

// Load reads configuration from configPath. An empty configPath selects
// DefaultPath. A missing file is not an error and returns Default().
func Load(configPath string) (Config, error) {
	cfg := Default()
	if configPath == "" {
		resolved, err := DefaultPath()
		if err != nil {
			return Config{}, err
		}
		configPath = resolved
	}

	data, err := os.ReadFile(configPath)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read config %q: %w", configPath, err)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %q: %w", configPath, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			err = errors.New("multiple JSON values")
		}
		return Config{}, fmt.Errorf("parse config %q: %w", configPath, err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("invalid config %q: %w", configPath, err)
	}
	return cfg, nil
}

// Validate checks configuration invariants.
func (c Config) Validate() error {
	if c.MinAgeDays < 0 {
		return errors.New("min_age_days must be non-negative")
	}
	if c.Guard.HighPercent <= 0 || c.Guard.HighPercent > 100 {
		return errors.New("guard.high_percent must be greater than 0 and at most 100")
	}
	if c.Guard.LowPercent <= 0 || c.Guard.LowPercent >= c.Guard.HighPercent {
		return errors.New("guard.low_percent must be greater than 0 and lower than guard.high_percent")
	}
	if c.Guard.PollIntervalSeconds <= 0 {
		return errors.New("guard.poll_interval_seconds must be positive")
	}
	return nil
}

// MinAge returns the project-artifact idle threshold as a duration.
func (c Config) MinAge() time.Duration {
	return time.Duration(c.MinAgeDays) * 24 * time.Hour
}

// GuardPollInterval returns the RAM polling interval.
func (c Config) GuardPollInterval() time.Duration {
	return time.Duration(c.Guard.PollIntervalSeconds) * time.Second
}

// IgnoreRule is one parsed ignore pattern. Rules follow gitignore-like
// semantics: blank lines and '#' comments are ignored, a leading '!' negates a
// match, a trailing '/' restricts a rule to directories, and a pattern
// containing '/' is anchored to the directory that owns the ignore file.
// A pattern without '/' matches a base name at any depth.
type IgnoreRule struct {
	Pattern  string
	Negated  bool
	DirOnly  bool
	Anchored bool

	segments []string
}

// ParseIgnore parses .bloatignore content. source is used in error messages.
func ParseIgnore(data []byte, source string) ([]IgnoreRule, error) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 4096), maxIgnorePatternLineLength)
	var rules []IgnoreRule
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		rule, ok, err := parsePattern(scanner.Text())
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", source, lineNo, err)
		}
		if ok {
			rules = append(rules, rule)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", source, err)
	}
	return rules, nil
}

// ParseGlobalIgnore parses ignore patterns from the JSON config. The patterns
// are relative to the scanned home directory. A leading "~/" is accepted as an
// explicit home-relative anchor.
func ParseGlobalIgnore(patterns []string, source string) ([]IgnoreRule, error) {
	var rules []IgnoreRule
	for i, raw := range patterns {
		pattern := strings.TrimSpace(raw)
		if pattern == "" || strings.HasPrefix(pattern, "#") {
			continue
		}
		if strings.HasPrefix(pattern, "~/") {
			pattern = "/" + strings.TrimPrefix(pattern, "~/")
		}
		rule, ok, err := parsePattern(pattern)
		if err != nil {
			return nil, fmt.Errorf("%s[%d]: %w", source, i, err)
		}
		if ok {
			rules = append(rules, rule)
		}
	}
	return rules, nil
}

func parsePattern(raw string) (IgnoreRule, bool, error) {
	line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
	if line == "" {
		return IgnoreRule{}, false, nil
	}

	escapedPrefix := false
	if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
		line = line[1:]
		escapedPrefix = true
	}
	if !escapedPrefix && strings.HasPrefix(line, "#") {
		return IgnoreRule{}, false, nil
	}

	negated := false
	if !escapedPrefix && strings.HasPrefix(line, "!") {
		negated = true
		line = strings.TrimSpace(strings.TrimPrefix(line, "!"))
		if line == "" {
			return IgnoreRule{}, false, nil
		}
	}

	dirOnly := strings.HasSuffix(line, "/")
	line = strings.TrimRight(line, "/")
	if line == "" {
		return IgnoreRule{}, false, nil
	}

	anchored := false
	if strings.HasPrefix(line, "/") {
		anchored = true
		line = strings.TrimLeft(line, "/")
	}
	if line == "" {
		return IgnoreRule{}, false, nil
	}

	if strings.Contains(line, "/") {
		anchored = true
	}

	if !anchored {
		if _, err := path.Match(line, ""); err != nil {
			return IgnoreRule{}, false, fmt.Errorf("invalid ignore pattern %q: %w", raw, err)
		}
		return IgnoreRule{
			Pattern: line, Negated: negated, DirOnly: dirOnly,
		}, true, nil
	}

	parts := strings.Split(line, "/")
	segments := make([]string, 0, len(parts))
	for _, segment := range parts {
		if segment == "" {
			continue
		}
		if segment != "**" {
			if _, err := path.Match(segment, ""); err != nil {
				return IgnoreRule{}, false, fmt.Errorf("invalid ignore pattern %q: %w", raw, err)
			}
		}
		segments = append(segments, segment)
	}
	if len(segments) == 0 {
		return IgnoreRule{}, false, nil
	}
	return IgnoreRule{
		Pattern: line, Negated: negated, DirOnly: dirOnly, Anchored: true, segments: segments,
	}, true, nil
}

// Match reports whether the slash-separated path relative to the rule's base
// directory is matched by this rule.
func (r IgnoreRule) Match(rel string, isDir bool) bool {
	if r.DirOnly && !isDir {
		return false
	}
	if !r.Anchored {
		matched, err := path.Match(r.Pattern, path.Base(rel))
		return err == nil && matched
	}
	return matchSegments(r.segments, strings.Split(rel, "/"))
}

func matchSegments(pattern, name []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			for i := 0; i <= len(name); i++ {
				if matchSegments(pattern[1:], name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		matched, err := path.Match(pattern[0], name[0])
		if err != nil || !matched {
			return false
		}
		pattern = pattern[1:]
		name = name[1:]
	}
	return len(name) == 0
}

// LoadIgnoreFile reads a .bloatignore file. It returns (nil, false, nil) when
// the file does not exist.
func LoadIgnoreFile(filePath string) ([]IgnoreRule, bool, error) {
	data, err := os.ReadFile(filePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read ignore file %q: %w", filePath, err)
	}
	rules, err := ParseIgnore(data, filePath)
	if err != nil {
		return nil, true, err
	}
	return rules, true, nil
}

type ignoreLayer struct {
	base  string
	rules []IgnoreRule
}

// IgnoreStack tracks global ignore rules and the nested .bloatignore files
// encountered during a top-down directory walk.
type IgnoreStack struct {
	layers []ignoreLayer
}

// NewIgnoreStack creates a stack rooted at baseDir with optional global rules.
func NewIgnoreStack(baseDir string, globalPatterns []string) (*IgnoreStack, error) {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, fmt.Errorf("resolve ignore base %q: %w", baseDir, err)
	}
	rules, err := ParseGlobalIgnore(globalPatterns, "config.ignore")
	if err != nil {
		return nil, err
	}
	stack := &IgnoreStack{}
	if len(rules) > 0 {
		stack.layers = append(stack.layers, ignoreLayer{base: absBase, rules: rules})
	}
	return stack, nil
}

// Push adds the rules from one directory to the top of the stack.
func (s *IgnoreStack) Push(baseDir string, rules []IgnoreRule) {
	if len(rules) == 0 {
		return
	}
	s.layers = append(s.layers, ignoreLayer{
		base:  filepath.Clean(baseDir),
		rules: append([]IgnoreRule(nil), rules...),
	})
}

// Prune removes layers whose base directory is no longer an ancestor of
// currentPath. Call it when the directory walk enters a new directory.
func (s *IgnoreStack) Prune(currentPath string) {
	for len(s.layers) > 0 && !isWithin(s.layers[len(s.layers)-1].base, currentPath) {
		s.layers = s.layers[:len(s.layers)-1]
	}
}

// Match evaluates all active layers from outermost to innermost. Within a
// layer the last matching rule wins, so a later '!' can re-include a path.
func (s *IgnoreStack) Match(currentPath string, isDir bool) bool {
	ignored := false
	for _, layer := range s.layers {
		rel, err := filepath.Rel(layer.base, currentPath)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		slashRel := filepath.ToSlash(rel)
		for _, rule := range layer.rules {
			if rule.Match(slashRel, isDir) {
				ignored = !rule.Negated
			}
		}
	}
	return ignored
}

func isWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}
