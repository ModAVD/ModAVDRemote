package node

import (
	"errors"
	"net"
	"net/netip"
	"syscall"
	_ "unsafe" // for go:linkname
)

// For the protocol between Tailscale devices (PeerAPI) the library also opens a TCP port on every network card of the
// computer. It is of no use here: such connections come in through the library's own network. When the port cannot be opened
// the library goes on without, and that is what is made to happen: this variable, which it asks before it listens, is not
// exported, so it is reached by its name. Should a later version not have it any more, the program does not link, which is
// better than a port nobody knows of. noport_test.go checks that there is none.
//
//go:linkname initListenConfig tailscale.com/ipn/ipnlocal.initListenConfig
var initListenConfig func(config *net.ListenConfig, addr netip.Addr, tunIfIndex int) error

func init() {
	initListenConfig = func(config *net.ListenConfig, _ netip.Addr, _ int) error {
		config.Control = func(string, string, syscall.RawConn) error { return errors.New("no ports are opened on this computer") }
		return nil
	}
}
