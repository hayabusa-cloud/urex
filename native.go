// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"errors"
	"time"
	"unsafe"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/iobuf"
)

// ErrFramedOnly rejects Runtime.Send on a native Framed or ByteStream endpoint.
var ErrFramedOnly = errors.New("urex: use the bound native transport's TrySend")

// Direction selects one half of a native stream.
type Direction uint8

const (
	Input Direction = iota
	Output
)

// FramedOptions provisions a bounded BinaryStream profile. Zero counts select
// 128 residents, eight output blocks and records per resident, and 64 decoder
// calls per endpoint per Poll. Blocks are 8 KiB; a record uses at most two.
// MaxMessage defaults to 16 KiB and cannot exceed it. Callbacks run on the owner
// and must not block. Chunk data is read-only and borrowed for its callback.
type FramedOptions struct {
	Residents, Blocks, Records, Quantum int
	MaxMessage                          int
	// InputBlocks opts into suffix receives and block rotation while earlier
	// chunks are retained. Zero uses one block unless Messages is enabled.
	// All selected input backing is reserved at endpoint admission.
	InputBlocks int
	// Messages enables whole-message input and bounds assembling, queued and
	// consumer-held messages together. InboxSlots bounds only the queue and
	// defaults to Messages. OnChunk must be nil in this mode. InputBlocks must
	// cover Messages times the maximum payload spans, 1 + ceil((MaxMessage-1)/8192).
	// Zero selects that minimum.
	Messages, InboxSlots int
	// AssemblyTimeout starts at the first consumed header byte, independently
	// of fixed and idle deadlines. Zero disables this deadline.
	AssemblyTimeout time.Duration
	OnChunk         func(Endpoint, InputChunk)
	OnReceipt       func(Receipt)
	OnEnd           func(Endpoint, Direction)
}

// Framed binds native storage and incremental framing to one Runtime. It uses
// existing iobuf storage and framer wire semantics. All methods and returned
// capabilities are owner-goroutine only; never copy Framed or mutate a sealed
// record. Ordinary kernel socket copies remain; payloads are not copied between
// the provider, codec and host operations.
type Framed struct {
	options   FramedOptions
	runtime   *Runtime
	conns     []framedConn
	stream    *ByteStream
	pumpStart int // 2*i for a read position, 2*i+1 for writer i
	readLag   int // read position i visits resident (i-readLag) mod len(conns)
}

type framedConn struct {
	endpoint                                 Endpoint
	state                                    connSendState
	inputs                                   []inputBlock
	active                                   int
	messages                                 []messageRecord
	messageFree, assembling, outstanding     int
	inbox                                    []int
	inboxHead, inboxLength                   int
	inputErr                                 error
	inputNoticed                             bool
	blocks                                   []iobuf.MediumBuffer
	free                                     []int
	freeN                                    int
	records                                  []frameRecord
	record                                   int
	head, tail                               int
	decoder                                  framer.Decoder
	cursor, length, loans                    int
	inputEnd, outputEnd, outputDone, settled bool
	inputCharge, controlCharge               Reservation
}

type frameRecord struct {
	generation                        uint64
	phase                             uint8
	blocks                            [2]int
	count, size, length, offset, next int
	header                            [framer.MaxHeaderSize]byte
	headerLen                         int
	charge                            Reservation
	result                            SendResult
	host                              bool
}

const (
	frameDraft uint8 = iota + 1
	frameSealed
	frameQueued
	frameReceipt
)

