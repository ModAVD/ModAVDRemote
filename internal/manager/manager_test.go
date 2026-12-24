package manager

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

type both struct {
	io.Reader
	io.Writer
	net.Conn
}

func (b both) Read(p []byte) (int, error)     { return b.Reader.Read(p) }
func (b both) Write(p []byte) (int, error)    { return b.Writer.Write(p) }
func (both) Close() error                     { return nil }
func (both) LocalAddr() net.Addr              { return pipeAddr{} }
func (both) RemoteAddr() net.Addr             { return pipeAddr{} }
func (both) SetDeadline(time.Time) error      { return nil }
func (both) SetReadDeadline(time.Time) error  { return nil }
func (both) SetWriteDeadline(time.Time) error { return nil }

type once struct {
	c    net.Conn
	wait chan struct{}
}

func (l *once) Accept() (net.Conn, error) {
	if c := l.c; c != nil {
		l.c = nil
		return c, nil
	}
	<-l.wait
	return nil, net.ErrClosed
}
func (l *once) Close() error   { return nil }
func (l *once) Addr() net.Addr { return pipeAddr{} }

// connect is a module at a manager that answers with h; leave is the manager's end.
func connect(t *testing.T, h http.HandlerFunc) (m *Manager, status *bytes.Buffer, leave func()) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var h2 http.Protocols
	h2.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: h, Protocols: &h2}
	wait := make(chan struct{})
	go srv.Serve(&once{both{Reader: outR, Writer: inW}, wait})
	leave = sync.OnceFunc(func() { inW.Close(); outR.Close(); close(wait); srv.Close() })
	t.Cleanup(leave)
	status = &bytes.Buffer{}
	m, err := Connect(t.Context(), inR, outW, status)
	if err != nil {
		t.Fatal(err)
	}
	return m, status, leave
}

// front serves the way on a port of this computer only, as the network would; every connection says it is from this address.
func front(t *testing.T, h http.Handler, from string) (url string) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go Serve(&Gate{Listener: ln, Admit: func(net.Conn) (netip.AddrPort, bool) { return netip.MustParseAddrPort(from), true }, Strangers: 100, Each: 100, Known: 100, KnownEach: 100}, h, time.Minute)
	return "http://" + ln.Addr().String()
}

func ask(t *testing.T, method, url, host string, change func(*http.Request)) (int, string) {
	t.Helper()
	r, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Host = host
	if change != nil {
		change(r)
	}
	res, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(data)
}

func TestHandOn(t *testing.T) {
	m, _, _ := connect(t, func(w http.ResponseWriter, r *http.Request) {
		data, _ := json.Marshal(map[string]any{"host": r.Host, "path": r.URL.String(), "header": r.Header})
		w.Write(data)
	})
	const host = "100.64.0.1:20080"
	url := front(t, m.Handler(Mesh, host, 10), "100.64.0.9:4711")
	code, body := ask(t, "GET", url+"/r/state?x=1", host, func(r *http.Request) {
		r.Header = http.Header{"Cookie": {"a=b"}, "Origin": {"http://" + host}, "X-Modavd": {"1"}, "User-Agent": {"phone"},
			// what would make it somebody else
			"Modavd-Way": {"public"}, "modavd-peer": {"1.1.1.1:1"}, "MODAVD-ELSE": {"x"}, "Connection": {"Modavd-Way, Modavd-Peer"}}
	})
	var got struct {
		Host, Path string
		Header     http.Header
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || code != 200 {
		t.Fatal(code, body)
	}
	if got.Host != host || got.Path != "/r/state?x=1" {
		t.Errorf("%+v", got)
	}
	for name, want := range map[string]string{"Modavd-Way": Mesh, "Modavd-Peer": "100.64.0.9:4711", "Cookie": "a=b", "Origin": "http://" + host, "X-Modavd": "1", "User-Agent": "phone", "Modavd-Else": ""} {
		if v := got.Header.Values(name); strings.Join(v, "|") != want {
			t.Errorf("%s: %q, want %q", name, v, want)
		}
	}
	for name, c := range map[string]struct{ method, host string }{"another name": {"GET", "evil.example"}, "a tunnel": {"CONNECT", host}, "DELETE": {"DELETE", host}} {
		if code, _ := ask(t, c.method, url, c.host, nil); code != 403 {
			t.Errorf("%s: %d", name, code)
		}
	}
}

// What the manager sends goes on at once, and a phone that takes nothing neither holds up the others nor lets much wait for it.
func TestStreams(t *testing.T) {
	var sent int64
	var mu sync.Mutex
	m, _, _ := connect(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/r/events" {
			io.WriteString(w, "one\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if r.URL.Path == "/r/instances/0/screen" {
			for {
				n, err := w.Write(make([]byte, 64<<10))
				if err != nil {
					return
				}
				mu.Lock()
				sent += int64(n)
				mu.Unlock()
			}
		}
	})
	ln, dial := memory()
	defer ln.Close()
	go Serve(ln, m.Handler(Mesh, "h", 10), time.Minute)
	slow := dial()
	defer slow.Close()
	io.WriteString(slow, "GET /r/instances/0/screen HTTP/1.1\r\nHost: h\r\n\r\n")
	before := int64(-1)
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		mu.Lock()
		now := sent
		mu.Unlock()
		if now == before && now > 0 {
			break
		}
		before = now
	}
	if before > 2*bufferEach {
		t.Errorf("%d bytes wait for a phone that takes nothing", before)
	}
	c := dial()
	defer c.Close()
	io.WriteString(c, "GET /r/events HTTP/1.1\r\nHost: h\r\n\r\n")
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(res.Body).ReadString('\n'); line != "one\n" {
		t.Fatalf("%q %v", line, err)
	}
}

