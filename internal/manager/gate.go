package manager

import (
	"net"
	"net/netip"
	"sync"
)

// Gate is a listener that lets only those in whom Admit knows, and not too many at the same time.
type Gate struct {
	net.Listener
	// Admit says whose connection it is; false: it is closed before a byte of it is read.
	Admit func(net.Conn) (netip.AddrPort, bool)
	// Max connections, and Each of one address. More are closed right away.
	Max, Each int

	mu   sync.Mutex
	all  int
	each map[netip.Addr]int
}

func (g *Gate) Accept() (net.Conn, error) {
	for {
		c, err := g.Listener.Accept()
		if err != nil {
			return nil, err
		}
		from, ok := g.Admit(c)
		if !ok || !g.enter(group(from.Addr())) {
			c.Close()
			continue
		}
		return &guest{Conn: c, from: from, leave: sync.OnceFunc(func() { g.exit(group(from.Addr())) })}, nil
	}
}

// group is whom an address is counted for: with IPv6 one user has a whole /64.
func group(ip netip.Addr) netip.Addr {
	ip = ip.Unmap()
	if ip.Is6() {
		if p, err := ip.WithZone("").Prefix(64); err == nil {
			return p.Addr()
		}
	}
	return ip
}

func (g *Gate) enter(ip netip.Addr) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.all >= g.Max || g.each[ip] >= g.Each {
		return false
	}
	if g.each == nil {
		g.each = map[netip.Addr]int{}
	}
	g.all++
	g.each[ip]++
	return true
}

func (g *Gate) exit(ip netip.Addr) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.all--
	if g.each[ip]--; g.each[ip] <= 0 {
		delete(g.each, ip)
	}
}

// guest is a connection of the phone at from, whoever has handed it on.
type guest struct {
	net.Conn
	from  netip.AddrPort
	leave func()
}

func (c *guest) RemoteAddr() net.Addr { return net.TCPAddrFromAddrPort(c.from) }
func (c *guest) Close() error         { c.leave(); return c.Conn.Close() }
