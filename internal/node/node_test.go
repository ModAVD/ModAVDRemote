package node

import (
	"context"
	"io"
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/envknob"
	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

// The tests have a Tailscale of their own on 127.0.0.1: nothing here talks to the real one.
func TestMain(m *testing.M) {
	envknob.Setenv("TS_DEBUG_ALWAYS_USE_DERP", "1") // no UDP port on the network cards either
	netns.SetEnabled(false)
	os.Exit(m.Run())
}

func network(t *testing.T, sameUser bool) string {
	t.Helper()
	control := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"), MagicDNSDomain: "example.ts.net",
		DNSConfig: &tailcfg.DNSConfig{Proxied: true}, AllNodesSameUser: sameUser, Logf: logger.Discard}
	control.HTTPTestServer = httptest.NewUnstartedServer(control)
	control.HTTPTestServer.Start()
	t.Cleanup(control.HTTPTestServer.Close)
	return control.HTTPTestServer.URL
}

func join(t *testing.T, control, name string) *Node {
	t.Helper()
	return joinWith(t, control, name, t.TempDir())
}

func joinWith(t *testing.T, control, name, dir string) *Node {
	t.Helper()
	n, err := start(&tsnet.Server{Dir: dir, Hostname: name, ControlURL: control})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	n.Watch(ctx, func(s State, _ string) {
		if s == Running {
			cancel()
		}
	})
	if !n.Address().IsValid() {
		t.Fatalf("%s is not connected", name)
	}
	return n
}

func TestMesh(t *testing.T) {
	for _, same := range []bool{true, false} {
		t.Run(map[bool]string{true: "own", false: "another user's"}[same], func(t *testing.T) {
			t.Parallel()
			control := network(t, same)
			pc, phone := join(t, control, "pc"), join(t, control, "phone")
			ln, err := pc.Listen(":20080")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			go func() {
				c, err := phone.srv.Dial(ctx, "tcp", netip.AddrPortFrom(pc.Address(), 20080).String())
				if err == nil {
					io.WriteString(c, "hello")
					<-ctx.Done()
					c.Close()
				}
			}()
			c, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			from, ok := pc.Own(c)
			if ok != same || ok && from.Addr() != phone.Address() {
				t.Errorf("%v %v, the phone is %v", from, ok, phone.Address())
			}
			if _, ok := Visitor(c); ok {
				t.Error("taken for a visitor from the internet")
			}
			public, err := pc.ListenPublic(":443") // the network of the tests allows it
			if err != nil || pc.Name() != "pc.example.ts.net" {
				t.Fatal(pc.Name(), err)
			}
			defer public.Close()
			if ports := listening(t); len(ports) > 0 {
				t.Errorf("open to other computers: %v", ports)
			}
		})
	}
}

// A run that was cut off with the internet open leaves that in the folder. The next one, which may not have it, takes it back.
func TestLeftOpen(t *testing.T) {
	t.Parallel()
	control, dir := network(t, true), t.TempDir()
	first := joinWith(t, control, "pc", dir)
	if _, err := first.ListenPublic(":443"); err != nil {
		t.Fatal(err)
	}
	open := func(n *Node) bool {
		c, err := n.lc.GetServeConfig(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return c != nil && len(c.AllowFunnel) > 0
	}
	if !open(first) {
		t.Fatal("not open")
	}
	first.Close() // without closing the listener, as when the process is killed
	second := joinWith(t, control, "pc", dir)
	if !open(second) {
		t.Skip("the library forgets it by itself now")
	}
	ln, err := second.Listen(":20080")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if open(second) {
		t.Error("still open to the internet")
	}
}

func TestSameUser(t *testing.T) {
	const me = tailcfg.UserID(7)
	of := func(change func(*tailcfg.Node)) *apitype.WhoIsResponse {
		n := &tailcfg.Node{User: me}
		change(n)
		return &apitype.WhoIsResponse{Node: n}
	}
	mine := of(func(*tailcfg.Node) {})
	if !sameUser(me, false, mine) {
		t.Error("an own device is kept out")
	}
	for name, who := range map[string]*apitype.WhoIsResponse{
		"nobody":          nil,
		"no device":       {},
		"another user's":  of(func(n *tailcfg.Node) { n.User = 8 }),
		"tagged":          of(func(n *tailcfg.Node) { n.Tags = []string{"tag:server"} }),
		"shared with me":  of(func(n *tailcfg.Node) { n.Sharer = 8 }),
		"shared this one": of(func(n *tailcfg.Node) { n.Hostinfo = (&tailcfg.Hostinfo{ShareeNode: true}).View() }),
	} {
		if sameUser(me, false, who) {
			t.Errorf("%s gets in", name)
		}
	}
	if sameUser(me, true, mine) || sameUser(0, false, of(func(n *tailcfg.Node) { n.User = 0 })) {
		t.Error("a device without a user has no own devices")
	}
}

// listening are the TCP ports of this process that another computer could reach.
func listening(t *testing.T) (out []netip.AddrPort) {
	t.Helper()
	proc := windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")
	for _, family := range []uintptr{windows.AF_INET, windows.AF_INET6} {
		const ownerPidListener = 3
		size := uint32(1 << 20)
		buf := make([]byte, size)
		if r, _, _ := proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, family, ownerPidListener, 0); r != 0 {
			t.Fatalf("GetExtendedTcpTable: %d", r)
		}
		n := *(*uint32)(unsafe.Pointer(&buf[0]))
		row := func(length int, i uint32) []byte { at := 4 + int(i)*length; return buf[at : at+length] }
		u32 := func(b []byte, at int) uint32 { return *(*uint32)(unsafe.Pointer(&b[at])) }
		port := func(v uint32) uint16 { return uint16(v&0xff)<<8 | uint16(v>>8&0xff) }
		for i := range n {
			var at netip.AddrPort
			var pid uint32
			if family == windows.AF_INET {
				r := row(24, i) // state, local address, local port, remote address, remote port, process
				at, pid = netip.AddrPortFrom(netip.AddrFrom4([4]byte(r[4:8])), port(u32(r, 8))), u32(r, 20)
			} else {
				r := row(56, i) // local address, scope, port, remote address, scope, port, state, process
				at, pid = netip.AddrPortFrom(netip.AddrFrom16([16]byte(r[0:16])), port(u32(r, 20))), u32(r, 52)
			}
			if pid == windows.GetCurrentProcessId() && !at.Addr().IsLoopback() {
				out = append(out, at)
			}
		}
	}
	return out
}

// The check above would see one.
func TestListeningSees(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if initListenConfig == nil {
		t.Fatal("the library may open ports")
	}
	var lc net.ListenConfig
	if err := initListenConfig(&lc, netip.Addr{}, 0); err != nil {
		t.Fatal(err)
	}
	if l, err := lc.Listen(t.Context(), "tcp4", "127.0.0.1:0"); err == nil {
		l.Close()
		t.Fatal("a port was opened")
	}
}
