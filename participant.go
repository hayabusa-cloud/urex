// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

// Participant holds per-connection state with an associated user-defined value.
// Not safe for concurrent use; access only from the event loop goroutine.
type Participant[T any] struct {
	conn     Conn
	userdata T
}

// Conn returns the connection handle.
func (p *Participant[T]) Conn() Conn { return p.conn }

// Userdata returns the user-defined state.
func (p *Participant[T]) Userdata() T { return p.userdata }

// SetUserdata replaces the user-defined state.
func (p *Participant[T]) SetUserdata(v T) { p.userdata = v }
