// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed_test

import (
	"net"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/locus"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/interest"
	"code.hybscloud.com/urex/interest/framed"
)

func TestIndependentObserverCheckpoints(t *testing.T) {
	const limit = framed.HeaderSize + 3
	space, err := locus.New(locus.Config{Dimensions: 2, Entities: 1, Subscriptions: 2, Snapshots: 1, Writers: 2})
	if err != nil {
		t.Fatal(err)
	}
	region, _ := locus.Rect(-1, -1, 1, 1)
	inside, _ := locus.Point(0, 0)
	id, _, err := space.Insert(inside)
	if err != nil {
		t.Fatal(err)
	}

	type observer struct {
		link   *pendingConnection
		peer   *net.TCPConn
		source *singleEntitySource
		sender *framed.Sender
		view   *framed.Receiver
	}
	deliver := func(o *observer, frame framed.Fragment) {
		t.Helper()
		receipt := nextReceipt(t, o.sender)
		settle(t, o.link.runtime, receipt, framed.HeaderSize+len(frame.Data))
		consumePeerFrame(t, o.peer, o.view, frame)
	}
	base := interest.Position{Generation: 1, Revision: 1}
	var observers [2]observer
	var baselineSpatial locus.Version
	for i := range observers {
		o := &observers[i]
		o.link = connectPending(t, 1, limit, nil)
		o.peer = o.link.accept(t)
		// The second registration preserves the world at the first watch's version.
		o.source = &singleEntitySource{space: space, region: region, id: id, spatial: baselineSpatial, visible: true}
		o.source.setValueAt(base.Revision, []byte("old"))
		projection, err := interest.NewSender(o.source, 1, 2)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := projection.Close(); err != nil {
				t.Error(err)
			}
		})
		o.sender, err = framed.NewSender(projection, o.link.output, o.link.endpoint, limit, func(framed.Disclosure) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		o.view, err = framed.NewReceiver(1, 3)
		if err != nil {
			t.Fatal(err)
		}
		deliver(o, framed.Fragment{Kind: interest.Enter, Position: base, Key: 7, Observation: 1, Total: 3, Data: []byte("old")})
		if i == 0 {
			baselineSpatial = o.source.pin.Spatial
		}
		if baselineSpatial == 0 || o.source.pin != (interest.Cut{Revision: base.Revision, Spatial: baselineSpatial}) {
			t.Fatalf("observer %d pinned %+v at baseline", i, o.source.pin)
		}
		deliver(o, framed.Fragment{Kind: interest.Checkpoint, Position: base})
		checkOriginalObservation(t, o.view, base, true)
	}

	outside, _ := locus.Point(2, 0)
	moved, err := space.Replace(id, outside)
	if err != nil {
		t.Fatal(err)
	}
	next := interest.Position{Generation: 1, Revision: 2}
	leave := framed.Fragment{Kind: interest.Leave, Position: next, Key: 7, Observation: 1}
	marker := framed.Fragment{Kind: interest.Checkpoint, Position: next}
	for i := range observers {
		o := &observers[i]
		o.source.revision, o.source.spatial = next.Revision, moved
		deliver(o, leave)
		checkOriginalObservation(t, o.view, base, true)
	}

	// Both receivers have staged the same exit. Hold just one owner's output
	// record so its peer keeps the old view while the other publishes the exit.
	slow, fast := &observers[0], &observers[1]
	func() {
		held, err := slow.link.output.Borrow(slow.link.endpoint, limit)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := held.Abort(); err != nil {
				t.Error(err)
			}
		}()
		if r, err := nextFrameResult(t, slow.sender); r != (urex.Receipt{}) || err != iox.ErrWouldBlock {
			t.Fatalf("checkpoint with held record returned receipt %v, error %v", r, err)
		}
		deliver(fast, marker)
		checkOriginalObservation(t, fast.view, next, false)
		checkOriginalObservation(t, slow.view, base, true)
		if slow.source.pin != (interest.Cut{Revision: next.Revision, Spatial: moved}) || fast.source.pin != (interest.Cut{}) {
			t.Fatalf("after fast checkpoint: slow pin %+v, fast pin %+v", slow.source.pin, fast.source.pin)
		}
	}()
	deliver(slow, marker)
	checkOriginalObservation(t, slow.view, next, false)
	checkOriginalObservation(t, fast.view, next, false)
	if slow.source.pin != (interest.Cut{}) {
		t.Fatalf("retried checkpoint retained %+v", slow.source.pin)
	}
}
