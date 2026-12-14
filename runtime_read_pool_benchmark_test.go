// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in the LICENSE file.

//go:build linux && (amd64 || arm64 || riscv64 || loong64)

package urex

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"testing"
	"time"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

type poolReaderState struct {
	record                [poolRecordSize]byte
	fill, id, next        int
	ordinal, live, booked int
	pooled                bool
}

type poolWave struct {
	due, scheduled, transit, firstSend int64
	pooled, ordered                    int
}

type poolObserver struct {
	NoopHandler
	rt                              *Runtime
	warm                            chan struct{}
	active                          map[Conn]*poolReaderState
	free                            []*poolReaderState
	seen                            []bool
	waves                           []poolWave
	port                            uint16
	accepts, closes, hellos, bursts int
	acquired, returned, fullWaves   int
	err                             error
}

func poolRuntimeOptions(slots int) RuntimeOptions {
	o := DefaultRuntimeOptions()
	o.MaxConnections, o.ReadBufferSize = slots, 8192
	o.MaxPendingSends, o.MaxPendingSendBytes = 2, 256
	o.Options = []func(*uring.Options){func(r *uring.Options) {
		r.Entries, r.LockedBufferMem = 256, 1<<18
		r.ReadBufferNum, r.ReadBufferSize = 8, 4096
	}}
	return o
}

func poolListenerPort(l Listener) (uint16, error) {
	fd := iofd.NewFD(l.Fd())
	addr, err := sock.GetSockname(&fd)
	if err != nil {
		return 0, err
	}
	tcp, ok := addr.(*sock.SockaddrInet4)
	if !ok || tcp.Port() == 0 {
		return 0, fmt.Errorf("unexpected loopback listener %v", addr)
	}
	return tcp.Port(), nil
}

func (h *poolObserver) HandleListen(_ context.Context, l Listener) {
	h.port, h.err = poolListenerPort(l)
}

func (h *poolObserver) fail(err error) {
	if h.err == nil {
		h.err = err
		h.rt.Stop()
	}
}

func (h *poolObserver) HandleError(_ context.Context, err error) { h.fail(err) }

func (h *poolObserver) HandleAccept(_ context.Context, c Conn, _ Listener) {
	if h.active[c] != nil || h.accepts >= len(h.seen) {
		h.fail(fmt.Errorf("unexpected admission %d at %d", c, h.accepts))
		return
	}
	var s *poolReaderState
	if n := len(h.free); n > 0 {
		s, h.free = h.free[n-1], h.free[:n-1]
	} else {
		s = new(poolReaderState)
	}
	*s = poolReaderState{id: -1, ordinal: h.accepts, live: len(h.active)}
	if p := h.rt.readPool; p != nil {
		s.booked = len(p.inFlight)
	}
	h.active[c] = s
	h.accepts++
}

func (h *poolObserver) HandleData(_ context.Context, c Conn, data []byte) {
	s := h.active[c]
	if s == nil {
		h.fail(fmt.Errorf("data for unknown connection %d", c))
		return
	}
	if s.next == 0 && s.fill == 0 {
		buf := h.rt.connBufs[c]
		if len(buf) != 8192 {
			h.fail(fmt.Errorf("reader %d has %d read bytes", c, len(buf)))
			return
		}
		if p := h.rt.readPool; p != nil {
			if rented := p.Buffer(c); len(rented) != 0 {
				if &rented[0] != &buf[0] {
					h.fail(fmt.Errorf("reader %d has a different pool backing", c))
					return
				}
				s.pooled = true
				h.acquired++
			}
		}
	}
	for len(data) != 0 {
		n := copy(s.record[s.fill:], data)
		s.fill += n
		data = data[n:]
		if s.fill == poolRecordSize {
			delivered := poolClock(zcall.CLOCK_MONOTONIC)
			if err := h.record(s, delivered); err != nil {
				h.fail(err)
				return
			}
			s.fill = 0
		}
	}
}

