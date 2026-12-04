/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.PolledRetention

namespace Urex.PolledRetention.Ledger

variable {ι : Type} [DecidableEq ι]

/-- One sparse controlTargets entry. A saved terminal holds the named context. -/
structure Row where
  refs : Nat
  terminal : Bool
  deriving DecidableEq

abbrev State (ι : Type) := ι → Option Row

def book (target : ι → Option ι) (s : State ι) (c x : ι) : Option Row :=
  if target c = some x then
    let r := (s x).getD ⟨0,false⟩
    some { r with refs := r.refs + 1 }
  else s x

private def unpin (keep : Nat → Bool) (r : Row) : Option Row :=
  let n := r.refs - 1
  if keep n then some { r with refs := n } else none

/-- The source certificate supplies the keep-after-decrement guard and whether
    a tracked control discharges its reference when its own name is pinned. -/
def observeWith (keep : Nat → Bool) (discharge : Bool → Bool) (target : ι → Option ι)
    (s : State ι) (c x : ι) : Option Row :=
  let row := if target c = some x ∧ discharge (s c).isSome then
    (s x).bind (unpin keep) else s x
  if c = x then row.map (fun r => { r with terminal := true }) else row

/-- Discharge the outgoing reference before keeping the completing request's
    own terminal in any surviving incoming row. -/
def observe (target : ι → Option ι) := observeWith (fun n => n != 0) (fun _ => true) target

def references (target : ι → Option ι) (pending : List ι) (x : ι) : Nat :=
  pending.countP (fun c => target c == some x)

private def entry (n : Nat) (terminal : Bool) : Option Row :=
  if n = 0 then none else some ⟨n, terminal⟩

def expected (target : ι → Option ι) (done pending : List ι) (x : ι) : Option Row :=
  entry (references target pending x) (decide (x ∈ done))

private theorem book_one (target : ι → Option ι) (pending : List ι) (c : ι) :
    book target (expected target [] pending) c = expected target [] (pending ++ [c]) := by
  funext x
  have add : references target (pending ++ [c]) x =
      references target pending x + (if target c = some x then 1 else 0) := by
    by_cases h : target c = some x <;> simp [references, h]
  by_cases edge : target c = some x <;> cases n : references target pending x <;>
    simp [book, expected, entry, add, edge, n]

private theorem book_history (target : ι → Option ι) (prior batch : List ι) :
    batch.foldl (book target) (expected target [] prior) = expected target [] (prior ++ batch) := by
  induction batch generalizing prior with
  | nil => simp
  | cons c batch ih => simp [book_one, ih]

private theorem observe_one (target : ι → Option ι) (done tail : List ι) (c : ι) :
    observe target (expected target done (c :: tail)) c = expected target (done ++ [c]) tail := by
  funext x
  have add : references target (c :: tail) x =
      references target tail x + (if target c = some x then 1 else 0) := by
    by_cases h : target c = some x <;> simp [references, h]
  by_cases self : c = x
  · subst c
    by_cases edge : target x = some x <;> cases n : references target tail x <;>
      simp [observe, observeWith, expected, entry, add, edge, n, unpin]
  · by_cases edge : target c = some x <;> cases n : references target tail x <;>
      simp [observe, observeWith, expected, entry, add, edge, n, unpin, self, Ne.symm self]

private theorem observe_history (target : ι → Option ι) (prior front rest : List ι) :
    front.foldl (observe target) (expected target prior (front ++ rest)) =
      expected target (prior ++ front) rest := by
  induction front generalizing prior with
  | nil => simp
  | cons c front ih => simp [observe_one, ih]

/-- Start with no rows, book every admitted control, then consume the listed
    terminal deliveries in observation order. -/
def replay (target : ι → Option ι) (batch done : List ι) : State ι :=
  done.foldl (observe target) (batch.foldl (book target) (fun _ => none))

theorem from_empty (target : ι → Option ι) {batch done pending : List ι}
    (perm : (done ++ pending).Perm batch) :
    replay target batch done = expected target done pending := by
  have init : (fun _ => none) = expected target [] ([] : List ι) := by
    funext x; simp [expected, references, entry]
  have same : expected target [] batch = expected target [] (done ++ pending) := by
    funext x
    simp only [expected, references, perm.countP_eq]
  simp only [replay, init, book_history, List.nil_append, same]
  simpa using observe_history target [] done pending

