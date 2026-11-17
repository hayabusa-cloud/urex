// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"time"

	"code.hybscloud.com/framer"
)

func inputEnvelope(length int) int { return (8191 + framer.MaxHeaderSize + length + 8191) / 8192 }

type inputSpan struct {
	block, start, end int
}

type messageRecord struct {
	generation          uint64
	phase               uint8
	spans               [4]inputSpan
	count, length, next int
	started             bool
	charge              Reservation
}

const (
	messageAssembling uint8 = iota + 1
	messageQueued
	messageTaken
)

// reserveMessage acquires the whole completion envelope before the first
// header byte. The endpoint already owns the fixed input backing reservation;
// this reservation assigns its free backing promises and message metadata.
func (f *Framed) reserveMessage(c *framedConn) error {
	if len(c.messages) == 0 || c.assembling >= 0 {
		return nil
	}
	if c.messageFree < 0 || c.outstanding == len(c.messages) || c.inboxLength == len(c.inbox) {
		c.endpoint.owner.observe(c.endpoint, PressureObservation, 1)
		return ErrWouldBlock
	}
	spans := inputEnvelope(f.options.MaxMessage)
	assigned := c.pinned
	if c.inputs[c.active].loans == 0 {
		assigned++
	}
	if len(c.inputs)-assigned < spans {
		c.endpoint.owner.observe(c.endpoint, PressureObservation, 1)
		return ErrWouldBlock
	}
	charge, err := c.endpoint.owner.reserve(c.endpoint, Resources{Records: 1, Spans: spans, Waiters: 1}, false)
	if err != nil {
		return err
	}
	i := c.messageFree
	m := &c.messages[i]
	c.messageFree = m.next
	generation := m.generation + 1
	if generation == 0 {
		_ = charge.Return()
		return ErrWouldBlock
	}
	*m = messageRecord{generation: generation, phase: messageAssembling, next: -1, charge: charge}
	c.assembling = i
	c.outstanding++
	return nil
}

func (f *Framed) assemble(c *framedConn, chunk framer.Chunk, start int, consumed int, now time.Time) {
	i := c.assembling
	m := &c.messages[i]
	if consumed > 0 && !m.started {
		m.started = true
		if f.options.AssemblyTimeout > 0 {
			c.endpoint.owner.arm(c.endpoint, 2, now.Add(f.options.AssemblyTimeout))
		}
	}
	if chunk.Begin {
		m.length = int(chunk.Length)
	}
	if len(chunk.Data) > 0 {
		// A chunk's payload is the consumed suffix; a header may precede it.
		start += consumed - len(chunk.Data)
		end := start + len(chunk.Data)
		if m.count > 0 && m.spans[m.count-1].block == c.active && m.spans[m.count-1].end == start {
			m.spans[m.count-1].end = end
		} else {
			b := &c.inputs[c.active]
			m.spans[m.count] = inputSpan{c.active, start, end}
			m.count++
			if b.loans == 0 {
				c.pinned++
			}
			b.loans++
			c.loans++
		}
	}
	if !chunk.End {
		return
	}
	if f.options.AssemblyTimeout > 0 {
		c.endpoint.owner.disarm(c.endpoint.slot*c.endpoint.owner.deadlineKinds + 2)
	}
	m.phase = messageQueued
	c.inbox[(c.inboxHead+c.inboxLength)%len(c.inbox)] = i
	c.inboxLength++
	c.assembling = -1
}

func (f *Framed) returnMessage(c *framedConn, i int) {
	m := &c.messages[i]
	for _, span := range m.spans[:m.count] {
		b := &c.inputs[span.block]
		b.loans--
		if b.loans == 0 {
			c.pinned--
		}
		c.loans--
	}
	charge, generation := m.charge, m.generation
	*m = messageRecord{generation: generation, next: c.messageFree}
	c.messageFree = i
	c.outstanding--
	f.releaseInput(c)
	_ = charge.Return()
}

func (f *Framed) discardInput(c *framedConn) {
	if c.assembling >= 0 {
		i := c.assembling
		c.assembling = -1
		f.returnMessage(c, i)
	}
	for c.inboxLength > 0 {
		i := c.inbox[c.inboxHead]
		c.inboxHead = (c.inboxHead + 1) % len(c.inbox)
		c.inboxLength--
		f.returnMessage(c, i)
	}
}
