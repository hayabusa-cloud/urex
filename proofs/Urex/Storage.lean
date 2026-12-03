/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Routes
import Urex

namespace Urex.Receipt.Framed
open Ledger

/-- At preparation, record links ascend to the signed sentinel. The block
    stack pops from the high end of the initialized free array. -/
def nextRecord (capacity i : Nat) : Int := if i+1 < capacity then Int.ofNat (i+1) else -1

theorem prepared_record {capacity i : Nat} (inRange : i < capacity) :
    (i+1 = capacity ∧ nextRecord capacity i = -1) ∨
    (i+1 < capacity ∧ nextRecord capacity i = Int.ofNat (i+1)) := by
  by_cases more : i+1 < capacity
  · exact Or.inr ⟨more,by simp [nextRecord,more]⟩
  · exact Or.inl ⟨by omega,by simp [nextRecord,more]⟩

structure Blocks where
  available : List Nat
  selected : List Nat
  sibling : List Nat
  deriving DecidableEq

def Blocks.all (q : Blocks) := q.available ++ q.selected ++ q.sibling

def provisionBlocks (n : Nat) : Blocks := ⟨(List.range n).reverse,[],[]⟩

def takeBlocks (q : Blocks) (n : Nat) : Blocks :=
  ⟨q.available.drop n,q.available.take n,q.sibling⟩

def releaseBlocks (q : Blocks) : Blocks := ⟨q.selected.reverse ++ q.available,[],q.sibling⟩

theorem take_conserves (q : Blocks) (n : Nat) (vacant : q.selected = []) :
    (takeBlocks q n).all.Perm q.all ∧ (takeBlocks q n).sibling = q.sibling := by
  constructor
  · simp only [Blocks.all, takeBlocks, vacant]
    apply List.Perm.append_right
    have p := List.perm_append_comm (l₁ := q.available.drop n) (l₂ := q.available.take n)
    simpa using p
  · rfl

theorem release_conserves (q : Blocks) : (releaseBlocks q).all.Perm q.all ∧ (releaseBlocks q).sibling = q.sibling := by
  constructor
  · simp only [Blocks.all, releaseBlocks, List.append_nil]
    exact ((List.reverse_perm q.selected).append_right q.available |>.trans List.perm_append_comm).append_right q.sibling
  · rfl

/-- The whole backing remains exclusive for short commits and stop. The
    physical release occurs on completion, before the separate ticket debit. -/
def storageAt (q : Blocks) (f : Flight) : Blocks := match f.stage with
  | .finished _ => releaseBlocks q | _ => q

theorem backing_at_cut (b h n closed : Nat) (q : Blocks) (word f route)
    (run : Routed b h n closed word f route) :
    (storageAt q f).all.Perm q.all ∧ (storageAt q f).sibling = q.sibling ∧
    (∀ a, loan f.stage = some a → (storageAt q f).selected = q.selected ∧ route.targetRoute = some a.token) := by
  have routing := (route_lifetime run).1
  cases stage : f.stage <;> simp [storageAt,stage,loan] at routing ⊢
  case running => exact routing.symm
  case stopped => exact routing.symm
  case finished => exact ⟨(release_conserves q).1,(release_conserves q).2⟩

/-- An obsolete claim generation cannot debit the replacement, even if its
    capacity and endpoint are identical. Valid source-issued indices are in range. -/
theorem stale_after_rebook (s : State) (i : Nat) (e : Endpoint) (q : Vector) (old : Reservation)
    (sameSlot : old.slot.toNat = i) (fresh : (s.cells i).generation + 1 ≠ old.generation) :
    returnTicket .subtract (book s i e q) old = none := by
  simp [returnTicket,validTicket,book,sameSlot,change,fresh]

/-- Start at the real message-before-output booking order. The intake claim
    is returned after Commit. A newly armed receive can book another claim.
    Other slots and the selected record coexist throughout the handoff. -/
theorem handoff_retirement (p : Program) (cert : Certified p) (x : Slots) {s} (prior : Allocated s)
    (message out : Nat) (spans size h closed : Nat) (mh : s.head false = Int.ofNat message)
    (mg : (s.cells message).generation+1 ≠ 0)
    (oh : (book s message x.endpoint (messageAmount spans)).head false = Int.ofNat out)
    (og : ((book s message x.endpoint (messageAmount spans)).cells out).generation+1 ≠ 0)
    {word f route} (path : Routed 8192 h size closed word f route) (done : f.stage = .finished reason) :
    let msg := book s message x.endpoint (messageAmount spans)
    let sent := book msg out x.endpoint (framedAmount ((size+8191)/8192) 8)
    let entered := debit .subtract sent message
    Retires p x h size (issuedTicket msg out) f entered := by
  obtain ⟨_,initial⟩ := workflow_prefix prior message out x.endpoint spans size h closed mh mg oh og
  exact completed_prefix p cert x (routed_prefix (prefix_safe (by decide) initial).2 path) done

/-- Service guarantees concern performed turns on this admission. Enabling
    submission, matching settlement, eventual positive progress or failure,
    and eventual consumer Return have independent owners. -/
inductive Work where | sending (left : Nat) | eligible | returned deriving DecidableEq

def Work.rank : Work → Nat | .sending left => left+2 | .eligible => 1 | .returned => 0

structure Service (atTurn : Nat → Work) : Prop where
  host : ∀ i left, atTurn i = .sending left → ∃ j, i ≤ j ∧
    (atTurn j = .eligible ∨ atTurn j = .returned ∨ ∃ smaller, smaller < left ∧ atTurn j = .sending smaller)
  consumer : ∀ i, atTurn i = .eligible → ∃ j, i ≤ j ∧ atTurn j = .returned

theorem retirement_under_service (atTurn : Nat → Work) (service : Service atTurn) (i : Nat) :
    ∃ j, i ≤ j ∧ atTurn j = .returned := by
  have progress (k : Nat) (openWork : 0 < (atTurn k).rank) : ∃ j, k ≤ j ∧ (atTurn j).rank < (atTurn k).rank := by
    cases value : atTurn k with
    | returned => simp [value, Work.rank] at openWork
    | eligible => obtain ⟨j,time,endState⟩ := service.consumer k value; exact ⟨j,time,by simp [endState,Work.rank]⟩
    | sending left =>
      obtain ⟨j,time,endState⟩ := service.host k left value
      refine ⟨j,time,?_⟩
      rcases endState with ready | done | ⟨smaller,lower,step⟩
      · simp [ready, Work.rank]
      · simp [done, Work.rank]
      · simpa [step,Work.rank] using lower
  obtain ⟨j,time,zero⟩ := Urex.Progress.eventual_zero (fun k => (atTurn k).rank) progress i
  refine ⟨j,time,?_⟩
  cases value : atTurn j <;> simp_all [Work.rank]

end Urex.Receipt.Framed
