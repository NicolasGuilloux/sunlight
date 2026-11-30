//go:build !linux && !windows

package sunshine

import "errors"

// sunshineChildren is not implemented here: /serverinfo's currentgame is the
// only app signal.
func sunshineChildren(int) ([]string, error) {
	return nil, errors.New("the process list is not read on this platform")
}
