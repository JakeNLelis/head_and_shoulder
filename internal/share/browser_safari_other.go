//go:build !darwin

package share

import "errors"

// StartSafariBrowser returns an error on non-macOS systems.
func StartSafariBrowser() (BrowserTarget, error) {
	return nil, errors.New("Safari is only available on macOS; choose Chrome, Firefox, Edge, or Brave")
}
