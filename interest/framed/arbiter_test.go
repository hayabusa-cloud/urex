// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed_test

import (
	"net"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/interest"
	"code.hybscloud.com/urex/interest/framed"
)

func TestArbiterIntermittentSharedRecord(t *testing.T) {
	const limit = framed.HeaderSize + 1
	var arbiter framed.Arbiter
	var senders [2]*framed.Sender
	var visits, slot int
	var receipt urex.Receipt
	var stepErr error
	driver, err := urex.NewDriver(urex.DriverOptions{Step: func(_ time.Time, stopping bool) urex.DriverState {
		if stopping {
			return urex.DriverState{Retired: true}
		}
		slot, receipt, stepErr = arbiter.Step(senders[:])
		visits++
		return urex.DriverState{}
	}})
	if err != nil {
		t.Fatal(err)
	}
	link := connectFramed(t, urex.FramedOptions{Residents: 2, Blocks: 1, Records: 1, MaxMessage: limit}, 1, driver)
	peers := [2]*net.TCPConn{link.accept(t)}
	endpoints := [2]urex.Endpoint{link.endpoint}
	link.connect(t)
	peers[1], endpoints[1] = link.accept(t), link.endpoint
	values := [2]string{"east", "west"}
	var views [2]*framed.Receiver
	var projections [2]*interest.Sender
	for i, value := range values {
		source, projection := newProjection(t)
		source.value = []byte(value)
		projections[i] = projection
		senders[i], err = framed.NewSender(projection, link.output, endpoints[i], limit, func(framed.Disclosure) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		views[i], err = framed.NewReceiver(1, len(value))
		if err != nil {
			t.Fatal(err)
		}
	}
	round := func() {
		t.Helper()
		before := visits
		if err := driver.Wake(); err != nil {
			t.Fatal(err)
		}
		pollFor(t, link.runtime, func() bool { return visits > before })
	}

	// Both projections must reach their first offer before the first credit.
	hold, err := link.policy.Reserve(endpoints[0], urex.Resources{Records: 1})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 32 {
		round()
		if slot != -1 || receipt != (urex.Receipt{}) {
			t.Fatalf("slot %d obtained a held record", slot)
		}
		if i > 0 && stepErr == iox.ErrWouldBlock {
			break
		}
		if stepErr != nil || i == 31 {
			t.Fatalf("preparing two offers after %d visits: %v", i+1, stepErr)
		}
	}
	if err := hold.Return(); err != nil {
		t.Fatal(err)
	}

	position := interest.Position{Generation: 1, Revision: 1}
	for offset := 0; offset <= len(values[0]); offset++ {
		for i, value := range values {
			round()
			if slot != i || receipt == (urex.Receipt{}) || stepErr != nil {
				t.Fatalf("offset %d: slot %d, want %d, receipt %v, error %v", offset, slot, i, receipt, stepErr)
			}
			owned := receipt
			// Leave the record charged for one extra driver visit on every
			// admission. A cursor advanced on each visit repeats one winner.
			round()
			if slot != -1 || receipt != (urex.Receipt{}) || stepErr != nil && stepErr != iox.ErrWouldBlock {
				t.Fatalf("held record: slot %d, receipt %v, error %v", slot, receipt, stepErr)
			}
			if offset < len(value)-1 && stepErr != iox.ErrWouldBlock {
				t.Fatalf("offset %d: two pinned offers reported progress without credit", offset)
			}
			frame := framed.Fragment{Kind: interest.Checkpoint, Position: position}
			if offset < len(value) {
				frame = framed.Fragment{Kind: interest.Enter, Position: position, Key: 7, Observation: 1,
					Offset: uint32(offset), Total: uint32(len(value)), Data: []byte(value[offset : offset+1])}
			}
			settle(t, link.runtime, owned, framed.HeaderSize+len(frame.Data))
			consumePeerFrame(t, peers[i], views[i], frame)
			_, got, published := views[i].Lookup(7)
			wantPublished := offset == len(value)
			if published != wantPublished || published && (string(got) != value || views[i].Position() != position) {
				t.Fatalf("peer %d at offset %d: visible %t, value %q, position %+v", i, offset, published, got, views[i].Position())
			}
		}
	}

	// Slot zero has no successor cut. A terminal error still names slot one.
	if err := projections[1].Close(); err != nil {
		t.Fatal(err)
	}
	round()
	if slot != 1 || stepErr != interest.ErrClosed || receipt != (urex.Receipt{}) {
		t.Fatalf("closed sender: slot %d, receipt %v, error %v", slot, receipt, stepErr)
	}
	senders[1] = nil
	round()
	if slot != -1 || stepErr != iox.ErrWouldBlock || receipt != (urex.Receipt{}) {
		t.Fatalf("idle roster: slot %d, receipt %v, error %v", slot, receipt, stepErr)
	}
}

func TestArbiterServiceThroughCheckpoint(t *testing.T) {
	const limit = framed.HeaderSize + 1
	link := connectFramed(t, urex.FramedOptions{Residents: 2, Blocks: 1, Records: 1, MaxMessage: limit}, 1, nil)
	var senders [2]*framed.Sender
	var sources [2]*singleEntitySource
	var peers [2]*net.TCPConn
	for i := range senders {
		if i != 0 {
			link.connect(t)
		}
		peers[i] = link.accept(t)
		source, projection := newProjection(t)
		sender, err := framed.NewSender(projection, link.output, link.endpoint, limit, func(framed.Disclosure) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		sources[i], senders[i] = source, sender
	}
	// Slot zero always has another fragment ready. Slot one starts its
	// measured cut with an existing peer observation.
	before := interest.Position{Generation: 1, Revision: 1}
	sources[0].value = []byte("abcdefgh")
	competingView, err := framed.NewReceiver(1, len(sources[0].value))
	if err != nil {
		t.Fatal(err)
	}
	offset := 0
	consumeCompetitor := func(r urex.Receipt) {
		t.Helper()
		settle(t, link.runtime, r, limit)
		data := sources[0].value
		consumePeerFrame(t, peers[0], competingView, framed.Fragment{Kind: interest.Enter, Position: before,
			Key: 7, Observation: 1, Offset: uint32(offset), Total: uint32(len(data)), Data: data[offset : offset+1]})
		offset++
	}
	consumeCompetitor(nextReceipt(t, senders[0]))
	sources[1].value = []byte("x")
	view, err := framed.NewReceiver(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	receive := func(r urex.Receipt, f framed.Fragment) {
		t.Helper()
		settle(t, link.runtime, r, framed.HeaderSize+len(f.Data))
		consumePeerFrame(t, peers[1], view, f)
	}
	receive(nextReceipt(t, senders[1]), framed.Fragment{Kind: interest.Enter, Position: before,
		Key: 7, Observation: 1, Total: 1, Data: []byte("x")})
	after := interest.Position{Generation: 1, Revision: 2}
	cut := interest.Cut{Revision: after.Revision, Spatial: sources[1].pin.Spatial}
	receive(nextReceipt(t, senders[1]), framed.Fragment{Kind: interest.Checkpoint, Position: before})

	sources[1].setValueAt(after.Revision, []byte("yz"))
	var arbiter framed.Arbiter
	// Slot zero also sends while slot one acquires the cut and captures
	// its entity. The same ordered identity needs no departure visit.
	frames := [...]framed.Fragment{
		{Kind: interest.Update, Position: after, Key: 7, Observation: 1, Total: 2, Data: []byte("y")},
		{Kind: interest.Update, Position: after, Key: 7, Observation: 1, Offset: 1, Total: 2, Data: []byte("z")},
		{Kind: interest.Checkpoint, Position: after},
	}
	delivered := 0
	for visit, want := range [...]int{0, 0, 0, 1, 0, 1, 0, 1} {
		slot, r, err := arbiter.Step(senders[:])
		if err != nil || slot != want || r == (urex.Receipt{}) {
			t.Fatalf("visit %d: slot %d, want %d, receipt %v, error %v", visit+1, slot, want, r, err)
		}
		wantPin := cut
		if visit == 0 || (slot == 1 && frames[delivered].Kind == interest.Checkpoint) {
			wantPin = interest.Cut{}
		}
		if sources[1].pin != wantPin || view.Position() != before {
			t.Fatalf("at admission on visit %d: source pin %+v, peer at %+v", visit+1, sources[1].pin, view.Position())
		}
		if slot == 0 {
			consumeCompetitor(r)
		} else {
			receive(r, frames[delivered])
			delivered++
		}
		wantPos, wantValue := before, "x"
		if delivered == len(frames) {
			wantPos, wantValue = after, "yz"
		}
		_, b, ok := view.Lookup(7)
		if view.Position() != wantPos || !ok || string(b) != wantValue {
			t.Fatalf("after consuming visit %d: peer at %+v with %q", visit+1, view.Position(), b)
		}
	}
}

func TestArbiterPassesBlockedEndpoint(t *testing.T) {
	const limit = framed.HeaderSize + 1
	link := connectFramed(t, urex.FramedOptions{Residents: 2, Blocks: 1, Records: 1, MaxMessage: limit}, 2, nil)
	var senders [3]*framed.Sender // Slot one is vacant.
	first := link.endpoint
	for _, slot := range []int{0, 2} {
		if slot == 2 {
			link.connect(t)
		}
		link.accept(t)
		_, projection := newProjection(t)
		var err error
		senders[slot], err = framed.NewSender(projection, link.output, link.endpoint, limit, func(framed.Disclosure) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
	}
	// Occupy the first endpoint's only local record. One shared credit is
	// still available to slot two.
	draft, err := link.output.Borrow(first, limit)
	if err != nil {
		t.Fatal(err)
	}
	var arbiter framed.Arbiter
	take := func(want int) urex.Receipt {
		t.Helper()
		for range 32 {
			slot, r, err := arbiter.Step(senders[:])
			if err == nil && slot == want && r != (urex.Receipt{}) {
				return r
			}
			if err != nil || slot != -1 || r != (urex.Receipt{}) {
				t.Fatalf("waiting for slot %d: slot %d, receipt %v, error %v", want, slot, r, err)
			}
		}
		t.Fatalf("slot %d never obtained the free record", want)
		return urex.Receipt{}
	}
	second := take(2)
	if err := draft.Abort(); err != nil {
		t.Fatal(err)
	}
	// Slot zero can admit a frame while slot two still owns its receipt.
	resumed := take(0)
	if slot, r, err := arbiter.Step(senders[:1]); slot != -1 || r != (urex.Receipt{}) || err != iox.ErrWouldBlock {
		t.Fatalf("shortened roster with its record held: slot %d, receipt %v, error %v", slot, r, err)
	}
	const runs = 64
	var reserved [runs + 1]framed.Arbiter // Include the AllocsPerRun warm-up.
	for i := range reserved {
		reserved[i].Grow(len(senders))
	}
	i := 0
	if allocs := testing.AllocsPerRun(runs, func() {
		a := &reserved[i]
		i++
		for _, size := range [...]int{1, len(senders), 0, len(senders)} {
			if slot, r, err := a.Step(senders[:size]); slot != -1 || r != (urex.Receipt{}) || err != iox.ErrWouldBlock {
				t.Fatalf("both records held, roster %d: slot %d, receipt %v, error %v", size, slot, r, err)
			}
		}
	}); allocs != 0 {
		t.Fatalf("allocations visiting a reserved roster: %g", allocs)
	}
	settle(t, link.runtime, resumed, limit)
	settle(t, link.runtime, second, limit)
}

func TestArbiterKeepsPriorityAcrossUnrelatedReceipt(t *testing.T) {
	const limit = framed.HeaderSize + 1
	var senders [3]*framed.Sender
	var arbiter framed.Arbiter
	arbiter.Grow(len(senders))
	var held int
	admit := func(want int) {
		t.Helper()
		slot, receipt, err := arbiter.Step(senders[:])
		if receipt != (urex.Receipt{}) {
			held++
		}
		if slot != want || receipt == (urex.Receipt{}) || err != nil {
			t.Fatalf("winner %d, want %d, receipt %v, error %v", slot, want, receipt, err)
		}
	}
	var resume, resumed, stopping bool
	driver, err := urex.NewDriver(urex.DriverOptions{
		Stop: func() { stopping = true },
		Step: func(_ time.Time, stop bool) urex.DriverState {
			if stop {
				return urex.DriverState{Retired: held == 0}
			}
			if resume && held == 0 {
				resume, resumed = false, true
				admit(1)
			}
			return urex.DriverState{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var completed, canceled int
	config := urex.FramedOptions{Residents: 3, Blocks: 1, Records: 1, MaxMessage: limit}
	config.OnReceipt = func(r urex.Receipt) {
		result, live := r.Observe()
		if !live || !result.Done {
			t.Fatalf("receipt notification: live %t, result %+v", live, result)
		}
		if !result.Released {
			return
		}
		if stopping {
			if result.Err != urex.ErrClosed {
				t.Fatalf("queued receipt at stop: %+v", result)
			}
			canceled++
		} else {
			if result.Err != nil || result.Written != limit {
				t.Fatalf("completed receipt: %+v", result)
			}
			completed++
		}
		if err := r.Return(); err != nil {
			t.Fatal(err)
		}
		held--
		if err := driver.Wake(); err != nil {
			t.Fatal(err)
		}
	}
	link := connectFramed(t, config, len(senders), driver)
	var endpoints [3]urex.Endpoint
	var drafts [3]urex.Draft
	for i := range senders {
		if i != 0 {
			link.connect(t)
		}
		link.accept(t)
		endpoints[i] = link.endpoint
		_, projection := newProjection(t)
		senders[i], err = framed.NewSender(projection, link.output, endpoints[i], limit, func(framed.Disclosure) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		drafts[i], err = link.output.Borrow(endpoints[i], limit)
		if err != nil {
			t.Fatal(err)
		}
	}
	// Reach the first fragment on all three senders with their records held.
	for i := range 32 {
		slot, r, err := arbiter.Step(senders[:])
		if err == iox.ErrWouldBlock && slot == -1 && r == (urex.Receipt{}) {
			break
		}
		if err != nil || slot != -1 || r != (urex.Receipt{}) || i == 31 {
			t.Fatalf("preparing offers: slot %d, receipt %v, error %v", slot, r, err)
		}
	}
	for _, d := range drafts {
		if err := d.Abort(); err != nil {
			t.Fatal(err)
		}
	}
	admit(0)
	// A's receipt occupies A's record. Hold B's record for this visit so
	// only C can admit. Then return both receipts before the decisive visit.
	pause, err := link.output.Borrow(endpoints[1], limit)
	if err != nil {
		t.Fatal(err)
	}
	admit(2)
	if err := pause.Abort(); err != nil {
		t.Fatal(err)
	}
	resume = true
	pollFor(t, link.runtime, func() bool { return resumed })
	if held != 1 || completed != 2 {
		t.Fatalf("after wake: held %d, completed %d", held, completed)
	}
	// The driver admitted B after the native pump. Shutdown owns the
	// stopping visits while OnReceipt returns B's still-queued record.
	if err := link.runtime.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if held != 0 || canceled != 1 {
		t.Fatalf("after shutdown: held %d, canceled %d", held, canceled)
	}
}
