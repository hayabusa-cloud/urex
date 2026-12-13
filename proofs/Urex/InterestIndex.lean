/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.Interest.Index

/-- A live link points into the retained range. Capture can follow every
    link. Pruning and publication stop at the first link outside the range. -/
inductive Tree (K : Type) where
  | empty
  | node (live : Bool) (key : K) (left right : Tree K)

inductive Pass where
  | reserve
  | prune
  | publish
  deriving DecidableEq

variable (bit : K → Nat → Bool)

def visit (p : Pass) (d : Nat) (t : Tree K) (k : K) : Tree K :=
  let start := match p with
    | .reserve => Tree.node false k .empty .empty
    | .prune => .empty
    | .publish => .node true k .empty .empty
  match t with
  | .empty => start
  | .node live x l r =>
    if live = true ∨ p = .reserve then
      if bit k d then .node live x l (visit p (d+1) r k)
      else .node live x (visit p (d+1) l k) r
    else start

def run (p : Pass) (d : Nat) (t : Tree K) (xs : List K) :=
  xs.foldl (visit bit p d) t

private theorem split_run {p : Pass} {d : Nat} {b : Bool} {x : K} {l r : Tree K}
    {xs : List K} (follow : b = true ∨ p = .reserve) :
    run bit p d (.node b x l r) xs = .node b x
      (run bit p (d+1) l (xs.filter fun k => !bit k d))
      (run bit p (d+1) r (xs.filter fun k => bit k d)) := by
  induction xs generalizing l r with
  | nil => rfl
  | cons k xs ih =>
    change run bit p d (visit bit p d (.node b x l r) k) xs = _
    cases h : bit k d <;> simp [visit, follow, h, ih] <;> rfl

/-- At each vacant edge of the retained tree, a provisional branch must
    be reached by an old key or a new key. One visit covers the branch. -/
def Covered (d : Nat) (t : Tree K) (old fresh next : List K) : Prop :=
  match t with
  | .empty => fresh ≠ [] → old ≠ [] ∨ next ≠ []
  | .node _ _ l r =>
    let lo := List.filter fun k => !bit k d
    let hi := List.filter fun k => bit k d
    Covered (d+1) l (lo old) (lo fresh) (lo next) ∧
    Covered (d+1) r (hi old) (hi fresh) (hi next)

def Tree.Live : Tree K → Prop
  | .empty => True
  | .node b _ l r => b = true ∧ l.Live ∧ r.Live

/-- The old suffix was inserted after the retained rows. Arrivals extend
    that same tree during capture. Both lie outside the retained range. -/
def prune (d : Nat) (t : Tree K) (old fresh : List K) :=
  run bit .prune d (run bit .reserve d t (old ++ fresh)) old

def remaining (d : Nat) (t : Tree K) (old fresh : List K) : Tree K :=
  match t with
  | .empty => if old.isEmpty then run bit .reserve d .empty fresh else .empty
  | .node b x l r =>
    let lo := List.filter fun k => !bit k d
    let hi := List.filter fun k => bit k d
    .node b x (remaining (d+1) l (lo old) (lo fresh))
              (remaining (d+1) r (hi old) (hi fresh))

private theorem prune_empty (d : Nat) (xs : List K) :
    run bit .prune d .empty xs = .empty := by
  induction xs with
  | nil => rfl
  | cons _ _ ih => exact ih

/-- Before reusing any old row, every branch reached by an old key is
    empty. Only reservations in previously vacant branches survive. -/
theorem prune_exact (d : Nat) (t : Tree K) (live : t.Live) (old fresh : List K) :
    prune bit d t old fresh = remaining bit d t old fresh := by
  induction t generalizing d old fresh with
  | empty =>
    cases old with
    | nil => rfl
    | cons k ks =>
      change run bit .prune d
        (run bit .reserve d (.node false k .empty .empty) (ks ++ fresh)) (k :: ks) = _
      rw [split_run bit (p := .reserve) (Or.inr rfl)]
      exact prune_empty bit d ks
  | node b x l r il ir =>
    obtain ⟨rfl, left, right⟩ := live
    simp only [prune, split_run bit (b := true) (Or.inl rfl), List.filter_append,
      remaining, Tree.node.injEq, true_and]
    exact ⟨il _ left _ _, ir _ right _ _⟩

/-- Select the first old insertion below each edge of the retained tree.
    Different branches may interleave in the scan. -/
def First (d : Nat) (t : Tree K) (old selected : List K) : Prop :=
  match t with
  | .empty => selected = old.take 1
  | .node _ _ l r =>
    let lo := List.filter fun k => !bit k d
    let hi := List.filter fun k => bit k d
    First (d+1) l (lo old) (lo selected) ∧ First (d+1) r (hi old) (hi selected)

/-- One walk per occupied old branch produces the same tree before row
    reuse. No shorter list of pruning walks produces that tree. -/
