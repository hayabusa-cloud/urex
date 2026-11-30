// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Command native-framed exchanges an empty and a 16 KiB BinaryStream message,
// then half-closes output while continuing to consume input.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"time"

	"code.hybscloud.com/urex"
)

type local struct{ sent int }

func main() {
	listen := flag.String("listen", "127.0.0.1:9000", "listen address")
	connect := flag.String("connect", "", "dial this address instead of listening")
	flag.Parse()
	if err := run(*listen, *connect); err != nil {
		log.Fatal(err)
	}
}

func run(listen, connect string) error {
	p, err := urex.NewPolicy(urex.PolicyOptions[local]{Residents: 1, Inbound: 1, Outbound: 1,
		Reservations: 3, ControlReservations: 1, Lifetime: 30 * time.Second,
		Budget:         urex.Resources{Bytes: 24584, Blocks: 3, Records: 1, Spans: 3, Requests: 4, Receipts: 1},
		ControlReserve: urex.Resources{Requests: 2}})
	if err != nil {
		return err
	}
	var rt *urex.Runtime
	var f *urex.Framed
	var endpoint urex.Endpoint
	var failure error
	fail := func(err error) {
		if failure == nil {
			failure = err
		}
		if rt != nil {
			rt.Stop()
		}
	}
	send := func(e urex.Endpoint, size int) {
		d, err := f.Borrow(e, size)
		if err != nil {
			fail(err)
			return
		}
		for segment := range 2 {
			for i := range d.Bytes(segment) {
				d.Bytes(segment)[i] = 'x'
			}
		}
		r, err := d.Commit(size)
		if err != nil {
			_ = d.Abort()
			fail(err)
			return
		}
		if _, err = f.TrySend(e, r); err != nil {
			_ = r.Return()
			fail(err)
		}
	}
	f, err = urex.NewFramed(urex.FramedOptions{Residents: 1, Blocks: 2, Records: 1,
		OnChunk: func(_ urex.Endpoint, c urex.InputChunk) {
			if c.End {
				fmt.Printf("received message length=%d\n", c.Length)
			}
		},
		OnReceipt: func(r urex.Receipt) {
			s, ok := r.Observe()
			if !ok || !s.Done || !s.Released {
				return
			}
			if err := r.Return(); err != nil {
				fail(err)
				return
			}
			if s.Err != nil {
				fail(s.Err)
				return
			}
			state, live := p.Local(endpoint)
			if !live {
				return
			}
			state.sent++
			if state.sent == 1 {
				send(endpoint, 16384)
			} else if err := f.End(endpoint, urex.Output); err != nil {
				fail(err)
			}
		}})
	if err != nil {
		return err
	}
	// A handler keeps the endpoint identity separately from its raw descriptor.
	h := new(urex.ServeMux)
	ready := func(conn urex.Conn) {
		endpoint, _ = rt.Endpoint(conn)
		send(endpoint, 0)
		// One record is already accepted; capacity pressure transfers nothing.
		if _, err := f.Borrow(endpoint, 1); !errors.Is(err, urex.ErrWouldBlock) {
			fail(fmt.Errorf("expected record pressure: %v", err))
		}
	}
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { ready(c) })
	h.OnConnect(func(_ context.Context, c urex.Conn) { ready(c) })
	h.OnClose(func(context.Context, int32) { rt.Stop() })
	h.OnError(func(_ context.Context, err error) { fail(err) })
	opts := urex.DefaultRuntimeOptions()
	opts.Policy, opts.Framed = p, f
	rt, err = urex.NewRuntime(h, opts)
	if err != nil {
		return err
	}
	defer rt.Stop()
	if connect != "" {
		_, err = rt.Connect("tcp4", connect)
	} else {
		err = rt.Listen("tcp4", listen)
	}
	if err != nil {
		return err
	}
	if err := rt.Run(context.Background()); err != nil {
		return err
	}
	if err := rt.Shutdown(); err != nil {
		return err
	}
	return failure
}
