/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Storage

namespace Urex.OutputBacking
open Receipt.Framed

/-- The active free prefix in pop order and every record's active block prefix
    in segment order, for one endpoint incarnation. -/
structure Arena where
  free : List Nat
  records : List (List Nat)
  deriving DecidableEq

variable {a : Arena}

def Arena.held (a : Arena) (i : Nat) := a.records[i]?.getD []
def Arena.view (a : Arena) (i : Nat) : Blocks :=
  ⟨a.free, a.held i, (a.records.eraseIdx i).flatten⟩
def Arena.inventory (a : Arena) := a.free ++ a.records.flatten
def Arena.Partition (a : Arena) (capacity : Nat) := a.inventory.Perm (List.range capacity)

def prepare (capacity slots : Nat) : Arena :=
  ⟨(List.range capacity).reverse, List.replicate slots []⟩

private theorem focus (slots : List (List Nat)) (i : Nat) :
    ((slots[i]?.getD []) ++ (slots.eraseIdx i).flatten).Perm slots.flatten := by
  induction slots generalizing i with
  | nil => simp
  | cons s rest ih =>
    cases i with
    | zero => simp
    | succ i =>
      have swap := (List.perm_append_comm (l₁ := rest[i]?.getD []) (l₂ := s)).append_right
        (rest.eraseIdx i).flatten
      simpa [List.append_assoc] using
        (show ((rest[i]?.getD [] ++ s) ++ (rest.eraseIdx i).flatten).Perm (s ++ rest.flatten) from
          swap.trans (by simpa [List.append_assoc] using (ih i).append_left s))

theorem view_inventory (a : Arena) (i : Nat) : (a.view i).all.Perm a.inventory := by
  simpa [Arena.view, Blocks.all, Arena.held, Arena.inventory, List.append_assoc] using
    (focus a.records i).append_left a.free

def Arena.replace (a : Arena) (i : Nat) (free held : List Nat) : Arena :=
  ⟨free, a.records.set i held⟩

private theorem view_replace (a : Arena) (inside : i < a.records.length) (f r : List Nat) :
    ((a.replace i f r).view i) = ⟨f, r, (a.view i).sibling⟩ := by
  simp [Arena.view, Arena.held, Arena.replace, List.eraseIdx_set_eq, inside]

def Arena.borrow (a : Arena) (i n : Nat) : Arena :=
  a.replace i (a.free.drop n) (a.free.take n)

def Arena.release (a : Arena) (i : Nat) : Arena :=
  a.replace i ((a.held i).reverse ++ a.free) []

theorem borrow_partition (ok : a.Partition capacity) (inside : i < a.records.length)
    (empty : a.held i = []) (n : Nat) : (a.borrow i n).Partition capacity := by
  have localStep := (take_conserves (a.view i) n empty).1
  have same : (a.borrow i n).view i = takeBlocks (a.view i) n := view_replace a inside _ _
  exact (view_inventory _ i).symm.trans (same ▸ localStep |>.trans ((view_inventory a i).trans ok))

/-- Dropping the selected prefix and returning an arbitrary sequence preserves
    the complete inventory exactly when it returns those physical IDs once each. -/
theorem release_iff (ok : a.Partition capacity) (inside : i < a.records.length) (pushed : List Nat) :
    (a.replace i (pushed ++ a.free) []).Partition capacity ↔ pushed.Perm (a.held i) := by
  let rest := a.free ++ (a.view i).sibling
  have old : ((a.held i) ++ rest).Perm (List.range capacity) := by
    have swap := (List.perm_append_comm (l₁ := a.held i) (l₂ := a.free)).append_right (a.view i).sibling
    exact (by simpa [rest,Blocks.all,Arena.view,List.append_assoc] using swap : ((a.held i) ++ rest).Perm (a.view i).all)
      |>.trans ((view_inventory a i).trans ok)
  let next := a.replace i (pushed ++ a.free) []
  have newView : next.inventory.Perm (pushed ++ rest) := by
    have h := (view_inventory next i).symm
    rw [show next.view i = _ from view_replace a inside _ _] at h
    simpa [Blocks.all,rest,List.append_assoc] using h
  constructor
  · intro conserved
    exact (List.perm_append_right_iff rest).mp ((newView.symm.trans conserved).trans old.symm)
  · intro exactIDs
    exact newView.trans ((exactIDs.append_right rest).trans old)

