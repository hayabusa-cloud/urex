// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

// Abort stops an exact endpoint and requests settlement of its host work.
// Consumer messages, unaccepted records and accepted receipts retain their
// explicit Return obligations. Abort does not wait for them or kernel activity
// unless a callback explicitly requests Runtime shutdown.
// Repeated calls on the same stopped instance succeed; a retired identity
// returns ErrClosed and cannot close a replacement connection.
func (f *Framed) Abort(e Endpoint) error {
	if f.lookup(e) == nil {
		return ErrClosed
	}
	s := e.owner.lookup(e)
	if s.life.stopped() {
		return nil
	}
	return f.runtime.Close(s.admission.Conn)
}
