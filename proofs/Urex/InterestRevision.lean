/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.InterestRecovery

namespace Urex.Interest.Wire.Revision

abbrev maxRevision : Nat := UInt64.size - 1

private theorem fits_word {n : Nat} (h : n ≤ maxRevision) : n < UInt64.size :=
  Nat.lt_of_le_of_lt h (by decide)

private theorem word_bound (v : UInt64) : v.toNat ≤ maxRevision := by
  have := v.toNat_lt_size
  unfold maxRevision
  omega

/-- The positive revision floor and an optional pending revision, encoded as
    zero before the first edit. At the maximum floor, its sole possible pin
    represents both histories. -/
def Representative (limit : Nat) (c : Nat × Nat) : Prop :=
  0 < c.1 ∧ c.1 ≤ limit ∧ ((c.2 = 0 ∧ c.1 < limit) ∨ (c.1 ≤ c.2 ∧ c.2 ≤ limit))

private def pinned : Nat → List (Nat × Nat)
  | 0 => []
  | n+1 => pinned n ++ (List.range (n+1)).map (fun i => (i+1,n+1))

/-- One pair for each pinned cut and for each distinct unchosen cut. -/
def representatives (n : Nat) : List (Nat × Nat) :=
  pinned n ++ (List.range (n-1)).map (fun i => (i+1,0))

private theorem mem_pinned (f p n : Nat) :
    (f,p) ∈ pinned n ↔ 0 < f ∧ f ≤ p ∧ p ≤ n := by
  induction n with
  | zero => simp [pinned]; omega
  | succ n ih =>
    simp only [pinned, List.mem_append, List.mem_map, List.mem_range, Prod.mk.injEq, ih]
    constructor
    · rintro (old | ⟨i, hi, eq, pin⟩) <;> omega
    · intro legal
      by_cases p ≤ n
      · exact Or.inl (by omega)
      · exact Or.inr ⟨f-1, by omega, by omega, by omega⟩

theorem mem_representatives (c : Nat × Nat) (n : Nat) :
    c ∈ representatives n ↔ Representative n c := by
  obtain ⟨f,p⟩ := c
  simp only [representatives, List.mem_append, List.mem_map, List.mem_range, Prod.mk.injEq, mem_pinned,
    Representative]
  constructor
  · rintro (old | ⟨i, hi, eq, pin⟩) <;> omega
  · rintro ⟨positive, bound, fresh | pin⟩
    · exact Or.inr ⟨f-1, by omega, by omega, by omega⟩
    · exact Or.inl (by omega)

private theorem row_distinct (n p : Nat) :
    ((List.range n).map fun i => (i+1,p)).Nodup :=
  List.nodup_range.map _ (by intro a b diff same; exact diff (Nat.succ.inj (congrArg Prod.fst same)))

private theorem cases_distinct (n : Nat) : (representatives n).Nodup := by
  have pins (limit : Nat) : (pinned limit).Nodup := by
    induction limit with
    | zero => simp [pinned]
    | succ k ih =>
      refine List.nodup_append.mpr ⟨ih, row_distinct .., ?_⟩
      rintro ⟨f,p⟩ held b member eq
      subst b
      have bound := (mem_pinned f p k).mp held
      obtain ⟨i, _, pair⟩ := List.mem_map.mp member
      have pin : k+1 = p := congrArg Prod.snd pair
      omega
  refine List.nodup_append.mpr ⟨pins n, row_distinct .., ?_⟩
  rintro ⟨f,p⟩ held b member eq
  subst b
  have bound := (mem_pinned f p n).mp held
  obtain ⟨i, _, pair⟩ := List.mem_map.mp member
  have pin : 0 = p := congrArg Prod.snd pair
  omega

private theorem pinned_length (n : Nat) : 2 * (pinned n).length = n*(n+1) := by
  induction n with
  | zero => rfl
  | succ n ih =>
    simp only [pinned, List.length_append, List.length_map, List.length_range]
    rw [Nat.succ_mul n (n+1+1), Nat.mul_succ n (n+1)]
    omega

private theorem classes_length (n : Nat) :
    (representatives n).length = n*(n+1)/2 + (n-1) := by
  have := pinned_length n
  simp only [representatives, List.length_append, List.length_map, List.length_range]
  omega

private theorem immediate (f p : Nat) (v : UInt64) :
    acceptsMarkers (emptyRecovery f p) false [.checkpoint 2 v] = true ↔
      0 < v.toNat ∧ f ≤ v.toNat ∧ (p = 0 ∨ v.toNat = p) := by
  rw [one_marker]
  simp only [Marker.advance, receive, emptyRecovery]
  split <;> simp_all

