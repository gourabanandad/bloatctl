//go:build darwin

package ram

import (
	"fmt"
	"runtime"
)

// NewPlatform reports that the RAM guard backend is not implemented yet on
// macOS. Add a darwin implementation of Platform here without changing
// monitor.go or the CLI.
func NewPlatform() (Platform, error) {
	return nil, fmt.Errorf("%w: %s", ErrUnsupportedPlatform, runtime.GOOS)
}
