package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ModAVD/ModAVDRemote/internal/manager"
	"github.com/ModAVD/ModAVDRemote/internal/node"
	"github.com/ModAVD/ModAVDRemote/internal/settings"
)

// pc is the manager's end of the pipes.
type pc struct {
	in     *io.PipeReader // the module's standard input
	out    *io.PipeWriter
	status *io.PipeWriter
	said   chan manager.Status
	leave  func()
}

type conn struct {
	net.Conn
	r io.Reader
	w io.Writer
}

func (c conn) Read(b []byte) (int, error)       { return c.r.Read(b) }
func (c conn) Write(b []byte) (int, error)      { return c.w.Write(b) }
func (c conn) Close() error                     { return nil }
func (c conn) RemoteAddr() net.Addr             { return &net.UnixAddr{} }
func (c conn) LocalAddr() net.Addr              { return &net.UnixAddr{} }
func (c conn) SetDeadline(time.Time) error      { return nil }
func (c conn) SetReadDeadline(time.Time) error  { return nil }
func (c conn) SetWriteDeadline(time.Time) error { return nil }

func newPC(t *testing.T) *pc {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	stR, stW := io.Pipe()
	p := &pc{in: inR, out: outW, status: stW, said: make(chan manager.Status, 100)}
	go func() {
		lines := bufio.NewScanner(stR)
		for lines.Scan() {
			var s manager.Status
			if json.Unmarshal(lines.Bytes(), &s) != nil {
				t.Errorf("said %q", lines.Text())
			}
			p.said <- s
		}
	}()
	var h2 http.Protocols
	h2.SetUnencryptedHTTP2(true)
	srv := &http.Server{Protocols: &h2, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Header.Get("Modavd-Way")+" "+r.Header.Get("Modavd-Peer")+" "+r.Host)
	})}
	ln := newMemory()
	go srv.Serve(ln)
	go func() { ln.conns <- conn{r: outR, w: inW} }()
	p.leave = sync.OnceFunc(func() { inW.Close(); outR.Close(); srv.Close() })
	t.Cleanup(p.leave)
	return p
}

func (p *pc) want(t *testing.T, want manager.Status) {
	t.Helper()
	select {
	case got := <-p.said:
		if got.State != want.State || got.Reason != want.Reason || got.Public != want.Public || !slices.Equal(got.Ways, want.Ways) {
			t.Fatalf("said %+v, want %+v", got, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("never said %+v", want)
	}
}

type memory struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newMemory() *memory { return &memory{conns: make(chan net.Conn), done: make(chan struct{})} }
func (l *memory) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *memory) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *memory) Addr() net.Addr { return &net.UnixAddr{} }

// fakeDevice is a node without any network.
type fakeDevice struct {
	states chan node.State
	ip     string
	mu     sync.Mutex
	deny   error
	open   map[string]*memory
}

