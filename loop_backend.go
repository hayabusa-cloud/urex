// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
)

// LoopBackend adapts a typed [Backend] to the general [takt.Loop] interpreter.
// It materializes kont.Resumed values: int32 for ordinary results, CQEResult
// for selected-buffer results. This conversion can allocate one value box per
// completion. Use Backend.Poll directly when completion decoding must not
// allocate. Polling through either surface shares one completion stream and
// must be serialized with all other operations on the underlying Backend.
type LoopBackend struct {
	backend     *Backend
	completions []Completion
}

var _ takt.Backend[*LoopBackend] = (*LoopBackend)(nil)

// NewLoopBackend creates an interpreter adapter with a reusable polling slab.
// The caller retains ownership of b and its ring; the adapter does not start
// or stop it. Construct the adapter once, before entering the execution loop.
func NewLoopBackend(b *Backend) *LoopBackend {
	return &LoopBackend{backend: b, completions: make([]Completion, len(b.cqes))}
}

// Submit delegates one-shot submission to the underlying [Backend].
func (b *LoopBackend) Submit(op kont.Operation) (takt.Token, error) {
	return b.backend.Submit(op)
}

// Poll materializes typed completions for continuation interpretation. Values
// retained by a caller remain independent of later polls. Queue ownership,
// progress classification, and terminal resource retirement are those of
// [Backend.Poll].
func (b *LoopBackend) Poll(completions []takt.Completion) (int, error) {
	n, err := b.backend.Poll(b.completions[:min(len(completions), len(b.completions))])
	for i := range n {
		c := b.completions[i]
		var value kont.Resumed
		if c.Value.HasBuffer {
			value = c.Value
		} else {
			value = c.Value.Res
		}
		completions[i] = takt.Completion{Token: c.Token, Value: value, Err: c.Err}
	}
	return n, err
}