private theorem reset_query (f p : Nat) (v : UInt64) :
    acceptsMarkers (emptyRecovery f p) false [.reset 3, .checkpoint 3 v] = true ↔
      0 < v.toNat ∧ f ≤ v.toNat := by
  rw [reset_checkpoint]
  simp [emptyRecovery]

/-- Every representative can be reached using one key with an empty value. -/
theorem attainable {c : Nat × Nat} (legal : Representative maxRevision c) :
    ∃ (prior : UInt64) (edit : Option UInt64),
      recoverEmpty prior edit = some (emptyRecovery c.1 c.2) := by
  obtain ⟨positive, bound, fresh | pin⟩ := legal
  · let prior := UInt64.ofNatLT c.1 (fits_word bound)
    have repr : prior.toNat = c.1 := rfl
    exact ⟨prior, none, by simpa only [repr, fresh.1] using recover_empty_state prior (by omega)⟩
  · let prior := UInt64.ofNatLT c.1 (fits_word bound)
    let q := UInt64.ofNatLT c.2 (fits_word pin.2)
    exact ⟨prior, some q, recover_pinned_state prior q positive pin.1⟩

/-- The unchosen and pinned cuts merge when only the final wire revision is
    admissible. Reported state here observes marker acceptance alone. -/
theorem final_floor (word : List Marker) :
    acceptsMarkers (emptyRecovery maxRevision 0) false word =
      acceptsMarkers (emptyRecovery maxRevision maxRevision) false word := by
  apply (marker_experiments_iff _ _ false false (by decide) (by decide)).mpr _ word
  constructor
  · intro g v
    have upper := v.toNat_lt_size
    by_cases eq : v.toNat = maxRevision
    · simp [one_marker, Marker.advance, receive, emptyRecovery, eq, publish]
    · have limit : maxRevision + 1 = UInt64.size := by decide
      have below : v.toNat < maxRevision := by omega
      simp [maxRevision] at below
      simp [one_marker, Marker.advance, receive, emptyRecovery, Nat.not_le_of_gt below]
  · intro g v
    apply Bool.eq_iff_iff.mpr
    rw [reset_checkpoint, reset_checkpoint]
    rfl

/-- Every valid choice in the recovery family has a representative, including
    the unchosen cut at the maximum floor. -/
theorem covered (v : UInt64) (edit : Option UInt64) (positive : 0 < v.toNat)
    (legal : ∀ q, edit = some q → v.toNat ≤ q.toNat) :
    ∃ r c, recoverEmpty v edit = some r ∧ Representative maxRevision c ∧
      ∀ word, acceptsMarkers r false word = acceptsMarkers (emptyRecovery c.1 c.2) false word := by
  cases edit with
  | none =>
    by_cases top : v.toNat = maxRevision
    · refine ⟨_, (maxRevision,maxRevision), recover_empty_state v positive,
        ⟨by decide, Nat.le_refl _, Or.inr ⟨Nat.le_refl _, Nat.le_refl _⟩⟩, ?_⟩
      simpa only [top] using final_floor
    · exact ⟨_, (v.toNat,0), recover_empty_state v positive,
        ⟨positive, word_bound v, Or.inl ⟨rfl, Nat.lt_of_le_of_ne (word_bound v) top⟩⟩, fun _ => rfl⟩
  | some q =>
    have ordered := legal q rfl
    exact ⟨_, (v.toNat,q.toNat), recover_pinned_state v q positive ordered,
      ⟨positive, word_bound v, Or.inr ⟨ordered, word_bound q⟩⟩, fun _ => rfl⟩

/-- Current checkpoint probes distinguish pins. A reset and checkpoint
    distinguish committed floors even when both histories pin the same cut. -/
