/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.ClaimPool

namespace Urex.Receipt.Framed
open Ledger

/-- Absolute end of the slice posted by Framed.send. Go first selects the
    header or block, then applies a full slice with capacity equal to length. -/
def sliceEnd (block header payload off : Nat) : Nat :=
  if off < header then header
  else header + min payload (((off-header)/block+1)*block)

theorem slice_bounds (block header payload off : Nat) (b : 0 < block) (h : off < header+payload) :
    off < sliceEnd block header payload off ∧ sliceEnd block header payload off ≤ header+payload := by
  unfold sliceEnd
  split
  · omega
  · have div := Nat.mod_add_div (off-header) block
    have rem := Nat.mod_lt (off-header) b
    rw [Nat.add_mul, Nat.one_mul, Nat.mul_comm ((off-header)/block) block]
    omega

structure Span where
  token : Nat
  start : Nat
  stop : Nat
  deriving DecidableEq

/-- Only an accepted target owns bytes. A separate cancellation can still
    refer to its identity after that target has returned its storage. -/
inductive Stage where
  | ready
  | running (attempt : Span)
  | stopped (attempt : Span) (reason : Nat)
  | finished (reason : Option Nat)
  deriving DecidableEq

structure Flight where
  offset : Nat
  stage : Stage
  deriving DecidableEq

inductive Reply where | retry | failed (reason : Nat) | bytes (n : Nat)
  deriving DecidableEq

def countBytes : Reply → Nat | .bytes n => n | _ => 0

def result (header : Nat) (f : Flight) : SendResult :=
  match f.stage with
  | .ready | .running _ => ⟨false,false,0,none⟩
  | .stopped _ why => ⟨true,false,Int.ofNat (f.offset-header),some why⟩
  | .finished why => ⟨true,true,Int.ofNat (f.offset-header),why⟩

def written (total closed : Nat) (f : Flight) (reply : Reply) : Flight :=
  match f.stage with
  | .stopped _ why => ⟨f.offset + countBytes reply, .finished (some why)⟩
  | .running _ => match reply with
    | .retry => ⟨f.offset,.ready⟩
    | .failed why => ⟨f.offset,.finished (some why)⟩
    | .bytes 0 => ⟨f.offset,.finished (some closed)⟩
    | .bytes (n+1) =>
      let next := f.offset + (n+1)
      ⟨next, if next = total then .finished none else .ready⟩
  | _ => f

def loan : Stage → Option Span | .running a | .stopped a _ => some a | _ => none

def Safe (b h n : Nat) (f : Flight) : Prop :=
  f.offset ≤ h+n ∧ ∀ a, loan f.stage = some a →
    a.start = f.offset ∧ a.stop = sliceEnd b h n f.offset ∧ a.start < a.stop ∧ a.stop ≤ h+n

/-- Each step is one turn on the single owner. SQ refusal, service pauses,
    synchronous read-only observations and cancel completions can stutter.
    A host reply names its submitted token and is bounded by that attempt. -/
inductive Step (b h n closed : Nat) : Flight → Flight → Prop
  | idle (f) : Step b h n closed f f
  | submit (off tok) (remaining : off < h+n) : Step b h n closed ⟨off,.ready⟩
      ⟨off,.running ⟨tok,off,sliceEnd b h n off⟩⟩
  | empty (empty : h+n = 0) : Step b h n closed ⟨0,.ready⟩ ⟨0,.finished none⟩
  | stopReady (off) : Step b h n closed ⟨off,.ready⟩ ⟨off,.finished (some closed)⟩
  | stopLive (off a) : Step b h n closed ⟨off,.running a⟩ ⟨off,.stopped a closed⟩
  | settle (f a tok reply) (host : loan f.stage = some a) (matched : a.token = tok)
      (extent : countBytes reply ≤ a.stop-a.start) : Step b h n closed f (written (h+n) closed f reply)

theorem step_safe {b h n closed f g} (hb : 0 < b) (old : Safe b h n f)
    (step : Step b h n closed f g) : Safe b h n g := by
  cases step with
  | idle => exact old
  | submit off tok rem =>
    have valid := slice_bounds b h n off hb rem
    exact ⟨old.1, by intro a found; cases found; exact ⟨rfl,rfl,valid⟩⟩
  | empty => exact ⟨Nat.zero_le _, by simp [loan]⟩
  | stopReady => exact ⟨old.1, by simp [loan]⟩
  | stopLive => exact old
  | settle f a tok reply host _ extent =>
    obtain ⟨bound,ok⟩ := old
    obtain ⟨start,_,ordered,stop⟩ := ok a host
    have next : f.offset + countBytes reply ≤ h+n := by omega
    rcases f with ⟨off, stage⟩
    change off + countBytes reply ≤ h+n at next
    change off ≤ h+n at bound
    cases stage with
    | ready | finished => cases host
    | stopped attempt why => exact ⟨next, by simp [written, loan]⟩
    | running attempt =>
      cases reply with
      | retry | failed => exact ⟨bound, by simp [written, loan]⟩
      | bytes k => cases k with
        | zero => exact ⟨bound, by simp [written, loan]⟩
        | succ k =>
          change off+(k+1) ≤ h+n at next
          by_cases full : off+(k+1) = h+n
          · exact ⟨by simpa [written] using next, by simp [written, full, loan]⟩
          · exact ⟨by simpa [written] using next, by simp [written, full, loan]⟩

/-- A single finite owner prefix carries the same reservation. Independent
    drafts, input/control claims and consumer loans can change other slots. -/
