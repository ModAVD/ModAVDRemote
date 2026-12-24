package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/ModAVD/ModAVDRemote/internal/manager"
	"github.com/ModAVD/ModAVDRemote/internal/node"
	"github.com/ModAVD/ModAVDRemote/internal/settings"
)

const (
	meshPort   = "20080"
	publicPort = "443"

	// The requests of all, strangers' connections and paired phones' requests, are less than the 100 the manager takes at the
	// same time, and the strangers' of one way not more than the 24 it has for them.
	meshStrangers, meshRequests     = 16, 28
	publicStrangers, publicRequests = 24, 28
	knownConns, knownEach           = 32, 16

	meshIdle, publicIdle = time.Minute, 15 * time.Second

	offlineAfter = 20 * time.Second // of trying to connect
	publicAgain  = time.Minute
)

// device is what serve needs of node.Node.
type device interface {
	Watch(ctx context.Context, f func(node.State, string)) error
	Address() netip.Addr
	Name() string
	Listen(addr string) (net.Listener, error)
	ListenPublic(addr string) (net.Listener, error)
	Own(net.Conn) (netip.AddrPort, bool)
	Close() error
}

// serve is the module as the manager runs it, until the manager ends it. public: the manager allows the internet.
func serve(dir settings.Dir, public bool, in io.Reader, out, status io.Writer) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := manager.Connect(ctx, in, out, status)
	if err != nil {
		return err
	}
	// There is nothing to do then but to say why, and to wait until the manager has had enough.
	fail := func(reason string, public bool) error {
		m.Say(manager.Status{State: "failed", Reason: reason, Public: public})
		<-m.Gone()
		return nil
	}
	set, err := dir.Load()
	if err != nil || !set.Ready {
		return fail("setup", set.Public)
	}
	unlock, err := dir.Lock()
	if errors.Is(err, settings.ErrInUse) {
		return fail("in_use", set.Public)
	} else if err != nil {
		return err
	}
	defer unlock()
	m.Say(manager.Status{State: "starting", Public: set.Public})
	n, err := node.Start(dir.Node(), set.Name)
	if err != nil {
		return err
	}
	defer n.Close()
	go func() {
		<-m.Gone()
		cancel()
	}()
	err = run(ctx, m, n, set.Public, set.Public && public, node.Visitor)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// run opens the ways while the device is connected. offers: the user has allowed the internet in the module; public: and in
// the manager as well.
func run(ctx context.Context, m *manager.Manager, n device, offers, public bool, visitor func(net.Conn) (netip.AddrPort, bool)) error {
	w := &ways{m: m, n: n, offers: offers, public: public, visitor: visitor}
	defer w.close()
	late := time.AfterFunc(offlineAfter, func() { w.say("failed", "offline") })
	defer late.Stop()
	was := node.Starting
	return n.Watch(ctx, func(now node.State, _ string) {
		if now == was && now != node.Running {
			return
		}
		was = now
		late.Stop()
		switch now {
		case node.Running:
			w.open(ctx)
		case node.NeedsLogin:
			w.close()
			w.say("failed", "expired")
		case node.Stopped:
			w.close()
			w.say("failed", "offline")
		default:
			w.say("starting", "")
			late.Reset(offlineAfter)
		}
	})
}

// ways are the addresses phones can use.
type ways struct {
	m              *manager.Manager
	n              device
	offers, public bool
	visitor        func(net.Conn) (netip.AddrPort, bool)

	mu     sync.Mutex
	url    string // of the private network, while that is open
	list   []manager.Way
	open_  []net.Listener
	round  int // of open and close: what an earlier one has begun does not count any more
	reason string
}

func (w *ways) say(state, reason string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tell(state, reason)
}

func (w *ways) tell(state, reason string) {
	s := manager.Status{State: state, Reason: reason, Public: w.offers}
	if state == "ready" {
		s.Ways = w.list
	}
	w.m.Say(s)
}

func (w *ways) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.shut()
}

func (w *ways) shut() {
	w.round++
	for _, ln := range w.open_ {
		ln.Close()
	}
	w.open_, w.list, w.url, w.reason = nil, nil, "", ""
}

// open is called when the device is connected, and again when it is so once more, perhaps with another address.
func (w *ways) open(ctx context.Context) {
	w.mu.Lock()
	defer w.mu.Unlock()
	host := net.JoinHostPort(w.n.Address().String(), meshPort)
	if w.url == "http://"+host {
		w.tell("ready", w.reason)
		return
	}
	w.shut()
	ln, err := w.n.Listen(":" + meshPort)
	if err != nil {
		w.tell("failed", "")
		return
	}
	w.url = "http://" + host
	w.add(manager.Mesh, w.url, host, meshRequests, meshIdle, &manager.Gate{Listener: ln, Admit: w.n.Own, Strangers: meshStrangers, Each: 8, Known: knownConns, KnownEach: knownEach})
	if w.public {
		w.reason = "no_public" // until it is there: the first certificate takes a while
		go w.openPublic(ctx, w.round)
	}
	w.tell("ready", "")
}

func (w *ways) add(kind, url, host string, requests int, idle time.Duration, ln net.Listener) {
	w.open_ = append(w.open_, ln)
	w.list = append(w.list, manager.Way{Kind: kind, URL: url})
	go manager.Serve(ln, w.m.Handler(kind, host, requests), idle)
}

// openPublic tries until the internet is there: the user may still be changing what their network allows.
func (w *ways) openPublic(ctx context.Context, round int) {
	for {
		ln, err := w.n.ListenPublic(":" + publicPort)
		w.mu.Lock()
		if w.round != round {
			w.mu.Unlock()
			if err == nil {
				ln.Close()
			}
			return
		}
		if name := w.n.Name(); err == nil && name != "" {
			w.reason = ""
			w.add(manager.Public, "https://"+name, name, publicRequests, publicIdle, &manager.Gate{Listener: ln, Admit: w.visitor, Strangers: publicStrangers, Each: 8, Known: knownConns, KnownEach: knownEach})
			w.tell("ready", "")
			w.mu.Unlock()
			return
		} else if err == nil {
			ln.Close()
		}
		w.tell("ready", "no_public")
		w.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(publicAgain):
		}
	}
}
