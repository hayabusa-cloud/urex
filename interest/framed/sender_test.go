// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed_test

import (
	"context"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/framer"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/locus"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/interest"
	"code.hybscloud.com/urex/interest/framed"
	"code.hybscloud.com/uring"
)

// The test publishes each successor only after the preceding cut is released.
type singleEntitySource struct {
	space                  *locus.Space
	region                 locus.Shape
	id                     locus.ID
	revision, valueVersion uint64
	spatial                locus.Version // Zero uses the watch or preceding cut's version.
	value                  []byte
	visible                bool
	pin                    interest.Cut
	cutIncludesEntity      bool
}

func (s *singleEntitySource) setValueAt(revision uint64, value []byte) {
	s.revision, s.valueVersion, s.value = revision, revision, value
}

func (s *singleEntitySource) cut(spatial locus.Version) interest.Cut {
	if s.spatial != 0 {
		spatial = s.spatial
	}
	return interest.Cut{Revision: s.revision, Spatial: spatial}
}

func (s *singleEntitySource) Open() (locus.Subscription, interest.Cut, error) {
	watch, err := s.space.Watch(s.region)
	if err != nil {
		return locus.Subscription{}, interest.Cut{}, err
	}
	s.pin = s.cut(watch.Version())
	return watch, s.pin, nil
}

func (s *singleEntitySource) Next(after interest.Cut) (interest.Cut, error) {
	if s.revision == after.Revision {
		return interest.Cut{}, iox.ErrWouldBlock
	}
	s.pin = s.cut(after.Spatial)
	return s.pin, nil
}

func (s *singleEntitySource) Value(c interest.Cut, id locus.ID) (interest.Value, bool) {
	if c != s.pin {
		panic("unpinned value lookup")
	}
	if id != s.id || !s.visible {
		return interest.Value{}, false
	}
	s.cutIncludesEntity = true
	return interest.Value{Key: 7, Version: s.valueVersion, Data: s.value}, true
}

func (s *singleEntitySource) Release(c interest.Cut) {
	if s.pin != c || c.Revision == 0 {
		panic("unpaired cut release")
	}
	s.pin = interest.Cut{}
	s.cutIncludesEntity = false
}

func pollFor(t *testing.T, rt *urex.Runtime, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("native completion deadline")
		}
		if err := rt.Poll(); err != nil && err != iox.ErrWouldBlock {
			t.Fatal(err)
		}
	}
}

func nextReceipt(t *testing.T, s *framed.Sender) urex.Receipt {
	t.Helper()
	r, err := nextFrameResult(t, s)
	if err != nil {
		t.Fatalf("while waiting for the next frame: %v", err)
	}
	return r
}

func nextFrameResult(t *testing.T, s *framed.Sender) (urex.Receipt, error) {
	t.Helper()
	for range 32 {
		r, err := s.Step()
		if r != (urex.Receipt{}) || err != nil {
			return r, err
		}
	}
	t.Fatal("no frame after 32 owner visits")
	return urex.Receipt{}, nil
}

func settle(t *testing.T, rt *urex.Runtime, r urex.Receipt, size int) {
	t.Helper()
	pollFor(t, rt, func() bool {
		result, live := r.Observe()
		if !live || result.Err != nil {
			t.Fatalf("receipt live %t, result %+v", live, result)
		}
		if result.Done && result.Released {
			if result.Written != size {
				t.Fatalf("wrote %d of %d bytes", result.Written, size)
			}
			return true
		}
		return false
	})
	if err := r.Return(); err != nil {
		t.Fatal(err)
	}
}

func consumePeerFrame(t *testing.T, peer net.Conn, rx *framed.Receiver, want framed.Fragment) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// Every message in this trace has the one-byte BinaryStream length prefix.
	var prefix [1]byte
	if _, err := io.ReadFull(peer, prefix[:]); err != nil {
		t.Fatal(err)
	}
	if n := int(prefix[0]); n != framed.HeaderSize+len(want.Data) {
		t.Fatalf("peer frame length %d, want %d", n, framed.HeaderSize+len(want.Data))
	}
	body := make([]byte, prefix[0])
	if _, err := io.ReadFull(peer, body); err != nil {
		t.Fatal(err)
	}
	got, err := framed.Decode(body)
	if err != nil || got.Kind != want.Kind || got.Position != want.Position || got.Offset != want.Offset ||
		got.Total != want.Total || got.Key != want.Key || got.Observation != want.Observation || string(got.Data) != string(want.Data) {
		t.Fatalf("peer frame %+v, error %v, want %+v", got, err, want)
	}
	if err := rx.Consume(framer.Chunk{Begin: true, End: true, Length: uint64(len(body)), Data: body}); err != nil {
		t.Fatal(err)
	}
}

