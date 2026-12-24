// Package node is this computer as a device in the user's own Tailscale network, run inside this process by Tailscale's
// library (tailscale.com/tsnet): no driver, no service and no administrator rights are needed, and the Tailscale program
// need not be installed.
package node

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/envknob"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
)

func init() {
	// The library would send its log to Tailscale and ask the router to open a port. Neither is done here.
	envknob.SetNoLogsNoSupport()
	envknob.Setenv("TS_DISABLE_PORTMAPPER", "1")
}

// Node is the device. Its key is in the folder it was made with, nowhere else.
type Node struct {
	srv *tsnet.Server
	lc  *local.Client
}

// Start brings the device up as far as it goes without the user. name is what it is called in the user's network.
func Start(dir, name string) (*Node, error) { return start(&tsnet.Server{Dir: dir, Hostname: name}) }

func start(srv *tsnet.Server) (*Node, error) {
	nothing := func(string, ...any) {} // the library's words have addresses in them, and the page to sign in
	srv.Logf, srv.UserLogf = nothing, nothing
	if err := srv.Start(); err != nil {
		return nil, err
	}
	lc, err := srv.LocalClient()
	if err != nil {
		srv.Close()
		return nil, err
	}
	return &Node{srv, lc}, nil
}

func (n *Node) Close() error { return n.srv.Close() }

// State of the device.
type State int

const (
	Starting State = iota
	Running
	NeedsLogin
	Stopped
)

// Watch calls f with every change until ctx is done or the device ends. page is where the user can sign in, once it is known.
func (n *Node) Watch(ctx context.Context, f func(state State, page string)) error {
	w, err := n.lc.WatchIPNBus(ctx, ipn.NotifyInitialState)
	if err != nil {
		return err
	}
	defer w.Close()
	state, page := Starting, ""
	for {
		msg, err := w.Next()
		if err != nil {
			return err
		}
		if msg.State != nil {
			switch *msg.State {
			case ipn.Running:
				state, page = Running, ""
			case ipn.NeedsLogin, ipn.NeedsMachineAuth:
				state = NeedsLogin
			case ipn.Stopped:
				state = Stopped
			default:
				state = Starting
			}
		}
		if msg.BrowseToURL != nil {
			page = *msg.BrowseToURL
		}
		if msg.State != nil || msg.BrowseToURL != nil {
			f(state, page)
		}
	}
}

// Logout gives the device up; it is gone from the user's network then.
func (n *Node) Logout(ctx context.Context) error { return n.lc.Logout(ctx) }

// Name and Address of the device; "" and invalid until it runs.
func (n *Node) Name() string {
	if names := n.srv.CertDomains(); len(names) > 0 {
		return names[0]
	}
	return ""
}

func (n *Node) Address() netip.Addr {
	ip, _ := n.srv.TailscaleIPs()
	return ip
}

// Listen takes connections from the user's network, once the device is connected. It is no port of this computer: the
// library has a network of its own.
func (n *Node) Listen(addr string) (net.Listener, error) {
	// The first time, this takes back what an earlier run that was cut off has left open to the internet.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := n.srv.Up(ctx); err != nil {
		return nil, err
	}
	return n.srv.Listen("tcp", addr)
}

// ErrNoPublic: the user's network does not allow it, or not yet.
var ErrNoPublic = errors.New("Funnel is not available")

// ListenPublic takes connections from the internet, through Tailscale's Funnel. The TLS ends here, in this process.
func (n *Node) ListenPublic(addr string) (net.Listener, error) {
	ln, err := n.srv.ListenFunnel("tcp", addr, tsnet.FunnelOnly())
	if err != nil {
		return nil, errors.Join(ErrNoPublic, err)
	}
	return ln, nil
}

// Own says who c is from, when that is a device of the same user as this one: none that was shared with them, none of
// another member of the network, and none that belongs to nobody (tagged).
func (n *Node) Own(c net.Conn) (netip.AddrPort, bool) {
	from, err := netip.ParseAddrPort(c.RemoteAddr().String())
	if err != nil {
		return netip.AddrPort{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := n.lc.StatusWithoutPeers(ctx)
	if err != nil || st.Self == nil {
		return netip.AddrPort{}, false
	}
	who, err := n.lc.WhoIs(ctx, from.String())
	if err != nil {
		return netip.AddrPort{}, false
	}
	return from, sameUser(st.Self.UserID, st.Self.IsTagged(), who)
}

func sameUser(self tailcfg.UserID, tagged bool, who *apitype.WhoIsResponse) bool {
	return !tagged && self != 0 && who != nil && who.Node != nil && !who.Node.IsTagged() && who.Node.Sharer == 0 &&
		!(who.Node.Hostinfo.Valid() && who.Node.Hostinfo.ShareeNode()) && who.Node.User == self
}

// Visitor says from which address c has come to Funnel; false for anything else.
func Visitor(c net.Conn) (netip.AddrPort, bool) {
	t, ok := c.(*tls.Conn)
	if !ok {
		return netip.AddrPort{}, false
	}
	f, ok := t.NetConn().(*ipn.FunnelConn)
	if !ok {
		return netip.AddrPort{}, false
	}
	return f.Src, f.Src.IsValid()
}
