// Package manager is the module's side of what ModAVD's manager and a module agree on (interface version 1).
//
// The manager starts the module as "modavd-remote.exe serve --interface 1 [--public]". Standard input and output are one
// HTTP/2 connection without TLS on which the module is the client: every request of a phone goes there. On standard error
// the module says how it is, one JSON object a line. The end of standard input is the sign to end.
//
// Who may see or do what is decided by the manager alone. The module only says where a request came from.
package manager

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync"
	"time"
)

const (
	// Interface is the version of all this; Version is the module's own.
	Interface = 1
	Version   = "0.1.0"
	// Mark is how the manager knows the file without running it. It has to be in the program as it is here.
	Mark = "MODAVD-REMOTE-MODULE interface=1 version=" + Version + ";"

	wayHeader  = "Modavd-Way"
	peerHeader = "Modavd-Peer"

	// Mesh is a private network of the user's own devices, Public the internet.
	Mesh   = "mesh"
	Public = "public"
)

// Status is one line for the manager.
type Status struct {
	State  string `json:"state"`            // starting, ready or failed
	Reason string `json:"reason,omitempty"` // setup, expired, offline, in_use or no_public
	Ways   []Way  `json:"ways,omitempty"`
	Public bool   `json:"public,omitempty"` // the module's own settings allow Public
}

// Way is an address phones can use now: scheme and host, nothing behind it.
type Way struct {
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

// Manager is the connection to the manager that has started this process.
type Manager struct {
	conn *http.ClientConn
	gone chan struct{}

	mu     sync.Mutex
	status io.Writer
	last   string
}

// The most that waits for one phone that does not keep up, so that its picture is never seconds old; and enough for all of
// them together that one does not hold up the others.
const (
	bufferEach = 256 << 10
	maxStreams = 100 // what the manager takes

	bodyTime   = 10 * time.Second // for the few bytes a phone sends
	answerTime = 30 * time.Second // for a phone to take an answer that is no stream
)

// Connect speaks first: the manager answers on in as soon as it has seen it on out.
func Connect(ctx context.Context, in io.Reader, out io.Writer, status io.Writer) (*Manager, error) {
	m := &Manager{status: status, gone: make(chan struct{})}
	pipe := &pipes{in: in, out: out, gone: sync.OnceFunc(func() { close(m.gone) })}
	var h2 http.Protocols
	h2.SetUnencryptedHTTP2(true)
	t := &http.Transport{
		Protocols:          &h2,
		DisableCompression: true, // what the phone asks for goes through as it is
		DialContext:        func(context.Context, string, string) (net.Conn, error) { return pipe, nil },
		HTTP2:              &http.HTTP2Config{MaxReceiveBufferPerStream: bufferEach, MaxReceiveBufferPerConnection: maxStreams * bufferEach},
	}
	var err error
	m.conn, err = t.NewClientConn(ctx, "http", "manager:80")
	return m, err
}

// Gone is closed when the manager has ended the connection, or itself.
func (m *Manager) Gone() <-chan struct{} { return m.gone }

// Say tells the manager how the module is, when that is news.
func (m *Manager) Say(s Status) {
	data, err := json.Marshal(s)
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if string(data) != m.last {
		m.last = string(data)
		m.status.Write(append(data, '\n'))
	}
}

// Handler passes the requests that come in by this way on to the manager. host is what they have to be addressed to; at most
// max requests of paired phones are on their way at the same time, so that one way cannot take the place of the other. A
// stranger's connection has one at a time, and the Gate counts those.
//
// RemoteAddr of a request has to be the phone's, as far as it is known.
func (m *Manager) Handler(way, host string, max int) http.Handler {
	places := make(chan struct{}, max)
	proxy := &httputil.ReverseProxy{
		Transport:     m.conn,
		FlushInterval: -1, // the picture and the events are streams
		ErrorLog:      log.New(io.Discard, "", 0),
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", "manager"
			r.Out.Host = r.In.Host
			// set here, after everything the phone has sent under these names is gone
			r.Out.Header.Set(wayHeader, way)
			r.Out.Header.Set(peerHeader, r.In.RemoteAddr)
		},
		ModifyResponse: func(res *http.Response) error {
			if c := guestOf(res.Request.Context()); c != nil && pairedOnly(res) {
				c.know()
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) },
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method == http.MethodGet && r.ContentLength != 0 {
			w.WriteHeader(http.StatusBadRequest) // no page sends that
			return
		}
		if c := guestOf(r.Context()); c == nil || c.isKnown() {
			select {
			case places <- struct{}{}:
				defer func() { <-places }()
			default:
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		for name := range r.Header {
			if strings.HasPrefix(strings.ToLower(name), "modavd-") {
				delete(r.Header, name)
			}
		}
		// all but the two streams are short: who sends or takes nothing must not keep a place
		rc := http.NewResponseController(w)
		if r.ContentLength != 0 {
			rc.SetReadDeadline(time.Now().Add(bodyTime))
		}
		if !strings.HasSuffix(r.URL.Path, "/screen") && r.URL.Path != "/r/events" {
			rc.SetWriteDeadline(time.Now().Add(answerTime))
		}
		defer func() {
			// how a proxy ends an answer that broke off: the connection is closed, nothing is logged
			if p := recover(); p != nil && p != http.ErrAbortHandler {
				panic(p)
			} else if p != nil {
				panic(http.ErrAbortHandler)
			}
		}()
		proxy.ServeHTTP(w, r)
	})
}

// pairedOnly: only a phone with a key gets this answer.
func pairedOnly(res *http.Response) bool {
	path := res.Request.URL.Path
	return res.StatusCode == http.StatusOK && (path == "/r/state" || path == "/r/events" || strings.HasPrefix(path, "/r/instances/"))
}

// Serve answers on ln until it is closed; a connection may be idle for this long. It writes no log.
func Serve(ln net.Listener, h http.Handler, idle time.Duration) error {
	s := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       idle,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, guestKey{}, c)
		},
		MaxHeaderBytes:               16 << 10,
		DisableGeneralOptionsHandler: true,
		ErrorLog:                     log.New(io.Discard, "", 0),
	}
	defer s.Close()
	if err := s.Serve(ln); !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}

// pipes is standard input and output as a connection.
type pipes struct {
	in   io.Reader
	out  io.Writer
	gone func()
}

func (p *pipes) Read(b []byte) (int, error) {
	n, err := p.in.Read(b)
	if err != nil {
		p.gone()
	}
	return n, err
}

func (p *pipes) Write(b []byte) (int, error) {
	n, err := p.out.Write(b)
	if err != nil {
		p.gone()
	}
	return n, err
}

func (p *pipes) Close() error                     { p.gone(); return nil }
func (p *pipes) LocalAddr() net.Addr              { return pipeAddr{} }
func (p *pipes) RemoteAddr() net.Addr             { return pipeAddr{} }
func (p *pipes) SetDeadline(time.Time) error      { return nil }
func (p *pipes) SetReadDeadline(time.Time) error  { return nil }
func (p *pipes) SetWriteDeadline(time.Time) error { return nil }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "manager" }
