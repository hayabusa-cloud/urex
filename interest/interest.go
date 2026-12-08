// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

// Package interest projects a spatial observer's eligible values at retained world cuts.
// A checkpoint makes a complete cut visible to the receiver.
package interest

import (
	"errors"
	"math"
	"unsafe"

	"code.hybscloud.com/locus"
)

// fitsTable checks the addressable size of a ledger with nonzero-sized entries.
func fitsTable[T any](rows, columns int) bool {
	var entry T
	return rows > 0 && columns > 0 && rows <= math.MaxInt/int(unsafe.Sizeof(entry))/columns
}

var (
	// ErrInvalid reports invalid configuration or a missing admission function.
	ErrInvalid = errors.New("interest: invalid argument")
	// ErrClosed reports use after the sender or receiver has ended.
	ErrClosed = errors.New("interest: closed")
	// ErrGap asks for an anonymous reset and a fresh baseline.
	ErrGap = errors.New("interest: source history unavailable")
	// ErrLimit reports exhausted configured storage or identity space.
	ErrLimit = errors.New("interest: capacity exhausted")
	// ErrSequence reports an inconsistent cut, payload or event transition.
	ErrSequence = errors.New("interest: invalid transition")
	// ErrDenied reports refusal at the disclosure boundary.
	ErrDenied = errors.New("interest: disclosure denied")
)

// Cut associates an application revision with its spatial coverage.
// Revisions are positive and consecutive after the baseline. Spatial may repeat.
type Cut struct {
	Revision uint64
	Spatial  locus.Version
}

// Value is an eligible entity's complete payload at a pinned cut. Key is a
// nonzero observer-visible name. Across adjacent cuts each key names a single
// entity and each continuously visible entity keeps its key. A change in its
// bytes requires a different Version. A new Version can carry identical bytes.
// Data is read-only until Release.
type Value struct {
	Key, Version uint64
	Data         []byte
}

// Source provides one observer's retained world history. Open transfers an unread
// watch and a published baseline for its region in the same space. The baseline's
// spatial version may be the version immediately before registration, the
// registration version, or a later version covered by the watch. Next returns
// the immediate successor of after, iox.ErrWouldBlock while caught up, or ErrGap
// if history was lost. After a reset the new baseline may repeat the last
// accepted checkpoint or start at a later revision.
// An error transfers nothing. Each successful Open or Next pins one cut until
// Release. Value returns false for an ineligible entity. Implementations must
// serialize or retain coherent cuts across concurrent world changes.
type Source interface {
	Open() (locus.Subscription, Cut, error)
	Next(after Cut) (Cut, error)
	Value(at Cut, id locus.ID) (Value, bool)
	Release(Cut)
}

// Kind identifies a change to a staged view or its publication state.
type Kind uint8

const (
	Enter Kind = iota + 1
	Update
	Leave
	Checkpoint
	Reset
)

// Position identifies a checkpoint in an ordered sequence. Revision zero means
// this generation is awaiting its baseline. The first generation is one.
type Position struct{ Generation, Revision uint64 }

// Event names a change to the receiver. Enter and Update carry the full value
// for [Receiver.Apply] or its current span for [Receiver.ApplyPart]. An empty
// value is valid. Leave names a live observation.
// Checkpoint and Reset are anonymous. A reset starts the successor generation.
type Event struct {
	Kind Kind
	Position
	Key, Observation uint64
	Data             []byte
}

// Offer adds sender-local context for a final admission decision. Entity is
// zero on markers. Spatial is the cut's version, or zero on Reset. Data is
// borrowed for the admission call and its capacity equals its length.
type Offer struct {
	Event
	Entity  locus.ID
	Spatial locus.Version
}
