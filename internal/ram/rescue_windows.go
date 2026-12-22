//go:build windows

package ram

import (
	"fmt"
	"runtime"
)

// NewPlatform reports that the RAM guard backend is not implemented yet on
// Windows. Add a windows implementation of Platform here without changing
// monitor.go or the CLI.
func NewPlatform() (Platform, error) {
	return nil, fmt.Errorf("%w: %s", ErrUnsupportedPlatform, runtime.GOOS)
}
