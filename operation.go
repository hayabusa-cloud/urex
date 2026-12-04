// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"time"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

// NopOp is a no-op operation for testing and synchronization.
type NopOp struct{}

// AcceptOp accepts a new connection from a listener socket.
type AcceptOp struct {
	ListenerFD int32
}

// AcceptMultiShotOp accepts connections on a listener through [StreamBackend.Subscribe].
// [Backend.Submit] accepts only one-shot operations. [Runtime.Listen] and
// [Runtime.ListenFD] manage their own accept subscriptions.
type AcceptMultiShotOp struct {
	ListenerFD int32
}

// ConnectOp initiates a connection to a remote address.
type ConnectOp struct {
	FD     int32
	Remote sock.Addr
}

// ReadOp reads from a file descriptor into a buffer.
// Caller must keep Buf valid until the target completion is observed.
//
// On a seekable file, a nonnegative Offset requests that byte position and
// leaves the shared file position unchanged. The zero value requests byte zero.
// Offset -1 uses the current position of the open file description and updates
// it on success. Serialize current-position operations on that description,
// including through duplicated descriptors, when their order matters.
// [Backend.Submit] needs a request context before it validates Offset.
// It returns [ErrWouldBlock] if the pool is full and [ErrInvalidParam] for
// values below -1 once a context is available.
type ReadOp struct {
	FD     int32
	Buf    []byte
	Offset int64
}

// WriteOp writes a buffer to a file descriptor.
// Caller must keep Buf valid until the target completion is observed.
// Offset follows [ReadOp]. On a regular file opened with O_APPEND, Linux
// places writes at EOF even when Offset is nonnegative.
type WriteOp struct {
	FD     int32
	Buf    []byte
	Offset int64
}

// ReadVOp performs vectored read from a file descriptor, starting at file
// offset zero.
// Caller must keep IOVs and their backing buffers valid until the target
// completion is observed.
type ReadVOp struct {
	FD   int32
	IOVs [][]byte
}

// WriteVOp performs a vectored write with a submitted offset of zero.
// On a regular file opened with O_APPEND, Linux places the write at EOF.
// Caller must keep IOVs and their backing buffers valid until the target
// completion is observed.
type WriteVOp struct {
	FD   int32
	IOVs [][]byte
}

// ReadFixedOp reads using a registered buffer at the given index.
// The registered buffer table must remain valid until the target completion is
// observed.
// Offset follows the [ReadOp] rules.
type ReadFixedOp struct {
	FD       int32
	BufIndex int
	Offset   int64
}

// WriteFixedOp writes from a registered buffer at the given index.
// The registered buffer table must remain valid until the target completion is
// observed.
// Offset and append placement follow [WriteOp].
type WriteFixedOp struct {
	FD       int32
	BufIndex int
	N        int
	Offset   int64
}

// ReceiveOp receives data from a socket via the low-level uring receive path.
// If Buf is non-nil, it follows the underlying uring.Receive wrapper semantics:
// MSG_WAITALL is used and caller must keep Buf valid until the target
// completion is observed.
// If Buf is nil, buffer selection from the kernel-provided buffer ring is used.
type ReceiveOp struct {
	FD  int32
	Buf []byte
}

// ReceiveMultiShotOp requests repeated socket receives through [StreamBackend.Subscribe].
// [Backend.Submit] accepts only one-shot operations.
// Buf must be nil: io_uring multishot receive requires buffer selection from a
// kernel-provided buffer ring. Stream completions expose the selected buffer
// identity through [CQEResult].
type ReceiveMultiShotOp struct {
	FD  int32
	Buf []byte
}

// SendOp sends data to a socket via the low-level uring send path.
// Caller must keep Buf valid until the target completion is observed.
type SendOp struct {
	FD  int32
	Buf []byte
}

// CloseOp closes a file descriptor.
type CloseOp struct {
	FD int32
}

// ShutdownOp shuts down part of a full-duplex connection.
type ShutdownOp struct {
	FD  int32
	How int
}

// CancelOp requests cancellation by the live target's kernel token.
// [Backend.Poll] reports the cancel request's own result.
type CancelOp struct {
	Target takt.Token
}

// TimeoutOp expires after Duration with -ETIME. Other completions do not
// satisfy this timer.
type TimeoutOp struct {
	Duration time.Duration
}

// LinkTimeoutOp encodes a kernel linked timeout. Backend.Submit submits each
// operation independently. To attach a deadline, queue the target with
// IOSQE_IO_LINK and its timeout together on an exclusively driven raw ring.
type LinkTimeoutOp struct {
	Duration time.Duration
}

// BindOp binds a socket to an address via IORING_OP_BIND.
type BindOp struct {
	FD   int32
	Addr sock.Addr
}

// ListenOp starts listening on a bound socket via IORING_OP_LISTEN.
type ListenOp struct {
	FD      int32
	Backlog int
}

// SpliceOp transfers up to N bytes from FDIn to FDOut through the kernel.
// At least one descriptor must be a pipe. A regular file uses and advances
// its current position by the number of bytes transferred.
type SpliceOp struct {
	FDOut int32
	FDIn  int32
	N     int
}

// TeeOp duplicates data between two pipes without consuming the source.
type TeeOp struct {
	FDOut  int32
	FDIn   int32
	Length int
}

// SyncOp submits an fsync for FD.
type SyncOp struct {
	FD int32
}

