// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import "code.hybscloud.com/iobuf"

// ReadBufferTier determines the iobuf tier used for connection read buffers.
// The default is [iobuf.TierMedium] (8 KiB), suitable for most workloads.
// Adjust to [iobuf.TierSmall] (2 KiB) for many low-throughput connections
// or [iobuf.TierBig] (32 KiB) for bulk transfer.
type ReadBufferTier = iobuf.BufferTier

// Buffer tier re-exports for convenience in RuntimeOptions.
const (
	TierPico   = iobuf.TierPico   // 32 B
	TierNano   = iobuf.TierNano   // 128 B
	TierMicro  = iobuf.TierMicro  // 512 B
	TierSmall  = iobuf.TierSmall  // 2 KiB
	TierMedium = iobuf.TierMedium // 8 KiB default
	TierBig    = iobuf.TierBig    // 32 KiB
	TierLarge  = iobuf.TierLarge  // 128 KiB
	TierGreat  = iobuf.TierGreat  // 512 KiB
	TierHuge   = iobuf.TierHuge   // 2 MiB
	TierVast   = iobuf.TierVast   // 8 MiB
	TierGiant  = iobuf.TierGiant  // 32 MiB
	TierTitan  = iobuf.TierTitan  // 128 MiB
)

// ReadPool manages pre-allocated read buffers for connection I/O.
// Each [iobuf.BoundedPool] slot holds one buffer of the requested tier.
// Runtime acquires a raw connection's buffer when arming its first receive.
// Closing releases the slot once any receive target using it has settled.
// A disconnect callback can run while the target still holds the slot.
// Not safe for concurrent use by multiple goroutines.
type ReadPool struct {
	bufSize  int
	slots    *iobuf.BoundedPool[[]byte]
	inFlight map[Conn]int // conn → pool index
}

// NewReadPool creates a buffer pool for connection read buffers.
// capacity is the requested number of pooled slots; iobuf rounds it up to a
// power of two. tier selects any valid iobuf buffer size tier. Invalid tiers
// use [TierMedium].
func NewReadPool(capacity int, tier iobuf.BufferTier) *ReadPool {
	if tier < iobuf.TierPico || tier >= iobuf.TierEnd {
		tier = iobuf.TierMedium
	}
	size := tier.Size()
	slots := iobuf.NewBoundedPool[[]byte](capacity)
	slots.Fill(func() []byte { return make([]byte, size) })
	slots.SetNonblock(true)

	return &ReadPool{
		bufSize:  size,
		slots:    slots,
		inFlight: make(map[Conn]int),
	}
}

// Acquire gets a buffer index for a connection. Returns -1 if the pool
// is exhausted (non-blocking).
func (rp *ReadPool) Acquire(conn Conn) int {
	if idx, ok := rp.inFlight[conn]; ok {
		return idx
	}
	idx, err := rp.slots.Get()
	if err != nil {
		return -1
	}
	rp.inFlight[conn] = idx
	return idx
}

// Release returns a connection's buffer to the pool.
// Caller must end all borrowed views and settle any I/O using the buffer first.
func (rp *ReadPool) Release(conn Conn) {
	if idx, ok := rp.inFlight[conn]; ok {
		delete(rp.inFlight, conn)
		rp.slots.Put(idx)
	}
}

// Buffer returns a borrowed byte view for a connection's acquired pool
// slot. The returned []byte is valid until [ReadPool.Release] for conn.
// Caller must not retain references after Release. It returns nil when the
// connection does not currently hold a pooled buffer.
func (rp *ReadPool) Buffer(conn Conn) []byte {
	idx, ok := rp.inFlight[conn]
	if !ok {
		return nil
	}
	return rp.slots.Value(idx)
}

// Size returns the buffer size for this pool's tier.
func (rp *ReadPool) Size() int {
	return rp.bufSize
}

// AlignBufferSize returns the size of the smallest iobuf tier that can hold
// the requested byte count. Requests above the largest tier use TierTitan.
func AlignBufferSize(size int) int {
	return iobuf.BufferSizeFor(size)
}

// TierByBufSize returns the smallest iobuf tier that fits the given buffer
// size. Sizes above the largest tier map to [TierTitan].
func TierByBufSize(size int) iobuf.BufferTier {
	return iobuf.TierBySize(size)
}
