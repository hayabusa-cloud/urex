// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"testing"

	"code.hybscloud.com/urex"
)

func TestParticipantGetSet(t *testing.T) {
	ps := urex.NewParticipants[string]()

	conn := urex.Conn(42)
	p := ps.Add(conn, "hello")

	if p.Conn() != conn {
		t.Errorf("Conn = %d, want %d", p.Conn(), conn)
	}
	if p.Userdata() != "hello" {
		t.Errorf("Userdata = %q, want %q", p.Userdata(), "hello")
	}

	p.SetUserdata("world")
	if p.Userdata() != "world" {
		t.Errorf("Userdata after set = %q, want %q", p.Userdata(), "world")
	}
}

func TestParticipantsZeroValueIsReady(t *testing.T) {
	var ps urex.Participants[string]
	p := ps.Add(42, "ready")
	if got, ok := ps.Get(42); !ok || got != p || got.Userdata() != "ready" {
		t.Fatalf("zero-value Participants Get = (%#v,%v), want inserted participant", got, ok)
	}
	if ps.Len() != 1 {
		t.Fatalf("zero-value Participants Len = %d, want 1", ps.Len())
	}
}

func TestParticipantsAddDuplicate(t *testing.T) {
	ps := urex.NewParticipants[int]()

	conn := urex.Conn(10)
	p1 := ps.Add(conn, 100)
	p2 := ps.Add(conn, 200)

	if p1 != p2 {
		t.Error("Add duplicate should return existing participant")
	}
	if p1.Userdata() != 100 {
		t.Errorf("Userdata = %d, want 100 (should not be overwritten)", p1.Userdata())
	}
}

func TestParticipantsGet(t *testing.T) {
	ps := urex.NewParticipants[int]()

	conn := urex.Conn(5)
	ps.Add(conn, 42)

	p, ok := ps.Get(conn)
	if !ok || p.Userdata() != 42 {
		t.Errorf("Get returned ok=%v, userdata=%d", ok, p.Userdata())
	}

	_, ok = ps.Get(urex.Conn(999))
	if ok {
		t.Error("Get non-existent should return false")
	}
}

func TestParticipantsRemove(t *testing.T) {
	ps := urex.NewParticipants[int]()

	conn := urex.Conn(7)
	ps.Add(conn, 99)

	p, ok := ps.Remove(conn)
	if !ok || p.Userdata() != 99 {
		t.Errorf("Remove returned ok=%v, userdata=%d", ok, p.Userdata())
	}

	_, ok = ps.Get(conn)
	if ok {
		t.Error("Get after Remove should return false")
	}

	_, ok = ps.Remove(conn)
	if ok {
		t.Error("Remove non-existent should return false")
	}
}

func TestParticipantsLen(t *testing.T) {
	ps := urex.NewParticipants[int]()

	if ps.Len() != 0 {
		t.Errorf("Len = %d, want 0", ps.Len())
	}

	for i := range 100 {
		ps.Add(urex.Conn(int32(i)), i)
	}

	if ps.Len() != 100 {
		t.Errorf("Len = %d, want 100", ps.Len())
	}
}

func TestParticipantsForEach(t *testing.T) {
	ps := urex.NewParticipants[int]()

	for i := range 10 {
		ps.Add(urex.Conn(int32(i)), i)
	}

	count := 0
	ps.ForEach(func(p *urex.Participant[int]) bool {
		count++
		return true
	})

	if count != 10 {
		t.Errorf("ForEach visited %d, want 10", count)
	}
}

func TestParticipantsForEachEarlyStop(t *testing.T) {
	ps := urex.NewParticipants[int]()

	for i := range 100 {
		ps.Add(urex.Conn(int32(i)), i)
	}

	count := 0
	ps.ForEach(func(p *urex.Participant[int]) bool {
		count++
		return count < 5
	})

	if count != 5 {
		t.Errorf("ForEach count = %d, want 5", count)
	}
}

func TestParticipantsSharding(t *testing.T) {
	ps := urex.NewParticipants[int]()

	// Add connections that map to different shards.
	for i := range 256 {
		ps.Add(urex.Conn(int32(i)), i)
	}

	if ps.Len() != 256 {
		t.Errorf("Len = %d, want 256", ps.Len())
	}

	// All should be retrievable.
	for i := range 256 {
		p, ok := ps.Get(urex.Conn(int32(i)))
		if !ok {
			t.Errorf("Get(%d) not found", i)
		} else if p.Userdata() != i {
			t.Errorf("Get(%d).Userdata() = %d", i, p.Userdata())
		}
	}
}
