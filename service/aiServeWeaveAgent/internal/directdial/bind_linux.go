package directdial

import (
	"net"

	"golang.org/x/sys/unix"
)

// bindToInterface needs no privilege on Linux 5.7 and later.
//
// bindToInterface 在 Linux 5.7 及以上不需要特权。
func bindToInterface(fd uintptr, _ bool, ifi *net.Interface) error {
	return unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, ifi.Name)
}