func (d *fakeDevice) Watch(ctx context.Context, f func(node.State, string)) error {
	for {
		select {
		case s := <-d.states:
			f(s, "https://login.example/secret")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
func (d *fakeDevice) Address() netip.Addr { return netip.MustParseAddr(d.ip) }
func (d *fakeDevice) Name() string        { return "modavd.example.ts.net" }
func (d *fakeDevice) Close() error        { return nil }
func (d *fakeDevice) listen(addr string) (net.Listener, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := newMemory()
	d.open[addr] = l
	return l, nil
}
func (d *fakeDevice) Listen(addr string) (net.Listener, error) { return d.listen(addr) }
func (d *fakeDevice) ListenPublic(addr string) (net.Listener, error) {
	if d.deny != nil {
		return nil, d.deny
	}
	return d.listen(addr)
}
func (d *fakeDevice) Own(net.Conn) (netip.AddrPort, bool) {
	return netip.MustParseAddrPort("100.64.0.9:1"), true
}

func (d *fakeDevice) get(t *testing.T, port, host string) string {
	t.Helper()
	d.mu.Lock()
	l := d.open[port]
	d.mu.Unlock()
	a, b := net.Pipe()
	defer a.Close()
	select {
	case l.conns <- b:
	case <-l.done:
		return "closed"
	}
	a.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(a, "GET / HTTP/1.1\r\nHost: "+host+"\r\nConnection: close\r\n\r\n")
	res, err := http.ReadResponse(bufio.NewReader(a), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	return res.Status[:3] + " " + string(body)
}

func TestRun(t *testing.T) {
	p := newPC(t)
	m, err := manager.Connect(t.Context(), p.in, p.out, p.status)
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDevice{states: make(chan node.State), ip: "100.64.0.1", open: map[string]*memory{}}
	visitor := func(net.Conn) (netip.AddrPort, bool) { return netip.MustParseAddrPort("203.0.113.5:7"), true }
	ctx, cancel := context.WithCancel(t.Context())
	over := make(chan struct{})
	go func() { run(ctx, m, d, true, true, visitor); close(over) }()

	mesh, public := manager.Way{Kind: "mesh", URL: "http://100.64.0.1:20080"}, manager.Way{Kind: "public", URL: "https://modavd.example.ts.net"}
	d.states <- node.Running
	p.want(t, manager.Status{State: "ready", Ways: []manager.Way{mesh}, Public: true})
	p.want(t, manager.Status{State: "ready", Ways: []manager.Way{mesh, public}, Public: true})
	for _, c := range []struct{ port, host, want string }{
		{":20080", "100.64.0.1:20080", "200 mesh 100.64.0.9:1 100.64.0.1:20080"},
		{":443", "modavd.example.ts.net", "200 public 203.0.113.5:7 modavd.example.ts.net"},
		{":443", "100.64.0.1:20080", "403 "}, {":20080", "modavd.example.ts.net", "403 "},
	} {
		if got := d.get(t, c.port, c.host); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.port, c.host, got, c.want)
		}
	}
	d.states <- node.NeedsLogin
	p.want(t, manager.Status{State: "failed", Reason: "expired", Public: true})
	if got := d.get(t, ":20080", "100.64.0.1:20080"); got != "closed" {
		t.Errorf("still there: %q", got)
	}
	d.deny, d.ip = errors.New("not allowed"), "100.64.0.2"
	d.states <- node.Running
	mesh.URL = "http://100.64.0.2:20080"
	p.want(t, manager.Status{State: "ready", Ways: []manager.Way{mesh}, Public: true})
	p.want(t, manager.Status{State: "ready", Reason: "no_public", Ways: []manager.Way{mesh}, Public: true})
	cancel()
	<-over
	if got := d.get(t, ":20080", ""); got != "closed" {
		t.Errorf("still there: %q", got)
	}
}

// Without the manager's or the module's own permission nothing is asked for from the internet.
func TestNotPublic(t *testing.T) {
	p := newPC(t)
	m, err := manager.Connect(t.Context(), p.in, p.out, p.status)
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDevice{states: make(chan node.State), ip: "100.64.0.1", open: map[string]*memory{}}
	go run(t.Context(), m, d, true, false, nil)
	d.states <- node.Running
	p.want(t, manager.Status{State: "ready", Ways: []manager.Way{{Kind: "mesh", URL: "http://100.64.0.1:20080"}}, Public: true})
	d.states <- node.Running
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.open) != 1 {
		t.Errorf("%v", d.open)
	}
}

// What cannot run says why, and stays until the manager ends it.
func TestServeRefuses(t *testing.T) {
	dir := settings.Dir(t.TempDir())
	try := func(want manager.Status) {
		t.Helper()
		p := newPC(t)
		over := make(chan error, 1)
		go func() { over <- serve(dir, false, p.in, p.out, p.status) }()
		p.want(t, want)
		select {
		case err := <-over:
			t.Fatalf("it has ended by itself: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		p.leave()
		select {
		case err := <-over:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("it does not end with the manager")
		}
	}
	try(manager.Status{State: "failed", Reason: "setup"})
	if err := dir.Save(settings.Settings{Name: "modavd", Ready: true, Public: true}); err != nil {
		t.Fatal(err)
	}
	unlock, err := dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	try(manager.Status{State: "failed", Reason: "in_use", Public: true})
}

func TestCommands(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	for _, c := range []struct {
		args string
		want string // of the error
	}{
		{"public on", ""}, {"public off", ""}, {"public", "unknown"}, {"public yes", "unknown"}, {"status", ""}, {"status x", "unknown"}, {"version", ""}, {"nothing", "unknown"},
		{"serve", "interface 0"}, {"serve --interface 2", "interface 2"}, {"serve x", "unknown"}, {"login --name A_B", "a name has"}, {"logout", ""}, {"", ""},
	} {
		if err := command(strings.Fields(c.args)); (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.args, err, c.want)
		}
	}
}