theorem release_partition (ok : a.Partition capacity) (i : Nat) : (a.release i).Partition capacity := by
  by_cases inside : i < a.records.length
  · exact (release_iff ok inside _).mpr (List.reverse_perm _)
  · simpa [Arena.release, Arena.replace, Arena.held, List.getElem?_eq_none (by omega : a.records.length ≤ i),
      List.set_eq_of_length_le (by omega : a.records.length ≤ i)] using ok

theorem release_room (ok : a.Partition capacity) (i : Nat) : a.free.length + (a.held i).length ≤ capacity := by
  have size := ((view_inventory a i).trans ok).length_eq
  simp only [Blocks.all,Arena.view,List.length_append,List.length_range] at size
  omega

@[simp] theorem released_slot (a : Arena) (i : Nat) : (a.release i).held i = [] := by
  by_cases h : i < a.records.length
  · simp [Arena.held,Arena.release,Arena.replace,h]
  · simp [Arena.held,Arena.release,Arena.replace,List.set_eq_of_length_le (Nat.le_of_not_gt h),
      List.getElem?_eq_none (Nat.le_of_not_gt h)]

theorem other_slot (a : Arena) (other : j ≠ i) :
    (a.replace i f r).held j = a.held j := by
  simp [Arena.held,Arena.replace,List.getElem?_set_ne other.symm]

theorem release_empty (a : Arena) (empty : a.held i = []) : a.release i = a := by
  cases a with
  | mk free records =>
    simp only [Arena.release,empty,List.reverse_nil,List.nil_append,Arena.replace,Arena.mk.injEq,true_and]
    by_cases h : i < records.length
    · have same : records[i] = [] := by simpa [Arena.held,List.getElem?_eq_getElem h] using empty
      rw [← same, List.set_getElem_self]
    · exact List.set_eq_of_length_le (Nat.le_of_not_gt h)

/-- This is the physical projection. Admission, receipt and host protocols
    decide when a slot may perform one of these moves. -/
inductive History (capacity slots width : Nat) : Arena → Prop where
  | prepared : History capacity slots width (prepare capacity slots)
  | borrow {a : Arena} (h : History capacity slots width a) (inside : i < a.records.length)
      (vacant : a.held i = []) (fits : n ≤ a.free.length) (short : n ≤ width) :
      History capacity slots width (a.borrow i n)
  | release {a : Arena} (h : History capacity slots width a) (i : Nat) : History capacity slots width (a.release i)

theorem History.partition (h : History capacity slots width a) : a.Partition capacity := by
  induction h with
  | prepared => simp [Arena.Partition,Arena.inventory,prepare]
  | borrow _ inside empty _ _ ih => exact borrow_partition ih inside empty _
  | release _ i ih => exact release_partition ih i

theorem History.record_count (h : History capacity slots width a) : a.records.length = slots := by
  induction h with
  | prepared => simp [prepare]
  | borrow _ _ _ _ _ ih => simpa [Arena.borrow,Arena.replace] using ih
  | release _ _ ih => simpa [Arena.release,Arena.replace] using ih

theorem History.bounded (h : History capacity slots width a) (j : Nat) : (a.held j).length ≤ width := by
  induction h with
  | prepared => by_cases inside : j < slots <;> simp [Arena.held,prepare,inside]
  | @borrow i n a _ inside _ _ short ih =>
    by_cases eq : j = i
    · subst j
      simpa [Arena.borrow,Arena.held,Arena.replace,inside] using Nat.le_trans (Nat.min_le_left n a.free.length) short
    · simpa [Arena.borrow,other_slot _ eq] using ih
  | release _ i ih =>
    by_cases eq : j = i
    · simp [eq]
    · simpa [Arena.release,other_slot _ eq] using ih

/-- Every writable block of one record differs from every block of any other
    record, including one still referenced by a kernel send. -/
theorem distinct_records (ok : a.Partition capacity) (other : j ≠ i)
    (left : x ∈ a.held i) (right : y ∈ a.held j) : x ≠ y := by
  have unique := ((view_inventory a i).trans ok).nodup_iff.mpr (List.nodup_range ..)
  have sibling : y ∈ (a.view i).sibling := by
    cases lookup : a.records[j]? with
    | none => simp [Arena.held,lookup] at right
    | some ids =>
      exact List.mem_flatten.mpr ⟨ids,List.mem_eraseIdx_iff_getElem?.mpr ⟨j,other,lookup⟩,
        by simpa [Arena.held,lookup] using right⟩
  exact (List.nodup_append.mp unique).2.2 x (List.mem_append_right _ left) y sibling