// NewFramed cold-provisions all payload and metadata storage. Bind it through
// RuntimeOptions.Framed together with a Policy of the same resident capacity.
// Budget must cover every selected input, output, receipt and retained loan.
// Runtime attaches the framed connection after both input and control reservations
// succeed. If control is unavailable, it returns the input reservation.
func NewFramed(o FramedOptions) (*Framed, error) {
	if o.Residents == 0 {
		o.Residents = 128
	}
	if o.Blocks == 0 {
		o.Blocks = 8
	}
	if o.Records == 0 {
		o.Records = 8
	}
	if o.Quantum == 0 {
		o.Quantum = 64
	}
	if o.MaxMessage == 0 {
		o.MaxMessage = 16384
	}
	if o.Messages < 0 || o.InboxSlots < 0 || o.AssemblyTimeout < 0 ||
		o.Messages == 0 && (o.InboxSlots != 0 || o.AssemblyTimeout != 0) || o.Messages > 0 && o.OnChunk != nil {
		return nil, ErrInvalidParam
	}
	if o.Messages > 0 {
		if o.InboxSlots == 0 {
			o.InboxSlots = o.Messages
		}
		if o.InboxSlots > o.Messages {
			return nil, ErrInvalidParam
		}
		if o.MaxMessage < 1 || o.MaxMessage > 16384 {
			return nil, ErrInvalidParam
		}
		spans := inputEnvelope(o.MaxMessage)
		if o.Messages > int(^uint(0)>>1)/spans {
			return nil, ErrInvalidParam
		}
		minimum := o.Messages * spans
		if o.InputBlocks == 0 {
			o.InputBlocks = minimum
		}
		if o.InputBlocks < minimum {
			return nil, ErrInvalidParam
		}
	}
	if o.InputBlocks == 0 {
		o.InputBlocks = 1
	}
	if o.Residents < 1 || o.Residents > int(^uint(0)>>1)/32 || o.Blocks < 1 || o.Records < 1 || o.Quantum < 1 ||
		o.MaxMessage < 1 || o.MaxMessage > 16384 || o.InputBlocks < 1 || o.InputBlocks > int(^uint(0)>>1)/8192 ||
		!policyAllocationFits(o.Residents, unsafe.Sizeof(framedConn{})) ||
		!policyAllocationFits(o.Blocks, unsafe.Sizeof(iobuf.MediumBuffer{})) ||
		!policyAllocationFits(o.Records, unsafe.Sizeof(frameRecord{})) ||
		!policyAllocationFits(o.Messages, unsafe.Sizeof(messageRecord{})) ||
		!policyAllocationFits(o.InputBlocks, unsafe.Sizeof(inputBlock{})) {
		return nil, ErrInvalidParam
	}
	f := &Framed{options: o, conns: make([]framedConn, o.Residents)}
	for i := range f.conns {
		c := &f.conns[i]
		c.inputs = make([]inputBlock, o.InputBlocks)
		c.messages = make([]messageRecord, o.Messages)
		c.inbox = make([]int, o.InboxSlots)
		c.blocks = make([]iobuf.MediumBuffer, o.Blocks)
		c.free = make([]int, o.Blocks)
		c.records = make([]frameRecord, o.Records)
	}
	return f, nil
}

func (f *Framed) prepare(e Endpoint) error {
	input, err := e.owner.reserve(e, Resources{Bytes: 8192 * f.options.InputBlocks, Blocks: f.options.InputBlocks, Requests: 2}, false)
	if err != nil {
		return err
	}
	control, err := e.owner.reserve(e, Resources{Requests: 2}, true)
	if err != nil {
		_ = input.Return()
		return err
	}
	c := &f.conns[e.slot]
	c.endpoint = e
	c.state = connSendState{endpoint: e}
	c.record, c.head, c.tail = 0, -1, -1
	c.freeN = len(c.free)
	for i := range c.free {
		c.free[i] = i
	}
	// Every local storage identity is scoped to the newly admitted endpoint.
	for i := range c.records {
		c.records[i].generation = 0
		c.records[i].next = i + 1
	}
	c.records[len(c.records)-1].next = -1
	c.decoder, _ = framer.NewDecoder(nil, uint64(f.options.MaxMessage))
	c.cursor, c.length, c.loans = 0, 0, 0
	c.active = 0
	c.outstanding, c.inboxHead, c.inboxLength = 0, 0, 0
	c.messageFree, c.assembling = 0, -1
	c.inputErr, c.inputNoticed = nil, false
	for i := range c.messages {
		c.messages[i].generation = 0
		c.messages[i].next = i + 1
	}
	if len(c.messages) > 0 {
		c.messages[len(c.messages)-1].next = -1
	}
	for i := range c.inputs {
		c.inputs[i].generation = 0
		c.inputs[i].end, c.inputs[i].loans = 0, 0
	}
	c.inputEnd, c.outputEnd, c.outputDone, c.settled = false, false, false, false
	c.inputCharge, c.controlCharge = input, control
	return nil
}

func (f *Framed) lookup(e Endpoint) *framedConn {
	if f.runtime == nil || e.owner != f.runtime.opts.Policy.policyState() || e.generation == 0 {
		return nil
	}
	c := &f.conns[e.slot]
	if c.endpoint != e || e.owner.lookup(e) == nil {
		return nil
	}
	return c
}

func (f *Framed) outputClosed(e Endpoint, c *framedConn) bool {
	return c == nil || c.outputEnd || f.runtime.isStopping() || !e.owner.slots[e.slot].life.live()
}

// Draft grants exclusive mutable access to at most two provider blocks. End
// all byte borrows before Commit or Abort; copies do not duplicate authority.
type Draft struct {
	owner      *Framed
	endpoint   Endpoint
	slot       int
	generation uint64
}

