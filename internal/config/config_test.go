package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadDefaultsAndPartialOverride(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.json")
	cfg, err := Load(missing)
	if err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	if cfg.MinAgeDays != 14 || cfg.Guard.HighPercent != 85 || cfg.Guard.LowPercent != 70 || cfg.Guard.PollIntervalSeconds != 3 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"min_age_days": 30, "guard": {"high_percent": 90}, "ignore": ["~/work/keep", "cache"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load partial: %v", err)
	}
	if cfg.MinAgeDays != 30 {
		t.Errorf("MinAgeDays = %d, want 30", cfg.MinAgeDays)
	}
	if cfg.Guard.HighPercent != 90 || cfg.Guard.LowPercent != 70 || cfg.Guard.PollIntervalSeconds != 3 {
		t.Errorf("partial guard override lost defaults: %+v", cfg.Guard)
	}
	if cfg.MinAge() != 30*24*time.Hour || cfg.GuardPollInterval() != 3*time.Second {
		t.Errorf("duration helpers returned wrong values")
	}
	if len(cfg.Ignore) != 2 {
		t.Errorf("Ignore = %v", cfg.Ignore)
	}
}

func TestLoadRejectsUnknownFieldsAndBadValues(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"unknown field":      `{"min_age_days": 14, "min_age_day": 2}`,
		"trailing json":      `{"min_age_days": 14} {"min_age_days": 1}`,
		"negative age":       `{"min_age_days": -1}`,
		"high too high":      `{"guard": {"high_percent": 101}}`,
		"low not below high": `{"guard": {"high_percent": 70, "low_percent": 70}}`,
		"zero poll":          `{"guard": {"poll_interval_seconds": 0}}`,
		"malformed":          `{`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil {
				t.Fatalf("Load(%s) succeeded, want error", body)
			}
		})
	}
}

func TestIgnoreMatchingSemantics(t *testing.T) {
	root := t.TempDir()
	stack, err := NewIgnoreStack(root, []string{"~/work/keep", "config-cache"})
	if err != nil {
		t.Fatal(err)
	}
	rules, err := ParseIgnore([]byte(`
# comment
node_modules
/dist
app/out
**/generated
cache/**
build/
*.log
!important.log
\#literal
\!literal
`), "test")
	if err != nil {
		t.Fatalf("ParseIgnore: %v", err)
	}
	stack.Push(root, rules)

	cases := []struct {
		rel   string
		isDir bool
		want  bool
	}{
		{"node_modules", true, true},
		{"a/b/node_modules", true, true},
		{"a/node_modules_backup", true, false},
		{"dist", true, true},
		{"a/dist", true, false},
		{"app/out", true, true},
		{"other/app/out", true, false},
		{"generated", true, true},
		{"a/b/generated", true, true},
		{"cache", true, true},
		{"cache/file.bin", false, true},
		{"cache/a/b", false, true},
		{"build", true, true},
		{"build", false, false},
		{"builds", true, false},
		{"debug.log", false, true},
		{"important.log", false, false},
		{"#literal", true, true},
		{"!literal", true, true},
		{"work/keep", true, true},
		{"nested/work/keep", true, false},
		{"nested/config-cache", true, true},
	}
	for _, tc := range cases {
		got := stack.Match(filepath.Join(root, filepath.FromSlash(tc.rel)), tc.isDir)
		if got != tc.want {
			t.Errorf("Match(%q, dir=%v) = %v, want %v", tc.rel, tc.isDir, got, tc.want)
		}
	}
}

func TestNestedIgnoreScopesAndPruning(t *testing.T) {
	root := t.TempDir()
	stack, err := NewIgnoreStack(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	rootRules, err := ParseIgnore([]byte("*.tmp\n"), "root")
	if err != nil {
		t.Fatal(err)
	}
	stack.Push(root, rootRules)

	appDir := filepath.Join(root, "app")
	stack.Prune(appDir)
	appRules, err := ParseIgnore([]byte("!keep.tmp\n"), "app")
	if err != nil {
		t.Fatal(err)
	}
	stack.Push(appDir, appRules)

	if stack.Match(filepath.Join(appDir, "keep.tmp"), false) {
		t.Error("child negation should re-include keep.tmp")
	}
	if !stack.Match(filepath.Join(appDir, "drop.tmp"), false) {
		t.Error("root rule should still ignore drop.tmp")
	}

	otherDir := filepath.Join(root, "other")
	stack.Prune(otherDir)
	if !stack.Match(filepath.Join(otherDir, "keep.tmp"), false) {
		t.Error("app layer was not pruned; keep.tmp should be ignored in other")
	}
}

func TestIgnoreRuleValidationAndLoadFile(t *testing.T) {
	if _, err := ParseIgnore([]byte("bad[\n"), "bad"); err == nil {
		t.Fatal("invalid glob should fail closed")
	}
	if _, err := ParseGlobalIgnore([]string{"bad["}, "config"); err == nil {
		t.Fatal("invalid global glob should fail")
	}

	dir := t.TempDir()
	rules, exists, err := LoadIgnoreFile(filepath.Join(dir, ".bloatignore"))
	if err != nil || exists || rules != nil {
		t.Fatalf("missing file: rules=%v exists=%v err=%v", rules, exists, err)
	}
	path := filepath.Join(dir, ".bloatignore")
	if err := os.WriteFile(path, []byte("ignored/\n!ignored/keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rules, exists, err = LoadIgnoreFile(path)
	if err != nil || !exists || len(rules) != 2 {
		t.Fatalf("LoadIgnoreFile: rules=%v exists=%v err=%v", rules, exists, err)
	}
}
