// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"io"
	"time"
)

// Inbox is an owner-only view of one endpoint's ordered whole-message queue.
// Copies refer to the same queue. Taking frees a queue slot, but the message's
// outstanding-item and backing charges remain until Message.Return.
type Inbox struct {
	owner    *Framed
	endpoint Endpoint
}

// Inbox selects the assembled delivery queue. FramedOptions.Messages must be
// positive. The queue remains observable through input end and stop, until the
// endpoint slot is reused. Its methods must run on the Runtime owner goroutine.
func (f *Framed) Inbox(e Endpoint) (Inbox, error) {
	if f.options.Messages == 0 {
		return Inbox{}, ErrInvalidParam
	}
	if f.lookup(e) == nil {
		return Inbox{}, ErrClosed
	}
	return Inbox{f, e}, nil
}

// Take transfers one immutable message, including empty messages. ErrWouldBlock
// means an open empty queue and transfers nothing. Graceful EOF drains queued
// items before io.EOF. Stop drops queue-owned items. An earlier failure or a
// drained EOF remains observable. Otherwise Take reports the failure that
// stopped the endpoint, or ErrClosed for an explicit stop. This result is
// already observable inside HandleError, before queue storage is reclaimed.
// Previously taken messages stay valid until returned. Expiry is checked before
// delivery. Taking does not copy payloads or wait for input. Taking the last
// queued message after EOF invokes OnEnd under Runtime dispatch; explicitly
// requested shutdown follows the callback and cannot revoke the taken message.
func (q Inbox) Take() (Message, error) {
	if q.owner == nil {
		return Message{}, ErrClosed
	}
	c := &q.owner.conns[q.endpoint.slot]
	if c.endpoint != q.endpoint {
		return Message{}, ErrClosed
	}
	if c.inputErr != nil {
		return Message{}, c.inputErr
	}
	if c.inboxLength > 0 {
		if err := q.owner.runtime.opts.Policy.check(q.endpoint, DeliveryFrontier, time.Now()); err != nil {
			q.endpoint.owner.abort(q.endpoint, err)
			return Message{}, err
		}
		i := c.inbox[c.inboxHead]
		c.inboxHead = (c.inboxHead + 1) % len(c.inbox)
		c.inboxLength--
		c.messages[i].phase = messageTaken
		message := Message{q.owner, q.endpoint, i, c.messages[i].generation}
		if c.inputEnd && c.inboxLength == 0 {
			q.owner.endNotice(c, Input)
		}
		return message, nil
	}
	if c.inputEnd {
		return Message{}, io.EOF
	}
	return Message{}, ErrWouldBlock
}

// Message owns readonly ranges in the input provider. Its segments concatenate
// to one complete payload. Copies alias one affine capability. Do not mutate
// Bytes, retain slices after Return, or return a message from another goroutine.
// Endpoint stop cannot revoke a taken message or its byte views.
type Message struct {
	owner       *Framed
	endpoint    Endpoint
	messageSlot int
	generation  uint64
}

func (m Message) lookup() (*framedConn, *messageRecord) {
	if m.owner == nil {
		return nil, nil
	}
	c := m.owner.lookup(m.endpoint)
	if c == nil {
		return nil, nil
	}
	r := &c.messages[m.messageSlot]
	if r.phase != messageTaken || r.generation != m.generation {
		return nil, nil
	}
	return c, r
}

// Len returns the payload length; an empty message has length zero.
func (m Message) Len() int {
	_, r := m.lookup()
	if r == nil {
		return 0
	}
	return r.length
}

// Segments returns the number of retained ranges, at most three in this profile.
// Empty messages have no segments. It is independent of receive fragmentation.
func (m Message) Segments() int {
	_, r := m.lookup()
	if r == nil {
		return 0
	}
	return r.count
}

// Bytes borrows readonly segment i, with capacity equal to its length.
// An absent segment or stale message returns nil.
func (m Message) Bytes(i int) []byte {
	c, r := m.lookup()
	if r == nil || i < 0 || i >= r.count {
		return nil
	}
	s := r.spans[i]
	return c.inputs[s.block].bytes(s.start, s.end)
}

// Return releases the message and its outstanding capacity once. End all byte
// borrows first. It requires no free queue slot and remains valid after stop.
func (m Message) Return() error {
	c, r := m.lookup()
	if r == nil {
		return ErrClosed
	}
	m.owner.returnMessage(c, m.messageSlot)
	return nil
}
