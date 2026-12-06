//go:build !darwin

package setup

import (
	"errors"
	"os"
)

func openPTY() (control, term *os.File, err error) {
	return nil, nil, errors.New("setup: pseudo-terminals are implemented for macOS only")
}
