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

	"code.hybscloud.com/cove/expr"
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
// connection. Permit checks each resolved request (including copies), each
// held request before publication and each reply offer. Keep these callbacks
// bounded and the grant stable through local admission.
type Access struct {
	Identify func(urex.ConnContext) lobby.Player
	Permit   func(lobby.Player, lobby.Session) bool
}

// Pass only the authenticated identity to dispatch, by value across callbacks.
type principal struct {
	player  lobby.Player
	session lobby.Session
}

// A client can receive the first reply just after sending a retry. The next
// request can then reach us while that retry still holds the bridge credit.
type delivery struct {
	principal
	conn urex.Conn
	held uint32 // One-based index of the waiting successor, if any.
	sent uint64 // Decided reply transferred before the current retry.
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
	protocol     *dispatch.Table[principal, match.Body, lobby.Request]
	byConn       map[urex.Conn]uint32
	slots        []delivery
	waiting      []successor
	free         uint32
	frame        [1 + match.ReplySize]byte
	send         func(urex.Conn, []byte) error
	closeConn    func(urex.Conn) error
	wake, sealed bool
	deadline     time.Time
	address      string
	listenErr    error
}

const recheck = 200 * time.Microsecond

// New gives the server exclusive use of o. Each reply fits in one logical
// send. The application session retires when the binding loses its connection.
func New(o *bridge.Origin, access Access, options urex.RuntimeOptions) (*Server, error) {
	if o == nil || access.Identify == nil || access.Permit == nil || options.Framed != nil || options.Stream != nil ||
		options.MaxPendingSendBytes > 0 && options.MaxPendingSendBytes < 1+match.ReplySize {
		return nil, urex.ErrInvalidParam
	}
	h, err := newHandler(o, access)
	if err != nil {
		return nil, err
	}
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

func newHandler(o *bridge.Origin, access Access) (*handler, error) {
	h := &handler{
		origin: o, access: access,
		byConn:  make(map[urex.Conn]uint32, o.Capacity()),
		slots:   make([]delivery, o.Capacity()),
		waiting: make([]successor, o.Depth()),
	}
	protocol, err := match.NewGuarded(expr.Atom(h.permit))
	if err != nil {
		return nil, err
	}
	h.protocol = protocol
	for i := range h.waiting {
		h.releaseWait(uint32(i + 1))
	}
	return h, nil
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
		if wake := s.driver.Wake(); wake != nil && err == nil {
			return wake
		}
	}
	return err
}

// Seal closes ingress. A successor already waiting behind a replay may still
// need to enter the bridge. Shutdown stops the origin after the grace interval.
func (s *Server) Seal() { s.h.sealed = true }

// Pending reports command and retirement work, independent of network receipts.
func (s *Server) Pending() bool { return s.h.origin.Pending() }

// Shutdown closes admission immediately, even inside an access callback.
// Keep servicing the lobby and retry an incomplete drain on this owner.
func (s *Server) Shutdown() error {
	s.Seal()
	s.h.origin.Seal()
	return s.rt.Shutdown()
}

func (h *handler) HandleAccept(ctx context.Context, c urex.Conn, _ urex.Listener) {
	cc, ok := urex.ConnContextFrom(ctx)
	if !ok || h.sealed {
		h.closeConn(c)
		return
	}
	p := h.access.Identify(cc)
	if h.sealed {
		h.closeConn(c)
		return
	}
	session, err := h.origin.Claim(p)
	if err != nil {
		h.closeConn(c)
		return
	}
	h.bind(c, session, p)
	h.wake = true
}

func (h *handler) permit(p principal) bool {
	return h.access.Permit(p.player, p.session)
}

// The origin owns len(slots) consecutive slots. Their residues are distinct,
// but the same cell can serve many generations.
func (h *handler) index(s lobby.Session) uint32 {
	return s.Slot % uint32(len(h.slots))
}

func (h *handler) bind(c urex.Conn, s lobby.Session, player lobby.Player) {
	i := h.index(s)
	h.slots[i] = delivery{principal: principal{player: player, session: s}, conn: c}
	h.byConn[c] = i
}

func (h *handler) connection(c urex.Conn) *delivery {
	i, ok := h.byConn[c]
	if !ok {
		return nil
	}
	return &h.slots[i]
}

