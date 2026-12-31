// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
)

// EchoProtocol echoes every byte slice received from a [sess.Endpoint] peer,
// including nil. Use [EffEchoProtocol] for socket I/O.
func EchoProtocol() kont.Eff[struct{}] {
	return replyLoop(struct{}{}, func(state struct{}, data []byte) sessionTurn[struct{}] {
		return sendReply(data, state)
	})
}

// RequestReplyProtocol applies process to each request from a [sess.Endpoint]
// peer. A nil reply closes the session. An empty, non-nil slice is a message.
// Use [EffRequestReplyProtocol] for socket I/O.
//
//	protocol := urex.RequestReplyProtocol(bytes.ToUpper)
func RequestReplyProtocol(process func([]byte) []byte) kont.Eff[struct{}] {
	return replyLoop(struct{}{}, func(state struct{}, data []byte) sessionTurn[struct{}] {
		return replyOrClose(process(data), state)
	})
}

// CountedProtocol works like [RequestReplyProtocol] and passes handler the
// number of replies sent so far in this run, starting at zero.
// Use [EffCountedProtocol] for socket I/O.
func CountedProtocol(handler func(count int, data []byte) []byte) kont.Eff[struct{}] {
	return replyLoop(0, func(count int, data []byte) sessionTurn[int] {
		return replyOrClose(handler(count, data), count+1)
	})
}

// A turn either sends a reply and supplies the next state or closes the role.
type sessionTurn[S any] = kont.Expr[kont.Either[S, struct{}]]

func replyLoop[S any](initial S, reply func(S, []byte) sessionTurn[S]) kont.Eff[struct{}] {
	turn := func(state S) sessionTurn[S] {
		return sess.ExprRecvBind(func(data []byte) sessionTurn[S] {
			return reply(state, data)
		})
	}
	// Build fresh frames per run and reflect the whole loop once.
	return kont.Suspend(func(k func(struct{}) kont.Resumed) kont.Resumed {
		return sess.Reflect(sess.ExprLoop(initial, turn))(k)
	})
}

func replyOrClose[S any](reply []byte, next S) sessionTurn[S] {
	if reply == nil {
		return sess.ExprCloseDone(kont.Right[S](struct{}{}))
	}
	return sendReply(reply, next)
}

func sendReply[S any](reply []byte, next S) sessionTurn[S] {
	return sess.ExprSendThen(reply, kont.ExprReturn(kont.Left[S, struct{}](next)))
}

// BranchProtocol runs onLeft or onRight according to the peer's choice
// of [sess.SelectLThen] or [sess.SelectRThen].
func BranchProtocol(onLeft, onRight func() kont.Eff[struct{}]) kont.Eff[struct{}] {
	return sess.OfferBranch(onLeft, onRight)
}

// EffEchoProtocol echoes each read on conn through [EffHandler]. It waits
// for the local write to finish before requesting the next read.
//
//	handler := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
//	    return urex.EffEchoProtocol(conn)
//	})
func EffEchoProtocol(conn Conn) kont.Eff[struct{}] {
	return RecvBind(conn, func(data []byte) kont.Eff[struct{}] {
		return SendThen(conn, data, EffEchoProtocol(conn))
	})
}

// EffRequestReplyProtocol applies process to each chunk delivered by
// [EffHandler]. A nil reply closes conn. Every other reply must contain
// at least one byte, as required by [Runtime.Send]. The next receive
// follows completion of the local write.
//
//	handler := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
//	    return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
//	})
func EffRequestReplyProtocol(conn Conn, process func([]byte) []byte) kont.Eff[struct{}] {
	return RecvBind(conn, func(data []byte) kont.Eff[struct{}] {
		reply := process(data)
		if reply == nil {
			return PerformClose(conn)
		}
		return SendThen(conn, reply, EffRequestReplyProtocol(conn, process))
	})
}

// EffCountedProtocol works like [EffRequestReplyProtocol] and passes handler
// the number of completed local writes in this run, starting at zero.
func EffCountedProtocol(conn Conn, handler func(count int, data []byte) []byte) kont.Eff[struct{}] {
	return effCountedStep(conn, handler, 0)
}

func effCountedStep(conn Conn, handler func(int, []byte) []byte, count int) kont.Eff[struct{}] {
	return RecvBind(conn, func(data []byte) kont.Eff[struct{}] {
		reply := handler(count, data)
		if reply == nil {
			return PerformClose(conn)
		}
		return SendThen(conn, reply, effCountedStep(conn, handler, count+1))
	})
}
