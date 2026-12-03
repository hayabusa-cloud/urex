/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.GrantHistory

/- One owner and one reused slot. Each letter grants a fresh exclusive right.
   Letters name distinctions preserved by the public handle representation.
   Every previous alias may survive. A fresh generation is never reused. -/

variable {α : Type}

/-- A schedule may advance the generation early. Its cost counts advances. -/
inductive Schedule : List α → List α → Nat → Prop where
  | done : Schedule seen [] 0
  | keep (fresh : x ∉ seen) (later : Schedule (x :: seen) xs n) :
      Schedule seen (x :: xs) n
  | advance (later : Schedule [x] xs n) : Schedule seen (x :: xs) (n + 1)

/-- Stamp the grants of a proposed schedule. True advances before issuance. -/
def names (g : Nat) : List (Bool × α) → List (Nat × α)
  | [] => []
  | (cut, x) :: tail =>
    let next := if cut then g + 1 else g
    (next, x) :: names next tail

def Fresh (g : Nat) (seen : List α) (p : List (Bool × α)) : Prop :=
  (names g p).Nodup ∧ ∀ x ∈ seen, (g, x) ∉ names g p

private theorem stamp_le (p : List (Bool × α)) (g : Nat) {i : Nat} {x : α}
    (h : (i,x) ∈ names g p) : g ≤ i := by
  induction p generalizing g with
  | nil => simp [names] at h
  | cons entry _ ih =>
    obtain ⟨cut, a⟩ := entry
    cases cut <;> simp only [names, Bool.false_eq_true, ↓reduceIte, List.mem_cons,
      Prod.mk.injEq] at h
    all_goals first
      | exact h.elim (fun eq => by omega) (fun mem => ih _ mem)
      | exact h.elim (fun eq => by omega) (fun mem => Nat.le_trans (Nat.le_succ _) (ih _ mem))

private theorem fresh_keep (g : Nat) (seen : List α) (x : α) (p : List (Bool × α)) :
    Fresh g seen ((false,x) :: p) ↔ x ∉ seen ∧ Fresh g (x :: seen) p := by
  simp only [Fresh, names, Bool.false_eq_true, ↓reduceIte, List.nodup_cons,
    List.mem_cons, Prod.mk.injEq, true_and]
  grind

private theorem fresh_advance (g : Nat) (seen : List α) (x : α) (p : List (Bool × α)) :
    Fresh g seen ((true,x) :: p) ↔ Fresh (g+1) [x] p := by
  have older (a : α) : (g,a) ∉ names (g+1) p := fun h => by have := stamp_le p (g+1) h; omega
  simp [Fresh, names, List.nodup_cons, older, and_comm]

/-- A legal schedule is exactly an assignment of distinct observable names
    which also avoids every surviving alias from the current generation. -/
theorem schedule_iff (seen xs : List α) (n g : Nat) :
    Schedule seen xs n ↔ ∃ p : List (Bool × α),
      p.map Prod.snd = xs ∧ p.countP Prod.fst = n ∧ Fresh g seen p := by
  constructor
  · intro s
    induction s generalizing g with
    | done => exact ⟨[], rfl, rfl, by simp [Fresh,names]⟩
    | @keep seen x tail n fresh _ ih =>
      obtain ⟨p,h,k,ok⟩ := ih g
      exact ⟨(false,x)::p, by simp [h], by simp [k], (fresh_keep ..).2 ⟨fresh,ok⟩⟩
    | @advance x tail n seen _ ih =>
      obtain ⟨p,h,k,ok⟩ := ih (g+1)
      exact ⟨(true,x)::p, by simp [h], by simp [k], (fresh_advance ..).2 ok⟩
  · rintro ⟨p, rfl, rfl, ok⟩
    induction p generalizing g seen with
    | nil => exact .done
    | cons entry tail ih =>
      obtain ⟨cut,x⟩ := entry
      cases cut with
      | false =>
        obtain ⟨h, valid⟩ := (fresh_keep ..).1 ok
        simpa using Schedule.keep h (ih _ _ valid)
      | true =>
        have valid := (fresh_advance ..).1 ok
        simpa using Schedule.advance (seen := seen) (ih _ _ valid)

/-- Include an admission identity in every child name. When admissions never
    repeat, global freshness is equivalent to freshness *within each admission*.
    Local names can therefore restart at the same value on each readmission. -/
theorem scoped_names {ρ β : Type} (rows : List (ρ × List β))
    (unique : (rows.map Prod.fst).Nodup) :
    (rows.flatMap fun row => row.2.map (fun child => (row.1, child))).Nodup ↔
      ∀ row ∈ rows, row.2.Nodup := by
  have parents : rows.Pairwise (fun a b => a.1 ≠ b.1) := by
    simpa [List.Nodup, List.pairwise_map] using unique
  simp only [List.Nodup, List.pairwise_flatMap, List.pairwise_map, ne_eq,
    Prod.mk.injEq, true_and]
  refine ⟨And.left, fun each => ⟨each, ?_⟩⟩
  apply parents.imp
  intro a b distinct x hx y hy same
  obtain ⟨_, _, rfl⟩ := List.mem_map.mp hx
  obtain ⟨_, _, rfl⟩ := List.mem_map.mp hy
  exact distinct (congrArg (fun pair : ρ × β => pair.1) same)

variable [DecidableEq α]

def advances (seen : List α) : List α → Nat
  | [] => 0
  | x :: xs => if x ∈ seen then advances [x] xs + 1 else advances (x :: seen) xs

