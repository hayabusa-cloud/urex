// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"bytes"
	"context"
	"runtime"
	"testing"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/iobuf"
	"code.hybscloud.com/uring"
)

func feedAssembly(t testing.TB, f *Framed, e Endpoint, data []byte, fragment int) {
	t.Helper()
	c := &f.conns[e.slot]
	for len(data) > 0 {
		buf, err := f.inputBuffer(c)
		if err != nil {
			t.Fatal(err)
		}
		n := min(len(data), len(buf), fragment)
		copy(buf, data[:n])
		c.receiving.phase = inputInFlight
		f.inputComplete(c, n)
		f.receive(context.Background(), c, &uring.CQEView{Res: int32(n)})
		f.decode(c)
		data = data[n:]
	}
}

func messageMatches(t testing.TB, m Message, payload []byte) {
	t.Helper()
	if m.Len() != len(payload) {
		t.Fatalf("length %d, want %d", m.Len(), len(payload))
	}
	off := 0
	for i := range m.Segments() {
		b := m.Bytes(i)
		if len(b) != cap(b) || !bytes.Equal(b, payload[off:off+len(b)]) {
			t.Fatal("payload or capacity mismatch")
		}
		off += len(b)
	}
	if off != len(payload) || m.Segments() > 3 {
		t.Fatal("incomplete payload or unbounded metadata")
	}
}

func frameBytes(payload []byte) []byte {
	var header [framer.MaxHeaderSize]byte
	n, _ := framer.EncodeHeader(header[:], uint64(len(payload)), nil)
	return append(append([]byte(nil), header[:n]...), payload...)
}

func TestAssemblyOneBlockShort(t *testing.T) {
	const block = iobuf.BufferSizeMedium
	const limit = 2 * block
	f, _, e := nativeStateOptions(t, FramedOptions{Residents: 1, Messages: 2, MaxMessage: limit})
	c := &f.conns[e.slot]
	// The constructor requires six blocks. Remove one before the first receive
	// to exercise the physical shortage independently of the admission check.
	c.inputs = c.inputs[:5]
	q, _ := f.Inbox(e)
	pad := func(n int) {
		t.Helper()
		for range n {
			feedAssembly(t, f, e, []byte{0}, 1)
			m, err := q.Take()
			if err != nil || m.Len() != 0 || m.Return() != nil {
				t.Fatal("padding frame occupied a slot after return")
			}
		}
	}
	firstBody, secondBody := bytes.Repeat([]byte{'a'}, limit), bytes.Repeat([]byte{'b'}, limit)
	first, second := frameBytes(firstBody), frameBytes(secondBody)
	header := len(first) - limit
	pad(block - 1 - header)
	feedAssembly(t, f, e, first, block)
	held, err := q.Take()
	if err != nil {
		t.Fatal(err)
	}
	pad(block - header)
	cut := header + 1 + block
	feedAssembly(t, f, e, second[:cut], block)
	for i := range c.inputs {
		if c.inputs[i].loans != 1 {
			t.Fatalf("block %d has %d loans", i, c.inputs[i].loans)
		}
	}
	if buf, err := f.inputBuffer(c); buf != nil || err != ErrWouldBlock {
		t.Fatal("received into a block held by an unfinished or retained message")
	}
	messageMatches(t, held, firstBody)
	if err := held.Return(); err != nil {
		t.Fatal(err)
	}
	feedAssembly(t, f, e, second[cut:], block)
	held, err = q.Take()
	if err != nil {
		t.Fatal(err)
	}
	messageMatches(t, held, secondBody)
	if err := held.Return(); err != nil {
		t.Fatal(err)
	}
}

