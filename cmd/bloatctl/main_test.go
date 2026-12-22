package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"bloatctl/internal/scanner"
)

func TestPrintPlainScanResultKeepsOutputPlain(t *testing.T) {
	var out, errOut bytes.Buffer
	printPlainScanResult(&out, &errOut, scanner.Result{
		Home:         "/home/test",
		DurationMS:   1200,
		TotalBytes:   2048,
		TotalFolders: 1,
		TotalFiles:   2,
		Groups: []scanner.Group{{
			Toolchain: "Python",
			SizeBytes: 2048,
			Folders:   1,
			Files:     2,
			Candidates: []scanner.Candidate{{
				DisplayPath: "~/project/.venv",
				SizeBytes:   2048,
			}},
		}},
	})

	got := out.String()
	for _, want := range []string{
		"Scanned /home/test in 1.20s",
		"Estimated reclaimable: 0.00 GB across 1 folders (2 files)",
		"Python - 2.00 KB (1 folders, 2 files)",
		"~/project/.venv",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("plain scan output missing %q:\n%s", want, got)
		}
	}

	if strings.Contains(got, "\x1b[") || strings.Contains(got, "━") {
		t.Errorf("piped scan output contains terminal styling:\n%s", got)
	}
}

func TestScanHomeProgressShowsLiveCounters(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "project", "src"), 0o755); err != nil {
		t.Fatal(err)
	}

	var progress bytes.Buffer
	if _, err := scanHome(context.Background(), root, 0, nil, &progress); err != nil {
		t.Fatal(err)
	}

	got := progress.String()
	if !strings.Contains(got, "Scanning…") {
		t.Fatalf("scan progress did not show a loading indicator:\n%s", got)
	}
	if !regexp.MustCompile(`Scanning… [1-9][0-9]* dirs · 0 found · ~0 B reclaimable`).MatchString(got) {
		t.Errorf("scan progress did not include completed directory counters:\n%s", got)
	}
}