inductive Prefix (b h n closed : Nat) (t : Reservation) : Flight → State → Prop
  | queued {s} (issued : Held t s) : Prefix b h n closed t ⟨0,.ready⟩ s
  | owner {f g s} (prior : Prefix b h n closed t f s) (step : Step b h n closed f g) :
      Prefix b h n closed t g s
  | issueOther {f s} (prior : Prefix b h n closed t f s) (i e v) (hi : i < s.bound)
      (free : (s.cells i).live = false) (other : t.slot.toNat ≠ i) : Prefix b h n closed t f (book s i e v)
  | returnOther {f s} (prior : Prefix b h n closed t f s) (i) (hi : i < s.bound)
      (live : (s.cells i).live = true) (other : t.slot.toNat ≠ i) : Prefix b h n closed t f (debit .subtract s i)

theorem prefix_safe {b h n closed t f s} (hb : 0 < b) (run : Prefix b h n closed t f s) :
    Safe b h n f ∧ Held t s := by
  induction run with
  | queued issued => exact ⟨⟨Nat.zero_le _, by simp [loan]⟩,issued⟩
  | owner _ step ih => exact ⟨step_safe hb ih.1 step,ih.2⟩
  | issueOther _ i e v hi free other ih => exact ⟨ih.1,.issueOther ih.2 i e v hi free other⟩
  | returnOther _ i hi live other ih => exact ⟨ih.1,.returnOther ih.2 i hi live other⟩

theorem submitted_charge {s : State} (run : Reachable s) (i : Nat) (e : Endpoint)
    (size h n closed : Nat) (hi : i < s.bound) (free : (s.cells i).live = false)
    (fresh : (s.cells i).generation+1 ≠ 0) :
    Prefix 8192 h n closed (issuedTicket s i) ⟨0,.ready⟩ (book s i e (framedAmount ((size+8191)/8192) 8)) :=
  .queued (.issue run i e _ hi free fresh)

/-- Borrow on the ordinary class, followed by a valid shorter commit and
    successful queue insertion. The charged vector depends on the borrow. -/
theorem borrow_admitted {s} (prior : Allocated s) (i : Nat) (e : Endpoint)
    (size header committed closed : Nat) (_within : committed ≤ size) (head : s.head false = Int.ofNat i)
    (fresh : (s.cells i).generation+1 ≠ 0) :
    let charge := framedAmount ((size+8191)/8192) 8
    Prefix 8192 header committed closed (issuedTicket s i) ⟨0,.ready⟩ (book s i e charge) ∧
    (s.cells i).control = false := by
  obtain ⟨_,held,ordinary⟩ := book_head prior false i e (framedAmount ((size+8191)/8192) 8) head fresh
  exact ⟨.queued held,ordinary⟩

theorem prefix_returns {b h n closed f s} (hb : 0 < b) (p : Program) (cert : Certified p)
    (w : Heap) (handle : Handle) (r : Record) (run : Prefix b h n closed r.charge f s)
    (found : matching w handle = some r) (stage : r.phase = .receipt)
    (visible : r.result = result h f) (endState : f.stage = .finished reason) :
    ∃ provider conn cut next, handle.provider = some provider ∧
      (w.providers provider).connections[handle.endpoint.slot]? = some conn ∧ Published p handle conn r cut ∧
      returnTicket .subtract s cut.ticket = some next ∧ Balanced next ∧ returnTicket .subtract next cut.ticket = none ∧
      (∀ j, j ≠ cut.ticket.slot.toNat → next.cells j = s.cells j) ∧
      (∀ a, next.used (s.cells cut.ticket.slot.toNat).control a =
        s.used (s.cells cut.ticket.slot.toNat).control a - (s.cells cut.ticket.slot.toNat).amount a) := by
  apply issued_return_debits p cert w handle r found _ s (prefix_safe hb run).2
  simp only [stage, visible, result, endState]
  rw [cert]
  rfl

theorem stopped_observations (h off closed : Nat) (a : Span) (reply : Reply) :
    result h ⟨off,.stopped a closed⟩ = ⟨true,false,Int.ofNat (off-h),some closed⟩ ∧
    result h (written total closed ⟨off,.stopped a closed⟩ reply) =
      ⟨true,true,Int.ofNat (off+countBytes reply-h),some closed⟩ := ⟨rfl,rfl⟩

def deferRetire (depth : Nat) (dispatch shutdown : Bool) := depth != 0 || dispatch || shutdown
inductive Retirement where | wait | enqueue | release deriving DecidableEq

def tryRetire (settled queued : Bool) (claims : Int) (busy : Bool) : Retirement :=
  if !settled || claims != 0 || queued then .wait else if busy then .enqueue else .release

def finishQueued (guard : Bool) (depth : Nat) (claims : Int) : Bool :=
  depth == 0 && (!guard || claims == 0)

theorem finalizer_cut (settled queued busy : Bool) (claims : Int) :
    (tryRetire settled queued claims busy = .release ↔ settled = true ∧ queued = false ∧ claims = 0 ∧ busy = false) ∧
    (∀ depth, finishQueued true depth claims = true ↔ depth = 0 ∧ claims = 0) := by
  cases settled <;> cases queued <;> cases busy <;> by_cases z : claims = 0 <;>
    simp_all [tryRetire, finishQueued]

theorem late_control_preserves_resident : finishQueued false 0 1 ≠ finishQueued true 0 1 := by decide

end Urex.Receipt.Framed
