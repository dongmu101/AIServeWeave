package directdial

import (
	"math/bits"
	"net"

	"golang.org/x/sys/windows"
)

const (
	ipUnicastIF   = 31 // IP_UNICAST_IF
	ipv6UnicastIF = 31 // IPV6_UNICAST_IF
)

func bindToInterface(fd uintptr, v6 bool, ifi *net.Interface) error {
	if v6 {
		return windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IPV6, ipv6UnicastIF, ifi.Index)
	}
	// IPv4 takes the index in network byte order, IPv6 in host order.
	// IPv4 要求索引为网络字节序，IPv6 为主机字节序。
	index := bits.ReverseBytes32(uint32(ifi.Index))
	return windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, ipUnicastIF, int(int32(index)))
}
