// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"net/netip"
	"time"
	"unsafe"

	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

// DatagramPath identifies a UDP peer and optional local source/interface.
// Peer must have an IP address and nonzero port. Local may be unspecified;
// Interface selects an interface or IPv6 scope by index. Address zones must be
// empty. A socket that supports IPv4 accepts plain and IPv4-mapped addresses
// for an IPv4 peer or local source. An IPv4 peer received on a dual-stack
// socket retains its mapped address. ECN contains the two ECN bits (0 through 3).
type DatagramPath struct {
	Peer      netip.AddrPort
	Local     netip.Addr
	Interface uint32
	ECN       uint8
}

// DatagramInfo describes a received packet. A complete packet-info message or a
// concrete bind identifies the destination in Local and sets LocalKnown. ECNKnown
// records receipt of the ECN bits, including zero. For a unicast reply to a
// broadcast or multicast packet, keep Peer and Interface and leave Local unset.
// ObservedAt records when the owner observed the CQE. Truncated reports discarded
// payload bytes. ControlTruncated reports lost ancillary data. Fields from
// complete control messages remain available.
type DatagramInfo struct {
	DatagramPath
	ObservedAt                  time.Time
	LocalKnown, ECNKnown        bool
	Truncated, ControlTruncated bool
}

// DatagramOptions provisions one UDP host before activation. Zero counts use
// 8 receive slots, 32 output records, and 1500 bytes per packet. MaxPacket may
// be at most 65535. Callbacks run on the runtime owner and must not block.
// OnReceipt is for queued sends; OnAttempt and OnWritable require Attempts.
type DatagramOptions struct {
	Receives, Records, MaxPacket int
	// Attempts selects TrySubmit instead of the queued TrySend writer.
	Attempts   bool
	OnPacket   func(PacketView)
	OnReceipt  func(PacketReceipt)
	OnAttempt  func(PacketAttempt)
	OnWritable func(PacketWait, error)
	OnError    func(error)
}

// Datagrams owns one UDP socket and bounded packet storage on a Runtime owner.
// Keep the pointer returned by [NewDatagrams]. Do not copy a Datagrams value.
// Mount Middleware before NewRuntime, then transfer a bound socket with BindFD.
// It preserves datagram boundaries and never invokes Handler.HandleData.
// A socket is not a protocol connection; protocol identity and reliability
// belong to the caller. All operations are owner-goroutine only.
type Datagrams struct {
	options                              DatagramOptions
	self                                 *Datagrams
	runtime                              *Runtime
	inputs                               []packetInput
	records                              []packetRecord
	fd                                   int32
	ipv4, ipv6                           bool
	local                                netip.AddrPort
	bound, closing                       bool
	freeInput, freeRecord                int
	head, tail                           int
	outstanding                          int // output records and retained input loans
	rxSlot                               int
	rxToken, txToken, rxCancel, txCancel takt.Token
	rxPoll, txPoll                       bool
	rxCancelRequested, txCancelRequested bool
	txRetired                            *uring.ExtSQE
	queuedTX                             *uring.ExtSQE
	txCancelWanted                       bool
	waitKind                             PacketWaitKind
	waitGeneration, txWaitGeneration     uint64
	dispatchDepth                        int
	rxSQE                                uring.ExtSQE
}

type packetRecord struct {
	buffer             packetBuffer
	generation         uint64
	phase              uint8
	size, length, next int
	path               DatagramPath
	result             DatagramResult
	publishedAt        time.Time
	targetErr          error
}

type packetInput struct {
	buffer                       packetBuffer
	generation                   uint64
	length, next                 int
	info                         DatagramInfo
	delivering, retained, issued bool
}

// NewDatagrams allocates all packet backing before activation. A Datagrams
// instance can bind only one Runtime and one socket during its lifetime.
func NewDatagrams(o DatagramOptions) (*Datagrams, error) {
	if o.Receives == 0 {
		o.Receives = 8
	}
	if o.Records == 0 {
		o.Records = 32
	}
	if o.MaxPacket == 0 {
		o.MaxPacket = 1500
	}
	if o.Receives < 1 || o.Records < 1 || o.MaxPacket < 1 || o.MaxPacket > 65535 ||
		o.Attempts && o.OnReceipt != nil || !o.Attempts && (o.OnAttempt != nil || o.OnWritable != nil) ||
		!policyAllocationFits(o.Receives, unsafe.Sizeof(packetInput{})) ||
		!policyAllocationFits(o.Records, unsafe.Sizeof(packetRecord{})) ||
		!policyAllocationFits(o.Receives, uintptr(o.MaxPacket)) ||
		!policyAllocationFits(o.Records, uintptr(o.MaxPacket)) {
		return nil, ErrInvalidParam
	}
	p := &Datagrams{options: o, fd: -1, head: -1, tail: -1, rxSlot: -1,
		inputs: make([]packetInput, o.Receives), records: make([]packetRecord, o.Records)}
	p.self = p
	if !o.Attempts {
		// The FIFO head and its writability wait use this one context in turn.
		p.queuedTX = new(uring.ExtSQE)
		storeToken(p.queuedTX, tokenFromContext(uring.PackExtended(p.queuedTX)))
	}
	in, out := make([]byte, o.Receives*o.MaxPacket), make([]byte, o.Records*o.MaxPacket)
	for i := range p.inputs {
		p.inputs[i].buffer.data = in[i*o.MaxPacket : (i+1)*o.MaxPacket : (i+1)*o.MaxPacket]
		p.inputs[i].next = i + 1
	}
	p.inputs[len(p.inputs)-1].next = -1
	for i := range p.records {
		p.records[i].buffer.data = out[i*o.MaxPacket : (i+1)*o.MaxPacket : (i+1)*o.MaxPacket]
		p.records[i].next = i + 1
	}
	p.records[len(p.records)-1].next = -1
	return p, nil
}