// Borrow charges the full backing and receipt capacity before lending storage.
// ErrWouldBlock transfers nothing. A zero-size draft represents an empty frame.
// Once the runtime receives a shutdown request, Borrow returns ErrClosed.
func (f *Framed) Borrow(e Endpoint, size int) (Draft, error) {
	c := f.lookup(e)
	if f.outputClosed(e, c) {
		return Draft{}, ErrClosed
	}
	if size < 0 || size > f.options.MaxMessage {
		return Draft{}, ErrInvalidParam
	}
	n := (size + 8191) / 8192
	if c.record < 0 || n > c.freeN {
		e.owner.observe(e, PressureObservation, 1)
		return Draft{}, ErrWouldBlock
	}
	headerBytes, headerSpans := framer.MaxHeaderSize, 1
	if f.stream != nil {
		headerBytes, headerSpans = 0, 0
	}
	charge, err := e.owner.reserve(e, Resources{Bytes: n*8192 + headerBytes, Blocks: n, Records: 1, Spans: n + headerSpans, Receipts: 1}, false)
	if err != nil {
		return Draft{}, err
	}
	i := c.record
	r := &c.records[i]
	c.record = r.next
	r.generation++
	if r.generation == 0 {
		_ = charge.Return()
		return Draft{}, ErrWouldBlock
	}
	r.phase, r.count, r.size, r.length, r.offset, r.next = frameDraft, n, size, 0, 0, -1
	r.charge, r.result, r.host = charge, SendResult{}, false
	for j := range n {
		c.freeN--
		r.blocks[j] = c.free[c.freeN]
	}
	return Draft{f, e, i, r.generation}, nil
}

func (d Draft) lookup(phase uint8) (*framedConn, *frameRecord) {
	if d.owner == nil {
		return nil, nil
	}
	c := d.owner.lookup(d.endpoint)
	if c == nil {
		return nil, nil
	}
	r := &c.records[d.slot]
	if r.generation != d.generation || r.phase != phase {
		return nil, nil
	}
	return c, r
}

// Bytes returns writable segment 0 or 1, with capacity equal to length. An
// absent segment is nil. A valid draft remains returnable after endpoint stop.
func (d Draft) Bytes(segment int) []byte {
	c, r := d.lookup(frameDraft)
	if r == nil || segment < 0 || segment >= r.count {
		return nil
	}
	n := min(8192, r.size-segment*8192)
	return c.blocks[r.blocks[segment]][:n:n]
}

// Commit seals the first length bytes without copying. The draft and every
// writable view become invalid; return the Record if it is never accepted.
func (d Draft) Commit(length int) (Record, error) {
	_, r := d.lookup(frameDraft)
	if r == nil {
		return Record{}, ErrClosed
	}
	if length < 0 || length > r.size {
		return Record{}, ErrInvalidParam
	}
	r.length = length
	r.headerLen = 0
	if d.owner.stream == nil {
		r.headerLen, _ = framer.EncodeHeader(r.header[:], uint64(length), nil)
	}
	r.phase = frameSealed
	return Record{sealed: d}, nil
}

// Abort returns an uncommitted draft and all of its charged capacity.
func (d Draft) Abort() error {
	c, r := d.lookup(frameDraft)
	if r == nil {
		return ErrClosed
	}
	d.owner.returnRecord(c, d.slot)
	return nil
}

// Record is an immutable provider record. Only successful TrySend transfers
// ownership; rejected records remain returnable or retryable by the caller.
type Record struct{ sealed Draft }

// Return releases a record that has not been accepted for sending.
func (r Record) Return() error {
	d := r.sealed
	c, record := d.lookup(frameSealed)
	if record == nil {
		return ErrClosed
	}
	d.owner.returnRecord(c, d.slot)
	return nil
}

// Receipt identifies one accepted frame. Keep it until both terminal outcome
// and host release have been observed, then Return it. Copies are aliases.
type Receipt struct{ accepted Draft }

// SendResult keeps logical outcome and physical release independent. Done fixes
// Err. When Done is true, Written counts observed payload bytes, excluding the
// header; it may increase until Released if a target completes after stop.
// A failed framed send with Written == 0 can still have sent header bytes.
type SendResult struct {
	Done, Released bool
	Written        int
	Err            error
}

// Observe returns the current receipt state. False denotes a stale handle.
func (r Receipt) Observe() (SendResult, bool) {
	d := r.accepted
	if d.owner == nil {
		return SendResult{}, false
	}
	c := d.owner.lookup(d.endpoint)
	if c == nil {
		return SendResult{}, false
	}
	x := &c.records[d.slot]
	if x.generation != d.generation || x.phase < frameQueued {
		return SendResult{}, false
	}
	return x.result, true
}