func TestAssemblySingleBlock(t *testing.T) {
	f, _, e := nativeStateOptions(t, FramedOptions{Residents: 1, Messages: 1, MaxMessage: 1})
	c := &f.conns[e.slot]
	if len(c.inputs) != 1 {
		t.Fatalf("backing blocks = %d", len(c.inputs))
	}
	q, err := f.Inbox(e)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range [][]byte{{'x'}, {'y'}, nil} {
		feedAssembly(t, f, e, frameBytes(body), 1)
		m, err := q.Take()
		if err != nil {
			t.Fatal(err)
		}
		messageMatches(t, m, body)
		if _, err := f.inputBuffer(c); err != ErrWouldBlock {
			t.Fatalf("held message: %v", err)
		}
		if err := m.Return(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAssemblyRetainedFragments(t *testing.T) {
	for _, fragment := range []int{1, 7, 8192} {
		f, p, e := nativeStateOptions(t, FramedOptions{Residents: 1, Messages: 2, InboxSlots: 1})
		q, err := f.Inbox(e)
		if err != nil {
			t.Fatal(err)
		}
		prefix := bytes.Repeat([]byte{0x25}, 8172)
		payload := bytes.Repeat([]byte{0x49, 0xa3}, 8192)
		feedAssembly(t, f, e, frameBytes(prefix), fragment)
		first, err := q.Take()
		if err != nil {
			t.Fatal(err)
		}
		feedAssembly(t, f, e, frameBytes(payload), fragment)
		second, err := q.Take()
		if err != nil {
			t.Fatal(err)
		}
		messageMatches(t, first, prefix)
		messageMatches(t, second, payload)
		c := &f.conns[e.slot]
		if c.loans > 5 || c.outstanding != 2 {
			t.Fatal("fragmentation increased retained metadata")
		}
		if _, err := f.inputBuffer(c); err != ErrWouldBlock {
			t.Fatal("Take released outstanding capacity")
		}
		p.state.stop(e)
		f.settled(c)
		p.state.settle(e)
		messageMatches(t, first, prefix)
		messageMatches(t, second, payload)
		if err := second.Return(); err != nil {
			t.Fatal(err)
		}
		// The two messages began in one block. Dropping the three-span
		// message must leave exactly the first message's one physical pin.
		shared := c.messages[first.slot].spans[0].block
		if c.loans != 1 || c.inputs[shared].loans != 1 {
			t.Fatalf("remaining pins: total %d, shared block %d", c.loans, c.inputs[shared].loans)
		}
		for block := range c.inputs {
			if block != shared && c.inputs[block].loans != 0 {
				t.Fatalf("returned message left block %d pinned", block)
			}
		}
		if p.Stats().Residents != 1 {
			t.Fatal("retired first consumer")
		}
		if err := first.Return(); err != nil {
			t.Fatal(err)
		}
		if first.Return() != ErrClosed || p.Stats().Residents != 0 || p.Stats().Used != (Resources{}) {
			t.Fatal("message debt leaked or aliased")
		}
	}
}

func TestAssemblyReservesBeforeHeaderAndTake(t *testing.T) {
	f, p, e := nativeStateOptions(t, FramedOptions{Residents: 1, Messages: 2, InboxSlots: 1})
	q, _ := f.Inbox(e)
	c := &f.conns[e.slot]
	feedAssembly(t, f, e, []byte{0, 0, 0}, 3)
	if c.cursor != 1 || f.decode(c) {
		t.Fatal("queue pressure consumed another header or claimed progress")
	}
	first, err := q.Take()
	if err != nil || first.Len() != 0 || first.Segments() != 0 {
		t.Fatal("empty message lost")
	}
	if !f.decode(c) || c.cursor != 2 {
		t.Fatal("returned queue slot did not wake input")
	}
	second, err := q.Take()
	if err != nil {
		t.Fatal(err)
	}
	if f.decode(c) || c.cursor != 2 {
		t.Fatal("consumer-held capacity was reused")
	}
	if err := first.Return(); err != nil {
		t.Fatal(err)
	}
	if !f.decode(c) || c.cursor != 3 {
		t.Fatal("returned item did not enable admission")
	}
	third, err := q.Take()
	if err != nil {
		t.Fatal(err)
	}
	_ = second.Return()
	_ = third.Return()
	p.state.stop(e)
	f.settled(c)
	p.state.settle(e)
	if p.Stats().Used != (Resources{}) {
		t.Fatal("empty message reservation leaked")
	}
}

func TestAssemblyFirstAndReusedAllocations(t *testing.T) {
	f, _, e := nativeStateOptions(t, FramedOptions{Residents: 1, Messages: 2})
	q, _ := f.Inbox(e)
	c := &f.conns[e.slot]
	cycle := func() {
		buf, err := f.inputBuffer(c)
		if err != nil {
			panic(err)
		}
		// A fixed empty frame exercises reservation, publication and return.
		buf[0] = 0
		c.receiving.phase = inputInFlight
		f.inputComplete(c, 1)
		f.decode(c)
		m, err := q.Take()
		if err != nil {
			panic(err)
		}
		if err := m.Return(); err != nil {
			panic(err)
		}
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	cycle()
	runtime.ReadMemStats(&after)
	if after.Mallocs != before.Mallocs {
		t.Fatalf("first assembly allocated %d", after.Mallocs-before.Mallocs)
	}
	if n := testing.AllocsPerRun(1000, cycle); n != 0 {
		t.Fatalf("reused assembly allocated %g", n)
	}
}

func FuzzAssemblyPartition(fz *testing.F) {
	fz.Add([]byte("fragmented"), uint8(1))
	fz.Add([]byte{}, uint8(7))
	fz.Add(bytes.Repeat([]byte{0x71}, 16384), uint8(255))
	fz.Fuzz(func(t *testing.T, payload []byte, split uint8) {
		if len(payload) > 16384 {
			t.Skip()
		}
		f, p, e := nativeStateOptions(t, FramedOptions{Residents: 1, Messages: 1})
		q, _ := f.Inbox(e)
		feedAssembly(t, f, e, frameBytes(payload), int(split)+1)
		m, err := q.Take()
		if err != nil {
			t.Fatal(err)
		}
		messageMatches(t, m, payload)
		if err := m.Return(); err != nil {
			t.Fatal(err)
		}
		p.state.stop(e)
		f.settled(&f.conns[e.slot])
		p.state.settle(e)
	})
}
