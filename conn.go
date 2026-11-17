// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

// Conn is a borrowed connection identity carrying only the raw kernel file
// descriptor. It does not transfer descriptor ownership from [Runtime].
//
// Caller must not use Conn after [DisconnectHandler.HandleDisconnect] or
// [CloseHandler.HandleClose] returns. The kernel recycles fd integers after
// close: a stale Conn held past its disconnect/close boundary may alias an
// unrelated, later-accepted connection. Do not use Conn as a long-term key
// across the close boundary.
type Conn int32

// Fd implements iofd.PollFd without transferring descriptor ownership.
func (c Conn) Fd() int { return int(c) }

// Listener is a borrowed identity for a runtime-owned listening socket.
// Use it only while the listener is active. Runtime may retire the listener
// after a fatal accept error or during shutdown; the kernel may then reuse
// its integer value. Neither a deferred Stop nor an incomplete shutdown
// transfers descriptor ownership back to the caller.
type Listener int32

// Fd implements iofd.PollFd without transferring descriptor ownership.
func (l Listener) Fd() int { return int(l) }
