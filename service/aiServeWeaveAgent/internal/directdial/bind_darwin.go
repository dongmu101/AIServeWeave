package directdial

import (
	"net"

	"golang.org/x/sys/unix"
)

func bindToInterface(fd uintptr, v6 bool, ifi *net.Interface) error {
	if v6 {
		return unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, ifi.Index)
	}
	return unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, ifi.Index)
}