// Middleware registers this host's service and mandatory shutdown independently
// of optional Handler delivery. Multiple paths to the same host share one
// registration. Downstream event order is unchanged.
func (p *Datagrams) Middleware() Middleware {
	return func(next Handler) Handler { return newServiceHandler(next, p) }
}

func (p *Datagrams) runtimeDatagrams() *Datagrams { return p }

func (p *Datagrams) register(r *Runtime) {
	if p.runtime != nil {
		return
	}
	p.runtime = r
	storeToken(&p.rxSQE, tokenFromContext(uring.PackExtended(&p.rxSQE)))
	r.datagrams = append(r.datagrams, p)
}

// LocalAddr returns the bound socket address, including the numeric interface
// zone on a scoped IPv6 bind. See [DatagramInfo] for a packet's destination.
func (p *Datagrams) LocalAddr() netip.AddrPort { return p.local }

// Close rejects further admission and requests retirement. Continue Runtime
// polling (or Shutdown) and return all drafts, records, receipts and input loans.
// Close does not promise that kernel requests have terminated. It is idempotent.
func (p *Datagrams) Close() { p.closing = true }

// Retired reports complete settlement, including caller-held capabilities.
// Physical socket closure can precede return of packet loans and receipts.
func (p *Datagrams) Retired() bool {
	return p.closing && p.fd < 0 && p.rxToken == 0 && p.txToken == 0 &&
		p.rxCancel == 0 && p.txCancel == 0 && p.outstanding == 0 && p.dispatchDepth == 0
}

func (p *Datagrams) active() bool {
	return p.self == p && p.bound && !p.closing && !p.runtime.isStopping()
}

// Borrow reserves a writable output record. Capacity pressure returns
// ErrWouldBlock without transferring or consuming any caller resource.
// A record retires when its final generation is returned.
func (p *Datagrams) Borrow(size int) (PacketDraft, error) {
	if !p.active() {
		return PacketDraft{}, ErrClosed
	}
	if size < 0 || size > p.options.MaxPacket {
		return PacketDraft{}, ErrInvalidParam
	}
	if p.freeRecord < 0 {
		return PacketDraft{}, ErrWouldBlock
	}
	i := p.freeRecord
	r := &p.records[i]
	p.freeRecord = r.next
	r.generation++
	r.phase, r.size, r.length, r.next = frameDraft, size, 0, -1
	r.result = DatagramResult{}
	p.outstanding++
	return PacketDraft{p, i, r.generation}, nil
}

// PacketDraft is a writable packet reservation. Commit consumes it; Abort
// returns it. Copies are aliases, not additional reservations.
type PacketDraft struct {
	owner      *Datagrams
	slot       int
	generation uint64
}

func (d PacketDraft) lookup(phase uint8) *packetRecord {
	if d.owner == nil {
		return nil
	}
	r := &d.owner.records[d.slot]
	if r.generation != d.generation || r.phase != phase {
		return nil
	}
	return r
}

// Bytes returns writable storage clipped to the reserved size.
func (d PacketDraft) Bytes() []byte {
	if r := d.lookup(frameDraft); r != nil {
		return r.buffer.data[:r.size:r.size]
	}
	return nil
}

// Commit seals one atomic datagram and its path. Empty datagrams are valid.
// Rejection leaves the draft writable; success invalidates all writable views.
func (d PacketDraft) Commit(length int, path DatagramPath) (Packet, error) {
	r := d.lookup(frameDraft)
	if r == nil {
		return Packet{}, ErrClosed
	}
	if length < 0 || length > r.size || !d.owner.validPath(path) {
		return Packet{}, ErrInvalidParam
	}
	r.length, r.path, r.phase = length, path, frameSealed
	return Packet{sealed: d}, nil
}

// Abort returns an uncommitted reservation, including after Close.
func (d PacketDraft) Abort() error {
	if d.lookup(frameDraft) == nil {
		return ErrClosed
	}
	d.owner.returnRecord(d.slot)
	return nil
}

// Packet is a sealed datagram. Successful TrySend or TrySubmit consumes it;
// rejection leaves it retryable or returnable. Its backing must remain immutable.
type Packet struct{ sealed PacketDraft }