func (h *poolObserver) record(s *poolReaderState, delivered int64) error {
	r := &s.record
	id := int(binary.LittleEndian.Uint32(r[0:4]))
	seq := int(binary.LittleEndian.Uint32(r[4:8]))
	due := int64(binary.LittleEndian.Uint64(r[8:16]))
	sent := int64(binary.LittleEndian.Uint64(r[16:24]))
	var want [poolRecordSize]byte
	fillPoolRecord(&want, id, seq, due)
	if id >= len(h.seen) || seq != s.next || sent <= 0 || sent > delivered || !bytes.Equal(r[24:], want[24:]) {
		return fmt.Errorf("invalid record id=%d seq=%d expected seq=%d", id, seq, s.next)
	}
	if seq == 0 {
		if h.seen[id] || due != 0 {
			return fmt.Errorf("invalid reader greeting %d", id)
		}
		s.id, h.seen[id] = id, true
		h.hellos++
		if id >= poolReaders {
			i := (id - poolReaders) % poolArrivals
			w := &h.waves[(id-poolReaders)/poolArrivals]
			if s.pooled {
				w.pooled++
			}
			if id == s.ordinal && s.live == poolReaders+i && s.booked == min(64, poolReaders+i) {
				w.ordered++
			}
		} else if h.hellos == poolReaders {
			close(h.warm)
		}
	} else {
		wave := (seq - 1) / 2
		if id != s.id || id >= poolTalkers || wave >= len(h.waves) || due <= 0 || due > sent {
			return fmt.Errorf("unexpected burst id=%d seq=%d", id, seq)
		}
		w := &h.waves[wave]
		if w.due == 0 {
			w.due, w.scheduled, w.transit = due, delivered-due, delivered-sent
		} else if w.due != due {
			return fmt.Errorf("inconsistent schedule for wave %d", wave)
		}
		if id == 0 && seq%2 == 1 {
			w.firstSend = sent - due
		}
		h.bursts++
	}
	s.next++
	return nil
}

func (h *poolObserver) HandleClose(_ context.Context, fd int32) {
	c := Conn(fd)
	s := h.active[c]
	if s == nil || s.id < 0 || s.fill != 0 || h.rt.sends[c].isReading() ||
		(h.rt.readPool != nil && h.rt.readPool.Buffer(c) != nil) {
		h.fail(fmt.Errorf("incomplete retirement of descriptor %d", fd))
		return
	}
	if s.id < poolTalkers && s.next != 1+2*len(h.waves) {
		h.fail(fmt.Errorf("reader %d retired at sequence %d", s.id, s.next))
		return
	}
	if s.pooled {
		h.returned++
	}
	delete(h.active, c)
	h.free = append(h.free, s)
	h.closes++
	if h.closes == len(h.seen) {
		h.rt.Stop()
	}
}

type poolInterval struct {
	idleCPU, idleWall, start, startCPU int64
	mallocs                            uint64
	err                                error
}

func BenchmarkTCPReadPool(b *testing.B) {
	if os.Getenv(poolClientEnv) == "1" {
		if err := runPoolClient(); err != nil {
			b.Fatal(err)
		}
		return
	}
	b.Run("Pooled64", func(b *testing.B) { runTCPReadPool(b, 64) })
	b.Run("Owned", func(b *testing.B) { runTCPReadPool(b, 0) })
}