// OpenAtOp resolves a relative Pathname against directory FD.
// A successful completion returns a caller-owned file descriptor in [CQEResult.Res].
type OpenAtOp struct {
	FD        int32
	Pathname  string
	OpenFlags uint32
	Mode      uint32
}

// PollAddOp adds a poll request for the given events.
type PollAddOp struct {
	FD     int32
	Events int
}

// PollRemoveOp removes a previously submitted poll request by the token
// returned from [Backend.Submit] for the matching [PollAddOp]. The removal
// and the target each produce a completion.
type PollRemoveOp struct {
	Target takt.Token
}

// A token-only control can use the private context when the ordinary pool is
// full. Embedding an operation promotes the same submit method, including its
// context type, so selecting a different Go representation preserves admission.
type controlContext uring.SQEContext

type submissionContext interface {
	uring.SQEContext | controlContext
}

type backendOp[C submissionContext] interface {
	submit(ring *uring.Uring, ctx C) error
}

// streamOp is the route-producing counterpart to [backendOp]. Values
// satisfying streamOp remain outside generic [Backend.Submit] because their
// completions require a route/cancel carrier.
type streamOp interface {
	submitStream(ring *uring.Uring, ctx uring.SQEContext) error
}

func (op NopOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.Nop(ctx)
}

func (op AcceptOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.Accept(ctx.WithFD(iofd.FD(op.ListenerFD)))
}

func (op AcceptMultiShotOp) submitStream(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.SubmitAcceptMultishot(
		ctx.WithFD(iofd.FD(op.ListenerFD)),
		uring.WithIOPrio(uring.IORING_ACCEPT_POLL_FIRST),
	)
}

func (op ConnectOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.Connect(ctx.WithFD(iofd.FD(op.FD)), op.Remote)
}

func (op ReadOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	ctx = ctx.WithFD(iofd.FD(op.FD))
	if op.Offset == 0 {
		return ring.Read(ctx, op.Buf)
	}
	return ring.Read(ctx, op.Buf, uring.WithOffset(op.Offset))
}

func (op WriteOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	ctx = ctx.WithFD(iofd.FD(op.FD))
	if op.Offset == 0 {
		return ring.Write(ctx, op.Buf)
	}
	return ring.Write(ctx, op.Buf, uring.WithOffset(op.Offset))
}

func (op ReadVOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.ReadV(ctx.WithFD(iofd.FD(op.FD)), op.IOVs)
}

func (op WriteVOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.WriteV(ctx.WithFD(iofd.FD(op.FD)), op.IOVs)
}

func (op ReadFixedOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	ctx = ctx.WithFD(iofd.FD(op.FD))
	if op.Offset == 0 {
		_, err := ring.ReadFixed(ctx, op.BufIndex)
		return err
	}
	_, err := ring.ReadFixed(ctx, op.BufIndex, uring.WithOffset(op.Offset))
	return err
}

func (op WriteFixedOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	ctx = ctx.WithFD(iofd.FD(op.FD))
	if op.Offset == 0 {
		return ring.WriteFixed(ctx, op.BufIndex, op.N)
	}
	return ring.WriteFixed(ctx, op.BufIndex, op.N, uring.WithOffset(op.Offset))
}

func (op ReceiveOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.ReceiveFD(ctx, iofd.FD(op.FD), op.Buf)
}

func (op ReceiveMultiShotOp) submitStream(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.SubmitReceiveMultishotFD(ctx, iofd.FD(op.FD), op.Buf)
}

func (op SendOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.SendFD(ctx, iofd.FD(op.FD), op.Buf)
}

func (op CloseOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.Close(ctx.WithFD(iofd.FD(op.FD)))
}

func (op ShutdownOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.Shutdown(ctx.WithFD(iofd.FD(op.FD)), op.How)
}

func (op CancelOp) submit(ring *uring.Uring, ctx controlContext) error {
	return ring.AsyncCancel(uring.SQEContext(ctx), uint64(op.Target))
}

func (op TimeoutOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.Timeout(ctx, op.Duration, uring.WithCount(0))
}

func (op LinkTimeoutOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.LinkTimeout(ctx, op.Duration)
}

func (op BindOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.Bind(ctx.WithFD(iofd.FD(op.FD)), op.Addr)
}

func (op ListenOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.Listen(ctx.WithFD(iofd.FD(op.FD)), func(opt *uring.OpOption) {
		opt.Backlog = op.Backlog
	})
}

func (op SpliceOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.Splice(ctx.WithFD(iofd.FD(op.FDOut)), iofd.FD(op.FDIn), op.N)
}

func (op TeeOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.Tee(ctx.WithFD(iofd.FD(op.FDOut)), iofd.FD(op.FDIn), op.Length)
}

func (op SyncOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.Sync(ctx.WithFD(iofd.FD(op.FD)))
}

func (op OpenAtOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.OpenAt(ctx.WithFD(iofd.FD(op.FD)), op.Pathname, op.OpenFlags, op.Mode)
}

func (op PollAddOp) submit(ring *uring.Uring, ctx uring.SQEContext) error {
	return ring.PollAdd(ctx.WithFD(iofd.FD(op.FD)), op.Events)
}

func (op PollRemoveOp) submit(ring *uring.Uring, ctx controlContext) error {
	return ring.PollUpdate(uring.SQEContext(ctx), uint64(op.Target), 0, 0, 0)
}
