//go:build !linux && !windows

package session

import (
	"fmt"
	"runtime"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// platformFinder: following games started by Steam is implemented for Linux
// and Windows only.
type platformFinder struct{}

func (platformFinder) find(w provider.Watch) (bool, []int, error) {
	return false, nil, fmt.Errorf("%w: following %s games on %s", provider.ErrNotSupported, w.Kind, runtime.GOOS)
}

func (platformFinder) terminate([]int, bool) {}