func (h *handler) lookup(s lobby.Session) *delivery {
	p := &h.slots[h.index(s)]
	if s.Generation == 0 || p.session != s {
		return nil
	}
	return p
}

func (h *handler) HandleData(_ context.Context, c urex.Conn, data []byte) {
	p := h.connection(c)
	if p == nil || h.sealed {
		return
	}
	who := p.principal
	q, status := match.Decode(h.protocol, who, data[:len(data):len(data)])
	// Permit can seal ingress or replace the session in the same cell.
	if h.sealed || p.session != who.session {
		return
	}
	if status != dispatch.Hit || !h.admit(p, q) {
		h.closeConn(c)
	}
}

func (h *handler) admit(p *delivery, q lobby.Request) bool {
	if p.held != 0 {
		return h.wait(p, &q)
	}
	published, err := h.origin.Publish(p.session, q)
	if err != nil {
		return err == bridge.ErrPending && h.wait(p, &q)
	}
	if !published {
		return true
	}
	if p.sent != q.Sequence {
		p.sent = 0
	}
	h.wake = true
	return true
}

func (h *handler) HandleWritten(_ context.Context, c urex.Conn, _ int) {
	if p := h.connection(c); p != nil && h.origin.Wake(p.session) {
		h.wake = true
	}
}

func (h *handler) FinalizeConn(c urex.Conn) {
	if p := h.connection(c); p != nil {
		s, held := p.session, p.held
		delete(h.byConn, c)
		*p = delivery{}
		if held != 0 {
			h.releaseWait(held)
		}
		h.origin.Retire(s)
		h.wake = true
	}
}

func (h *handler) sendReply(p *delivery, d lobby.Decision) bool {
	// All replies use the short BinaryStream header. Send copies both parts.
	wire := match.Reply(d)
	h.frame[0] = match.ReplySize
	copy(h.frame[1:], wire[:])
	err := h.send(p.conn, h.frame[:])
	if p.session != d.Session {
		return true
	}
	switch {
	case err == nil || iox.IsWouldBlock(err):
		if d.Decided {
			p.sent = d.Sequence
		}
		return true
	case err == urex.ErrSendQueueFull:
		return false
	default:
		h.closeConn(p.conn)
		return true
	}
}

func (h *handler) advance() bool {
	var resume lobby.Session
	var conn urex.Conn
	var next lobby.Request
	progress := h.origin.StepReady(func(d lobby.Decision) bool {
		p := h.lookup(d.Session)
		if p == nil {
			return true
		}
		allowed := h.permit(p.principal)
		if p.session != d.Session {
			return true
		}
		if !allowed || d.Sequence == 0 && d.Result != lobby.OK {
			h.closeConn(p.conn)
			return true
		}
		if p.held == 0 {
			return h.sendReply(p, d)
		}
		if d.Decided && d.Sequence == p.sent {
			// The successor supersedes this unsent copy of the first reply.
			resume, conn = d.Session, p.conn
			next = h.waiting[p.held-1].request(d.Sequence + 1)
			h.releaseWait(p.held)
			p.held, p.sent = 0, 0
		} else {
			h.closeConn(p.conn)
		}
		return true
	})
	if resume.Generation != 0 {
		// StepReady has returned the credit. No callback intervenes between
		// the grant check above and publication on this loop.
		if err := h.origin.Submit(resume, next); err != nil {
			h.closeConn(conn)
		}
	}
	return progress
}

func (h *handler) step(now time.Time, stopping bool) urex.DriverState {
	// Traffic on another connection must not postpone the fallback.
	if !h.deadline.IsZero() && !now.Before(h.deadline) {
		h.origin.Recheck()
		h.deadline = time.Time{}
	}
	progress := h.advance()
	// This step includes local notifications through the end of the offer.
	woke := h.wake
	h.wake = false
	if stopping && h.origin.Settled() {
		return urex.DriverState{Retired: true}
	}
	if h.origin.Pending() {
		ready := h.origin.Runnable()
		// A slow pass of refusals must finish before the timer can start
		// another. New work, returns and settlements can arm it sooner.
		if h.deadline.IsZero() && (!ready || woke || progress) {
			// The offer itself can outlast the interval.
			h.deadline = time.Now().Add(recheck)
		}
		if ready {
			return urex.DriverState{Ready: true}
		}
		return urex.DriverState{Deadline: h.deadline}
	}
	h.deadline = time.Time{}
	return urex.DriverState{}
}