type pendingConnection struct {
	runtime   *urex.Runtime
	output    *urex.Framed
	policy    *urex.Policy[int]
	endpoint  urex.Endpoint
	listener  *net.TCPListener
	connected bool
}

func connectPending(t *testing.T, records, limit int, onChunk func(urex.Endpoint, urex.InputChunk)) *pendingConnection {
	t.Helper()
	return connectFramed(t, urex.FramedOptions{Residents: 1, Blocks: records, Records: records, MaxMessage: limit, OnChunk: onChunk}, 8, nil)
}

func connectFramed(t *testing.T, config urex.FramedOptions, sharedRecords int, driver *urex.Driver) *pendingConnection {
	t.Helper()
	output, err := urex.NewFramed(config)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := urex.NewPolicy(urex.PolicyOptions[int]{Residents: config.Residents, Outbound: config.Residents,
		Reservations: 16, ControlReservations: config.Residents, Budget: urex.Resources{Bytes: 1 << 18, Blocks: 8, Records: sharedRecords, Spans: 16, Requests: 8 * config.Residents, Receipts: 8},
		ControlReserve: urex.Resources{Requests: 2 * config.Residents}})
	if err != nil {
		t.Fatal(err)
	}
	options := urex.DefaultRuntimeOptions()
	options.Policy, options.Framed = policy, output
	options.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries = uring.EntriesPico; o.LockedBufferMem = 1 << 18 }}
	mux := new(urex.ServeMux)
	c := new(pendingConnection)
	mux.OnConnect(func(context.Context, urex.Conn) { c.connected = true })
	var handler urex.Handler = mux
	if driver != nil {
		handler = driver.Middleware()(handler)
	}
	rt, err := urex.NewRuntime(handler, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	c.runtime, c.output, c.policy, c.listener = rt, output, policy, ln
	c.connect(t)
	return c
}

func (c *pendingConnection) connect(t *testing.T) {
	t.Helper()
	c.connected = false
	conn, err := c.runtime.Connect("tcp4", c.listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	endpoint, ok := c.runtime.Endpoint(conn)
	if !ok {
		t.Fatal("missing pending endpoint")
	}
	c.endpoint = endpoint
}

func (c *pendingConnection) accept(t *testing.T) *net.TCPConn {
	t.Helper()
	pollFor(t, c.runtime, func() bool { return c.connected })
	if err := c.listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer, err := c.listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return peer
}

func newProjection(t *testing.T) (*singleEntitySource, *interest.Sender) {
	t.Helper()
	space, err := locus.New(locus.Config{Dimensions: 2, Entities: 2, Subscriptions: 1, Snapshots: 1, Writers: 2})
	if err != nil {
		t.Fatal(err)
	}
	area, _ := locus.Rect(-1, -1, 1, 1)
	point, _ := locus.Point(0, 0)
	id, _, err := space.Insert(point)
	if err != nil {
		t.Fatal(err)
	}
	source := &singleEntitySource{space: space, region: area, id: id, visible: true}
	source.setValueAt(1, []byte("old"))
	projection, err := interest.NewSender(source, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := projection.Close(); err != nil {
			t.Error(err)
		}
	})
	return source, projection
}

