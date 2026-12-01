//go:build !darwin && !linux && !windows

package directdial

import (
	"errors"
	"net"
)

func bindToInterface(uintptr, bool, *net.Interface) error { return errors.ErrUnsupported }
