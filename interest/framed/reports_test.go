// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed_test

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/interest"
	"code.hybscloud.com/urex/interest/framed"
)

func TestCheckpointReportAcrossResetAndReconnect(t *testing.T) {
	// This application's reply carries the published position. The receiving
	// Runtime supplies its endpoint separately when the reply arrives.
	type report struct {
		from urex.Endpoint
		interest.Position
	}
	var reports []report
	var body []byte
	link := connectPending(t, 1, framed.HeaderSize, func(e urex.Endpoint, c urex.InputChunk) {
		if c.Begin {
			body = body[:0]
		}
		body = append(body, c.Data...)
		if c.End {
			if len(body) != 16 {
				t.Fatalf("report has %d bytes", len(body))
			}
			reports = append(reports, report{e, interest.Position{
				Generation: binary.BigEndian.Uint64(body[:8]), Revision: binary.BigEndian.Uint64(body[8:]),
			}})
		}
	})
	reply := func(peer net.Conn, p interest.Position) report {
		t.Helper()
		var msg [17]byte
		msg[0] = 16 // BinaryStream length
		binary.BigEndian.PutUint64(msg[1:9], p.Generation)
		binary.BigEndian.PutUint64(msg[9:], p.Revision)
		want := len(reports) + 1
		if err := peer.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if n, err := peer.Write(msg[:]); err != nil || n != len(msg) {
			t.Fatalf("wrote %d report bytes: %v", n, err)
		}
		pollFor(t, link.runtime, func() bool { return len(reports) >= want })
		got := reports[want-1]
		if got.from != link.endpoint || got.Position != p {
			t.Fatalf("received report %+v, want %+v on the sending connection", got, p)
		}
		return got
	}
	open := func() (*interest.Sender, *framed.Sender, *framed.Receiver) {
		t.Helper()
		source, projection := newProjection(t)
		source.revision, source.visible = 7, false
		sender, err := framed.NewSender(projection, link.output, link.endpoint, framed.HeaderSize,
			func(framed.Disclosure) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		rx, err := framed.NewReceiver(1, 0)
		if err != nil {
			t.Fatal(err)
		}
		return projection, sender, rx
	}
	first := framed.Fragment{Kind: interest.Checkpoint, Position: interest.Position{Generation: 1, Revision: 7}}
	reset := framed.Fragment{Kind: interest.Reset, Position: interest.Position{Generation: 2}}
	second := framed.Fragment{Kind: interest.Checkpoint, Position: interest.Position{Generation: 2, Revision: 7}}
	peer := link.accept(t)
	projection, sender, rx := open()
	settle(t, link.runtime, nextReceipt(t, sender), framed.HeaderSize)
	projection.Reset()
	settle(t, link.runtime, nextReceipt(t, sender), framed.HeaderSize)
	settle(t, link.runtime, nextReceipt(t, sender), framed.HeaderSize)
	if rx.Position() != (interest.Position{Generation: 1}) || len(reports) != 0 {
		t.Fatalf("before peer read: position %+v, reports %v", rx.Position(), reports)
	}
	consumePeerFrame(t, peer, rx, first)
	saved := rx.Position()
	consumePeerFrame(t, peer, rx, reset)
	if saved != first.Position || rx.Position() != reset.Position {
		t.Fatalf("before and after reset: %+v, %+v", saved, rx.Position())
	}
	consumePeerFrame(t, peer, rx, second)
	if rx.Position() != second.Position {
		t.Fatalf("recovery published %+v", rx.Position())
	}
	current := reply(peer, rx.Position())
	old := reply(peer, saved)
	if old.Generation == current.Generation || old.Revision != current.Revision {
		t.Fatalf("reports of the repeated revision: %+v, %+v", old, current)
	}

	if err := link.output.Abort(link.endpoint); err != nil {
		t.Fatal(err)
	}
	pollFor(t, link.runtime, func() bool { return link.policy.Stats().Residents == 0 })
	if err := rx.Finish(); err != nil || rx.Position() != (interest.Position{}) {
		t.Fatalf("retired view %+v, error %v", rx.Position(), err)
	}
	link.connect(t)
	peer = link.accept(t)
	_, newSender, newRx := open()
	settle(t, link.runtime, nextReceipt(t, newSender), framed.HeaderSize)
	// An application can forward its saved report on the new connection
	// before consuming the first checkpoint there.
	replayed := reply(peer, saved)
	if replayed.from == old.from || replayed.Position != old.Position || newRx.Position().Revision != 0 {
		t.Fatalf("forwarded report %+v, old report %+v, replacement view %+v", replayed, old, newRx.Position())
	}
	consumePeerFrame(t, peer, newRx, first)
	fresh := reply(peer, newRx.Position())
	if fresh != replayed {
		t.Fatalf("forwarded and freshly issued reports differ: %+v, %+v", replayed, fresh)
	}
}

func TestCheckpointInterruptedBeforeTransmission(t *testing.T) {
	for _, tc := range []struct {
		name     string
		sendEdit bool
	}{{"queued_edit", false}, {"completed_edit", true}} {
		t.Run(tc.name, func(t *testing.T) {
			const limit = framed.HeaderSize + len("old")
			link := connectPending(t, 2, limit, nil)
			peer := link.accept(t)
			source, projection := newProjection(t)
			source.visible = false
			tx, err := framed.NewSender(projection, link.output, link.endpoint, limit,
				func(framed.Disclosure) bool { return true })
			if err != nil {
				t.Fatal(err)
			}
			rx, err := framed.NewReceiver(1, len(source.value))
			if err != nil {
				t.Fatal(err)
			}
			first := interest.Position{Generation: 1, Revision: 1}
			settle(t, link.runtime, nextReceipt(t, tx), framed.HeaderSize)
			consumePeerFrame(t, peer, rx, framed.Fragment{Kind: interest.Checkpoint, Position: first})

			source.revision, source.visible = 2, true
			edit := nextReceipt(t, tx)
			if tc.sendEdit {
				settle(t, link.runtime, edit, limit)
				consumePeerFrame(t, peer, rx, framed.Fragment{Kind: interest.Enter,
					Position: interest.Position{Generation: 1, Revision: 2},
					Key:      7, Observation: 1, Total: uint32(len(source.value)), Data: source.value})
			}
			// TrySend queues the marker. Abort before the next owner poll.
			marker := nextReceipt(t, tx)
			if err := link.output.Abort(link.endpoint); err != nil {
				t.Fatal(err)
			}
			returnUnsent := func(r urex.Receipt) {
				t.Helper()
				got, live := r.Observe()
				if !live || !got.Done || !got.Released || got.Written != 0 || got.Err != urex.ErrClosed {
					t.Fatalf("queued record after abort: live %t, result %+v", live, got)
				}
				if err := r.Return(); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.sendEdit {
				returnUnsent(edit)
			}
			returnUnsent(marker)
			pollFor(t, link.runtime, func() bool { return link.policy.Stats().Residents == 0 })
			if err := peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var next [1]byte
			if n, err := peer.Read(next[:]); n != 0 || err != io.EOF {
				t.Fatalf("peer read after final record: %d bytes, %v", n, err)
			}
			if _, _, visible := rx.Lookup(7); visible || rx.Position() != first {
				t.Fatalf("before Finish: published %+v, edit visible %t", rx.Position(), visible)
			}
			if err := rx.Finish(); err != nil || rx.Position() != (interest.Position{}) {
				t.Fatalf("after Finish: published %+v, error %v", rx.Position(), err)
			}
		})
	}
}

func TestPeerPublishesBeforeStoppedMarkerIsReleased(t *testing.T) {
	link := connectPending(t, 1, framed.HeaderSize, nil)
	peer := link.accept(t)
	source, projection := newProjection(t)
	source.visible = false
	tx, err := framed.NewSender(projection, link.output, link.endpoint, framed.HeaderSize,
		func(framed.Disclosure) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	rx, err := framed.NewReceiver(1, 0)
	if err != nil {
		t.Fatal(err)
	}
	marker := nextReceipt(t, tx)
	// The peer sends no input. Each poll posts one span after dispatching
	// completions. Flush it and wait for its CQE without reaping it.
	for _, span := range []string{"length header", "checkpoint payload"} {
		if err := link.runtime.Poll(); err != nil {
			t.Fatalf("posting %s: %v", span, err)
		}
		ring := link.runtime.Ring()
		deadline := time.Now().Add(5 * time.Second)
		for ring.CQPending() == 0 {
			if n, err := ring.WaitExtended(nil); err != nil || n != 0 {
				t.Fatalf("flushing %s: %d completions, %v", span, n, err)
			}
			if time.Now().After(deadline) {
				t.Fatalf("no completion for %s", span)
			}
		}
	}
	checkpoint := interest.Position{Generation: 1, Revision: 1}
	consumePeerFrame(t, peer, rx, framed.Fragment{Kind: interest.Checkpoint, Position: checkpoint})
	if rx.Position() != checkpoint {
		t.Fatalf("peer published %+v", rx.Position())
	}
	if err := link.output.Abort(link.endpoint); err != nil {
		t.Fatal(err)
	}
	got, live := marker.Observe()
	if !live || !got.Done || got.Released || got.Written != 0 || got.Err != urex.ErrClosed {
		t.Fatalf("before target dispatch: live %t, result %+v", live, got)
	}
	pollFor(t, link.runtime, func() bool {
		got, live = marker.Observe()
		return !live || got.Released
	})
	if !live || !got.Done || got.Err != urex.ErrClosed || got.Written != framed.HeaderSize {
		t.Fatalf("after target dispatch: live %t, result %+v", live, got)
	}
	if err := marker.Return(); err != nil {
		t.Fatal(err)
	}
}