/-- The greedy schedule requires only the past. -/
theorem attainable (seen xs : List α) : Schedule seen xs (advances seen xs) := by
  induction xs generalizing seen with
  | nil => exact .done
  | cons x xs ih =>
    by_cases h : x ∈ seen
    · simpa [advances, h] using Schedule.advance (seen := seen) (ih [x])
    · simpa [advances, h] using Schedule.keep h (ih (x :: seen))

private theorem compareSeen (xs : List α) :
    (∀ a b : List α, a ⊆ b → advances a xs ≤ advances b xs) ∧
    (∀ a b : List α, advances a xs ≤ advances b xs + 1) := by
  induction xs with
  | nil => simp [advances]
  | cons x xs ih =>
    obtain ⟨mono, gap⟩ := ih
    constructor
    · intro a b sub
      by_cases ha : x ∈ a
      · simp [advances, ha, sub ha]
      · by_cases hb : x ∈ b
        · simpa [advances, ha, hb] using gap (x :: a) [x]
        · simpa [advances, ha, hb] using mono (x :: a) (x :: b) (List.cons_subset_cons x sub)
    · intro a b
      by_cases ha : x ∈ a <;> by_cases hb : x ∈ b
      · simp [advances, ha, hb]
      · have sub : [x] ⊆ x :: b := by simp
        simpa [advances, ha, hb] using mono [x] (x :: b) sub
      · have h := gap (x :: a) [x]
        simp only [advances, ite_eq_right ha, ite_eq_left hb]
        omega
      · simpa [advances, ha, hb] using gap (x :: a) (x :: b)

/-- Even a schedule chosen with the whole trace in advance needs this many
    generation changes. Together with attainable this gives the exact minimum. -/
theorem minimum {seen xs : List α} {n : Nat} (s : Schedule seen xs n) :
    advances seen xs ≤ n := by
  induction s with
  | done => simp [advances]
  | keep fresh _ ih => simpa [advances, fresh] using ih
  | @advance x xs n seen _ ih =>
    by_cases h : x ∈ seen
    · simpa [advances, h] using Nat.add_le_add_right ih 1
    · simpa [advances, h] using
        Nat.le_trans ((compareSeen xs).2 (x :: seen) [x]) (Nat.add_le_add_right ih 1)

/-- A finite counter with this many increments left can serve the whole trace
    precisely when the online cost fits its remaining budget. -/
theorem fits_budget (seen xs : List α) (left : Nat) :
    (∃ n ≤ left, Schedule seen xs n) ↔ advances seen xs ≤ left :=
  ⟨fun ⟨_, fits, schedule⟩ => Nat.le_trans (minimum schedule) fits,
   fun fits => ⟨_, fits, attainable seen xs⟩⟩

/-- Any two current generations differ in their optimal cost on a common
    continuation by at most one advance, independently of its length. -/
theorem history_gap (a b xs : List α) : advances a xs ≤ advances b xs + 1 :=
  (compareSeen xs).2 a b

/-- The set of labels already issued in this generation is exactly the
    history visible to future generation budgets. A single grant distinguishes
    any two unequal sets. -/
theorem same_continuations (a b : List α) :
    (∀ xs, advances a xs = advances b xs) ↔ ∀ x, x ∈ a ↔ x ∈ b := by
  constructor
  · intro eq x
    have single := eq [x]
    by_cases ha : x ∈ a <;> by_cases hb : x ∈ b <;> simp_all [advances]
  · intro same xs
    exact Nat.le_antisymm ((compareSeen xs).1 a b (fun x h => (same x).1 h))
      ((compareSeen xs).1 b a (fun x h => (same x).2 h))

private theorem repeated_pairs (x y : α) (n : Nat) (seen : List α) (issued : x ∈ seen) :
    advances seen ((List.replicate n [x,y]).flatten) = if y = x then 2*n else n := by
  induction n generalizing seen with
  | zero => simp [advances]
  | succ n ih =>
    by_cases h : y = x
    · subst y
      have tail := ih [x] (by simp)
      simp [List.replicate_succ, advances, issued] at tail ⊢
      omega
    · have tail := ih [y,x] (by simp)
      simp [List.replicate_succ, advances, issued, h] at tail ⊢
      omega

/-- The cost of losing a type distinction grows with the number of transfers.
    Alternating two distinct labels for n+1 rounds needs n advances. Giving
    both rights the same observable label needs 2n+1. -/
theorem alternating_kinds (x y : α) (n : Nat) :
    advances [] ((List.replicate (n+1) [x,y]).flatten) = if y = x then 2*n+1 else n := by
  by_cases h : y = x
  · subst y
    simpa [List.replicate_succ, advances] using repeated_pairs x x n [x] (by simp)
  · simpa [List.replicate_succ, advances, h] using repeated_pairs x y n [y,x] (by simp)

inductive PacketGrant where | draft | sealed | published
  deriving DecidableEq

/-- The rights issued by repeated recoveries and subsequent publications. -/
def republications : Nat → List PacketGrant
  | 0 => []
  | n + 1 => .sealed :: .published :: republications n

private theorem retry_cost (n : Nat) (seen : List PacketGrant) (sealed : .sealed ∈ seen) :
    advances seen (republications n) = n := by
  induction n generalizing seen with
  | zero => rfl
  | succ n ih =>
    simpa [republications, advances, sealed] using ih [.published, .sealed] (by simp)

/-- Borrow, seal and publish can share a generation. Each successful recovery
    and republication on this slot needs exactly one further generation. -/
theorem packet_recoveries (n : Nat) :
    advances [] (.draft :: .sealed :: .published :: republications n) = n := by
  simpa [advances] using retry_cost n [.published, .sealed, .draft] (by simp)

end Urex.GrantHistory
