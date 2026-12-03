// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex

import (
	"testing"

	"code.hybscloud.com/takt"
)

// FramedInputWitnessForTest follows the actual taken request across Commit.
// The receiver can already have reserved a new assembly envelope by handoff.
func FramedInputWitnessForTest(t *testing.T, f *Framed, e Endpoint) func() {
	t.Helper()
	c := f.lookup(e)
	for i := range c.messages {
		m := &c.messages[i]
		if m.phase != messageTaken {
			continue
		}
		generation, ticket := m.generation, m.charge
		if !ticket.ledger.claims[ticket.slot].live || ticket.ledger.claims[ticket.slot].generation != ticket.generation {
			t.Fatal("missing taken message claim")
		}
		t.Logf("taken message %d/%d ticket %d/%d", i, generation, ticket.slot, ticket.generation)
		return func() {
			t.Helper()
			claim := ticket.ledger.claims[ticket.slot]
			if m.phase == messageTaken && m.generation == generation || claim.live && claim.generation == ticket.generation {
				t.Fatal("admitted output retained the consumed request")
			}
		}
	}
	t.Fatal("no taken message at receive")
	return nil
}

// FramedReturnWitnessForTest observes the selected queued record and its policy
// reservation across a public workflow step, then exercises both stale handles
// after the record and claim slots have been issued to a replacement.
func FramedReturnWitnessForTest(t *testing.T, f *Framed, e Endpoint, sibling Draft) (afterPoll, afterReturn func()) {
	t.Helper()
	c := f.lookup(e)
	if c == nil || c.head < 0 {
		t.Fatal("missing admitted head")
	}
	slot := c.head
	r := &c.records[slot]
	if r.phase != frameQueued || r.charge.ledger == nil {
		t.Fatal("record was not admitted")
	}
	receipt := Receipt{accepted: Draft{f, e, slot, r.generation}}
	ticket := r.charge
	_, other := sibling.lookup(frameDraft)
	if other == nil {
		t.Fatal("missing independent draft")
	}
	survivor := other.charge
	p := ticket.ledger
	claim, otherClaim := p.claims[ticket.slot], p.claims[survivor.slot]
	if ticket == survivor || !claim.live || !otherClaim.live || claim.control || claim.endpoint != e || claim.generation != ticket.generation {
		t.Fatal("invalid admission ledger")
	}
	input, provision := c.inputCharge, c.controlCharge
	if input.ledger != p || provision.ledger != p || !p.claims[input.slot].live || p.claims[input.slot].control || !p.claims[provision.slot].live || !p.claims[provision.slot].control {
		t.Fatal("missing provider reservations or retained input message at handoff")
	}
	if c.outstanding != 0 {
		if c.outstanding != 1 || c.assembling < 0 || c.messages[c.assembling].phase != messageAssembling {
			t.Fatal("unexpected input custody at handoff")
		}
		pending := c.messages[c.assembling].charge
		if !p.claims[pending.slot].live || p.claims[pending.slot].generation != pending.generation || p.claims[pending.slot].endpoint != e {
			t.Fatal("rearmed input lost its assembly reservation")
		}
		t.Logf("next input assembly %d/%d ticket %d/%d", c.assembling, c.messages[c.assembling].generation, pending.slot, pending.generation)
	}
	inputClaim, controlClaim := p.claims[input.slot], p.claims[provision.slot]
	if inputClaim.endpoint != e || inputClaim.generation != input.generation || controlClaim.endpoint != e || controlClaim.generation != provision.generation {
		t.Fatal("provider reservations refer to a different incarnation")
	}
	t.Logf("handoff endpoint %d/%d record %d/%d ticket %d/%d sibling %d/%d input %d/%d control %d/%d", e.slot, e.generation, slot, r.generation, ticket.slot, ticket.generation, survivor.slot, survivor.generation, input.slot, input.generation, provision.slot, provision.generation)
	t.Logf("storage sibling record %d/%d free record %d available blocks %d held blocks %d header %d payload %d", sibling.slot, sibling.generation, c.record, c.freeN, r.count, r.headerLen, r.length)
	expectedUsed, control := p.used.sub(claim.amount), p.controlUsed
	expectedClaims := p.slots[e.slot].claims - 1
	attempts, lastOffset := 0, -1
	settled := false
	afterPoll = func() {
		t.Helper()
		if r.host && r.offset != lastOffset {
			fd := int32(p.slots[e.slot].admission.Conn)
			var token takt.Token
			routes := 0
			f.runtime.routes.ForEach(func(tok takt.Token, route runtimeCompletionRoute) bool {
				if route.kind == runtimeRouteSend && route.fd == fd {
					token = tok
					routes++
				}
				return true
			})
			if routes != 1 || token == 0 || r.charge != ticket || !p.claims[ticket.slot].live {
				t.Fatal("host loan lost its target or reservation")
			}
			end := r.headerLen
			if r.offset >= r.headerLen {
				end = r.headerLen + min(r.length, ((r.offset-r.headerLen)/8192+1)*8192)
			}
			t.Logf("target %x submitted range [%d,%d)", token, r.offset, end)
			lastOffset = r.offset
			attempts++
		}
		if !settled && r.result.Done && r.result.Released {
			if r.host || r.result.Err != nil || r.result.Written != r.length || r.charge != ticket {
				t.Fatal("invalid local settlement")
			}
			t.Logf("settled payload %d with ticket live", r.result.Written)
			settled = true
		}
	}
	afterReturn = func() {
		t.Helper()
		if attempts == 0 || !settled || p.claims[input.slot] != inputClaim || p.claims[provision.slot] != controlClaim {
			t.Fatal("missing target observation or changed provider charge")
		}
		if p.claims[ticket.slot].live || p.claims[survivor.slot] != otherClaim || p.used != expectedUsed || p.controlUsed != control || p.slots[e.slot].claims != expectedClaims {
			t.Fatal("handoff did not return the selected ordinary charge")
		}
		if _, live := receipt.Observe(); live {
			t.Fatal("retired receipt still observable")
		}
		t.Logf("returned record head %d claim head %d available blocks %d resident claims %d", c.record, p.ordinaryFree, c.freeN, p.slots[e.slot].claims)
		replacement, err := f.Borrow(e, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := replacement.Abort(); err != nil {
				t.Error(err)
			}
		}()
		_, current := replacement.lookup(frameDraft)
		if replacement.slot != slot || replacement.generation == receipt.accepted.generation || current.charge.slot != ticket.slot || current.charge.generation == ticket.generation {
			t.Fatal("expected fresh incarnations of both slots")
		}
		if receipt.Return() != ErrClosed || ticket.Return() != ErrClosed || !p.claims[current.charge.slot].live || p.claims[survivor.slot] != otherClaim {
			t.Fatal("stale authority affected a live reservation")
		}
	}
	return afterPoll, afterReturn
}
