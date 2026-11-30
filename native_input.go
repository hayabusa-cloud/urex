// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import "code.hybscloud.com/iobuf"

type inputBlock struct {
	data       iobuf.MediumBuffer
	generation uint64
	end, loans int
}

// A consumer can reslice only within the interval published by the owner.
func (b *inputBlock) bytes(start, end int) []byte { return b.data[start:end:end] }

type inputPhase uint8

const (
	inputIdle inputPhase = iota
	inputPrepared
	inputInFlight
)

// A prepared binding names the same writable suffix across submission retries.
// The host owns it from successful submission through the target completion.
type inputBinding struct {
	block  int
	offset int
	phase  inputPhase
}

func (f *Framed) inputBuffer(c *framedConn) ([]byte, error) {
	if c.inputEnd || c.cursor != c.length || len(c.inputs) == 1 && c.loans != 0 {
		return nil, ErrWouldBlock
	}
	switch c.receiving.phase {
	case inputInFlight:
		return nil, ErrWouldBlock
	case inputPrepared:
		return c.inputs[c.receiving.block].data[c.receiving.offset:], nil
	}
	if err := f.reserveMessage(c); err != nil {
		return nil, err
	}
	b := &c.inputs[c.active]
	if b.end == len(b.data) || len(c.inputs) == 1 {
		if b.loans != 0 || b.generation == ^uint64(0) {
			found := false
			for offset := 1; offset < len(c.inputs); offset++ {
				i := (c.active + offset) % len(c.inputs)
				if c.inputs[i].loans == 0 && c.inputs[i].generation != ^uint64(0) {
					c.active, b, found = i, &c.inputs[i], true
					break
				}
			}
			if !found {
				return nil, ErrWouldBlock
			}
		}
		b.generation++
		b.end = 0
	}
	if b.generation == 0 {
		b.generation = 1
	}
	c.cursor, c.length = b.end, b.end
	c.receiving = inputBinding{block: c.active, offset: b.end, phase: inputPrepared}
	return b.data[b.end:], nil
}

func (f *Framed) inputComplete(c *framedConn, count int) {
	binding := c.receiving
	if count <= 0 {
		c.receiving.phase = inputPrepared
		return
	}
	c.receiving.phase = inputIdle
	b := &c.inputs[binding.block]
	b.end = binding.offset + count
	c.active = binding.block
	c.cursor, c.length = binding.offset, b.end
}
