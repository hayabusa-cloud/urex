/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.DescriptorBinding

namespace Urex.SendDispatch
open Receipt Receipt.Ledger

/-- The SEND rows and the host bits on attached output heads are observed
    independently. A retired token is available for another modeled issue. -/
structure Inventory where
  row : Nat → Option Int
  host : Int → Bool

def empty : Inventory := ⟨fun _ => none, fun _ => false⟩

def issue (s : Inventory) (t : Nat) (fd : Int) (mark : Bool) : Inventory :=
  ⟨change s.row t (some fd), change s.host fd mark⟩

def settle (s : Inventory) (t : Nat) (fd : Int) (mark : Bool) : Inventory :=
  ⟨change s.row t none, change s.host fd mark⟩

structure Matches (s : Inventory) : Prop where
  covered : ∀ d, s.host d = true ↔ ∃ t, s.row t = some d
  unique : ∀ {a b d}, s.row a = some d → s.row b = some d → a = b

theorem empty_matches : Matches empty := by
  constructor <;> simp [empty]

theorem Matches.issue (m : Matches s) (fresh : s.row t = none) (idle : s.host fd = false) :
    Matches (SendDispatch.issue s t fd true) := by
  have unused (u : Nat) : s.row u ≠ some fd := fun h => by
    have := (m.covered fd).mpr ⟨u,h⟩
    simp_all
  constructor
  · intro d
    by_cases eq : d = fd
    · subst d
      exact ⟨fun _ => ⟨t,by simp [SendDispatch.issue,change]⟩,fun _ => by simp [SendDispatch.issue,change]⟩
    · simp only [SendDispatch.issue,change,ite_eq_right eq]
      constructor
      · intro h
        obtain ⟨u,hit⟩ := (m.covered d).mp h
        exact ⟨u,by split <;> simp_all⟩
      · rintro ⟨u,hit⟩
        apply (m.covered d).mpr
        by_cases same : u = t
        · simp_all
        · exact ⟨u,by simpa [same] using hit⟩
  · intro a b d ha hb
    by_cases atok : a = t <;> by_cases btok : b = t <;>
      simp_all [SendDispatch.issue,change]
    exact m.unique ha hb

/-- After removing any subset of live SEND rows, the unmatched host bits
    identify precisely the descriptors of the removed rows. -/
def remaining (row : Nat → Option Int) (removed : Nat → Bool) (t : Nat) :=
  if removed t then none else row t

theorem Matches.missing (m : Matches s) (removed : Nat → Bool) (d : Int) :
    (s.host d = true ∧ ∀ u, remaining s.row removed u ≠ some d) ↔
      ∃ t, s.row t = some d ∧ removed t = true := by
  constructor
  · rintro ⟨held,absent⟩
    obtain ⟨t,hit⟩ := (m.covered d).mp held
    exact ⟨t,hit,by cases h : removed t <;> simp_all [remaining]⟩
  · rintro ⟨t,hit,gone⟩
    refine ⟨(m.covered d).mpr ⟨t,hit⟩,?_⟩
    intro u bad
    cases h : removed u with
    | true => simp [remaining,h] at bad
    | false =>
      have eq := m.unique (by simpa [remaining,h] using bad) hit
      simp_all

theorem Matches.deleted (m : Matches s) (hit : s.row t = some fd) (d : Int) :
    (s.host d = true ∧ ∀ u, change s.row t none u ≠ some d) ↔ d = fd := by
  have erased := m.missing (fun u => decide (u = t)) d
  simpa [remaining,change,hit] using erased.trans (show
    (∃ u, s.row u = some d ∧ decide (u = t) = true) ↔ d = fd by simp [hit,eq_comm])

theorem Matches.settle (m : Matches s) (hit : s.row t = some fd) :
    Matches (SendDispatch.settle s t fd false) := by
  constructor
  · intro d
    by_cases eq : d = fd
    · subst d
      have absent := ((m.deleted hit fd).mpr rfl).2
      simp [SendDispatch.settle,change,show ∀ u, (if u = t then none else s.row u) ≠ some fd from absent]
    · simp only [SendDispatch.settle,change,ite_eq_right eq]
      constructor
      · intro held
        obtain ⟨u,found⟩ := (m.covered d).mp held
        exact ⟨u,by split <;> simp_all⟩
      · rintro ⟨u,found⟩
        apply (m.covered d).mpr
        exact ⟨u,by split at found <;> simp_all⟩
  · intro a b d ha hb
    apply m.unique (d := d)
    · by_cases eq : a = t <;> simp_all [SendDispatch.settle,change]
    · by_cases eq : b = t <;> simp_all [SendDispatch.settle,change]

inductive History : Inventory → Prop where
  | start : History empty
  | issue : History s → s.row t = none → s.host fd = false → History (SendDispatch.issue s t fd true)
  | settle : History s → s.row t = some fd → History (SendDispatch.settle s t fd false)

