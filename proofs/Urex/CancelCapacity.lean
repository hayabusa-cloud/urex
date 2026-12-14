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

namespace Reserve

inductive Post where
  | ordinary | cancel | retry
  deriving DecidableEq

/-- A static assignment chooses how many requests of each kind to place
on private identities. All remaining requests share the ordinary pool. -/
def Fits (xs : List Post) (pool : Nat) (control writer : Bool) : Prop :=
  ∃ c w : Nat, c ≤ credit control ∧ c ≤ xs.count .cancel ∧
    w ≤ credit writer ∧ w ≤ xs.count .retry ∧
    xs.count .ordinary + (xs.count .cancel - c) + (xs.count .retry - w) ≤ pool

/-- No releases during the sequence. Both operations use the same selector
on distinct private identities. A direct send is an ordinary request. -/
def admit (take : Bool → Bool) : List Post → Nat → Bool → Bool → Bool
  | [], _, _, _ => true
  | .ordinary :: xs, n, c, w => n != 0 && admit take xs (n-1) c w
  | .cancel :: xs, n, c, w =>
    if take c then c && admit take xs n false w
    else n != 0 && admit take xs (n-1) c w
  | .retry :: xs, n, c, w =>
    if take w then w && admit take xs n c false
    else n != 0 && admit take xs (n-1) c w

theorem exact (xs : List Post) (n : Nat) (c w : Bool) :
    admit id xs n c w = true ↔
      xs.count .ordinary + (xs.count .cancel - credit c) + (xs.count .retry - credit w) ≤ n := by
  induction xs generalizing n c w with
  | nil => simp [admit]
  | cons q qs ih =>
    cases q <;> cases c <;> cases w <;>
      simp [admit, ih, credit] <;> omega

theorem optimal (xs : List Post) (n : Nat) (c w : Bool) :
    admit id xs n c w = true ↔ Fits xs n c w := by
  rw [exact]
  constructor
  · intro h
    refine ⟨min (credit c) (xs.count .cancel), min (credit w) (xs.count .retry), ?_⟩
    omega
  · rintro ⟨a,b,h⟩
    omega

/-- One cancel after a retry can require both names before either returns. -/
theorem independent (c w : Bool) :
    admit id [.retry, .cancel] 0 c w = true ↔ c = true ∧ w = true := by
  cases c <;> cases w <;> decide

/-- Exactness for all future requests forces the common selector. One
ordinary continuation already distinguishes a premature pooled choice. -/
theorem optimal_iff (take : Bool → Bool) :
    (∀ xs n c w, admit take xs n c w = true ↔ Fits xs n c w) ↔ take = id := by
  constructor
  · intro h
    have agree := fun xs n c w => (h xs n c w).trans (optimal xs n c w).symm
    funext b
    cases b with
    | false =>
      have busy := agree [.cancel] 1 false false
      cases eq : take false <;> simp [admit, eq] at busy ⊢
    | true =>
      have idle := agree [.retry, .ordinary] 1 false true
      cases eq : take true <;> simp [admit, eq] at idle ⊢
  · rintro rfl
    exact optimal

private theorem within_pool {xs : List Post} {n : Nat} (fit : xs.length ≤ n) (c w : Bool) :
    admit id xs n c w = true := by
  induction xs generalizing n c w with
  | nil => rfl
  | cons q xs ih =>
    cases n with
    | zero => simp at fit
    | succ n =>
      have enough : xs.length ≤ n := by simpa using fit
      cases q <;> simp [admit, ih enough, ih (Nat.le_succ_of_le enough)]

/-- The shortest distinguishing continuation for two different offers
has exactly one more post than the smaller ordinary pool. Ordinary posts
followed by a single probe suffice, even with equal total capacity. -/
theorem observation_iff (k n m : Nat) (c w d v : Bool) :
    (∀ xs : List Post, xs.length ≤ k → admit id xs n c w = admit id xs m d v) ↔
      k ≤ min n m ∨ (n = m ∧ c = d ∧ w = v) := by
  constructor
  · induction k generalizing n m with
    | zero => simp
    | succ k ih =>
      intro same
      have pooled := same [.ordinary] (by simp)
      cases n <;> cases m
      · have ctrl := same [.cancel] (by simp)
        have send := same [.retry] (by simp)
        simp [admit] at ctrl send
        simp [ctrl, send]
      · simp [admit] at pooled
      · simp [admit] at pooled
      · rename_i n m
        have after := ih n m fun xs fit => by
          simpa [admit] using same (.ordinary :: xs) (by simpa using fit)
        simpa [Nat.succ_min_succ] using after
  · rintro (small | ⟨rfl,rfl,rfl⟩) xs fit
    · rw [within_pool (n := n) (xs := xs) (by omega), within_pool (n := m) (xs := xs) (by omega)]
    · rfl

/-- Each post also consumes one shared submission entry. Supply is fixed
throughout the prefix and the probe. -/
def CanPost (xs : List Post) (pool slots : Nat) (c w : Bool) : Prop :=
  xs.length ≤ slots ∧ admit id xs pool c w = true

/-- A refusal rules out ordinary posts, its own kind and every kind
already admitted. Only a fresh, different reserve could still help. -/
theorem refusal_iff (xs : List Post) (q r : Post) :
    (∀ n s c w, CanPost xs n s c w → ¬CanPost (xs ++ [q]) n s c w →
      ¬CanPost (xs ++ [r]) n s c w) ↔
    r = .ordinary ∨ r = q ∨ r ∈ xs := by
  rw [← List.count_pos_iff]
  constructor
  · intro h
    -- Give the prefix one ordinary identity per post and leave just
    -- the candidate's private identity available for the last slot.
    let k := xs.count .ordinary + xs.count .cancel + xs.count .retry
    have cancel := h k (xs.length + 1) true false
    have write := h k (xs.length + 1) false true
    cases q <;> cases r <;>
      simp [CanPost, exact, credit, k, List.count_append, -List.count_pos_iff]
        at cancel write ⊢ <;> omega
  · intro hr n s c w
    have hc : credit c ≤ 1 := by cases c <;> decide
    have hw : credit w ≤ 1 := by cases w <;> decide
    cases q <;> cases r <;>
      simp [CanPost, exact, List.count_append, -List.count_pos_iff] at hr ⊢ <;> omega

end Reserve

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