func runTCPReadPool(b *testing.B, slots int) {
	b.StopTimer()
	h := &poolObserver{
		warm: make(chan struct{}), active: make(map[Conn]*poolReaderState, poolReaders+poolArrivals),
		seen: make([]bool, poolReaders+poolArrivals*b.N), waves: make([]poolWave, b.N),
	}
	cold := time.Now()
	var err error
	h.rt, err = NewRuntime(h, poolRuntimeOptions(slots))
	if err != nil {
		b.Fatalf("create native benchmark runtime: %v", err)
	}
	defer h.rt.Stop()
	if err := h.rt.Listen("tcp4", "127.0.0.1:0"); err != nil {
		b.Fatal(err)
	}
	if h.err != nil || h.port == 0 {
		b.Fatalf("listener port=%d error=%v", h.port, h.err)
	}
	provision := time.Since(cold)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(b.N)*poolWaveGap+30*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		b.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^$", "-test.bench=^BenchmarkTCPReadPool$", "-test.benchtime=1x")
	cmd.Env = append(os.Environ(), poolClientEnv+"=1")
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	input, err := cmd.StdinPipe()
	if err != nil {
		b.Fatal(err)
	}
	defer input.Close()
	if err := cmd.Start(); err != nil {
		b.Fatal(err)
	}
	childDone := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		if err != nil {
			cancel()
		}
		childDone <- err
	}()
	timed := make(chan poolInterval, 1)
	go func() {
		var m poolInterval
		defer func() { timed <- m }()
		m.err = binary.Write(input, binary.LittleEndian, [2]uint32{uint32(h.port), uint32(b.N)})
		if m.err != nil {
			cancel()
			return
		}
		select {
		case <-h.warm:
		case <-ctx.Done():
			m.err = ctx.Err()
			return
		}
		idleStart, cpu := poolClock(zcall.CLOCK_MONOTONIC), poolClock(poolCPUClock)
		time.Sleep(poolIdleSample)
		m.idleWall, m.idleCPU = poolClock(zcall.CLOCK_MONOTONIC)-idleStart, poolClock(poolCPUClock)-cpu
		// Give testing a measured duration for ordinary -benchtime calibration.
		// The reported ns/op uses the cross-process scheduled start below.
		b.StartTimer()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		m.mallocs, m.startCPU = mem.Mallocs, poolClock(poolCPUClock)
		m.start = poolClock(zcall.CLOCK_MONOTONIC) + int64(time.Millisecond)
		m.err = binary.Write(input, binary.LittleEndian, m.start)
		if m.err != nil {
			cancel()
		}
	}()
	runErr := h.rt.Run(ctx)
	end, cpuEnd := poolClock(zcall.CLOCK_MONOTONIC), poolClock(poolCPUClock)
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	if runErr != nil || h.err != nil {
		cancel()
	}
	m := <-timed
	b.StopTimer()
	childErr := <-childDone
	if h.err != nil || runErr != nil || m.err != nil || childErr != nil {
		b.Fatalf("owner=%v run=%v schedule=%v child=%v %s", h.err, runErr, m.err, childErr, output.Bytes())
	}
	if h.hellos != len(h.seen) || h.closes != h.hellos || len(h.active) != 0 ||
		h.acquired != h.returned || h.bursts != b.N*poolTalkers*2 || !h.rt.stopComplete ||
		(slots == 0 && h.acquired != 0) || (slots > 0 && (h.acquired < poolReaders || len(h.rt.readPool.inFlight) != 0)) {
		b.Fatalf("unreconciled admissions=%d greetings=%d closes=%d acquired=%d returned=%d bursts=%d",
			h.accepts, h.hellos, h.closes, h.acquired, h.returned, h.bursts)
	}
	scheduled, transit := make([]int64, b.N), make([]int64, b.N)
	missed := 0
	for i, w := range h.waves {
		if w.due != m.start+int64(i)*int64(poolWaveGap) {
			b.Fatalf("incorrect burst schedule for wave %d", i)
		}
		if w.ordered == poolArrivals {
			if w.pooled != 16 {
				b.Fatalf("ordered wave %d acquired %d pooled slots", i, w.pooled)
			}
			h.fullWaves++
		}
		scheduled[i], transit[i] = w.scheduled, w.transit
		if w.firstSend > int64(time.Millisecond) {
			missed++
		}
	}
	seconds := float64(end-m.start) / 1e9
	records := float64(h.bursts + h.hellos - poolReaders)
	mib := records * poolRecordSize / (1 << 20)
	b.ReportMetric(float64(end-m.start)/float64(b.N), "ns/op")
	b.ReportMetric(float64(provision.Nanoseconds()), "cold-ns")
	b.ReportMetric(float64(m.idleWall)/1e6, "warm-idle-ms")
	b.ReportMetric(float64(m.idleCPU)*1000/float64(m.idleWall), "idle-CPU-ms/s")
	b.ReportMetric(float64(cpuEnd-m.startCPU)/1e6/mib, "server-CPU-ms/MiB")
	b.ReportMetric(float64((cmd.ProcessState.UserTime()+cmd.ProcessState.SystemTime()).Microseconds())/1000, "client-CPU-ms")
	b.ReportMetric(float64(mem.Mallocs-m.mallocs)/float64(h.hellos-poolReaders), "allocs/new-conn")
	b.ReportMetric(records/seconds, "records/s")
	b.ReportMetric(mib/seconds, "MiB/s")
	b.ReportMetric(float64(h.acquired), "pooled")
	b.ReportMetric(float64(h.returned), "returned")
	b.ReportMetric(float64(h.hellos-h.acquired), "owned")
	if slots > 0 {
		b.ReportMetric(float64(h.fullWaves), "ordered-16+8-waves")
	}
	b.ReportMetric(float64(b.N), "bursts")
	b.ReportMetric(float64(missed), "sends-over-1ms-late")
	for _, metric := range []struct {
		name string
		data []int64
	}{{"scheduled", scheduled}, {"actual", transit}} {
		slices.Sort(metric.data)
		for _, q := range []struct {
			label             string
			permille, minimum int
		}{{"p50", 500, 1}, {"p99", 990, 100}, {"p99.9", 999, 10000}} {
			if b.N >= q.minimum {
				i := (b.N*q.permille+999)/1000 - 1
				b.ReportMetric(float64(metric.data[i]), metric.name+"-"+q.label+"-ns")
			}
		}
	}
}

