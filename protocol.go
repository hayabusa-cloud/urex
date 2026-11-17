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

// EchoProtocol returns a pure sess protocol term that echoes values exchanged
// with another sess.Endpoint peer. It is not a wire-level socket echo helper;
// use [EffEchoProtocol] when the protocol should drive runtime socket I/O.
func EchoProtocol() kont.Eff[struct{}] {
	return sess.Loop[struct{}, struct{}](struct{}{}, func(struct{}) kont.Eff[kont.Either[struct{}, struct{}]] {
		return sess.RecvBind[[]byte, kont.Either[struct{}, struct{}]](func(data []byte) kont.Eff[kont.Either[struct{}, struct{}]] {
			return sess.SendThen[[]byte, kont.Either[struct{}, struct{}]](data,
				kont.Pure[kont.Either[struct{}, struct{}]](kont.Left[struct{}, struct{}](struct{}{})),
			)
		})
	})
}

// RequestReplyProtocol returns a pure sess protocol term that receives a value
// from another sess.Endpoint peer, applies process, and sends the reply back
// through that sess peer. The loop runs until process returns nil. For
// wire-level socket request/reply behavior use [EffRequestReplyProtocol].
//
// Example uppercase echo:
//
//	protocol := urex.RequestReplyProtocol(func(data []byte) []byte {
//	    return bytes.ToUpper(data)
//	})
func RequestReplyProtocol(process func([]byte) []byte) kont.Eff[struct{}] {
	return sess.Loop[struct{}, struct{}](struct{}{}, func(struct{}) kont.Eff[kont.Either[struct{}, struct{}]] {
		return sess.RecvBind[[]byte, kont.Either[struct{}, struct{}]](func(data []byte) kont.Eff[kont.Either[struct{}, struct{}]] {
			reply := process(data)
			if reply == nil {
				return sess.CloseDone[kont.Either[struct{}, struct{}]](
					kont.Right[struct{}, struct{}](struct{}{}),
				)
			}
			return sess.SendThen[[]byte, kont.Either[struct{}, struct{}]](reply,
				kont.Pure[kont.Either[struct{}, struct{}]](kont.Left[struct{}, struct{}](struct{}{})),
			)
		})
	})
}

// CountedProtocol returns a pure sess protocol term that exchanges values with
// another sess.Endpoint peer while tracking a running count. Return nil from
// handler to terminate. For wire-level socket request/reply behavior use
// [EffCountedProtocol].
func CountedProtocol(handler func(count int, data []byte) []byte) kont.Eff[struct{}] {
	return sess.Loop[int, struct{}](0, func(count int) kont.Eff[kont.Either[int, struct{}]] {
		return sess.RecvBind[[]byte, kont.Either[int, struct{}]](func(data []byte) kont.Eff[kont.Either[int, struct{}]] {
			reply := handler(count, data)
			if reply == nil {
				return sess.CloseDone[kont.Either[int, struct{}]](
					kont.Right[int, struct{}](struct{}{}),
				)
			}
			return sess.SendThen[[]byte, kont.Either[int, struct{}]](reply,
				kont.Pure[kont.Either[int, struct{}]](kont.Left[int, struct{}](count+1)),
			)
		})
	})
}

// BranchProtocol returns a session-typed protocol with two branches.
// The peer selects left or right; the matching protocol is executed.
// Use with [sess.SelectLThen] / [sess.SelectRThen] on the peer side.
func BranchProtocol(onLeft, onRight func() kont.Eff[struct{}]) kont.Eff[struct{}] {
	return sess.OfferBranch(onLeft, onRight)
}

// EffEchoProtocol returns an [EffHandler]-compatible protocol that echoes
// received data back to the connection. The protocol loops until the
// connection is closed. Unlike [EchoProtocol] which uses sess session
// types, this protocol uses urex algebraic effects directly:
//
//	handler := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
//	    return urex.EffEchoProtocol(conn)
//	})
func EffEchoProtocol(conn Conn) kont.Eff[struct{}] {
	return RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		return SendThen(conn, data, EffEchoProtocol(conn))
	})
}

// EffRequestReplyProtocol returns an [EffHandler]-compatible protocol that
// receives data, applies the process function, and sends the response.
// The loop runs until process returns nil (signaling termination), at
// which point the connection is closed. Unlike [RequestReplyProtocol]
// which uses sess session types, this protocol uses urex algebraic
// effects directly:
//
//	handler := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
//	    return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
//	})
func EffRequestReplyProtocol(conn Conn, process func([]byte) []byte) kont.Eff[struct{}] {
	return RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		reply := process(data)
		if reply == nil {
			return PerformClose(conn)
		}
		return SendThen(conn, reply, EffRequestReplyProtocol(conn, process))
	})
}

// EffCountedProtocol returns an [EffHandler]-compatible protocol that
// receives data, applies the handler with a running count, and sends
// the response. The count increments after each successful exchange.
// Return nil from handler to close the connection. Unlike
// [CountedProtocol] which uses sess session types, this protocol uses
// urex algebraic effects directly.
func EffCountedProtocol(conn Conn, handler func(count int, data []byte) []byte) kont.Eff[struct{}] {
	return effCountedStep(conn, handler, 0)
}

func effCountedStep(conn Conn, handler func(int, []byte) []byte, count int) kont.Eff[struct{}] {
	return RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		reply := handler(count, data)
		if reply == nil {
			return PerformClose(conn)
		}
		return SendThen(conn, reply, effCountedStep(conn, handler, count+1))
	})
}
