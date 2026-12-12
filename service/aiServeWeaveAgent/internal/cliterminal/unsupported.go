//go:build !linux && !darwin && !windows

package cliterminal

import (
	"context"
	"errors"
	"os"
)

func Attach(context.Context, string, *os.File, *os.File) error {
	return errors.New("interactive PTY requires Linux, macOS or Windows")
}