// Return reclaims receipt metadata after Done and Released. Until then it
// returns ErrWouldBlock. It never cancels an operation or waits for the kernel.
func (r Receipt) Return() error {
	d := r.accepted
	c, x := d.lookup(frameReceipt)
	if x == nil {
		if _, ok := r.Observe(); ok {
			return ErrWouldBlock
		}
		return ErrClosed
	}
	if !x.result.Done || !x.result.Released {
		return ErrWouldBlock
	}
	d.owner.returnRecord(c, d.slot)
	return nil
}

func (f *Framed) releaseBlocks(c *framedConn, r *frameRecord) {
	count := r.count
	for i := range r.count {
		c.free[c.freeN] = r.blocks[i]
		c.freeN++
	}
	r.count = 0
	r.result.Released = true
	if count > 0 {
		c.endpoint.owner.observe(c.endpoint, ReleaseObservation, uint64(count))
	}
}

func (f *Framed) returnRecord(c *framedConn, i int) {
	r := &c.records[i]
	if !r.result.Released {
		f.releaseBlocks(c, r)
	}
	charge := r.charge
	generation := r.generation
	*r = frameRecord{generation: generation, next: c.record}
	c.record = i
	_ = charge.Return()
}

// TrySend accepts one complete framed record atomically. On nil, it transfers
// the record and returns a receipt, even if SQ pressure delays submission.
// Every error transfers nothing. Records belong to the same endpoint/provider.
func (f *Framed) TrySend(e Endpoint, record Record) (Receipt, error) {
	d := record.sealed
	if d.owner != f || d.endpoint != e {
		return Receipt{}, ErrInvalidParam
	}
	c, r := d.lookup(frameSealed)
	if f.outputClosed(e, c) {
		return Receipt{}, ErrClosed
	}
	conn := e.owner.slots[e.slot].admission.Conn
	if _, pending := f.runtime.pendingConns[conn]; pending {
		return Receipt{}, ErrNotConnected
	}
	if err := f.runtime.opts.Policy.check(e, SendFrontier, time.Now()); err != nil {
		e.owner.abort(e, err)
		return Receipt{}, err
	}
	r.phase = frameQueued
	r.next = -1
	if c.tail < 0 {
		c.head = d.slot
	} else {
		c.records[c.tail].next = d.slot
	}
	c.tail = d.slot
	// Submission occurs only on the owner pump, after acceptance is observable.
	return Receipt{accepted: d}, nil
}

// InputChunk is a borrowed framer chunk. Retain it when needed across callbacks.
// With multiple input blocks, receives advance into unused suffixes and rotate
// without overwriting retained ranges. The single-block profile waits for return.
type InputChunk struct {
	framer.Chunk
	owner      *Framed
	endpoint   Endpoint
	block      int
	generation uint64
}

// Retain obtains an affine loan covering this chunk's backing. The chunk must
// be current in OnChunk; failure transfers nothing. Empty chunks need no loan.
func (c InputChunk) Retain() (InputLoan, error) {
	if len(c.Data) == 0 {
		return InputLoan{}, ErrInvalidParam
	}
	charge, err := c.endpoint.owner.reserve(c.endpoint, Resources{Waiters: 1}, false)
	if err != nil {
		return InputLoan{}, err
	}
	state := &c.owner.conns[c.endpoint.slot]
	state.loans++
	state.inputs[c.block].loans++
	return InputLoan{chunk: c, charge: charge}, nil
}

// InputLoan retains immutable input across owner turns, including after stop.
// End all Data borrows before Return. Copies do not duplicate the loan.
type InputLoan struct {
	chunk  InputChunk
	charge Reservation
}

// Data returns the retained bytes until Return succeeds.
func (l InputLoan) Data() []byte { return l.chunk.Data }

// Return releases the input loan once, without acquiring queue capacity.
func (l InputLoan) Return() error {
	p := l.charge.ledger
	if p == nil {
		return ErrClosed
	}
	x := &p.claims[l.charge.slot]
	if !x.live || x.generation != l.charge.generation {
		return ErrClosed
	}
	c := &l.chunk.owner.conns[l.chunk.endpoint.slot]
	block := &c.inputs[l.chunk.block]
	if block.generation != l.chunk.generation {
		return ErrClosed
	}
	block.loans--
	c.loans--
	l.chunk.owner.releaseInput(c)
	return l.charge.Return()
}
