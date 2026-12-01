// Package directdial opens TCP connections bound to a physical network
// interface, so they bypass a VPN or proxy that captures the default route
// with a virtual (TUN) interface. Names are resolved over the same interface:
// such a proxy usually answers DNS with placeholder addresses that only mean
// something inside its own tunnel.
//
// directdial 包建立绑定到物理网卡的 TCP 连接，使其绕过用虚拟（TUN）网卡接管默认路由的
// VPN 或代理。域名也经同一网卡解析：这类代理通常用只在自己隧道内有意义的占位地址回答 DNS。
package directdial

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	connectTimeout = 5 * time.Second
	lookupTimeout  = 3 * time.Second
)

// defaultDNS is asked when Config.DNS is empty. The system's own servers are
// not used: a local proxy often replaces them, and a loopback stub resolver
// cannot be reached from a physical interface.
//
// defaultDNS 在 Config.DNS 为空时使用。不用系统自己的服务器：本地代理常会替换它们，而回环
// 上的存根解析器从物理网卡也访问不到。
var defaultDNS = []string{"223.5.5.5", "1.1.1.1"}

// fakeIPRange is the benchmarking range proxies hand out as placeholder
// addresses; an answer inside it did not come from a real DNS server.
//
// fakeIPRange 是代理用作占位地址的基准测试网段；落在其中的应答不是真实 DNS 服务器给出的。
var fakeIPRange = netip.MustParsePrefix("198.18.0.0/15")

// Config configures a Dialer.
//
// Config 是 Dialer 的配置。
type Config struct {
	// Interface names the network interface to use. Empty tries every
	// physical interface that is up, in system order.
	//
	// Interface 指定要使用的网卡；为空时按系统顺序尝试每个已启用的物理网卡。
	Interface string
	// DNS lists the DNS servers to ask, each an IP or IP:port. Empty uses
	// public servers.
	//
	// DNS 是要询问的 DNS 服务器，每项为 IP 或 IP:port；为空时使用公共服务器。
	DNS []string
}

// Dialer dials over a physical interface. It is safe for concurrent use.
//
// Dialer 经物理网卡拨号，可并发使用。
type Dialer struct {
	iface string
	dns   []string

	mu sync.Mutex
	// known is each host's last good answer, used when no DNS server does.
	// known 是每个主机上一次有效的解析结果，在没有 DNS 服务器应答时使用。
	known map[string][]netip.Addr
}

// New validates cfg. A named interface is looked up on each dial rather than
// here: it may come and go.
//
// New 校验 cfg。指定的网卡在每次拨号时而不是在这里查找：它可能时有时无。
func New(cfg Config) (*Dialer, error) {
	servers := cfg.DNS
	if len(servers) == 0 {
		servers = defaultDNS
	}
	d := &Dialer{iface: strings.TrimSpace(cfg.Interface), known: map[string][]netip.Addr{}}
	for _, server := range servers {
		server = strings.TrimSpace(server)
		if addr, err := netip.ParseAddr(server); err == nil {
			d.dns = append(d.dns, netip.AddrPortFrom(addr, 53).String())
			continue
		}
		ap, err := netip.ParseAddrPort(server)
		if err != nil || ap.Port() == 0 {
			return nil, fmt.Errorf("direct DNS server %q must be an IP or IP:port", server)
		}
		d.dns = append(d.dns, ap.String())
	}
	return d, nil
}

// DialContext connects to address (host:port) over the first interface that
// can reach it.
//
// DialContext 经第一个能够到达的网卡连接 address（host:port）。
func (d *Dialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ifaces, err := d.interfaces()
	if err != nil {
		return nil, err
	}
	var errs []error
	for i := range ifaces {
		conn, err := d.dialOn(ctx, &ifaces[i], host, port)
		if err == nil {
			return conn, nil
		}
		errs = append(errs, fmt.Errorf("interface %s: %w", ifaces[i].Name, err))
		if ctx.Err() != nil {
			break
		}
	}
	return nil, errors.Join(errs...)
}

