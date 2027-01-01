package docker

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

var ErrNotInstalled = errors.New("Docker CLI is not installed")

type commandRunner func(context.Context, string, ...string) ([]byte, error)

// Client queries and prunes the currently selected Docker Buildx builder.
type Client struct {
	path string
	run  commandRunner
}

func New() (*Client, error) {
	path, err := exec.LookPath("docker")
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, ErrNotInstalled
		}
		return nil, fmt.Errorf("find Docker CLI: %w", err)
	}
	return &Client{path: path, run: runCommand}, nil
}

func runCommand(ctx context.Context, path string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, path, args...).CombinedOutput()
}

// ReclaimableBytes returns the size reported by the selected Buildx builder.
func (c *Client) ReclaimableBytes(ctx context.Context) (int64, error) {
	output, err := c.run(ctx, c.path, "buildx", "du")
	if err != nil {
		return 0, fmt.Errorf("inspect Docker Buildx cache: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return parseReclaimableBytes(string(output))
}

// Prune removes reclaimable cache from the currently selected Buildx builder.
func (c *Client) Prune(ctx context.Context) error {
	output, err := c.run(ctx, c.path, "buildx", "prune", "--force")
	if err != nil {
		return fmt.Errorf("prune Docker Buildx cache: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

var dockerSizePattern = regexp.MustCompile(`(?i)^([0-9]+(?:\.[0-9]+)?)\s*(b|kb|kib|mb|mib|gb|gib|tb|tib)$`)

func parseReclaimableBytes(output string) (int64, error) {
	marker := "Reclaimable:"
	index := strings.LastIndex(output, marker)
	if index < 0 {
		return 0, errors.New("Docker Buildx output has no reclaimable-size summary")
	}
	line := strings.TrimSpace(strings.SplitN(output[index+len(marker):], "\n", 2)[0])
	size, err := parseDockerSize(line)
	if err != nil {
		return 0, fmt.Errorf("parse Docker Buildx reclaimable size %q: %w", line, err)
	}
	return size, nil
}

func parseDockerSize(value string) (int64, error) {
	matches := dockerSizePattern.FindStringSubmatch(strings.TrimSpace(value))
	if matches == nil {
		return 0, errors.New("unsupported size format")
	}
	amount, err := strconv.ParseFloat(matches[1], 64)
	if err != nil {
		return 0, err
	}
	unit := strings.ToLower(matches[2])
	base := float64(1000)
	if strings.HasSuffix(unit, "i") || unit == "b" {
		base = 1024
	}
	exponent := 0
	switch strings.TrimRight(unit, "ib") {
	case "k":
		exponent = 1
	case "m":
		exponent = 2
	case "g":
		exponent = 3
	case "t":
		exponent = 4
	}
	for range exponent {
		amount *= base
	}
	return int64(amount), nil
}
