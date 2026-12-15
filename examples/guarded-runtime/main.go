//go:build linux

package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/tempo"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

var listen = flag.String("listen", "", "serve one guarded TCP reply at this address")

func guardedHandler() urex.Handler {
	contexts := urex.NewConnContextMap()
	alive := urex.RequireConnExpr("alive", urex.IsAliveExpr())
	return urex.Apply(
		urex.DiscardHandler{},
		urex.WithConnContext(contexts),
		urex.GuardExprMiddleware(nil, contexts, alive),
	)
}

func main() {
	flag.Parse()
	handler := guardedHandler()
	if *listen != "" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := serve(ctx, handler, *listen); err != nil {
			log.Fatal(err)
		}
	}
}

type peerServer struct {
	rt     *urex.Runtime
	policy *urex.Policy[bool]
	writer replyWriter
	input  requestHistory
	reply  wireReply
}

// This service owns one connection and one output record.
func newPeerServer(handler urex.Handler) (*peerServer, error) {
	s := &peerServer{input: tempo.Both(requestPrefix{}, inputEnded(false))}
	policy, err := urex.NewPolicy(urex.PolicyOptions[bool]{
		Residents: 1, Inbound: 1, Outbound: 1, Reservations: 6, ControlReservations: 1,
		Budget:         urex.Resources{Bytes: 3 * 8192, Blocks: 3, Records: 2, Spans: 4, Requests: 4, Receipts: 2},
		ControlReserve: urex.Resources{Requests: 2},
		Filter:         func(urex.Admission) bool { return s.writer.endpoint == (urex.Endpoint{}) },
		Initialize:     func(grant *bool, _ urex.Admission) error { *grant = true; return nil },
	})
	if err != nil {
		return nil, err
	}
	s.policy = policy
	s.writer.stream, err = urex.NewByteStream(urex.ByteStreamOptions{
		Residents: 1, Records: 1, Blocks: 1,
		OnOpen: func(e urex.Endpoint, _ urex.Admission) { s.writer.endpoint = e },
		OnData: func(_ urex.Endpoint, chunk urex.StreamChunk) { s.input = observeBytes(s.input, chunk.Bytes()) },
		OnEnd: func(_ urex.Endpoint, dir urex.Direction) {
			if dir == urex.Input {
				s.input = s.input.Step(inputEvent{end: true})
			}
		},
	})
	if err != nil {
		return nil, err
	}
	o := urex.DefaultRuntimeOptions()
	o.Policy, o.Stream = policy, s.writer.stream
	o.Options = []func(*uring.Options){func(r *uring.Options) { r.Entries, r.LockedBufferMem = uring.EntriesPico, 1<<18 }}
	s.rt, err = urex.NewRuntime(handler, o)
	return s, err
}

// A step returns WouldBlock while it needs another owner turn.
func (s *peerServer) drive(ctx context.Context, step func() error) error {
	var backoff iox.Backoff
	for ctx.Err() == nil {
		if err := step(); !iox.IsWouldBlock(err) {
			return err
		}
		switch err := s.rt.Poll(); {
		case err == nil:
			backoff.Reset()
		case iox.IsWouldBlock(err):
			backoff.Wait()
		default:
			return err
		}
	}
	return ctx.Err()
}

func (s *peerServer) read(ctx context.Context) (*pendingReply, error) {
	err := s.drive(ctx, func() error {
		if s.input.Observe().Right {
			return nil
		}
		if e := s.writer.endpoint; e != (urex.Endpoint{}) {
			if _, live := s.policy.Local(e); !live {
				return urex.ErrClosed
			}
		}
		return iox.ErrWouldBlock
	})
	if err != nil {
		return nil, err
	}
	return s.reply.prepareReply(s.input), nil
}

func (s *peerServer) admit(ctx context.Context, pending *pendingReply) (*urex.Receipt, error) {
	if pending == nil {
		return nil, nil
	}
	var receipt *urex.Receipt
	err := s.drive(ctx, func() error {
		var err error
		receipt, pending, err = s.writer.offer(s.policy, pending)
		return err
	})
	if pending != nil {
		pending.Discard()
	}
	return receipt, err
}

func (s *peerServer) finish(ctx context.Context, receipt *urex.Receipt) error {
	if receipt != nil {
		// The admission deadline cannot revoke a write already owned by the provider.
		var sendErr error
		err := s.drive(context.Background(), func() error {
			result, live := receipt.Observe()
			if !live {
				return urex.ErrClosed
			}
			if !result.Done || !result.Released {
				return iox.ErrWouldBlock
			}
			sendErr = result.Err
			if sendErr == nil && result.Written != 2 {
				sendErr = io.ErrShortWrite
			}
			return receipt.Return()
		})
		if err := errors.Join(sendErr, err); err != nil {
			return err
		}
	}
	if err := s.writer.stream.End(s.writer.endpoint, urex.Output); err != nil {
		return err
	}
	return s.drive(ctx, func() error {
		if s.policy.Stats().Residents == 0 {
			return nil
		}
		return iox.ErrWouldBlock
	})
}

func serve(ctx context.Context, handler urex.Handler, addr string) (err error) {
	s, err := newPeerServer(handler)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, s.rt.Shutdown()) }()
	if err = s.rt.Start(ctx); err != nil {
		return err
	}
	if err = s.rt.Listen("tcp4", addr); err != nil {
		return err
	}
	pending, err := s.read(ctx)
	if err != nil {
		return err
	}
	receipt, err := s.admit(ctx, pending)
	if err != nil {
		return err
	}
	return s.finish(ctx, receipt)
}
