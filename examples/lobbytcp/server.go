// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Package lobbytcp binds the match protocol to one raw urex Runtime.
// The caller supplies authenticated identity and integrity for the connection.
package lobbytcp

import (
	"context"
	"time"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/iofd"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/dispatch"
	"code.hybscloud.com/urex/examples/match"
	"code.hybscloud.com/urex/lobby"
	"code.hybscloud.com/urex/lobby/bridge"
)

// Access runs on the loop owner. Identify returns zero for an unauthenticated
// connection. Permit reads the current grant for each request and reply offer.
// Keep these callbacks bounded and the grant stable through local admission.
type Access struct {
	Identify func(urex.ConnContext) lobby.Player
	Permit   func(lobby.Player, lobby.Session) bool
}

type binding struct {
	conn    urex.Conn
	session lobby.Session
	player  lobby.Player
}

// Server drives one origin. Start, Poll, Seal and Shutdown on the same goroutine.
type Server struct {
	rt     *urex.Runtime
	driver *urex.Driver
	h      *handler
}

type handler struct {
	urex.NoopHandler
	origin       *bridge.Origin
	access       Access
	protocol     *match.Protocol
	byConn       map[urex.Conn]binding
	bySession    map[lobby.Session]binding
	frame        [1 + match.ReplySize]byte
	send         func(urex.Conn, []byte) error
	closeConn    func(urex.Conn) error
	wake, sealed bool
	address      string
	listenErr    error
}

const recheck = 200 * time.Microsecond

// New provisions a raw server. Each reply fits in one logical send. The
// application session is retired when this binding loses its connection.
func New(o *bridge.Origin, access Access, options urex.RuntimeOptions) (*Server, error) {
	if o == nil || access.Identify == nil || access.Permit == nil || options.Framed != nil || options.Stream != nil ||
		options.MaxPendingSendBytes > 0 && options.MaxPendingSendBytes < 1+match.ReplySize {
		return nil, urex.ErrInvalidParam
	}
	protocol, err := match.New()
	if err != nil {
		return nil, err
	}
	h := &handler{origin: o, access: access, protocol: protocol, byConn: make(map[urex.Conn]binding, o.Capacity()), bySession: make(map[lobby.Session]binding, o.Capacity())}
	driver, err := urex.NewDriver(urex.DriverOptions{Step: h.step, Stop: o.Stop})
	if err != nil {
		return nil, err
	}
	options.ReadBufferSize = 4096
	limit := urex.AlignBufferSize(options.ReadBufferSize) + framer.MaxHeaderSize + match.MaxRequest
	graph := urex.Apply(h, driver.Middleware(), urex.WithConnContext(urex.NewConnContextMap()),
		urex.FramerMiddlewareWithLimit(limit, framer.WithReadTCP(), framer.WithReadLimit(match.MaxRequest)))
	rt, err := urex.NewRuntime(graph, options)
	if err != nil {
		return nil, err
	}
	h.send, h.closeConn = rt.Send, rt.Close
	return &Server{rt: rt, driver: driver, h: h}, nil
}

func (h *handler) HandleListen(_ context.Context, l urex.Listener) {
	fd := iofd.FD(l)
	sa, err := sock.GetSockname(&fd)
	if err != nil {
		h.listenErr = err
		return
	}
	h.address = sock.SockaddrToTCPAddr(sa).String()
}

// Start binds an IPv4 listener and returns the address including the assigned port.
// Shut down even on setup failure once New has succeeded.
func (s *Server) Start(ctx context.Context, address string) (string, error) {
	if err := s.rt.Start(ctx); err != nil {
		return "", err
	}
	if err := s.rt.Listen("tcp4", address); err != nil {
		return "", err
	}
	return s.h.address, s.h.listenErr
}

// Poll drives one loop round. Retry idle polls within the service interval.
func (s *Server) Poll() error {
	err := s.rt.Poll()
	if s.h.wake {
		s.h.wake = false
		if wake := s.driver.Wake(); wake != nil && err == nil {
			return wake
		}
	}
	return err
}

// Seal rejects new requests while accepted work finishes. Drive Poll until
// Pending clears or the caller's grace interval expires.
func (s *Server) Seal() { s.h.sealed = true; s.h.origin.Seal() }

// Pending reports command and retirement work, independent of network receipts.
func (s *Server) Pending() bool { return s.h.origin.Pending() }

// Shutdown retires all sessions, including pending claims. The other owner
// must keep servicing messages. Retry an incomplete drain on this owner.
func (s *Server) Shutdown() error { return s.rt.Shutdown() }

func (h *handler) HandleAccept(ctx context.Context, c urex.Conn, _ urex.Listener) {
	cc, ok := urex.ConnContextFrom(ctx)
	if !ok || h.sealed {
		h.closeConn(c)
		return
	}
	p := h.access.Identify(cc)
	session, err := h.origin.Claim(p)
	if err != nil {
		h.closeConn(c)
		return
	}
	b := binding{c, session, p}
	h.byConn[c], h.bySession[session] = b, b
	h.wake = true
}

func (h *handler) current(b binding) bool { return h.byConn[b.conn] == b && b.session.Generation != 0 }

func (h *handler) HandleData(_ context.Context, c urex.Conn, data []byte) {
	b, ok := h.byConn[c]
	if !ok {
		return
	}
	if h.sealed {
		return
	}
	grant := match.Access{Session: b.session, Allowed: h.access.Permit(b.player, b.session)}
	q, status := match.Decode(h.protocol, grant, data[:len(data):len(data)])
	if !h.current(b) {
		return
	}
	if status != dispatch.Hit || h.origin.Submit(b.session, q) != nil {
		// One outstanding exchange. On overload or a conflicting request this
		// binding ends the session instead of retaining a second reply.
		h.closeConn(c)
		return
	}
	h.wake = true
}

func (h *handler) HandleWritten(_ context.Context, c urex.Conn, _ int) {
	if _, ok := h.byConn[c]; ok && h.origin.Pending() {
		h.origin.Recheck()
		h.wake = true
	}
}

func (h *handler) FinalizeConn(c urex.Conn) {
	if b, ok := h.byConn[c]; ok {
		delete(h.byConn, c)
		delete(h.bySession, b.session)
		h.origin.Retire(b.session)
		h.wake = true
	}
}

func (h *handler) offer(d lobby.Decision) bool {
	b, ok := h.bySession[d.Session]
	if !ok {
		return true
	}
	allowed := h.access.Permit(b.player, b.session)
	if !h.current(b) {
		return true
	}
	if !allowed || d.Sequence == 0 && d.Result != lobby.OK {
		h.closeConn(b.conn)
		return true
	}
	// All replies use the short BinaryStream header. Send copies both parts.
	wire := match.Reply(d)
	h.frame[0] = match.ReplySize
	copy(h.frame[1:], wire[:])
	err := h.send(b.conn, h.frame[:])
	if !h.current(b) {
		return true
	}
	switch {
	case err == nil || iox.IsWouldBlock(err):
		return true
	case err == urex.ErrSendQueueFull:
		return false
	default:
		h.closeConn(b.conn)
		return true
	}
}

func (h *handler) step(now time.Time, stopping bool) urex.DriverState {
	h.origin.Step(h.offer)
	if stopping && h.origin.Settled() {
		return urex.DriverState{Retired: true}
	}
	if h.origin.Pending() {
		if h.origin.Runnable() {
			return urex.DriverState{Ready: true}
		}
		return urex.DriverState{Deadline: now.Add(recheck)}
	}
	return urex.DriverState{}
}
