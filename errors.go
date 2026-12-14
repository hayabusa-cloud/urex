// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"errors"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/uring"
)

// Sentinel errors classify runtime control and failure outcomes.
var (
	// ErrWouldBlock is an outcome-dependent non-blocking control signal.
	//
	// Runtime uses it for:
	//   - [Runtime.Poll] when no work makes progress. [Runtime.Run] retries
	//     through a bounded CPU pause phase, then [iox.Backoff] sleep.
	//   - [Runtime.Send] as a backpressure hint when the io_uring submission
	//     queue is full. The runtime has accepted the data; subsequent Poll
	//     calls retry submission while the connection remains open. The caller
	//     must not resubmit the same logical send.
	//   - Reentrant [Runtime.Poll] after Start, or [Runtime.Shutdown] during
	//     callback dispatch or shutdown. A shutdown requested during Poll,
	//     Close, ListenFD, or RemoveTimer is deferred until the outer dispatch
	//     finishes its callbacks; the handler does not need to retry it.
	ErrWouldBlock = iox.ErrWouldBlock

	// ErrMore indicates that an operation remains active and another completion
	// is expected. The result may be zero. Raw backend decoding may surface it
	// as an iox outcome; multishot consumers observe liveness
	// through the More field on [code.hybscloud.com/takt.StreamCompletion] via
	// [StreamBackend].
	ErrMore = iox.ErrMore

	// ErrInvalidParam indicates an invalid parameter or unsupported option
	// combination. Returned by [NewRuntime] for invalid Policy, Framed, or
	// Stream bindings, by [Runtime.Listen] and [Runtime.ListenFD] for a second
	// listener on Framed or ByteStream, by [Runtime.Send] when the data slice
	// is empty, and by [Runtime.RegisterTimer] when the interval is not
	// positive or Framed or ByteStream is active.
	ErrInvalidParam = uring.ErrInvalidParam

	// ErrClosed indicates that the runtime or connection no longer accepts work.
	// Returned by [Runtime.Listen], [Runtime.ListenFD], [Runtime.Connect],
	// [Runtime.Send], [Runtime.RegisterTimer], and [Runtime.Start] once shutdown
	// has been requested, and by [Runtime.Send] when the target connection is
	// unknown or already closing.
	//
	// Note: this is a urex-package sentinel and is not the same value as
	// uring.ErrClosed; errors.Is(urex.ErrClosed, uring.ErrClosed) is false.
	ErrClosed = errors.New("urex: closed")

	// ErrNotStarted indicates the runtime has not been started.
	// Returned by [Runtime.Poll] when called before [Runtime.Start].
	ErrNotStarted = errors.New("urex: not started")

	// ErrAlreadyStarted indicates that [Runtime.Start] has already bound the
	// runtime context. A Runtime has one context for its entire lifecycle.
	ErrAlreadyStarted = errors.New("urex: already started")

	// ErrNotConnected indicates that [Runtime.Send] targeted an outbound
	// connection whose connect completion has not been delivered yet.
	ErrNotConnected = errors.New("urex: not connected")

	// ErrSendQueueFull indicates that a send was rejected before its data was
	// copied because accepting it would exceed a per-connection queue bound.
	// The caller retains ownership. A payload within the byte limit can be
	// retried after HandleWritten. A larger payload can never fit.
	ErrSendQueueFull = errors.New("urex: send queue full")

	// ErrEffPendingDataFull indicates that an effect protocol remained
	// suspended on a non-receive operation while its bounded copied inbound
	// data queue filled. EffHandler reports the error and closes the connection.
	ErrEffPendingDataFull = errors.New("urex: effect pending data full")

	// ErrConnectionAffinity indicates that a connection-scoped effect targeted
	// a connection other than the ambient ConnContext connection.
	ErrConnectionAffinity = errors.New("urex: connection effect affinity violation")

	// ErrUnsupportedEffect indicates that the runtime effect bridge does not
	// support the requested operation in the current execution context.
	ErrUnsupportedEffect = errors.New("urex: unsupported effect operation")

	// ErrDrainTimeout indicates that runtime shutdown could not observe terminal
	// completions for all runtime-owned routes. Runtime retains live routes and
	// their backing resources; a later Shutdown or Stop call retries the drain.
	ErrDrainTimeout = errors.New("urex: stop drain timeout")

	// ErrInvalidHandlerGraph indicates a nil node or a nil pointer on a
	// built-in binding path, an uninitialized runtime-aware handler or
	// service, a new service added after construction, an uninspectable
	// RuntimeBinder, or a custom binder, custom finalizer, or child provider
	// passed by value.
	// Child providers require typed pointer identity even when traversal
	// comes from an embedded handler.
	ErrInvalidHandlerGraph = errors.New("urex: invalid handler graph")

	// ErrHandlerBound indicates that a handler graph node, policy, or native
	// stream provider belongs to another [Runtime]. Bindings remain exclusive
	// after shutdown.
	ErrHandlerBound = errors.New("urex: handler bound to another runtime")
)

// ShutdownError reports that [ListenAndServe] returned before its internally
// created Runtime reached terminal release. Runtime remains owned by the
// caller, which must retry [Runtime.Shutdown] or [Runtime.Stop] on the same
// goroutine after the unresolved completions can settle.
type ShutdownError struct {
	Runtime *Runtime
	Err     error
}

// Error formats the shutdown ownership error.
func (e *ShutdownError) Error() string {
	if e == nil || e.Err == nil {
		return "urex: incomplete shutdown"
	}
	return "urex: incomplete shutdown: " + e.Err.Error()
}

// Unwrap returns the error that prevented terminal release.
func (e *ShutdownError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// GuardViolation is returned when a connection fails a guard rule check.
// Failed names the first rule that did not hold.
type GuardViolation struct {
	Conn   Conn
	Failed string
}

// Error formats the guard violation.
func (e *GuardViolation) Error() string {
	return "urex: guard violation on conn " + connStr(e.Conn) + ": " + e.Failed
}

// ProtocolError represents a typed error during protocol execution.
// It is the error payload for [kont.Throw] in the effect handler dispatch,
// enabling protocols to signal application-level failures that are
// distinct from I/O errors.
type ProtocolError struct {
	Conn Conn
	Err  error
}

// Error formats the protocol error.
func (e *ProtocolError) Error() string {
	msg := "urex: protocol error on conn " + connStr(e.Conn)
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

// Unwrap returns the underlying error.
func (e *ProtocolError) Unwrap() error { return e.Err }

func connStr(c Conn) string {
	// Minimal int-to-string without fmt to avoid the import.
	if c == 0 {
		return "0"
	}
	neg := false
	v := int64(c)
	if v < 0 {
		neg = true
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
