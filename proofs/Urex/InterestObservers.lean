/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Interest

namespace Urex.Interest.Observers

/-- Each peer can expose its own applied prefix. A joint read has a common
    cut if both values occur at one revision between the two readings. -/
def CommonAt (a : Nat → α) (b : Nat → β) (i j : Nat) : Prop :=
  ∃ k, min i j ≤ k ∧ k ≤ max i j ∧ a k = a i ∧ b k = b j

def AllPairs (a : Nat → α) (b : Nat → β) (lo hi : Nat) : Prop :=
  ∀ i j, lo ≤ i → i ≤ hi → lo ≤ j → j ≤ hi → CommonAt a b i j

def ConstantOn (a : Nat → α) (lo hi : Nat) : Prop :=
  ∀ i, lo ≤ i → i ≤ hi → a i = a lo

private theorem swap (h : AllPairs a b lo hi) : AllPairs b a lo hi := by
  intro i j li ih lj jh
  obtain ⟨k, low, high, left, right⟩ := h j i lj jh li ih
  exact ⟨k, by simpa [Nat.min_comm] using low, by simpa [Nat.max_comm] using high, right, left⟩

private theorem extend (bound : lo ≤ hi) (pairs : AllPairs a b lo (hi+1))
    (fixed : ConstantOn a lo hi) :
    ConstantOn a lo (hi+1) ∨ ConstantOn b lo (hi+1) := by
  classical
  by_cases same : a (hi+1) = a lo
  · left
    intro i li ih
    by_cases old : i ≤ hi
    · exact fixed i li old
    · simpa [show i = hi+1 by omega] using same
  · right
    -- The new value of a is available only at hi+1. Pairing it with
    -- each earlier reading of b forces every such reading to equal the last.
    have last (j : Nat) (lj : lo ≤ j) (jh : j ≤ hi+1) : b (hi+1) = b j := by
      obtain ⟨k, low, high, ha, hb⟩ := pairs (hi+1) j (by omega) (by omega) lj jh
      rw [Nat.min_eq_right jh] at low
      rw [Nat.max_eq_left jh] at high
      have atLast : k = hi+1 := by
        apply Classical.byContradiction
        intro other
        exact same (ha.symm.trans (fixed k (by omega) (by omega)))
      simpa [atLast] using hb
    intro j lj jh
    exact (last j lj jh).symm.trans (last lo (by omega) (by omega))

/-- Exact criterion over a finite history, including histories that revisit
    an earlier state. The two observation types may differ. -/
theorem all_pairs_iff (a : Nat → α) (b : Nat → β) (lo n : Nat) :
    AllPairs a b lo (lo+n) ↔ ConstantOn a lo (lo+n) ∨ ConstantOn b lo (lo+n) := by
  constructor
  · induction n with
    | zero =>
      intro _
      exact Or.inl (fun i li ih => by rw [show i = lo by omega])
    | succ n ih =>
      intro pairs
      have prefixPairs : AllPairs a b lo (lo+n) :=
        fun i j li il lj jl => pairs i j li (by omega) lj (by omega)
      rcases ih prefixPairs with left | right
      · exact extend (Nat.le_add_right lo n) pairs left
      · exact (extend (Nat.le_add_right lo n) (swap pairs) right).symm
  · rintro (fixed | fixed) i j li ih lj jh
    · exact ⟨j, Nat.min_le_right .., Nat.le_max_right .., (fixed j lj jh).trans (fixed i li ih).symm, rfl⟩
    · exact ⟨i, Nat.min_le_left .., Nat.le_max_left .., rfl, (fixed i li ih).trans (fixed j lj jh).symm⟩

/-- All allowed pairs of readings in this published, finite history. -/
def WithinSkew (a : Nat → α) (b : Nat → β) (first last d : Nat) : Prop :=
  ∀ i j, first ≤ i → i ≤ last → first ≤ j → j ≤ last →
    i ≤ j+d → j ≤ i+d → CommonAt a b i j

