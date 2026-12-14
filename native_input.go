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

// Only fresh preparation can rotate the active block. Its initialized end
// stays fixed across refusals and while the host owns the writable suffix.
func (f *Framed) inputBuffer(c *framedConn) ([]byte, error) {
	if c.inputEnd || c.cursor != c.length || len(c.inputs) == 1 && c.loans != 0 || c.state.isReading() {
		return nil, ErrWouldBlock
	}
	b := &c.inputs[c.active]
	if c.state.receiving == inputIdle {
		if err := f.reserveMessage(c); err != nil {
			return nil, err
		}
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
		c.state.receiving = inputPrepared
	}
	return b.data[b.end:], nil
}

func (f *Framed) inputComplete(c *framedConn, count int) {
	if count <= 0 {
		c.state.receiving = inputPrepared
		return
	}
	c.state.receiving = inputIdle
	// Stop can discard the decoder cursor before this target completes.
	b := &c.inputs[c.active]
	start := b.end
	b.end = start + count
	c.cursor, c.length = start, b.end
}