// Return releases a packet that has not been accepted.
func (p Packet) Return() error {
	d := p.sealed
	if d.lookup(frameSealed) == nil {
		return ErrClosed
	}
	d.owner.returnRecord(d.slot)
	return nil
}

// TrySend atomically accepts a sealed packet from this host. Accepted packets
// retain FIFO order, including across EAGAIN. A short send is a failed datagram;
// its suffix is never resubmitted. Success is not peer acknowledgment.
func (p *Datagrams) TrySend(packet Packet) (PacketReceipt, error) {
	d := packet.sealed
	if d.owner != p || p.options.Attempts {
		return PacketReceipt{}, ErrInvalidParam
	}
	r := d.lookup(frameSealed)
	if r == nil || p.closing || p.runtime.isStopping() {
		return PacketReceipt{}, ErrClosed
	}
	r.phase = frameQueued
	if p.tail < 0 {
		p.head = d.slot
	} else {
		p.records[p.tail].next = d.slot
	}
	p.tail = d.slot
	return PacketReceipt{queued: d}, nil
}

// DatagramResult separates the local outcome from backing release. ObservedAt
// is the target CQE observation time, not a network transmission timestamp.
// As with SendResult, late positive target progress may increase Written after
// Close fixes Done/Err, until Released is true.
type DatagramResult struct {
	SendResult
	ObservedAt time.Time
}

// PacketReceipt owns observation and return of an accepted output record.
type PacketReceipt struct{ queued PacketDraft }

// Observe returns the current result, or false for an invalidated receipt.
func (p PacketReceipt) Observe() (DatagramResult, bool) {
	d := p.queued
	r := d.lookup(frameQueued)
	if r == nil {
		r = d.lookup(frameReceipt)
	}
	if r == nil {
		return DatagramResult{}, false
	}
	return r.result, true
}

// Return releases a terminal receipt and its record.
// Before target release it returns ErrWouldBlock without changing ownership.
func (p PacketReceipt) Return() error {
	d := p.queued
	if r := d.lookup(frameQueued); r != nil {
		return ErrWouldBlock
	}
	if d.lookup(frameReceipt) == nil {
		return ErrClosed
	}
	d.owner.returnRecord(d.slot)
	return nil
}

func (p *Datagrams) returnRecord(i int) {
	r := &p.records[i]
	r.phase = 0
	if r.generation != ^uint64(0) {
		r.next, p.freeRecord = p.freeRecord, i
	}
	p.outstanding--
}

// PacketView is a callback-scoped input borrow. Retain it before returning from
// OnPacket to preserve its payload and ancillary backing. Do not mutate either.
type PacketView struct {
	owner      *Datagrams
	input      int
	generation uint64
}

// Bytes returns the received payload, including an empty slice for an empty packet.
func (v PacketView) Bytes() []byte {
	b := &v.owner.inputs[v.input]
	return b.buffer.data[:b.length:b.length]
}

// Control returns the raw ancillary bytes, with capacity clipped to length.
func (v PacketView) Control() []byte {
	b := &v.owner.inputs[v.input].buffer
	n := min(int(b.msg.Controllen), len(b.control))
	return b.control[:n:n]
}

// Info returns the received address, ECN, truncation and observation facts.
func (v PacketView) Info() DatagramInfo { return v.owner.inputs[v.input].info }

// Retain holds this input slot and all metadata until PacketLoan.Return.
// Each callback can issue one loan, even if it returns that loan before exit.
func (v PacketView) Retain() (PacketLoan, error) {
	if v.owner == nil {
		return PacketLoan{}, ErrClosed
	}
	b := &v.owner.inputs[v.input]
	if b.generation != v.generation || !b.delivering {
		return PacketLoan{}, ErrClosed
	}
	if b.issued {
		return PacketLoan{}, ErrWouldBlock
	}
	b.issued, b.retained = true, true
	v.owner.outstanding++
	return PacketLoan{retained: v}, nil
}

// PacketLoan retains one packet and its control metadata. Copies are aliases.
type PacketLoan struct{ retained PacketView }

// View returns the retained borrow while the loan remains valid.
func (l PacketLoan) View() (PacketView, bool) {
	v := l.retained
	if v.owner == nil {
		return PacketView{}, false
	}
	b := &v.owner.inputs[v.input]
	return v, b.generation == v.generation && b.retained
}

// Return releases the input slot. Duplicate or stale returns fail with ErrClosed.
func (l PacketLoan) Return() error {
	v, ok := l.View()
	if !ok {
		return ErrClosed
	}
	v.owner.inputs[v.input].retained = false
	v.owner.outstanding--
	v.owner.returnInput(v.input)
	return nil
}

// The callback and its loan may finish in either order. The later return
// makes the slot available if another view can still be issued.
func (p *Datagrams) returnInput(slot int) {
	b := &p.inputs[slot]
	if !b.delivering && !b.retained && b.generation != ^uint64(0) {
		b.next, p.freeInput = p.freeInput, slot
	}
}