func (d *Dialer) dialOn(ctx context.Context, ifi *boundInterface, host, port string) (net.Conn, error) {
	addrs, err := d.resolve(ctx, ifi, host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: connectTimeout, ControlContext: ifi.control}
	var errs []error
	for _, addr := range addrs {
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(addr.String(), port))
		if err == nil {
			return conn, nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

// resolve returns host's addresses that ifi can reach, IPv4 first.
//
// resolve 返回 host 中 ifi 可以到达的地址，IPv4 在前。
func (d *Dialer) resolve(ctx context.Context, ifi *boundInterface, host string) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		if !ifi.reaches(addr) {
			return nil, fmt.Errorf("no address of the family of %s", host)
		}
		return []netip.Addr{addr}, nil
	}
	var errs []error
	for _, server := range d.dns {
		addrs, err := lookup(ctx, ifi, server, host)
		if err == nil {
			d.mu.Lock()
			d.known[host] = addrs
			d.mu.Unlock()
			return addrs, nil
		}
		errs = append(errs, err)
	}
	d.mu.Lock()
	addrs := slices.Clone(d.known[host])
	d.mu.Unlock()
	addrs = slices.DeleteFunc(addrs, func(a netip.Addr) bool { return !ifi.reaches(a) })
	if len(addrs) > 0 {
		return addrs, nil
	}
	return nil, errors.Join(errs...)
}

func lookup(ctx context.Context, ifi *boundInterface, server, host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	dialer := net.Dialer{ControlContext: ifi.control}
	resolver := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, server)
	}}
	network := "ip"
	switch {
	case !ifi.v6:
		network = "ip4"
	case !ifi.v4:
		network = "ip6"
	}
	// The trailing dot keeps the system's search domains out of it.
	// 结尾的点使系统的搜索域不参与解析。
	found, err := resolver.LookupNetIP(ctx, network, strings.TrimSuffix(host, ".")+".")
	if err != nil {
		return nil, err
	}
	addrs := make([]netip.Addr, 0, len(found))
	for _, addr := range found {
		if addr = addr.Unmap(); ifi.reaches(addr) && !fakeIPRange.Contains(addr) {
			addrs = append(addrs, addr)
		}
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("DNS server %s gave no usable address", server)
	}
	slices.SortStableFunc(addrs, func(a, b netip.Addr) int { return a.BitLen() - b.BitLen() })
	return addrs, nil
}

// boundInterface is one interface a connection can be bound to, with the
// address families it has.
//
// boundInterface 是连接可以绑定的一个网卡，及其具有的地址族。
type boundInterface struct {
	net.Interface
	v4, v6 bool
}

func (b *boundInterface) reaches(addr netip.Addr) bool {
	if addr.Unmap().Is4() {
		return b.v4
	}
	return b.v6
}

func (b *boundInterface) control(_ context.Context, network, _ string, c syscall.RawConn) error {
	var bindErr error
	err := c.Control(func(fd uintptr) {
		bindErr = bindToInterface(fd, strings.HasSuffix(network, "6"), &b.Interface)
	})
	return errors.Join(err, bindErr)
}

func (d *Dialer) interfaces() ([]boundInterface, error) {
	if d.iface != "" {
		ifi, err := net.InterfaceByName(d.iface)
		if err != nil {
			return nil, fmt.Errorf("interface %s: %w", d.iface, err)
		}
		b, ok := usable(*ifi)
		if !ok {
			return nil, fmt.Errorf("interface %s is down or has no usable address", d.iface)
		}
		return []boundInterface{b}, nil
	}
	all, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []boundInterface
	for _, ifi := range all {
		if !physical(ifi) {
			continue
		}
		if b, ok := usable(ifi); ok {
			out = append(out, b)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no physical network interface is up")
	}
	return out, nil
}

// usable reports whether ifi is up with a routable address. Link-local ones do
// not count.
//
// usable 报告 ifi 是否已启用且有可路由的地址；链路本地地址不算。
func usable(ifi net.Interface) (boundInterface, bool) {
	b := boundInterface{Interface: ifi}
	if ifi.Flags&net.FlagUp == 0 {
		return b, false
	}
	addrs, err := ifi.Addrs()
	if err != nil {
		return b, false
	}
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		addr, ok := netip.AddrFromSlice(ipNet.IP)
		if !ok {
			continue
		}
		addr = addr.Unmap()
		switch {
		case !addr.IsGlobalUnicast() && !addr.IsLoopback(), fakeIPRange.Contains(addr):
		case addr.Is4():
			b.v4 = true
		default:
			b.v6 = true
		}
	}
	return b, b.v4 || b.v6
}

// virtualPrefixes start the names of interfaces that carry a hardware address
// without being a way out of the machine.
//
// virtualPrefixes 是带有硬件地址、却不是本机出口的网卡名称的开头。
var virtualPrefixes = []string{
	"anpi", "ap", "awdl", "br-", "bridge", "cni", "docker", "flannel", "llw", "podman", "tailscale",
	"tap", "tun", "utun", "vboxnet", "vethernet", "veth", "virbr", "vmnet", "vnic", "wg", "zt",
}

func physical(ifi net.Interface) bool {
	if ifi.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 || len(ifi.HardwareAddr) == 0 {
		return false
	}
	name := strings.ToLower(ifi.Name)
	return !slices.ContainsFunc(virtualPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}