type poolCloseObserver struct {
	NoopHandler
	conn   Conn
	port   uint16
	err    error
	closed bool
}

func (h *poolCloseObserver) HandleListen(_ context.Context, l Listener) {
	h.port, h.err = poolListenerPort(l)
}

func (h *poolCloseObserver) HandleAccept(_ context.Context, c Conn, _ Listener) { h.conn = c }
func (h *poolCloseObserver) HandleError(_ context.Context, err error)           { h.err = err }
func (h *poolCloseObserver) HandleClose(_ context.Context, fd int32)            { h.closed = Conn(fd) == h.conn }

func TestTCPReadPoolReturnAfterTarget(t *testing.T) {
	h := &poolCloseObserver{conn: -1}
	rt, err := NewRuntime(h, poolRuntimeOptions(1))
	if err != nil {
		if errors.Is(err, uring.ErrPermission) || errors.Is(err, uring.ErrNotSupported) {
			t.Skipf("io_uring unavailable: %v", err)
		}
		t.Fatal(err)
	}
	defer rt.Stop()
	if err := rt.Listen("tcp4", "127.0.0.1:0"); err != nil || h.err != nil {
		t.Fatalf("listen=%v callback=%v", err, h.err)
	}
	peer, err := net.DialTCP("tcp4", nil, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(h.port)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	pollUntil := func(done func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !done() {
			if err := rt.Poll(); err != nil && !errors.Is(err, ErrWouldBlock) {
				t.Fatal(err)
			}
			if h.err != nil || time.Now().After(deadline) {
				t.Fatalf("polling conn=%d closed=%v error=%v", h.conn, h.closed, h.err)
			}
			runtime.Gosched()
		}
	}
	pollUntil(func() bool { return h.conn >= 0 && rt.sends[h.conn].isReading() })
	slot, held := rt.readPool.inFlight[h.conn]
	if !held {
		t.Fatal("accepted read has no pooled buffer")
	}
	if err := rt.Close(h.conn); err != nil && !errors.Is(err, ErrWouldBlock) {
		t.Fatal(err)
	}
	const other = Conn(-1)
	if h.closed || !rt.sends[h.conn].isReading() || rt.readPool.Buffer(h.conn) == nil || rt.readPool.Acquire(other) >= 0 {
		t.Fatal("closing an armed read made its slot reusable before target settlement")
	}
	pollUntil(func() bool { return h.closed })
	if rt.sends[h.conn].isReading() || rt.readPool.Buffer(h.conn) != nil || rt.readPool.Acquire(other) != slot {
		t.Fatal("settling the target did not return its original slot")
	}
	rt.readPool.Release(other)
}
