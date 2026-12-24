package manager

import (
	"context"
	"net"
	"net/netip"
	"sync"
)

// Gate is a listener that lets only those in whom Admit knows. Nobody can fill it up: a connection is a stranger's until the
// manager has answered something on it that only a paired phone gets, and for a new one the oldest stranger has to go.
type Gate struct {
	net.Listener
	// Admit says whose connection it is; false: it is closed before a byte of it is read.
	Admit func(net.Conn) (netip.AddrPort, bool)
	// The most connections of strangers, of strangers at one address, of paired phones, and of those at one address.
	Strangers, Each, Known, KnownEach int

	mu     sync.Mutex
	seq    int64
	guests map[*guest]bool
}

func (g *Gate) Accept() (net.Conn, error) {
	for {
		c, err := g.Listener.Accept()
		if err != nil {
			return nil, err
		}
		from, ok := g.Admit(c)
		if !ok {
			c.Close()
			continue
		}
		n := &guest{Conn: c, gate: g, from: from, group: group(from.Addr())}
		if old := g.enter(n); old != nil {
			go old.Close() // it may take a while to say goodbye
		}
		return n, nil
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

// guest is a connection of the phone at from, whoever has handed it on.
type guest struct {
	net.Conn
	gate  *Gate
	from  netip.AddrPort
	group netip.Addr
	// guarded by gate.mu
	seq   int64
	known bool
}

func (c *guest) RemoteAddr() net.Addr { return net.TCPAddrFromAddrPort(c.from) }

func (c *guest) Close() error {
	c.gate.mu.Lock()
	delete(c.gate.guests, c)
	c.gate.mu.Unlock()
	return c.Conn.Close()
}

// enter takes n in and returns the one that has to go for it, if any.
func (g *Gate) enter(n *guest) *guest {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.guests == nil {
		g.guests = map[*guest]bool{}
	}
	g.seq++
	n.seq = g.seq
	g.guests[n] = true
	if old := g.over(g.Each, func(o *guest) bool { return !o.known && o.group == n.group }); old != nil {
		return old
	}
	return g.over(g.Strangers, func(o *guest) bool { return !o.known })
}

// over is the oldest of these when there are more than most.
func (g *Gate) over(most int, these func(*guest) bool) (oldest *guest) {
	n := 0
	for o := range g.guests {
		if these(o) {
			if n++; oldest == nil || o.seq < oldest.seq {
				oldest = o
			}
		}
	}
	if n <= most {
		return nil
	}
	return oldest
}

// know: the manager has answered c as it answers paired phones only.
func (c *guest) know() {
	c.gate.mu.Lock()
	var old *guest
	if !c.known {
		c.known = true
		old = c.gate.over(c.gate.KnownEach, func(o *guest) bool { return o.known && o.group == c.group })
		if old == nil {
			old = c.gate.over(c.gate.Known, func(o *guest) bool { return o.known })
		}
	}
	c.gate.mu.Unlock()
	if old != nil {
		go old.Close()
	}
}

func (c *guest) isKnown() bool {
	c.gate.mu.Lock()
	defer c.gate.mu.Unlock()
	return c.known
}

type guestKey struct{}

// guestOf is the connection a request came in by; nil when it did not come through a Gate.
func guestOf(ctx context.Context) *guest {
	c, _ := ctx.Value(guestKey{}).(*guest)
	return c
}
