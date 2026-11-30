// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in the LICENSE file.

//go:build linux && (amd64 || arm64 || riscv64 || loong64)

package urex

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"
	"unsafe"

	"code.hybscloud.com/zcall"
)

const (
	poolReaders    = 48
	poolArrivals   = 24
	poolRetire     = 16
	poolTalkers    = 4
	poolRecordSize = 128
	poolWaveGap    = 10 * time.Millisecond
	poolIdleSample = 100 * time.Millisecond
	poolClientEnv  = "UREX_BENCH_TCP_POOL_CHILD"
	poolCPUClock   = 2 // Linux CLOCK_PROCESS_CPUTIME_ID
)

// Linux CLOCK_MONOTONIC is shared by the two processes in the same time
// namespace. CLOCK_PROCESS_CPUTIME_ID (2) counts only the calling process.
func poolClock(clock uintptr) int64 {
	var ts zcall.Timespec
	if _, errno := zcall.Syscall4(syscall.SYS_CLOCK_GETTIME, clock, uintptr(unsafe.Pointer(&ts)), 0, 0); errno != 0 {
		panic(zcall.Errno(errno))
	}
	return ts.Sec*int64(time.Second) + ts.Nsec
}

func waitPoolSchedule(at int64) {
	time.Sleep(time.Duration(at - poolClock(zcall.CLOCK_MONOTONIC)))
}

func poolReplacement(wave, i int) int {
	return poolTalkers + (wave*poolRetire+i)%(poolReaders-poolTalkers)
}

// The tag covers the bytes following the four header fields. A repeated,
// missing, truncated or misrouted TCP record is detectable by the receiver.
func fillPoolRecord(record *[poolRecordSize]byte, id, seq int, due int64) {
	binary.LittleEndian.PutUint32(record[0:4], uint32(id))
	binary.LittleEndian.PutUint32(record[4:8], uint32(seq))
	binary.LittleEndian.PutUint64(record[8:16], uint64(due))
	for i := 24; i < len(record); i++ {
		record[i] = byte(id*37 + seq*17 + i)
	}
}

func writePoolRecord(c *net.TCPConn, id, seq int, due int64) error {
	var record [poolRecordSize]byte
	fillPoolRecord(&record, id, seq, due)
	binary.LittleEndian.PutUint64(record[16:24], uint64(poolClock(zcall.CLOCK_MONOTONIC)))
	n, err := c.Write(record[:])
	if err == nil && n != len(record) {
		err = io.ErrShortWrite
	}
	return err
}

func openPoolReader(addr *net.TCPAddr, id int) (*net.TCPConn, error) {
	c, err := net.DialTCP("tcp4", nil, addr)
	if err != nil {
		return nil, err
	}
	if err = c.SetNoDelay(true); err == nil {
		err = writePoolRecord(c, id, 0, 0)
	}
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// The parent sends its ephemeral port and wave count, then releases the
// warmed readers once. All subsequent actions use absolute times, independent
// of server delivery or connection retirement.
func runPoolClient() error {
	var config [2]uint32
	if err := binary.Read(os.Stdin, binary.LittleEndian, &config); err != nil {
		return err
	}
	if config[0] == 0 || config[0] > 65535 || config[1] == 0 {
		return fmt.Errorf("invalid read-pool workload")
	}
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(config[0])}
	var active [poolReaders]*net.TCPConn
	var arrivals [poolArrivals]*net.TCPConn
	defer func() {
		for _, group := range [][]*net.TCPConn{active[:], arrivals[:]} {
			for _, c := range group {
				if c != nil {
					_ = c.Close()
				}
			}
		}
	}()
	for i := range active {
		c, err := openPoolReader(addr, i)
		if err != nil {
			return err
		}
		active[i] = c
	}
	var start int64
	if err := binary.Read(os.Stdin, binary.LittleEndian, &start); err != nil {
		return err
	}
	for wave := range int(config[1]) {
		due := start + int64(wave)*int64(poolWaveGap)
		waitPoolSchedule(due)
		for id := range poolTalkers {
			for part := range 2 {
				if err := writePoolRecord(active[id], id, 1+2*wave+part, due); err != nil {
					return err
				}
			}
		}
		waitPoolSchedule(due + int64(2*time.Millisecond))
		for i := range arrivals {
			c, err := openPoolReader(addr, poolReaders+poolArrivals*wave+i)
			if err != nil {
				return err
			}
			arrivals[i] = c
		}
		waitPoolSchedule(due + int64(6*time.Millisecond))
		for i := range poolRetire {
			slot := poolReplacement(wave, i)
			if err := active[slot].Close(); err != nil {
				return err
			}
			active[slot], arrivals[i] = arrivals[i], nil
		}
		waitPoolSchedule(due + int64(8*time.Millisecond))
		for i := poolRetire; i < poolArrivals; i++ {
			if err := arrivals[i].Close(); err != nil {
				return err
			}
			arrivals[i] = nil
		}
	}
	return nil
}

// WorkflowClockForTest supplies the same Linux clock to the external workflow benchmark.
func WorkflowClockForTest(clock uintptr) int64 { return poolClock(clock) }
