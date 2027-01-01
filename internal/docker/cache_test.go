package docker

import (
	"context"
	"strings"
	"testing"
)

func TestParseReclaimableBytes(t *testing.T) {
	output := strings.Join([]string{
		"Reclaimable:  true",
		"Size:         1.653GB",
		"Reclaimable:  1.5GB",
	}, "\n")
	got, err := parseReclaimableBytes(output)
	if err != nil {
		t.Fatal(err)
	}
	if got != 1_500_000_000 {
		t.Fatalf("reclaimable bytes = %d, want 1500000000", got)
	}
}

func TestParseReclaimableBytesRejectsMissingSummary(t *testing.T) {
	if _, err := parseReclaimableBytes("no cache data"); err == nil {
		t.Fatal("expected missing summary error")
	}
}

func TestClientUsesBuildxCommands(t *testing.T) {
	var calls []string
	client := &Client{
		path: "/usr/bin/docker",
		run: func(_ context.Context, path string, args ...string) ([]byte, error) {
			calls = append(calls, path+" "+strings.Join(args, " "))
			if strings.Contains(strings.Join(args, " "), "du") {
				return []byte("Reclaimable: 1GB\n"), nil
			}
			return nil, nil
		},
	}
	if _, err := client.ReclaimableBytes(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := client.Prune(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0] != "/usr/bin/docker buildx du" ||
		calls[1] != "/usr/bin/docker buildx prune --force" {
		t.Fatalf("Docker calls = %v", calls)
	}
}