func TestSenderResumesAtAdmittedOffset(t *testing.T) {
	const limit = framed.HeaderSize + 2
	for _, mode := range []string{"resume", "revoke", "reset", "pipeline"} {
		t.Run(mode, func(t *testing.T) {
			records := 1
			if mode == "pipeline" {
				records = 2
			}
			link := connectPending(t, records, limit, nil)
			rt := link.runtime
			source, projection := newProjection(t)
			var checks []framed.Disclosure
			s, err := framed.NewSender(projection, link.output, link.endpoint, limit, func(d framed.Disclosure) bool {
				checks = append(checks, d)
				return mode != "revoke" || d.Kind != interest.Update || d.Offset == 0
			})
			if err != nil {
				t.Fatal(err)
			}
			for range 32 {
				r, err := s.Step()
				if r != (urex.Receipt{}) || err != nil && err != iox.ErrWouldBlock {
					t.Fatalf("unconnected admission: receipt %v, error %v", r, err)
				}
				if len(checks) != 0 {
					break
				}
			}
			if len(checks) != 1 || checks[0].Endpoint != link.endpoint || checks[0].Entity != source.id ||
				checks[0].Identified || checks[0].Offset != 0 || checks[0].Length != 2 || checks[0].Total != 3 {
				t.Fatalf("first attempt before connection: %+v", checks)
			}
			peer := link.accept(t)
			rx, err := framed.NewReceiver(1, 4)
			if err != nil {
				t.Fatal(err)
			}
			old := interest.Position{Generation: 1, Revision: 1}
			next := interest.Position{Generation: 1, Revision: 2}
			piece := func(kind interest.Kind, pos interest.Position, offset, total uint32, data string) framed.Fragment {
				return framed.Fragment{Kind: kind, Position: pos, Key: 7, Observation: 1, Offset: offset, Total: total, Data: []byte(data)}
			}
			send := func(f framed.Fragment) {
				t.Helper()
				settle(t, rt, nextReceipt(t, s), framed.HeaderSize+len(f.Data))
				consumePeerFrame(t, peer, rx, f)
			}
			first := nextReceipt(t, s)
			if len(checks) != 2 || checks[1] != checks[0] {
				t.Fatalf("changed first fragment after connect: %+v", checks)
			}
			a, b := piece(interest.Enter, old, 0, 3, "ol"), piece(interest.Enter, old, 2, 3, "d")
			if mode == "pipeline" {
				second := nextReceipt(t, s)
				settle(t, rt, second, framed.HeaderSize+1)
				settle(t, rt, first, framed.HeaderSize+2)
				consumePeerFrame(t, peer, rx, a)
				consumePeerFrame(t, peer, rx, b)
			} else {
				if err := first.Return(); err != iox.ErrWouldBlock {
					t.Fatalf("return before native completion: %v", err)
				}
				if r, err := s.Step(); err != iox.ErrWouldBlock || r != (urex.Receipt{}) || len(checks) != 2 {
					t.Fatalf("second frame with the only record held: %v, %v, checks %d", r, err, len(checks))
				}
				settle(t, rt, first, framed.HeaderSize+2)
				consumePeerFrame(t, peer, rx, a)
				send(b)
			}
			if last := checks[len(checks)-1]; !last.Identified || last.Offset != 2 {
				t.Fatalf("entry suffix check: %+v", last)
			}
			send(framed.Fragment{Kind: interest.Checkpoint, Position: old})
			if _, data, ok := rx.Lookup(7); !ok || string(data) != "old" || source.pin != (interest.Cut{}) {
				t.Fatalf("baseline: value %q, pin %+v", data, source.pin)
			}
			source.setValueAt(2, []byte("abcd"))
			first = nextReceipt(t, s)
			if mode == "reset" {
				projection.Reset()
				if r, err := s.Step(); r != (urex.Receipt{}) || err != iox.ErrWouldBlock {
					t.Fatalf("reset while prefix receipt held: %v, %v", r, err)
				}
			}
			settle(t, rt, first, framed.HeaderSize+2)
			consumePeerFrame(t, peer, rx, piece(interest.Update, next, 0, 4, "ab"))
			if _, data, ok := rx.Lookup(7); !ok || string(data) != "old" || rx.Position() != old {
				t.Fatalf("partial update changed the published view: %q at %+v", data, rx.Position())
			}
			if mode == "revoke" {
				r, err := s.Step()
				last := checks[len(checks)-1]
				if r != (urex.Receipt{}) || err != nil || !last.Identified || last.Offset != 2 {
					t.Fatalf("denied suffix: %+v, receipt %v, error %v", last, r, err)
				}
			}
			if mode == "reset" || mode == "revoke" {
				if source.pin != (interest.Cut{}) {
					t.Fatalf("recovery kept the previous pin: %+v", source.pin)
				}
				source.revision, source.visible = 3, false
				send(framed.Fragment{Kind: interest.Reset, Position: interest.Position{Generation: 2}})
				if _, _, visible := rx.Lookup(7); visible {
					t.Fatal("reset left the previous checkpoint visible")
				}
				send(framed.Fragment{Kind: interest.Checkpoint, Position: interest.Position{Generation: 2, Revision: 3}})
			} else {
				send(piece(interest.Update, next, 2, 4, "cd"))
				send(framed.Fragment{Kind: interest.Checkpoint, Position: next})
				if _, data, ok := rx.Lookup(7); !ok || string(data) != "abcd" {
					t.Fatalf("resumed value %q", data)
				}
				next.Revision++
				source.setValueAt(3, nil)
				send(piece(interest.Update, next, 0, 0, ""))
				send(framed.Fragment{Kind: interest.Checkpoint, Position: next})
				if _, data, ok := rx.Lookup(7); !ok || len(data) != 0 {
					t.Fatalf("empty replacement visible %t, data %q", ok, data)
				}
			}
			if err := rx.Finish(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDisclosureDecisionAfterPrefix(t *testing.T) {
	const limit = framed.HeaderSize + 2
	for _, outcome := range []cove.Decision{cove.Permit, cove.Reject} {
		link := connectPending(t, 1, limit, nil)
		peer := link.accept(t)
		source, projection := newProjection(t)
		if _, err := framed.NewSender(projection, link.output, link.endpoint, limit, nil); err != interest.ErrInvalid {
			t.Fatalf("missing predicate: %v", err)
		}
		if _, err := framed.NewSenderWithDecision(projection, link.output, link.endpoint, limit, nil); err != interest.ErrInvalid {
			t.Fatalf("missing decision: %v", err)
		}
		var suffix framed.Disclosure
		var decision cove.Decision
		checks := 0
		tx, err := framed.NewSenderWithDecision(projection, link.output, link.endpoint, limit, func(d framed.Disclosure) cove.Decision {
			if d.Kind != interest.Enter || d.Offset == 0 {
				return cove.Permit
			}
			if checks != 0 && suffix != d {
				t.Fatalf("suffix changed from %+v to %+v", suffix, d)
			}
			suffix = d
			checks++
			return decision
		})
		if err != nil {
			t.Fatal(err)
		}
		rx, err := framed.NewReceiver(1, 3)
		if err != nil {
			t.Fatal(err)
		}
		send := func(f framed.Fragment) {
			t.Helper()
			settle(t, link.runtime, nextReceipt(t, tx), framed.HeaderSize+len(f.Data))
			consumePeerFrame(t, peer, rx, f)
		}
		pos := interest.Position{Generation: 1, Revision: 1}
		piece := framed.Fragment{Kind: interest.Enter, Position: pos, Key: 7, Observation: 1, Total: 3, Data: []byte("ol")}
		send(piece)
		for i, hold := range []cove.Decision{cove.Hold, 255} {
			decision = hold
			r, err := tx.Step()
			if r != (urex.Receipt{}) || err != iox.ErrWouldBlock || checks != i+1 || suffix.Offset != 2 ||
				source.pin.Revision != 1 || rx.Position().Revision != 0 {
				t.Fatalf("held suffix: receipt %v, error %v, checks %d, offset %d, pin %+v", r, err, checks, suffix.Offset, source.pin)
			}
		}
		decision = outcome
		if outcome == cove.Permit {
			piece.Offset, piece.Data = 2, []byte("d")
			send(piece)
			send(framed.Fragment{Kind: interest.Checkpoint, Position: pos})
			checkOriginalObservation(t, rx, pos, true)
		} else {
			send(framed.Fragment{Kind: interest.Reset, Position: interest.Position{Generation: 2}})
			checkOriginalObservation(t, rx, interest.Position{Generation: 2}, false)
		}
		if checks != 3 || source.pin != (interest.Cut{}) {
			t.Fatalf("final decision: %d checks, pin %+v", checks, source.pin)
		}
		if err := rx.Finish(); err != nil {
			t.Fatal(err)
		}
	}
}

func checkOriginalObservation(t *testing.T, rx *framed.Receiver, want interest.Position, visible bool) {
	t.Helper()
	obs, data, ok := rx.Lookup(7)
	if rx.Position() != want || ok != visible || ok && (obs != 1 || string(data) != "old") {
		t.Fatalf("peer at %+v has observation %d, value %q, present %t (want %+v, present %t)", rx.Position(), obs, data, ok, want, visible)
	}
}

func TestCheckpointGrantForCarriedValue(t *testing.T) {
	const limit = framed.HeaderSize + 3
	for _, when := range []string{"before admission", "after admission"} {
		t.Run(when, func(t *testing.T) {
			link := connectPending(t, 1, limit, nil)
			peer := link.accept(t)
			source, projection := newProjection(t)
			base := interest.Position{Generation: 1, Revision: 1}
			next := interest.Position{Generation: 1, Revision: 2}
			granted, markerChecks := true, 0
			s, err := framed.NewSender(projection, link.output, link.endpoint, limit, func(d framed.Disclosure) bool {
				if d.Position == next {
					want := framed.Disclosure{Endpoint: link.endpoint, Position: next, Spatial: source.pin.Spatial, Kind: interest.Checkpoint}
					if d != want || source.pin.Revision != next.Revision {
						t.Fatalf("successor offered %+v with pin %+v", d, source.pin)
					}
					markerChecks++
				}
				switch d.Kind {
				case interest.Reset:
					return true
				case interest.Checkpoint:
					return !source.cutIncludesEntity || granted
				default:
					return granted
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			rx, err := framed.NewReceiver(1, 3)
			if err != nil {
				t.Fatal(err)
			}
			apply := func(r urex.Receipt, f framed.Fragment) {
				t.Helper()
				settle(t, link.runtime, r, framed.HeaderSize+len(f.Data))
				consumePeerFrame(t, peer, rx, f)
			}
			apply(nextReceipt(t, s), framed.Fragment{Kind: interest.Enter, Position: base, Key: 7, Observation: 1, Total: 3, Data: source.value})
			baseline := nextReceipt(t, s)
			source.revision = next.Revision // Carry the same value and observation into this cut.
			// The baseline receipt holds the only record while the source projects the successor.
			for step := 0; ; step++ {
				if step == 32 {
					t.Fatal("successor never reached the held output record")
				}
				r, err := s.Step()
				if r != (urex.Receipt{}) || err != nil && err != iox.ErrWouldBlock {
					t.Fatalf("held record: receipt %v, error %v", r, err)
				}
				if err == iox.ErrWouldBlock {
					break
				}
			}
			if source.pin.Revision != next.Revision || !source.cutIncludesEntity || markerChecks != 0 {
				t.Fatalf("successor under pressure: pin %+v, member %t, marker checks %d", source.pin, source.cutIncludesEntity, markerChecks)
			}
			apply(baseline, framed.Fragment{Kind: interest.Checkpoint, Position: base})

			granted = when == "after admission"
			marker, err := s.Step()
			admitted := marker != (urex.Receipt{})
			if err != nil || admitted != granted || markerChecks != 1 || source.pin != (interest.Cut{}) {
				t.Fatalf("checkpoint decision: granted %t, admitted %t, error %v, checks %d, pin %+v", granted, admitted, err, markerChecks, source.pin)
			}
			checkOriginalObservation(t, rx, base, true)
			if admitted {
				granted = false
				projection.Reset()
				apply(marker, framed.Fragment{Kind: interest.Checkpoint, Position: next})
				checkOriginalObservation(t, rx, next, true)
			}

			source.revision, source.visible = 3, false
			reset := interest.Position{Generation: 2}
			apply(nextReceipt(t, s), framed.Fragment{Kind: interest.Reset, Position: reset})
			checkOriginalObservation(t, rx, reset, false)
			empty := interest.Position{Generation: 2, Revision: 3}
			apply(nextReceipt(t, s), framed.Fragment{Kind: interest.Checkpoint, Position: empty})
			checkOriginalObservation(t, rx, empty, false)
			if err := rx.Finish(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLeaveDisclosure(t *testing.T) {
	const limit = framed.HeaderSize + 3
	for _, tc := range []struct {
		name    string
		allowed interest.Kind
	}{
		{"named leave", interest.Leave},
		{"anonymous reset", interest.Reset},
		{"both denied", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			link := connectPending(t, 1, limit, nil)
			peer := link.accept(t)
			source, projection := newProjection(t)
			base := interest.Position{Generation: 1, Revision: 1}
			next := interest.Position{Generation: 1, Revision: 2}
			reset := interest.Position{Generation: 2}
			var checks []framed.Disclosure
			allowed := tc.allowed
			s, err := framed.NewSender(projection, link.output, link.endpoint, limit, func(d framed.Disclosure) bool {
				if source.visible {
					return true
				}
				checks = append(checks, d)
				if d.Kind == interest.Checkpoint {
					return !source.cutIncludesEntity
				}
				return d.Kind == allowed
			})
			if err != nil {
				t.Fatal(err)
			}
			rx, err := framed.NewReceiver(1, 3)
			if err != nil {
				t.Fatal(err)
			}
			receive := func(r urex.Receipt, f framed.Fragment) {
				t.Helper()
				settle(t, link.runtime, r, framed.HeaderSize+len(f.Data))
				consumePeerFrame(t, peer, rx, f)
			}
			receive(nextReceipt(t, s), framed.Fragment{Kind: interest.Enter, Position: base, Key: 7, Observation: 1, Total: 3, Data: source.value})
			spatial := source.pin.Spatial
			receive(nextReceipt(t, s), framed.Fragment{Kind: interest.Checkpoint, Position: base})
			source.revision, source.visible = next.Revision, false

			r, err := nextFrameResult(t, s)
			want := []framed.Disclosure{{Endpoint: link.endpoint, Position: next, Kind: interest.Leave,
				Entity: source.id, Spatial: spatial, Key: 7, Observation: 1, Identified: true}}
			if allowed != interest.Leave {
				want = append(want, framed.Disclosure{Endpoint: link.endpoint, Position: reset, Kind: interest.Reset})
			}
			if !slices.Equal(checks, want) {
				t.Fatalf("disclosure checks %+v, want %+v", checks, want)
			}
			if allowed != 0 {
				if err != nil || r == (urex.Receipt{}) {
					t.Fatalf("expected admitted frame: receipt %v, error %v", r, err)
				}
				if allowed == interest.Leave {
					receive(r, framed.Fragment{Kind: interest.Leave, Position: next, Key: 7, Observation: 1})
					checkOriginalObservation(t, rx, base, true)
				} else {
					receive(r, framed.Fragment{Kind: interest.Reset, Position: reset})
					checkOriginalObservation(t, rx, reset, false)
					next.Generation = reset.Generation
				}
				receive(nextReceipt(t, s), framed.Fragment{Kind: interest.Checkpoint, Position: next})
				if len(checks) != len(want)+1 || checks[len(want)].Kind != interest.Checkpoint || checks[len(want)].Position != next {
					t.Fatalf("empty checkpoint checks %+v", checks)
				}
				checkOriginalObservation(t, rx, next, false)
			} else {
				if err != interest.ErrDenied || r != (urex.Receipt{}) || source.pin != (interest.Cut{}) {
					t.Fatalf("denied reset: receipt %v, error %v, pin %+v", r, err, source.pin)
				}
				allowed = interest.Reset
				if r, err := s.Step(); r != (urex.Receipt{}) || err != interest.ErrDenied {
					t.Fatalf("retry after terminal denial: receipt %v, error %v", r, err)
				}
				if err := projection.Close(); err != nil {
					t.Fatal(err)
				}
				// Both refusals returned the only record. Closing the projection
				// still leaves that record available on the live endpoint.
				draft, err := link.output.Borrow(link.endpoint, limit)
				if err != nil {
					t.Fatal(err)
				}
				if err := draft.Abort(); err != nil {
					t.Fatal(err)
				}
				if err := link.output.Abort(link.endpoint); err != nil {
					t.Fatal(err)
				}
				pollFor(t, link.runtime, func() bool { return link.policy.Stats().Residents == 0 })
				var b [1]byte
				if err := peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
				if n, err := peer.Read(b[:]); n != 0 || err != io.EOF {
					t.Fatalf("expected EOF after baseline, read %d bytes with %v", n, err)
				}
				checkOriginalObservation(t, rx, base, true)
			}
			if err := rx.Finish(); err != nil {
				t.Fatal(err)
			}
			checkOriginalObservation(t, rx, interest.Position{}, false)
		})
	}
}