/-- Constancy is required separately in each window of at most d steps. -/
theorem skew_iff (a : Nat → α) (b : Nat → β) (first last d : Nat) :
    WithinSkew a b first last d ↔
      ∀ lo n, first ≤ lo → lo+n ≤ last → n ≤ d →
        ConstantOn a lo (lo+n) ∨ ConstantOn b lo (lo+n) := by
  constructor
  · intro common lo n fl nl nd
    exact (all_pairs_iff a b lo n).mp (fun i j li ih lj jh =>
      common i j (by omega) (by omega) (by omega) (by omega) (by omega) (by omega))
  · intro windows i j fi il fj jl ij ji
    let lo := min i j
    let n := max i j - lo
    have endAt : lo+n = max i j := by dsimp [lo,n]; omega
    have fixed := windows lo n (by dsimp [lo]; omega) (by omega) (by dsimp [n,lo]; omega)
    exact (all_pairs_iff a b lo n).mpr fixed i j
      (Nat.min_le_left ..) (by omega) (Nat.min_le_right ..) (by omega)

private theorem constant_iff_steps (a : Nat → α) (lo n : Nat) :
    ConstantOn a lo (lo+n) ↔ ∀ u, lo ≤ u → u < lo+n → a u = a (u+1) := by
  constructor
  · intro fixed u lu uh
    exact (fixed u lu (by omega)).trans (fixed (u+1) (by omega) (by omega)).symm
  · induction n with
    | zero =>
      intro _ u lu uh
      rw [show u = lo by omega]
    | succ n ih =>
      intro steps
      have prefixFixed := ih (fun u lu uh => steps u lu (by omega))
      intro u lu uh
      by_cases old : u ≤ lo+n
      · exact prefixFixed u lu old
      · rw [show u = lo+n+1 by omega]
        exact (steps (lo+n) (by omega) (by omega)).symm.trans (prefixFixed (lo+n) (by omega) (by omega))

/-- Changes on the edges u → u+1 and v → v+1 fit in a window of at most
    d steps exactly when their distance is less than d. Thus their minimum
    separation is the greatest safe skew if both projections ever change. -/
theorem change_spacing_iff (a : Nat → α) (b : Nat → β) (first last d : Nat) :
    WithinSkew a b first last d ↔ ∀ u v, first ≤ u → u < last → first ≤ v → v < last →
      a u ≠ a (u+1) → b v ≠ b (v+1) → min u v + d ≤ max u v := by
  rw [skew_iff]
  constructor
  · intro windows u v fu ul fv vl ac bc
    apply Classical.byContradiction
    intro close
    let lo := min u v
    let n := max u v + 1 - lo
    have endAt : lo+n = max u v + 1 := by dsimp [lo,n]; omega
    rcases windows lo n (by dsimp [lo]; omega) (by omega) (by dsimp [n,lo]; omega) with left | right
    · exact ac ((constant_iff_steps ..).mp left u (Nat.min_le_left ..) (by omega))
    · exact bc ((constant_iff_steps ..).mp right v (Nat.min_le_right ..) (by omega))
  · intro spacing lo n fl nl nd
    by_cases left : ConstantOn a lo (lo+n)
    · exact Or.inl left
    · right
      apply (constant_iff_steps ..).mpr
      intro v lv vh
      apply Classical.byContradiction
      intro bc
      apply left
      apply (constant_iff_steps ..).mpr
      intro u lu uh
      apply Classical.byContradiction
      intro ac
      have separated := spacing u v (by omega) (by omega) (by omega) (by omega) ac bc
      omega

/-- When both observers ask the same question about the same world history,
    their readings fit a common revision exactly when the answers agree. -/
theorem same_query_iff (a : Nat → α) (i j : Nat) :
    CommonAt a a i j ↔ a i = a j := by
  constructor
  · rintro ⟨_, _, _, left, right⟩
    exact left.symm.trans right
  · intro equal
    exact ⟨i, Nat.min_le_left .., Nat.le_max_left .., rfl, equal⟩

/-- Each receiver publishes its own staged table at the given application
    revision. Queries can forget local observation numbers. The single-owner
    projection premises of `published_cut` identify those tables with the world. -/
theorem published_reads_iff (a : Nat → Receiver K V) (b : Nat → Receiver L W)
    (qa : (K → Option V) → α) (qb : (L → Option W) → β) (lo n : Nat) :
    AllPairs (fun r => (publish (a r) r).published.map qa)
      (fun r => (publish (b r) r).published.map qb) lo (lo+n) ↔
      ConstantOn (fun r => qa (a r).staged) lo (lo+n) ∨
      ConstantOn (fun r => qb (b r).staged) lo (lo+n) := by
  rw [all_pairs_iff]
  simp [ConstantOn, publish]

end Urex.Interest.Observers
