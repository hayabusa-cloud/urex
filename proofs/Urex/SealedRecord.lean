/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.IssuedSend
import Urex.Residency

namespace Urex.SealedRecord
open Receipt Retirement

/-- The immutable part of a record the caller can later transfer. -/
structure Contents where
  frame : IssuedSend.Frame
  host : Bool
  charge : Reservation
  booking : Option Custody.Binding

def contents (s : State) (i : Nat) : Contents :=
  ⟨IssuedSend.frameAt s i,(s.record i).host,(s.record i).charge,s.custody.fields (.output i)⟩

/-- One physical row during one endpoint incarnation. A wrapped free head
    is absent from the pool until the next endpoint is prepared. -/
inductive Cut where
  | available (g : UInt64)
  | draft (g : UInt64)
  | sealed (g : UInt64) (value : Contents)
  | queued (g : UInt64)
  | receipt (g : UInt64)
  | exhausted

def read (s : State) (i : Nat) (removed : Bool) : Cut :=
  let g := (s.record i).generation
  match (s.record i).phase with
  | .vacant => if removed then .exhausted else .available g
  | .draft => .draft g
  | .sealed => .sealed g (contents s i)
  | .queued => .queued g
  | .receipt => .receipt g

theorem read_sealed : read s i removed = .sealed g v ↔
    (s.record i).phase = .sealed ∧ (s.record i).generation = g ∧ contents s i = v := by
  cases ph : (s.record i).phase <;> cases removed <;> simp [read,ph]

inductive Change : Cut → Cut → Prop where
  | same (s) : Change s s
  | borrow (g) (fresh : g+1 ≠ 0) : Change (.available g) (.draft (g+1))
  | wrap (g) (overflow : g+1 = 0) : Change (.available g) .exhausted
  | commit (g v) : Change (.draft g) (.sealed g v)
  | accept (g v) : Change (.sealed g v) (.queued g)
  | settle (g) : Change (.queued g) (.receipt g)
  | abort (g) : Change (.draft g) (.available g)
  | discard (g v) : Change (.sealed g v) (.available g)
  | collect (g) : Change (.receipt g) (.available g)

private def rank : Cut → Nat
  | .draft g => 5*g.toNat
  | .sealed g _ => 5*g.toNat+1
  | .queued g => 5*g.toNat+2
  | .receipt g => 5*g.toNat+3
  | .available g => 5*g.toNat+4
  | .exhausted => 5*UInt64.size

private theorem Change.progress (step : Change a b) : a = b ∨ rank a < rank b := by
  cases step with
  | same => exact .inl rfl
  | borrow g fresh => right; simp only [rank,Residency.fresh_successor g fresh]; omega
  | wrap g _ => right; have := g.toNat_lt_size; simp only [rank]; omega
  | _ => right; simp only [rank]; omega

private theorem interval (cut : Nat → Cut) (steps : ∀ j < n, Change (cut j) (cut (j+1))) :
    rank (cut 0) ≤ rank (cut n) ∧
      (rank (cut n) = rank (cut 0) → ∀ j ≤ n, cut j = cut 0) := by
  induction n with
  | zero =>
    exact ⟨Nat.le_refl _, fun _ j hj => congrArg cut (Nat.eq_zero_of_le_zero hj)⟩
  | succ n ih =>
    obtain ⟨le,eqs⟩ := ih (fun j h => steps j (by omega))
    rcases (steps n (by omega)).progress with same | strict
    · refine ⟨same ▸ le, fun equal j hj => ?_⟩
      have previous : rank (cut n) = rank (cut 0) := by rw [same,equal]
      by_cases last : j = n+1
      · exact last ▸ same.symm.trans (eqs previous n (by omega))
      · exact eqs previous j (by omega)
    · exact ⟨by omega, fun impossible => by omega⟩

/-- Successful lookup of the original sealed generation certifies the whole
    intervening interval, including the value captured when it was sealed. -/
theorem sealed_interval (cut : Nat → Cut) (steps : ∀ j < n, Change (cut j) (cut (j+1)))
    (start : cut 0 = .sealed g v) (finish : cut n = .sealed g w) :
    w = v ∧ ∀ j ≤ n, cut j = .sealed g v := by
  have eqRank : rank (cut n) = rank (cut 0) := by rw [start,finish]; rfl
  have each := (interval cut steps).2 eqRank
  exact ⟨(Cut.sealed.inj (finish.symm.trans ((each n (Nat.le_refl n)).trans start))).2,
    fun j hj => (each j hj).trans start⟩

/-- A mutation of another resource may alter the free lists and the rest of
    the ledger while preserving the row, its booking, and its ordered blocks. -/
theorem read_other (kept : Preserves s t i) (blocks : t.backing.held i = s.backing.held i) :
    read t i removed = read s i removed := by
  unfold read contents IssuedSend.frameAt
  rw [kept.1,kept.2,blocks]

theorem borrow_change (a : IssuedSend.Borrow o s) (ok : Accounted o s) (i : Nat) :
    Change (read s i false) (read a.issue i false) := by
  by_cases atHead : i = a.slot
  · subst i
    have vacant := (OutputIssue.head_vacant ok a.pool a.recordHead).2.2
    simpa [read,vacant,IssuedSend.Borrow.issue,OutputIssue.issue,Ledger.change] using
      Change.borrow (s.record a.slot).generation a.freshRecord
  · have kept : Preserves s a.issue i := by
      simp [Preserves,IssuedSend.Borrow.issue,OutputIssue.issue,Custody.attach,Ledger.change,atHead]
    rw [read_other kept (OutputBacking.other_slot _ atHead)]
    exact .same _

