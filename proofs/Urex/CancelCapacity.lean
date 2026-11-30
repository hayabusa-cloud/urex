/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.CancelCapacity

inductive Request where
  | ordinary | cancel

def ordinaryCount : List Request → Nat
  | [] => 0
  | .ordinary :: rest => ordinaryCount rest + 1
  | .cancel :: rest => ordinaryCount rest

def credit (idle : Bool) : Nat := if idle then 1 else 0

/-- A finite sequence before any completion. Publication is assumed possible.
    The selection function says whether a cancel uses the private context. -/
def admit (usePrivate : Bool → Bool) : List Request → Nat → Bool → Bool
  | [], _, _ => true
  | .cancel :: rest, pool, idle =>
    if usePrivate idle then idle && admit usePrivate rest pool false
    else match pool with
      | 0 => false
      | n+1 => admit usePrivate rest n idle
  | .ordinary :: _, 0, _ => false
  | .ordinary :: rest, n+1, idle => admit usePrivate rest n idle

/-- Any legal allocation may choose either available source for a cancel. -/
inductive Allocates : List Request → Nat → Bool → Prop
  | nil (n b) : Allocates [] n b
  | ordinary {xs n b} : Allocates xs n b → Allocates (.ordinary :: xs) (n+1) b
  | pooled {xs n b} : Allocates xs n b → Allocates (.cancel :: xs) (n+1) b
  | reserved {xs n} : Allocates xs n false → Allocates (.cancel :: xs) n true

private theorem count_le (xs : List Request) : ordinaryCount xs ≤ xs.length := by
  induction xs with
  | nil => simp [ordinaryCount]
  | cons q qs ih => cases q <;> simp only [ordinaryCount, List.length_cons] <;> omega

theorem exact (xs : List Request) (n : Nat) (b : Bool) :
    admit id xs n b = true ↔ ordinaryCount xs ≤ n ∧ xs.length ≤ n + credit b := by
  induction xs generalizing n b with
  | nil => simp [admit, ordinaryCount]
  | cons q qs ih =>
    have bound := count_le qs
    cases q <;> cases n <;> cases b <;>
      simp [admit, ordinaryCount, credit, ih] <;> omega

private theorem necessary {xs n b} (h : Allocates xs n b) :
    ordinaryCount xs ≤ n ∧ xs.length ≤ n + credit b := by
  induction h with
  | nil => simp [ordinaryCount]
  | ordinary _ ih => simp only [ordinaryCount, List.length_cons]; omega
  | pooled _ ih => simp only [ordinaryCount, List.length_cons]; omega
  | reserved _ ih => simp [ordinaryCount, credit] at ih ⊢; omega

private theorem realizes (xs : List Request) (n : Nat) (b : Bool) :
    admit id xs n b = true → Allocates xs n b := by
  induction xs generalizing n b with
  | nil => exact fun _ => .nil n b
  | cons q qs ih =>
    cases q with
    | ordinary =>
      cases n with
      | zero => simp [admit]
      | succ n => exact fun h => .ordinary (ih n b h)
    | cancel =>
      cases b with
      | true => exact fun h => .reserved (ih n false h)
      | false =>
        cases n with
        | zero => simp [admit]
        | succ n => exact fun h => .pooled (ih n false h)

/-- The owner admits every sequence for which any allocation exists,
    without knowing the order of future requests. -/
theorem optimal (xs : List Request) (n : Nat) (b : Bool) :
    admit id xs n b = true ↔ Allocates xs n b :=
  ⟨realizes xs n b, fun h => (exact xs n b).mpr (necessary h)⟩

/-- A round issues k controls and observes both terminals of every pair.
    k target names then join the control names available for the next round. -/
inductive Rounds : Nat → Nat → Nat → Prop where
  | stop (credits) : Rounds credits 0 0
  | batch {credits k tail w} : k ≤ credits → Rounds (credits+k) tail w →
      Rounds credits (k+tail) (w+1)

private theorem idleRounds (credits w : Nat) : Rounds credits 0 w := by
  induction w with
  | zero => exact .stop _
  | succ w ih => simpa using (Rounds.batch (k := 0) (Nat.zero_le credits) (by simpa using ih))

theorem round_bound (credits targets w : Nat) :
    Rounds credits targets w ↔ targets + credits ≤ credits * 2^w := by
  induction w generalizing credits targets with
  | zero =>
    constructor
    · intro run; cases run; simp
    · intro h
      have empty : targets = 0 := by simp at h; omega
      subst targets; exact .stop _
  | succ w ih =>
    simp only [Nat.pow_succ, ← Nat.mul_assoc]
    constructor
    · intro run
      cases run with
      | @batch _ k tail _ fits rest =>
        have h := (ih _ _).1 rest
        rw [Nat.add_mul] at h
        have bound := Nat.mul_le_mul_right (2^w) fits
        omega
    · intro h
      by_cases fits : targets ≤ credits
      · simpa using (Rounds.batch fits (idleRounds (credits+targets) w))
      · have tail : targets - credits + (credits+credits) ≤ (credits+credits) * 2^w := by
          rw [Nat.add_mul]; omega
        have run := Rounds.batch (Nat.le_refl credits) ((ih _ _).2 tail)
        have split : credits + (targets-credits) = targets := by omega
        simpa only [split] using run

/-- One private credit allows an initially full ordinary pool to start. -/
theorem direct_rounds (ordinary targets w : Nat) :
    Rounds (ordinary+1) targets w ↔ targets + (ordinary+1) ≤ (ordinary+1) * 2^w :=
  round_bound _ _ _

/-- The direct owner keeps one reference-count entry per named target while
    its count is positive. An empty ledger therefore has no pending replies. -/
theorem empty_ledger (counts : List Nat) (pos : ∀ n ∈ counts, 0 < n) :
    counts.length = 0 ↔ counts.sum = 0 := by
  cases counts with
  | nil => simp
  | cons n rest =>
    have h := pos n (by simp)
    simp only [List.length_cons, List.sum_cons]
    omega

end Urex.CancelCapacity