theorem free_separate (ok : a.Partition capacity) (free : x ∈ a.free) (held : y ∈ a.held i) : x ≠ y := by
  have unique := ((view_inventory a i).trans ok).nodup_iff.mpr (List.nodup_range ..)
  exact (List.nodup_append.mp (List.nodup_append.mp unique).1).2.2 x free y held

theorem held_bound (ok : a.Partition capacity) (held : b ∈ a.held i) : b < capacity := by
  have present : b ∈ (a.view i).all := List.mem_append_left _ (List.mem_append_right _ held)
  exact List.mem_range.mp (((view_inventory a i).trans ok).mem_iff.mp present)

/-- Observe an ordered subsequence of physical IDs, including their slots. -/
def Arena.restrict (a : Arena) (keep : Nat → Bool) : Arena :=
  ⟨a.free.filter keep, a.records.map (List.filter keep)⟩

theorem restrict_held (a : Arena) (i : Nat) (keep : Nat → Bool) :
    (a.restrict keep).held i = (a.held i).filter keep := by
  simp only [Arena.held,Arena.restrict,List.getElem?_map]
  cases a.records[i]? <;> rfl

theorem restrict_release (a : Arena) (i : Nat) (keep : Nat → Bool) :
    (a.release i).restrict keep = (a.restrict keep).release i := by
  unfold Arena.release Arena.replace
  rw [restrict_held]
  simp [Arena.restrict]

/-- A caller who may either keep or give back a record leaves the observed
    free stack deterministic exactly when none of that record's IDs are observed. -/
theorem visible_release_iff (a : Arena) (i : Nat) (keep : Nat → Bool) :
    (a.release i).free.filter keep = a.free.filter keep ↔ (a.held i).filter keep = [] := by
  simp [Arena.release,Arena.replace,List.filter_reverse]

/-- Indexed Go loops in active-prefix form. Unused array entries are unobservable. -/
def popLoop (pick : Nat → Nat → Nat) : Nat → Nat → List Nat → List Nat × List Nat
  | 0, _, free => ([],free)
  | _+1, _, [] => ([],[])
  | n+1, i, b::free =>
    let (ids,left) := popLoop pick n (i+1) free
    (pick i b :: ids,left)

def pushLoop (pick : Nat → Nat → Nat) : Nat → List Nat → List Nat → List Nat
  | _, [], free => free
  | i, b::ids, free => pushLoop pick (i+1) ids (pick i b :: free)

theorem pop_prefix (physical : ∀ i b, pick i b = b) (n i : Nat) (free : List Nat) :
    popLoop pick n i free = (free.take n,free.drop n) := by
  induction n generalizing free i with
  | zero => simp [popLoop]
  | succ n ih => cases free <;> simp [popLoop,ih,physical]

theorem push_prefix (physical : ∀ i b, pick i b = b) (i : Nat) (ids free : List Nat) :
    pushLoop pick i ids free = ids.reverse ++ free := by
  induction ids generalizing i free with
  | nil => simp [pushLoop]
  | cons b ids ih => simp [pushLoop,ih,physical,List.reverse_cons,List.append_assoc]

/-- Both release observations count two. Returning the loop ordinals gives
    a new borrower both segments of the still-live second draft. -/
theorem count_cannot_decide_isolation :
    let a := ((prepare 4 3).borrow 0 2).borrow 1 2
    let correct := a.release 0
    let wrong := a.replace 0 (pushLoop (fun i _ => i) 0 (a.held 0) a.free) []
    History 4 3 2 a ∧ correct.free.length = wrong.free.length ∧
      correct.Partition 4 ∧ ¬ wrong.Partition 4 ∧
      (correct.borrow 2 2).held 2 = [2,3] ∧ (wrong.borrow 2 2).held 2 = a.held 1 ∧ a.held 1 = [1,0] := by
  refine ⟨.borrow (.borrow .prepared (by decide) rfl (by decide) (by decide)) (by decide) rfl
    (by decide) (by decide), ?_⟩
  unfold Arena.Partition
  decide

end Urex.OutputBacking