theorem commit_change (draft : (s.record j).phase = .draft) (i length : Nat) :
    Change (read s i removed) (read (sealRecord s j length) i removed) := by
  by_cases same : i = j
  · subst i
    simpa [read,sealRecord,Ledger.change,draft] using
      Change.commit (s.record j).generation (contents (sealRecord s j length) j)
  · have kept : Preserves s (sealRecord s j length) i := by simp [Preserves,sealRecord,Ledger.change,same]
    rw [read_other kept rfl]
    exact .same _

theorem return_change (owned : CallerOwned (s.record j) ∨ (s.record j).phase = .receipt)
    (i : Nat) : Change (read s i false) (read (returnOutput s j) i false) := by
  by_cases same : i = j
  · subst i
    rcases owned with (draft | sealedRow) | receipt
    · simpa [read,draft,returnOutput,Ledger.change,vacateRecord] using Change.abort (s.record j).generation
    · simpa [read,sealedRow,returnOutput,Ledger.change,vacateRecord] using
        Change.discard (s.record j).generation (contents s j)
    · simpa [read,receipt,returnOutput,Ledger.change,vacateRecord] using Change.collect (s.record j).generation
  · have kept : Preserves s (returnOutput s j) i := by simp [Preserves,returnOutput,Ledger.change,Custody.refund_fields,same]
    have blocks : (returnOutput s j).backing.held i = s.backing.held i := by
      cases released : (s.record j).result.released <;> simp [returnOutput,released,OutputBacking.Arena.release,OutputBacking.other_slot _ same]
    rw [read_other kept blocks]
    exact .same _

theorem accept_change (atSeal : (s.record j).phase = .sealed) (tail : Int) (i : Nat) :
    Change (read s i removed) (read (SendQueue.enqueue tail j s) i removed) := by
  by_cases same : i = j
  · subst i
    by_cases last : (j : Int) = tail <;>
      simpa [read,SendQueue.enqueue,last,atSeal] using Change.accept (s.record j).generation (contents s j)
  · have keep : read (SendQueue.enqueue tail j s) i removed = read s i removed := by
      by_cases last : (i : Int) = tail <;> simp [read,contents,IssuedSend.frameAt,SendQueue.enqueue,same,last]
    rw [keep]
    exact .same _

theorem finish_change (active : (s.record j).phase = .queued) (result : SendResult) (i : Nat) :
    Change (read s i removed) (read (SendQueue.finishHead s j result) i removed) := by
  by_cases same : i = j
  · subst i
    simpa [read,active,SendQueue.finishHead,Ledger.change] using Change.settle (s.record j).generation
  · have kept : Preserves s (SendQueue.finishHead s j result) i := by simp [Preserves,SendQueue.finishHead,Ledger.change,same]
    rw [read_other kept (OutputBacking.other_slot _ same)]
    exact .same _

abbrev afterCommit (a : IssuedSend.Admission o s) := sealRecord a.toBorrow.issue a.slot a.length

def original (a : IssuedSend.Admission o s) : Contents :=
  ⟨⟨⟨a.length,0⟩,s.backing.free.take (OutputIssue.blocks a.size),false⟩,false,a.entry.binding.ticket,some a.entry.binding⟩

theorem committed (a : IssuedSend.Admission o s) (ok : Accounted o s) :
    read (afterCommit a) a.slot removed = .sealed a.entry.generation (original a) := by
  have ids := (a.toBorrow.storage ok).2
  apply read_sealed.mpr
  refine ⟨?_,?_,?_⟩
  · simp [afterCommit,sealRecord,Ledger.change]
  · simp [afterCommit,sealRecord,IssuedSend.Borrow.issue,OutputIssue.issue,IssuedSend.Admission.entry,Ledger.change]
  · simp only [contents,IssuedSend.frameAt,afterCommit,sealRecord,Ledger.change,ids]
    simp [original,IssuedSend.Admission.entry,IssuedSend.Borrow.issue,OutputIssue.issue,Custody.attach,Ledger.change]

theorem returned_vacant (s : State) (i : Nat) : ((returnOutput s i).record i).phase = .vacant := by
  simp [returnOutput,vacateRecord,Ledger.change]

/-- Primitive owner operations on the same endpoint. Independent operations
    can change the rest of the heap, including shared free lists. -/
inductive Step (o : Owner) (i : Nat) : State → Bool → State → Bool → Prop where
  | other (row : Preserves s t i) (blocks : t.backing.held i = s.backing.held i) : Step o i s removed t removed
  | borrow (a : IssuedSend.Borrow o s) : Step o i s false a.issue false
  | commit (draft : (s.record j).phase = .draft) (length : Nat) : Step o i s rem (sealRecord s j length) rem
  | accept (sealed : (s.record j).phase = .sealed) (tail : Int) : Step o i s rem (SendQueue.enqueue tail j s) rem
  | finish (queued : (s.record j).phase = .queued) (r : SendResult) : Step o i s rem (SendQueue.finishHead s j r) rem
  | giveBack (owned : CallerOwned (s.record j) ∨ (s.record j).phase = .receipt) : Step o i s false (returnOutput s j) false
  | wrap (vacant : (s.record i).phase = .vacant) (overflow : (s.record i).generation+1 = 0)
      (removed : (t.record i).phase = .vacant) : Step o i s false t true

theorem Step.change (step : Step o i s old t new) (ok : Accounted o s) :
    Change (read s i old) (read t i new) := by
  cases step with
  | other row blocks => rw [read_other row blocks]; exact .same _
  | borrow a => exact borrow_change a ok i
  | commit ph length => exact commit_change ph i length
  | accept ph tail => exact accept_change ph tail i
  | finish ph r => exact finish_change ph r i
  | giveBack owned => exact return_change owned i
  | wrap vacant overflow removed => simpa [read,vacant,removed] using Change.wrap _ overflow

end Urex.SealedRecord