theorem first_prune_minimal (d : Nat) (t : Tree K) (live : t.Live)
    (old fresh selected : List K) (first : First bit d t old selected) :
    let cut := run bit .prune d (run bit .reserve d t (old ++ fresh))
    cut selected = prune bit d t old fresh ∧
      ∀ keys, cut keys = prune bit d t old fresh → selected.length ≤ keys.length := by
  induction t generalizing d old fresh selected with
  | empty =>
    change selected = old.take 1 at first
    subst selected
    cases old with
    | nil => exact ⟨rfl, fun _ _ => Nat.zero_le _⟩
    | cons k ks =>
      rw [prune_exact bit d .empty live]
      change let cut := run bit .prune d
               (run bit .reserve d (.node false k .empty .empty) (ks ++ fresh))
             cut [k] = .empty ∧ ∀ keys, cut keys = .empty → 1 ≤ keys.length
      rw [split_run bit (p := .reserve) (Or.inr rfl)]
      refine ⟨rfl, ?_⟩
      intro keys hit
      cases keys with
      | nil => cases hit
      | cons => exact Nat.succ_le_succ (Nat.zero_le _)
  | node b x l r il ir =>
    obtain ⟨rfl, left, right⟩ := live
    obtain ⟨lo, hi⟩ := first
    obtain ⟨leq, lmin⟩ := il _ left _ (fresh.filter fun k => !bit k d) _ lo
    obtain ⟨req, rmin⟩ := ir _ right _ (fresh.filter fun k => bit k d) _ hi
    simp only [prune, split_run bit (b := true) (Or.inl rfl), List.filter_append,
      Tree.node.injEq, true_and]
    refine ⟨⟨leq, req⟩, ?_⟩
    intro keys hit
    rw [List.length_eq_countP_add_countP (fun k => bit k d) (l := selected),
        List.length_eq_countP_add_countP (fun k => bit k d) (l := keys)]
    simp only [List.countP_eq_length_filter, decide_not, Bool.decide_eq_true]
    exact Nat.add_le_add (rmin _ hit.2) (lmin _ hit.1)

theorem suffix_repair_iff (d : Nat) (t : Tree K) (live : t.Live) (old fresh next : List K) :
    run bit .publish d (prune bit d t old fresh) next = run bit .publish d t next ↔
    Covered bit d t old fresh next := by
  rw [prune_exact bit _ _ live]
  induction t generalizing d old fresh next with
  | empty =>
    cases old with
    | cons => simp [remaining, Covered]
    | nil =>
      cases fresh with
      | nil => simp [remaining, Covered, run]
      | cons k ks =>
        change run bit .publish d (run bit .reserve d (.node false k .empty .empty) ks) next =
          _ ↔ _
        rw [split_run bit (p := .reserve) (Or.inr rfl)]
        cases next <;> simp [Covered, run, visit]
  | node b x l r il ir =>
    obtain ⟨rfl, left, right⟩ := live
    simp only [remaining, split_run bit (b := true) (Or.inl rfl),
      Covered, Tree.node.injEq, true_and]
    exact and_congr (il _ left _ _ _) (ir _ right _ _ _)

private theorem covered_of_subset (d : Nat) (t : Tree K) (old fresh next : List K)
    (captured : fresh ⊆ next) : Covered bit d t old fresh next := by
  induction t generalizing d old fresh next with
  | empty =>
    intro h
    exact Or.inr fun he => h (List.eq_nil_of_subset_nil (he ▸ captured))
  | node _ _ _ _ il ir =>
    exact ⟨il _ _ _ _ (List.filter_subset _ captured),
           ir _ _ _ _ (List.filter_subset _ captured)⟩

private theorem publish_live (d : Nat) (t : Tree K) (live : t.Live) (xs : List K) :
    (run bit .publish d t xs).Live := by
  have one (k : K) (t : Tree K) (d : Nat) (h : t.Live) :
      (visit bit .publish d t k).Live := by
    induction t generalizing d with
    | empty => exact ⟨rfl, trivial, trivial⟩
    | node b x l r il ir =>
      obtain ⟨rfl, left, right⟩ := h
      cases h : bit k d <;> simp only [visit, h, true_or, ↓reduceIte, Bool.false_eq_true]
      · exact ⟨rfl, il _ left, right⟩
      · exact ⟨rfl, left, ir _ right⟩
  induction xs generalizing t with
  | nil => exact live
  | cons k _ ih => exact ih _ (one k t d live)

def build (keys : List K) := run bit .publish 0 .empty keys

/-- With no retained nodes the sender drops the root in one operation. -/
def repair (kept old fresh next : List K) :=
  let base := if kept.isEmpty then .empty else prune bit 0 (build bit kept) old fresh
  run bit .publish 0 base next

/-- Publishing every reserved key suffices for equality of keys, paths
    and link states with insertion from scratch. -/
theorem suffix_repair (kept old fresh next : List K) (captured : fresh ⊆ next) :
    repair bit kept old fresh next = build bit (kept ++ next) := by
  cases kept with
  | nil => rfl
  | cons k ks =>
    have live := publish_live bit 0 .empty trivial (k :: ks)
    simp only [repair, List.isEmpty_cons, Bool.false_eq_true, ↓reduceIte, build, run,
      List.foldl_append]
    exact (suffix_repair_iff bit _ _ live old fresh next).mpr
      (covered_of_subset bit _ _ _ _ _ captured)

end Urex.Interest.Index