type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	close func()
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *pipeListener) Close() error { l.close(); return nil }
func (*pipeListener) Addr() net.Addr { return pipeAddr{} }

// memory is a network without any buffers.
func memory() (net.Listener, func() net.Conn) {
	l := &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
	l.close = sync.OnceFunc(func() { close(l.done) })
	return l, func() net.Conn { a, b := net.Pipe(); l.conns <- b; return a }
}

// paired answers as the manager does: a cookie is a key.
func paired(w http.ResponseWriter, r *http.Request) {
	switch {
	case !strings.HasPrefix(r.URL.Path, "/r/"):
	case r.URL.Path == "/r/pair":
		io.ReadAll(r.Body)
		w.WriteHeader(http.StatusForbidden)
	case r.Header.Get("Cookie") == "":
		w.WriteHeader(http.StatusUnauthorized)
	case r.URL.Path == "/r/events":
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
}

// line is one connection of a phone, for requests one after the other.
type line struct {
	net.Conn
	r *bufio.Reader
}

func (l line) ask(t *testing.T, request string) int {
	t.Helper()
	l.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(l, strings.ReplaceAll(request, "\n", "\r\n")+"\r\n\r\n")
	res, err := http.ReadResponse(l.r, nil)
	if err != nil {
		return 0
	}
	if res.Header.Get("Transfer-Encoding") == "" && res.ContentLength >= 0 {
		io.Copy(io.Discard, res.Body)
	}
	return res.StatusCode
}

func (l line) open() bool {
	l.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	_, err := l.r.Peek(1)
	var late net.Error
	return err == nil || errors.As(err, &late) && late.Timeout()
}

const (
	state = "GET /r/state HTTP/1.1\nHost: h\nCookie: key"
	page  = "GET / HTTP/1.1\nHost: h"
)

// crowd is a way with these limits; from says which address the next connection comes from.
func crowd(t *testing.T, g *Gate, requests int, idle time.Duration) (dial func(from string) line) {
	t.Helper()
	m, _, _ := connect(t, paired)
	ln, open := memory()
	t.Cleanup(func() { ln.Close() })
	who := make(chan string, 1)
	g.Listener = ln
	g.Admit = func(net.Conn) (netip.AddrPort, bool) { return netip.MustParseAddrPort(<-who), true }
	go Serve(g, m.Handler(Public, "h", requests), idle)
	return func(from string) line {
		who <- from
		c := open()
		t.Cleanup(func() { c.Close() })
		return line{c, bufio.NewReader(c)}
	}
}

// However many strangers there are and whatever they keep open, a paired phone stays, and a new one gets in.
func TestStrangersMakeRoom(t *testing.T) {
	dial := crowd(t, &Gate{Strangers: 6, Each: 3, Known: 10, KnownEach: 10}, 10, time.Minute)
	phone := dial("9.9.9.9:1")
	if code := phone.ask(t, state); code != 200 {
		t.Fatal(code)
	}
	var idle []line
	for i := range 20 {
		c := dial(netip.AddrPortFrom(netip.AddrFrom4([4]byte{1, 1, 1, byte(i / 2)}), 1).String())
		if i%2 == 0 {
			c.ask(t, page)
		} else { // says that something comes, and sends nothing
			io.WriteString(c, "POST /r/pair HTTP/1.1\r\nHost: h\r\nContent-Length: 100\r\n\r\n{")
		}
		idle = append(idle, c)
	}
	if code := phone.ask(t, state); code != 200 {
		t.Errorf("the paired phone: %d", code)
	}
	if code := dial("8.8.8.8:1").ask(t, state); code != 200 {
		t.Errorf("another connection of a paired phone: %d", code)
	}
	if idle[0].open() || !idle[len(idle)-1].open() {
		t.Error("the oldest has to go, not the newest")
	}
	// one address alone only pushes itself out
	other := dial("2.2.2.2:1")
	for range 6 {
		dial("3.3.3.3:1")
	}
	if !other.open() {
		t.Error("one address has pushed out another")
	}
}

// A body that never comes does not keep its place for ever, on a connection nobody pushes out either.
func TestSlowBody(t *testing.T) {
	t.Parallel()
	dial := crowd(t, &Gate{Strangers: 10, Each: 10, Known: 10, KnownEach: 10}, 10, time.Minute)
	c := dial("1.1.1.1:1")
	began := time.Now()
	io.WriteString(c, "POST /r/pair HTTP/1.1\r\nHost: h\r\nContent-Length: 100\r\n\r\n{")
	c.SetDeadline(began.Add(bodyTime + 5*time.Second))
	for {
		if _, err := c.r.ReadByte(); err != nil {
			break
		}
	}
	if took := time.Since(began); took < bodyTime || took > bodyTime+4*time.Second {
		t.Errorf("over after %v", took)
	}
	if code := dial("1.1.1.1:2").ask(t, "GET /r/state HTTP/1.1\nHost: h\nContent-Length: 1\n\nx"); code != 400 {
		t.Errorf("a GET with a body: %d", code)
	}
}

func TestIdle(t *testing.T) {
	dial := crowd(t, &Gate{Strangers: 10, Each: 10, Known: 10, KnownEach: 10}, 10, 100*time.Millisecond)
	c := dial("1.1.1.1:1")
	c.ask(t, page)
	time.Sleep(500 * time.Millisecond)
	if c.open() {
		t.Error("it stays")
	}
}

// The requests of paired phones have a limit as well, for each way.
func TestTooMany(t *testing.T) {
	dial := crowd(t, &Gate{Strangers: 10, Each: 10, Known: 10, KnownEach: 10}, 2, time.Minute)
	for range 2 {
		c := dial("1.2.3.4:1")
		c.ask(t, state)
		io.WriteString(c, "GET /r/events HTTP/1.1\r\nHost: h\r\nCookie: key\r\n\r\n")
		if _, err := http.ReadResponse(c.r, nil); err != nil {
			t.Fatal(err)
		}
	}
	c := dial("1.2.3.4:1")
	if first, second := c.ask(t, state), c.ask(t, state); first != 200 || second != 503 {
		t.Errorf("%d %d", first, second)
	}
}

func TestSayAndGone(t *testing.T) {
	m, status, leave := connect(t, func(http.ResponseWriter, *http.Request) {})
	m.Say(Status{State: "starting"})
	m.Say(Status{State: "starting"})
	m.Say(Status{State: "ready", Ways: []Way{{Mesh, "http://a.b"}}, Public: true})
	want := `{"state":"starting"}` + "\n" + `{"state":"ready","ways":[{"kind":"mesh","url":"http://a.b"}],"public":true}` + "\n"
	if status.String() != want {
		t.Errorf("%q", status)
	}
	select {
	case <-m.Gone():
		t.Fatal("gone already")
	default:
	}
	leave() // without a single request before
	select {
	case <-m.Gone():
	case <-time.After(5 * time.Second):
		t.Fatal("it does not notice that the manager is gone")
	}
}

func TestGate(t *testing.T) {
	ln, dial := memory()
	who := make(chan string, 1)
	g := &Gate{Listener: ln, Strangers: 3, Each: 2, Known: 2, KnownEach: 2, Admit: func(net.Conn) (netip.AddrPort, bool) {
		a, err := netip.ParseAddrPort(<-who)
		return a, err == nil
	}}
	in := make(chan net.Conn, 10)
	go func() {
		for {
			c, err := g.Accept()
			if err != nil {
				return
			}
			in <- c
		}
	}()
	enter := func(from string) *guest {
		who <- from
		dial()
		c := (<-in).(*guest)
		if c.RemoteAddr().String() != from {
			t.Errorf("%s is called %s", from, c.RemoteAddr())
		}
		return c
	}
	here := func(c *guest) bool { g.mu.Lock(); defer g.mu.Unlock(); return g.guests[c] }
	who <- "nobody"
	refused := dial()
	if _, err := refused.Read(make([]byte, 1)); err == nil || len(in) > 0 {
		t.Fatal("nobody gets in")
	}
	a, b, c := enter("[2001:db8::1]:1"), enter("1.1.1.1:1"), enter("[2001:db8::2]:1")
	d := enter("[2001:db8::3]:1")                                                   // the third of one user
	eventually(t, func() bool { return !here(a) && here(b) && here(c) && here(d) }) // the oldest of the same user goes
	e := enter("2.2.2.2:1")
	eventually(t, func() bool { return !here(b) && here(c) && here(d) && here(e) }) // the oldest of all goes
	c.know()
	c.know()
	f, h := enter("3.3.3.3:1"), enter("4.4.4.4:1")
	eventually(t, func() bool { return here(c) && !here(d) && here(e) }) // one that is known stays
	e.know()
	f.know()
	eventually(t, func() bool { return !here(c) && here(e) && here(f) && here(h) }) // too many that are known: the oldest goes
	h.Close()
	h.Close()
	if here(h) {
		t.Fatal("it is still counted")
	}
	// one phone that opens more and more pushes out its own, not another's
	g.Known, g.KnownEach = 10, 2
	first := enter("2.2.2.2:2")
	first.know()
	enter("2.2.2.2:3").know()
	eventually(t, func() bool { return !here(e) && here(f) && here(first) })
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never")
		}
	}
}