theorem History.matches (h : History s) : Matches s := by
  induction h with
  | start => exact empty_matches
  | issue _ free idle ih => exact ih.issue free idle
  | settle _ hit ih => exact ih.settle hit

/-- Even if every host bit and surviving SEND row is observable, deleting
    two rows before routing their replies can erase the pairing. -/
theorem two_deletions_lose_pairing :
    ∃ a b, History a ∧ History b ∧ a.host = b.host ∧
      remaining a.row (fun _ => true) = remaining b.row (fun _ => true) ∧
      a.row 7 = some 3 ∧ b.row 7 = some 4 ∧ a.row 9 = some 4 ∧ b.row 9 = some 3 := by
  let a := issue (issue empty 7 3 true) 9 4 true
  let b := issue (issue empty 9 3 true) 7 4 true
  have first7 : History (issue empty 7 3 true) := .issue .start rfl rfl
  have first9 : History (issue empty 9 3 true) := .issue .start rfl rfl
  exact ⟨a,b,.issue first7 rfl rfl,.issue first9 rfl rfl,rfl,rfl,rfl,rfl,rfl,rfl⟩

open DescriptorBinding

/-- A live fd index points at its own physical resident and that resident
    points back at the descriptor. A detached slot can retain its old fd. -/
def Indexed (h : DescriptorBinding.Heap) : Prop :=
  ∀ d i, h.address d = some i → (h.endpoint i).slot = i ∧ h.descriptor i = d

theorem Indexed.free_iff {h : DescriptorBinding.Heap} (valid : Indexed h) (i : Nat) :
    (∀ d, h.address d ≠ some i) ↔ h.address (h.descriptor i) ≠ some i := by
  refine ⟨fun all => all _,?_⟩
  intro vacant d found
  exact vacant ((valid d i found).2.symm ▸ found)

inductive IndexHistory : DescriptorBinding.Heap → Prop where
  | cold (eps : Nat → Endpoint) (fds : Nat → Int) : IndexHistory ⟨fun _ => none,eps,fds⟩
  | bind : IndexHistory h → e.owner.isSome = true → h.address (h.descriptor e.slot) ≠ some e.slot →
      IndexHistory (install true h fd e)
  | close : IndexHistory h → IndexHistory {h with address := change h.address fd none}

theorem IndexHistory.indexed (run : IndexHistory h) : Indexed h := by
  induction run with
  | cold => intro d i hit; cases hit
  | @bind old fd e _ owned vacant ih =>
    intro d i hit
    by_cases same : d = fd
    · subst d
      have eq : e.slot = i := by simpa [install,change] using hit
      subst i
      simp [install,change,owned]
    · have prior : old.address d = some i := by simpa [install,change,same] using hit
      have apart : i ≠ e.slot := by
        intro eq
        exact ((ih.free_iff _).mpr vacant d) (eq ▸ prior)
      simpa [install,change,apart,owned] using ih d i prior
  | @close old fd _ ih =>
    intro d i hit
    by_cases same : d = fd
    · simp [change,same] at hit
    · exact ih d i (by simpa [change,same] using hit)

theorem Indexed.descriptor {h : DescriptorBinding.Heap} (valid : Indexed h) {d e}
    (found : resolve h d = some e) : h.descriptor e.slot = d := by
  cases entry : h.address d with
  | none => simp [resolve,entry] at found
  | some i =>
    have resident : h.endpoint i = e := by simpa [resolve,entry] using found
    obtain ⟨slot,fd⟩ := valid d i entry
    simpa [← resident,slot] using fd

/-- Read the host bit from the head of the resident selected by this fd. -/
def markedHead (h : DescriptorBinding.Heap) (ends : Nat → SendQueue.Ends) (bits : Nat → Nat → Bool) (d : Int) :=
  match resolve h d with
  | none => false
  | some e => let head := (ends e.slot).head
              if head < 0 then false else bits e.slot head.toNat

def writeBit (bits : Nat → Nat → Bool) (resident record : Nat) (v : Bool) :=
  change bits resident (change (bits resident) record v)

/-- A store to one physical record changes this projected bit at precisely
    the indexed descriptor, even if another resident uses the same record index. -/
theorem marked_write {h fd e} {i : Nat} (valid : Indexed h) (bound : Attached h fd e)
    (ends : Nat → SendQueue.Ends) (bits : Nat → Nat → Bool) (head : (ends e.slot).head = (i : Int)) (v : Bool) :
    markedHead h ends (writeBit bits e.slot i v) = change (markedHead h ends bits) fd v := by
  funext d
  by_cases same : d = fd
  · subst d
    simp [markedHead,bound.resolve,head,writeBit,change]
  · cases found : resolve h d with
    | none => simp [markedHead,change,same,found]
    | some peer =>
      have apart : peer.slot ≠ e.slot := by
        intro equal
        exact same ((valid.descriptor found).symm.trans (equal ▸ bound.descriptor))
      simp [markedHead,found,writeBit,change,same,apart]

end Urex.SendDispatch
