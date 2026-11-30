/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.TokenReclaim

namespace Urex.Receipt.Reclaim.Callback

/-- A native attempt's result if a context is available. A refusal returns
    its context. The observer can distinguish failure from backpressure. -/
inductive Outcome where
  | submitted | blocked | failed
  deriving DecidableEq, Repr

open Outcome

def used : List Outcome → Nat
  | [] => 0
  | .submitted :: w => used w + 1
  | _ :: w => used w

/-- Least initial credit that preserves the unlimited result codes. -/
def peak : List Outcome → Nat
  | [] => 0
  | .submitted :: w => peak w + 1
  | .blocked :: w => peak w
  | .failed :: w => max 1 (peak w)

/-- The two continuations of a submission or failure may differ if an empty
    pool masks its nominal result. A blocked attempt has a single outcome. -/
inductive Program where
  | stop
  | wait (next : Program)
  | submit (accepted refused : Program)
  | fail (reported refused : Program)

def nominal : Program → List Outcome
  | .stop => []
  | .wait k => .blocked :: nominal k
  | .submit k _ => .submitted :: nominal k
  | .fail k _ => .failed :: nominal k

def run (q : Nat) : Program → List Outcome
  | .stop => []
  | .wait k => .blocked :: run q k
  | .submit k no => match q with
    | 0 => .blocked :: run 0 no
    | n+1 => .submitted :: run n k
  | .fail k no => match q with
    | 0 => .blocked :: run 0 no
    | n+1 => .failed :: run (n+1) k

/-- The first visible difference lies on the common nominal prefix, even
    when the caller chooses subsequent attempts from earlier results. -/
theorem same_codes (program : Program) (q r : Nat) (more : 0 < r) :
    run q program = run (q+r) program ↔ peak (nominal program) ≤ q := by
  obtain ⟨r,rfl⟩ := Nat.exists_eq_succ_of_ne_zero (Nat.ne_of_gt more)
  induction program generalizing q with
  | stop => simp [run,nominal,peak]
  | wait k ih => simpa [run,nominal,peak] using ih q
  | submit k no ih _ =>
    cases q with
    | zero => simp [run,nominal,peak]
    | succ q => simpa [run,nominal,peak,Nat.succ_add,Nat.add_assoc] using ih q
  | fail k no ih _ =>
    cases q with
    | zero => simp [run,nominal,peak]
    | succ q =>
      have h := ih (q+1)
      simp only [run,nominal,peak,Nat.succ_add,List.cons.injEq,true_and] at h ⊢
      have equal : (q+1).add r + 1 = (q+r.succ).succ := by
        change (q+1)+r+1 = (q+(r+1))+1
        omega
      rw [equal,h]
      omega

def sequence : List Outcome → Program
  | [] => .stop
  | .blocked :: xs => .wait (sequence xs)
  | .submitted :: xs => .submit (sequence xs) (sequence xs)
  | .failed :: xs => .fail (sequence xs) (sequence xs)

@[simp] theorem nominal_sequence (w : List Outcome) : nominal (sequence w) = w := by
  induction w with
  | nil => rfl
  | cons a w ih => cases a <;> simp [nominal,sequence,ih]

theorem credit_bounds (w : List Outcome) : used w ≤ peak w ∧ peak w ≤ used w + 1 := by
  induction w with
  | nil => decide
  | cons a w ih => cases a <;> simp only [used,peak] <;> omega

theorem append_demand (a b : List Outcome) :
    used (a++b) = used a + used b ∧ peak (a++b) = max (peak a) (used a + peak b) := by
  induction a with
  | nil => simp [used,peak]
  | cons a w ih =>
    cases a with
    | blocked => exact ih
    | failed => exact ⟨ih.1, by simp only [List.cons_append,peak,used,ih.2,Nat.max_assoc]⟩
    | submitted =>
      constructor
      · simp only [List.cons_append,used,ih.1]; omega
      · simp only [List.cons_append,peak,used,ih.2]
        rw [show used w + 1 + peak b = (used w + peak b) + 1 by omega]
        exact (Nat.succ_max_succ _ _).symm

/-- Testing a word and then testing it followed by one successful submission
    recovers both numbers. A hard failure can require one more context
    without consuming it. -/
theorem two_probes (a b : List Outcome) :
    (peak a = peak b ∧ peak (a++[submitted]) = peak (b++[submitted])) ↔
    (used a = used b ∧ peak a = peak b) := by
  have ha := credit_bounds a
  have hb := credit_bounds b
  rw [(append_demand a _).2,(append_demand b _).2]
  simp only [peak]
  omega

/-- Coarsest summary for the question whether settlement commutes with the
    result trace, quantified over initial capacity and every continuation. -/
theorem continuation_iff (a b : List Outcome) :
    (∀ (suffix : List Outcome) (q : Nat),
      (run q (sequence (a++suffix)) = run (q+1) (sequence (a++suffix))) ↔
      (run q (sequence (b++suffix)) = run (q+1) (sequence (b++suffix)))) ↔
    (used a = used b ∧ peak a = peak b) := by
  simp only [same_codes _ _ 1 (by decide),nominal_sequence]
  constructor
  · intro agree
    have h (s : List Outcome) : peak (a++s) = peak (b++s) :=
      Nat.le_antisymm ((agree s _).mpr (Nat.le_refl _)) ((agree s _).mp (Nat.le_refl _))
    exact (two_probes a b).mp ⟨by simpa using h [], h [submitted]⟩
  · rintro ⟨hu,hp⟩ s q
    rw [(append_demand a s).2,(append_demand b s).2,hu,hp]

end Urex.Receipt.Reclaim.Callback
