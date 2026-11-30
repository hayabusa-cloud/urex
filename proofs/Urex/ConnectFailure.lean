/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.ConnectFailure

/-- The original, empty inbox and the eligibility of one caller-owned sealed
    record on the same admission. A published cause survives later failures. -/
structure View (E : Type) where
  cause : Option E
  revoked : Bool
  deriving DecidableEq, Repr

inductive Action (E : Type) where
  | publish (cause : E)
  | revoke
  | report
  deriving DecidableEq

def initial : View E := ⟨none, false⟩
def refused (why : E) : View E := ⟨some why, true⟩

/-- Reports expose the current view. To test send eligibility, the caller may
    offer the original record once at a chosen report in a fresh execution. -/
def run (s : View E) : List (Action E) → List (View E) × View E
  | [] => ([], s)
  | .publish e :: rest => run {s with cause := s.cause.orElse (fun _ => some e)} rest
  | .revoke :: rest => run {s with revoked := true} rest
  | .report :: rest => let (trace, last) := run s rest; (s :: trace, last)

theorem run_append (s : View E) (xs ys : List (Action E)) :
    run s (xs ++ ys) =
      let (seen, atReturn) := run s xs
      let (later, last) := run atReturn ys
      (seen ++ later, last) := by
  induction xs generalizing s with
  | nil => simp [run]
  | cons a xs ih => cases a <;> simp [run, ih]

/-- For all finite continuations, the complete observable invariant is the
    trace already emitted paired with the state at return. Appending just one
    report identifies both, including a publication after the last callback. -/
theorem one_report_complete (s : View E) (xs ys : List (Action E)) :
    (∀ tail, (run s (xs ++ tail)).1 = (run s (ys ++ tail)).1) ↔
      (run s (xs ++ [.report])).1 = (run s (ys ++ [.report])).1 := by
  constructor
  · exact fun same => same _
  · intro probe tail
    simp only [run_append, run] at probe
    have both := congrArg List.reverse probe
    simp only [List.reverse_append, List.reverse_cons, List.reverse_nil, List.nil_append,
      List.cons_append, List.cons.injEq, List.reverse_inj] at both
    simp only [run_append, both.1, both.2]

theorem publication_commutes (s : View E) (why : E) (rest : List (Action E)) :
    run s (.publish why :: .revoke :: rest) = run s (.revoke :: .publish why :: rest) := rfl

theorem refusal_persists (why : E) (rest : List (Action E)) :
    (run (refused why) rest).2 = refused why ∧
      ∀ v ∈ (run (refused why) rest).1, v = refused why := by
  induction rest with
  | nil => simp [run]
  | cons a rest ih =>
    cases a <;> simpa [run, refused] using ih

end Urex.ConnectFailure
