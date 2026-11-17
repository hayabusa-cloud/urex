// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"code.hybscloud.com/kont"
)

// SendDataOp is a kont algebraic effect that requests sending data
// on a connection. The resumed value is the number of bytes accepted.
type SendDataOp struct {
	kont.Phantom[int]
	Conn Conn
	Data []byte
}

// RecvDataOp is a kont algebraic effect that requests receiving data
// from a connection. The resumed value is the received byte slice.
// Buf exists for forward compatibility; the runtime manages receive
// buffers internally and resumes the continuation with the runtime's
// own buffer content rather than writing into Buf.
type RecvDataOp struct {
	kont.Phantom[[]byte]
	Conn Conn
	Buf  []byte
}

// CloseConnOp is a kont algebraic effect that requests closing a connection.
type CloseConnOp struct {
	kont.Phantom[struct{}]
	Conn Conn
}

// AcceptConnOp is a kont algebraic effect that requests accepting a
// connection from a listener. The resumed value is the new Conn.
//
// AcceptConnOp is rejected by the connection-scoped [EffHandler] /
// [EffMiddleware] bridge with [ErrUnsupportedEffect]; runtimes that
// support cross-connection acquisition can interpret it directly.
type AcceptConnOp struct {
	kont.Phantom[Conn]
	Listener Listener
}

// DialOp is a kont algebraic effect that requests initiating an
// outbound connection. The resumed value is the connected Conn.
//
// DialOp is rejected by the connection-scoped [EffHandler] /
// [EffMiddleware] bridge with [ErrUnsupportedEffect]; runtimes that
// support cross-connection acquisition can interpret it directly.
type DialOp struct {
	kont.Phantom[Conn]
	Network string
	Address string
}

// PerformSend creates a kont computation that sends data on a connection.
func PerformSend(conn Conn, data []byte) kont.Eff[int] {
	return kont.Perform[SendDataOp, int](SendDataOp{Conn: conn, Data: data})
}

// PerformRecv creates a kont computation that receives data from a connection.
func PerformRecv(conn Conn, buf []byte) kont.Eff[[]byte] {
	return kont.Perform[RecvDataOp, []byte](RecvDataOp{Conn: conn, Buf: buf})
}

// PerformClose creates a kont computation that closes a connection.
func PerformClose(conn Conn) kont.Eff[struct{}] {
	return kont.Perform[CloseConnOp, struct{}](CloseConnOp{Conn: conn})
}

// PerformAccept creates a kont computation that accepts a connection.
// The pure effect term can be stepped or handled by runtimes that support
// cross-connection acquisition. The connection-scoped [EffHandler] /
// [EffMiddleware] bridge rejects it with [ErrUnsupportedEffect].
func PerformAccept(listener Listener) kont.Eff[Conn] {
	return kont.Perform[AcceptConnOp, Conn](AcceptConnOp{Listener: listener})
}

// SendThen sends data then continues with the next computation.
func SendThen[B any](conn Conn, data []byte, next kont.Eff[B]) kont.Eff[B] {
	return kont.Then[kont.Resumed, int, B](
		PerformSend(conn, data),
		next,
	)
}

// RecvBind receives data then passes it to a continuation.
func RecvBind[B any](conn Conn, buf []byte, f func([]byte) kont.Eff[B]) kont.Eff[B] {
	return kont.Bind[kont.Resumed, []byte, B](
		PerformRecv(conn, buf),
		f,
	)
}

// CloseThen closes a connection then continues.
func CloseThen[B any](conn Conn, next kont.Eff[B]) kont.Eff[B] {
	return kont.Then[kont.Resumed, struct{}, B](
		PerformClose(conn),
		next,
	)
}

// PerformDial creates a kont computation that initiates an outbound connection.
// The pure effect term can be stepped or handled by runtimes that support
// cross-connection acquisition. The connection-scoped [EffHandler] /
// [EffMiddleware] bridge rejects it with [ErrUnsupportedEffect].
func PerformDial(network, address string) kont.Eff[Conn] {
	return kont.Perform[DialOp, Conn](DialOp{Network: network, Address: address})
}

// DialBind initiates a connection then passes it to a continuation.
func DialBind[B any](network, address string, f func(Conn) kont.Eff[B]) kont.Eff[B] {
	return kont.Bind[kont.Resumed, Conn, B](
		PerformDial(network, address),
		f,
	)
}

// AcceptBind accepts a connection then passes it to a continuation.
func AcceptBind[B any](listener Listener, f func(Conn) kont.Eff[B]) kont.Eff[B] {
	return kont.Bind[kont.Resumed, Conn, B](
		PerformAccept(listener),
		f,
	)
}

// WithConn executes body then closes conn, guaranteeing close on normal
// completion. This is the lifecycle combinator for connection scoping
// within the suspension model. Use [DialWith] or [AcceptWith] to
// combine acquisition with scoped use.
func WithConn(conn Conn, body kont.Eff[struct{}]) kont.Eff[struct{}] {
	return kont.Then[kont.Resumed, struct{}, struct{}](body, PerformClose(conn))
}

// DialWith dials a connection and executes body, closing on completion.
// Equivalent to DialBind(network, address, func(c) { WithConn(c, body(c)) }).
func DialWith(network, address string, body func(Conn) kont.Eff[struct{}]) kont.Eff[struct{}] {
	return DialBind(network, address, func(conn Conn) kont.Eff[struct{}] {
		return WithConn(conn, body(conn))
	})
}

// AcceptWith accepts a connection and executes body, closing on completion.
// Equivalent to AcceptBind(listener, func(c) { WithConn(c, body(c)) }).
func AcceptWith(listener Listener, body func(Conn) kont.Eff[struct{}]) kont.Eff[struct{}] {
	return AcceptBind(listener, func(conn Conn) kont.Eff[struct{}] {
		return WithConn(conn, body(conn))
	})
}

// ThrowProtocol creates a kont computation that aborts with a typed
// [ProtocolError]. The [EffHandler] dispatch interprets this as a
// protocol-level failure: the error is reported, the continuation
// discarded, and the connection closed. EffHandler rejects a conn that differs
// from the continuation's ambient connection with [ErrConnectionAffinity].
func ThrowProtocol(conn Conn, err error) kont.Eff[struct{}] {
	return kont.ThrowError[ProtocolError, struct{}](ProtocolError{Conn: conn, Err: err})
}