/-- A present row contains the exact strictly positive number of controls
    still naming this identity, including multiple controls on the same name. -/
theorem live_row {target : ι → Option ι} {batch done pending : List ι}
    (perm : (done ++ pending).Perm batch) {x : ι} {r : Row}
    (live : replay target batch done x = some r) :
    r.refs = references target pending x ∧ 0 < r.refs ∧
      (r.terminal = true ↔ x ∈ done) := by
  rw [from_empty target perm] at live
  simp only [expected, entry] at live
  split at live
  · contradiction
  · cases live; simp_all [Nat.pos_iff_ne_zero]

/-- Enumerate the table's keys using only names supplied by the admitted controls. -/
def keys (target : ι → Option ι) (batch done : List ι) :=
  (batch.filterMap target).eraseDups.filter (fun x => (replay target batch done x).isSome)

theorem mem_keys {target : ι → Option ι} {batch done pending : List ι}
    (perm : (done ++ pending).Perm batch) (x : ι) :
    x ∈ keys target batch done ↔ ∃ c ∈ pending, target c = some x := by
  have pos : 0 < references target pending x ↔ ∃ c ∈ pending, target c = some x := by
    simp [references]
  have present : (replay target batch done x).isSome = true ↔ 0 < references target pending x := by
    rw [from_empty target perm]
    cases n : references target pending x <;> simp [expected, entry, n]
  simp only [keys, List.mem_filter, List.mem_eraseDups, List.mem_filterMap, present, pos]
  exact ⟨And.right, fun ⟨c,hc,h⟩ => ⟨⟨c,perm.mem_iff.mp (List.mem_append_right _ hc),h⟩,c,hc,h⟩⟩

/-- An empty table is equivalent to consumption of every control terminal,
    even when unrelated target terminals are pending. -/
theorem keys_empty {target : ι → Option ι} {batch done pending : List ι}
    (perm : (done ++ pending).Perm batch) :
    (keys target batch done).length = 0 ↔ ∀ c ∈ pending, target c = none := by
  constructor
  · intro h c hc
    cases e : target c with
    | none => rfl
    | some x =>
      have member := (mem_keys perm x).mpr ⟨c,hc,e⟩
      simp [List.length_eq_zero_iff.mp h] at member
  · intro h
    apply List.length_eq_zero_iff.mpr
    apply List.eq_nil_iff_forall_not_mem.mpr
    intro x hx
    obtain ⟨c,hc,edge⟩ := (mem_keys perm x).mp hx
    simp [h c hc] at edge

theorem held_from_empty (target : ι → Option ι) (counted : ι → Bool)
    {batch done pending : List ι} (perm : (done ++ pending).Perm batch) :
    done.filter (fun x => counted x && ((replay target batch done x).any Row.terminal)) =
      held target counted done pending := by
  rw [from_empty target perm]
  apply List.filter_congr
  intro x hx
  have pos : 0 < references target pending x ↔ ∃ c ∈ pending, target c = some x := by
    simp [references]
  by_cases zero : references target pending x = 0
  · have absent (c) (hc : c ∈ pending) : target c ≠ some x := by
      intro h
      have := pos.mpr ⟨c,hc,h⟩
      omega
    simpa [expected, entry, zero] using (fun (_ : counted x = true) => absent)
  · have present := pos.mp (Nat.pos_iff_ne_zero.mpr zero)
    simp [expected, entry, zero, hx, List.any_eq_true, present]

/-- The sparse ledger reaches the matching bound at every cut of the same replay. -/
theorem worst_replay {batch : List ι} {target : ι → Option ι} {counted : ι → Bool}
    (hb : batch.Nodup) (m : Matching batch target counted)
    (maximum : ∀ q : Matching batch target counted, q.heads.length ≤ m.heads.length)
    (d : Nat) (bound : d ≤ batch.length) :
    ((m.order.take d).filter (fun x => counted x &&
      (replay target batch (m.order.take d) x).any Row.terminal)).length =
      min m.heads.length (min d (batch.length - d)) := by
  have perm := m.order_perm hb
  have partition := partition_perm hb ((List.take_sublist d m.order).nodup (perm.symm.nodup hb))
    (fun _ hx => perm.mem_iff.mp (List.mem_of_mem_take hx))
  rw [held_from_empty target counted partition]
  exact worst_order hb m maximum d bound

end Urex.PolledRetention.Ledger