theorem distinguished {x y : Nat × Nat} (lx : Representative maxRevision x)
    (ly : Representative maxRevision y)
    (agree : ∀ word, acceptsMarkers (emptyRecovery x.1 x.2) false word =
      acceptsMarkers (emptyRecovery y.1 y.2) false word) : x = y := by
  have checkpoint (v : Nat) (pos : 0 < v) (bound : v ≤ maxRevision) :
      (x.1 ≤ v ∧ (x.2 = 0 ∨ v = x.2)) ↔ (y.1 ≤ v ∧ (y.2 = 0 ∨ v = y.2)) := by
    let q := UInt64.ofNatLT v (fits_word bound)
    have repr : q.toNat = v := rfl
    have same := Bool.eq_iff_iff.mp (agree [.checkpoint 2 q])
    simpa only [immediate, repr, pos, true_and] using same
  have baseline (v : Nat) (pos : 0 < v) (bound : v ≤ maxRevision) : x.1 ≤ v ↔ y.1 ≤ v := by
    let q := UInt64.ofNatLT v (fits_word bound)
    have repr : q.toNat = v := rfl
    have same := Bool.eq_iff_iff.mp (agree [.reset 3, .checkpoint 3 q])
    simpa only [reset_query, repr, pos, true_and] using same
  obtain ⟨xp, xb, xs⟩ := lx
  obtain ⟨yp, yb, ys⟩ := ly
  have floor := Nat.le_antisymm ((baseline y.1 yp yb).mpr (Nat.le_refl _))
    ((baseline x.1 xp xb).mp (Nat.le_refl _))
  apply Prod.ext floor
  have first := checkpoint x.1 xp xb
  rcases xs with fresh | pin <;> rcases ys with other | chosen
  · omega
  · have second := checkpoint (x.1+1) (by omega) (by omega)
    omega
  · have second := checkpoint (x.1+1) (by omega) (by omega)
    omega
  · have atPin := checkpoint x.2 (by omega) pin.2
    omega

/-- Number of different future marker languages in the positive-floor,
    empty-view recovery family. The count includes all unchosen cuts. -/
theorem state_count : (representatives maxRevision).length = 2^127 + 2^63 - 2 := by
  rw [classes_length]
  decide

/-- A fixed-width representation of a recovering receiver's revision information
    needs at least 128 bits, even with both views empty and the generation fixed. -/
private theorem revision_bits {bits : Nat} (save : Nat × Nat → Fin (2^bits))
    (answer : Fin (2^bits) → List Marker → Bool)
    (correct : ∀ c, Representative maxRevision c → ∀ word,
      answer (save c) word = acceptsMarkers (emptyRecovery c.1 c.2) false word) :
    128 ≤ bits := by
  have unique : ((representatives maxRevision).map save).Nodup := by
    apply List.pairwise_map.mpr
    refine (cases_distinct maxRevision).imp_of_mem ?_
    intro x y hx hy diff eq
    have lx := (mem_representatives x _).mp hx
    have ly := (mem_representatives y _).mp hy
    apply diff
    apply distinguished lx ly
    intro word
    rw [← correct x lx, ← correct y ly, eq]
  have size := unique.length_le_of_subset (l₂ := List.finRange (2^bits)) (fun n _ => List.mem_finRange n)
  simp only [List.length_map, List.length_finRange, state_count] at size
  by_cases enough : 128 ≤ bits
  · exact enough
  · have small : 2^bits ≤ 2^127 := Nat.pow_le_pow_right (by decide) (by omega)
    omega

/-- Exact fixed width for the revision information in this family. The upper
    bound stores the two wire words and recovers them by division and remainder. -/
theorem revision_bits_iff (bits : Nat) :
    (∃ (save : Nat × Nat → Fin (2^bits)) (answer : Fin (2^bits) → List Marker → Bool),
      ∀ c, Representative maxRevision c → ∀ word,
        answer (save c) word = acceptsMarkers (emptyRecovery c.1 c.2) false word) ↔ 128 ≤ bits := by
  constructor
  · rintro ⟨save, answer, correct⟩
    exact revision_bits save answer correct
  · intro room
    let save (c : Nat × Nat) : Fin (2^bits) :=
      ⟨(2^64*c.1 + c.2) % 2^bits, Nat.mod_lt _ (Nat.two_pow_pos _)⟩
    refine ⟨save, fun index => acceptsMarkers (emptyRecovery (index.val / 2^64) (index.val % 2^64)) false, ?_⟩
    rintro c ⟨_, bound, pin⟩ word
    have first : c.1 < 2^64 := fits_word bound
    have second : c.2 < 2^64 := by
      rcases pin with fresh | pinned
      · rw [fresh.1]; decide
      · exact fits_word pinned.2
    have width : 2^128 ≤ 2^bits := Nat.pow_le_pow_right (by decide) room
    have fits : 2^64*c.1 + c.2 < 2^bits := by omega
    simp only [save, Nat.mod_eq_of_lt fits, Nat.mul_add_div (by decide : 0 < 2^64),
      Nat.div_eq_of_lt second, Nat.add_zero, Nat.mul_add_mod, Nat.mod_eq_of_lt second]

end Urex.Interest.Wire.Revision
