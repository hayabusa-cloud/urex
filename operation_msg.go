// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"code.hybscloud.com/iofd"
	"code.hybscloud.com/uring"
)

// ReceiveMsgOp receives one message into caller-owned metadata and buffers.
// Keep Msg and every referenced allocation reachable and address-stable until
// target completion. A cancellation completion alone does not release them.
// On success, Res counts payload bytes. Check Msg.Flags for payload and
// control truncation. On Unix sockets, take ownership of every descriptor
// returned in SCM_RIGHTS, even for an empty datagram or with MSG_CTRUNC set.
// Read only the returned Msg.Controllen bytes of control data. Restore the
// offered Namelen and Controllen before reusing Msg for another receive.
type ReceiveMsgOp struct {
	FD  int32
	Msg *uring.Msghdr
}

// RecvMsg reads the descriptor through iofd.PollFd. Borrow an aligned
// *iofd.FD after the completion metadata to avoid boxing the descriptor.
type receiveMsgData struct {
	_  [trackedControlOffset + 1]byte
	fd iofd.FD
}

func (o ReceiveMsgOp) submit(r *uring.Uring, c uring.SQEContext) error {
	data := uring.CastUserData[receiveMsgData](c.ExtSQE())
	data.fd = iofd.FD(o.FD)
	return r.RecvMsg(c, &data.fd, o.Msg)
}

// SendMsgOp sends one message through a caller-owned header. Keep Msg and all
// referenced storage reachable, address-stable and immutable until the target
// completion. Rejection retains nothing.
//
// Keep descriptors listed in SCM_RIGHTS open through target completion.
// On a Unix stream, include at least one payload byte. After a positive
// short send, advance by Res bytes and omit those rights from the suffix.
type SendMsgOp struct {
	FD  int32
	Msg *uring.Msghdr
}

func (o SendMsgOp) submit(r *uring.Uring, c uring.SQEContext) error {
	return r.SendMsgHeader(c, iofd.FD(o.FD), o.Msg)
}
