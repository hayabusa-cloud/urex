// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"time"

	"code.hybscloud.com/iofd"
)

// timerEntry tracks a registered periodic timer.
type timerEntry struct {
	id       int
	fd       *iofd.TimerFD
	interval time.Duration
	buf      [8]byte // read buffer for timerfd expiration count
}

// timerState manages all registered timers for a Runtime.
type timerState struct {
	timers map[int]*timerEntry
	nextID int
}

func newTimerState() *timerState {
	return &timerState{
		timers: make(map[int]*timerEntry),
	}
}

// register creates a periodic timer that fires at the given interval.
// Returns the timer id for use with HandleTicked.
func (ts *timerState) register(interval time.Duration) (int, *timerEntry, error) {
	tfd, err := iofd.NewTimerFD()
	if err != nil {
		return 0, nil, err
	}

	if err := tfd.ArmDuration(interval, interval); err != nil {
		tfd.Close()
		return 0, nil, err
	}

	ts.nextID++
	id := ts.nextID
	entry := &timerEntry{
		id:       id,
		fd:       tfd,
		interval: interval,
	}
	ts.timers[id] = entry
	return id, entry, nil
}

// remove disarms and closes the timer with the given id.
func (ts *timerState) remove(id int) {
	entry, ok := ts.timers[id]
	if !ok {
		return
	}
	entry.fd.Disarm()
	entry.fd.Close()
	delete(ts.timers, id)
}

// closeAll disarms and closes all timers.
func (ts *timerState) closeAll() {
	for id, entry := range ts.timers {
		entry.fd.Disarm()
		entry.fd.Close()
		delete(ts.timers, id)
	}
}

// findByFD returns the timer entry for a given raw fd, or nil.
// Linear scan is intentional: timer count is small (typically <10),
// so a secondary fd index would add more state than this lookup warrants.
func (ts *timerState) findByFD(fd int32) *timerEntry {
	for _, entry := range ts.timers {
		if entry.fd.Raw() == fd {
			return entry
		}
	}
	return nil
}
