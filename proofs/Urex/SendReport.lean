/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.SendReport

/-- The policy may notify before the internal send returns. The wrapper can
    then notify on return. The intervening action can disconnect the endpoint
    or change any state observable by a reentrant handler. -/
def deliver (early late : Bool) (notify between : σ → σ) (s : σ) : σ :=
  let returned := between (if early then notify s else s)
  if late then notify returned else returned

def once (early : Bool) (notify between : σ → σ) (s : σ) : σ :=
  if early then between (notify s) else notify (between s)

theorem complement (early : Bool) (notify between : σ → σ) (s : σ) :
    deliver early (!early) notify between s = once early notify between s := by
  cases early <;> rfl

/-- A counter suffices to distinguish every incorrect return decision.
    The same decision preserves all state-transforming observers. -/
theorem unique_return (early late : Bool) :
    deliver early late Nat.succ id 0 = 1 ↔ late = !early := by
  cases early <;> cases late <;> decide

/-- The notification can be moved across a particular intervening operation
    precisely on the states where the two operations commute. -/
theorem move_iff (notify between : σ → σ) (s : σ) :
    once true notify between s = once false notify between s ↔
      between (notify s) = notify (between s) := Iff.rfl

/-- Exact delivery can be recovered from a projection of failing returns
    precisely when that projection separates published and silent returns. -/
theorem projection_iff (published : τ → Bool) (observe : τ → ο) :
    (∃ report : ο → Bool, ∀ x,
        deliver (published x) (report (observe x)) Nat.succ id 0 = 1) ↔
      ∀ x y, observe x = observe y → published x = published y := by
  constructor
  · rintro ⟨report, h⟩ x y eq
    have same := congrArg report eq
    rw [(unique_return _ _).mp (h x), (unique_return _ _).mp (h y)] at same
    simpa using same
  · intro h
    classical
    refine ⟨fun o => decide (∃ x, observe x = o ∧ published x = false), ?_⟩
    intro x
    apply (unique_return _ _).mpr
    cases b : published x with
    | false => simp [show ∃ y, observe y = observe x ∧ published y = false from ⟨x, rfl, b⟩]
    | true =>
      have no : ¬ ∃ y, observe y = observe x ∧ published y = false := by
        rintro ⟨y, eq, silent⟩
        have same := h y x eq
        simp [silent, b] at same
      simp [no]

inductive Wrapper where | effect | helper

inductive Event (ε : Type) where
  | notice (cause : ε)
  | returned (cause : ε)

/-- A notification may issue children before returning. A silent direct
    failure bypasses its callback and goes straight to its caller. -/
inductive Calls (τ : Type) where
  | done
  | direct (x : τ) (onNotice next : Calls τ)
  | wrapped (via : Wrapper) (x : τ) (onNotice next : Calls τ)

variable (published : τ → Bool) (cause : τ → ε)

def events : Calls τ → List (Event ε)
  | .done => []
  | .direct x children rest =>
    (if published x then .notice (cause x) :: events children else []) ++ .returned (cause x) :: events rest
  | .wrapped _ x children rest => .notice (cause x) :: (events children ++ events rest)

def observeReturns (returned : τ → Bool) (report : Wrapper → Bool → Bool) : Calls τ → List (Event ε)
  | .done => []
  | .direct x children rest =>
    (if published x then .notice (cause x) :: observeReturns returned report children else []) ++
      .returned (cause x) :: observeReturns returned report rest
  | .wrapped via x children rest =>
    let callback := .notice (cause x) :: observeReturns returned report children
    (if published x then callback else []) ++ (if report via (returned x) then callback else []) ++
      observeReturns returned report rest

abbrev observe (report : Wrapper → Bool → Bool) :=
  observeReturns published cause published report

theorem preorder (report : Wrapper → Bool → Bool) (correct : ∀ via b, report via b = !b)
    (calls : Calls τ) : observe published cause report calls = events published cause calls := by
  change observeReturns published cause published report calls = _
  induction calls with
  | done => rfl
  | direct x children rest ih₁ ih₂ => simp only [observeReturns, events, ih₁, ih₂]
  | wrapped via x children rest ih₁ ih₂ =>
    cases b : published x <;> simp [observeReturns, events, b, correct, ih₁, ih₂]

def count : Calls τ → Nat
  | .done => 0
  | .direct x children rest => 1 + (if published x then count children else 0) + count rest
  | .wrapped _ _ children rest => 1 + count children + count rest

def weight (reported : ε → Bool) : Event ε → Nat
  | .notice _ => 1
  | .returned e => if reported e then 0 else 1

def tally (reported : ε → Bool) (word : List (Event ε)) : Nat := (word.map (weight reported)).sum

theorem tally_exact (classify : ε → Bool) (known : ∀ x, classify (cause x) = published x)
    (cs : Calls τ) : tally classify (events published cause cs) = count published cs := by
  induction cs with
  | done => rfl
  | direct x children rest ih₁ ih₂ =>
    cases b : published x <;>
      simp [events, count, tally, weight, known, b, List.sum_append] at * <;> omega
  | wrapped via x children rest ih₁ ih₂ =>
    simp [events, count, tally, weight, List.sum_append] at *; omega

private theorem collision (read : List (Event ε) → Nat)
    (exactly : ∀ cs, read (events published cause cs) = count published cs)
    (x y : τ) (yes : published x = true) (no : published y = false) (same : cause x = cause y) : False := by
  have one := exactly (.direct x .done .done)
  have two := exactly (.wrapped .helper x .done (.direct y .done .done))
  simp [events, count, yes, same] at one
  simp [events, count, no, same] at two
  omega

/-- Even a decoder of the *whole ordered trace*, with all direct returns,
    can recover the number of failing sends iff the visible cause of a direct
    failure determines whether that send notified. Both surfaces can be used. -/
theorem count_observable_iff :
    (∃ read : List (Event ε) → Nat, ∀ cs, read (events published cause cs) = count published cs) ↔
      ∀ x y, cause x = cause y → published x = published y := by
  constructor
  · rintro ⟨read, h⟩ x y eq
    cases a : published x <;> cases b : published y
    · rfl
    · exact (collision published cause read h y x b a eq.symm).elim
    · exact (collision published cause read h x y a b eq).elim
    · rfl
  · intro consistent
    obtain ⟨late, h⟩ := (projection_iff published cause).mpr consistent
    refine ⟨tally (fun e => !late e), tally_exact published cause _ ?_⟩
    intro x
    simp [(unique_return _ _).mp (h x)]

namespace Written

/-- Each visit offers to resolve the original wait or passes it on. A
    resolution may also be retirement by disconnect. The last answer is
    the undelivered wait to discharge when the root returns. -/
def answers (pending : Bool) : List Bool → List Bool
  | [] => [pending]
  | hit :: xs => (pending && hit) :: answers (pending && !hit) xs

theorem exactly_one (xs : List Bool) : (answers true xs).count true = 1 := by
  suffices h : ∀ p, (answers p xs).count true = p.toNat from h true
  induction xs with
  | nil => intro p; cases p <;> simp [answers]
  | cons hit xs ih =>
    intro p
    cases p <;> cases hit <;> simp [answers, ih]

private theorem remaining (xs ys : List Bool) (p : Bool) :
    (answers p (xs ++ ys)).drop xs.length =
      answers (p && !xs.contains true) ys := by
  induction xs generalizing p with
  | nil => simp
  | cons b xs ih =>
    cases b <;> cases p <;> simp [answers, ih]

/-- The pending bit is the exact quotient of histories by all future
    decisions, including discharge. Even the empty suffix separates it. -/
theorem same_future_iff (xs ys : List Bool) :
    (∀ zs, (answers true (xs ++ zs)).drop xs.length =
      (answers true (ys ++ zs)).drop ys.length) ↔
    (true ∈ xs ↔ true ∈ ys) := by
  simp only [remaining]
  constructor
  · intro same
    simpa [answers] using same []
  · intro eq zs
    simp [eq]

private theorem suppress (xs ys : List Bool) (p : Bool) :
    answers p (xs ++ ys.map (fun _ => false)) = answers p (xs ++ ys) ↔
      (p = true → true ∉ xs → true ∉ ys) := by
  induction xs generalizing p with
  | nil =>
    simp only [List.nil_append]
    induction ys generalizing p with
    | nil => simp
    | cons b ys ih => cases b <;> cases p <;> simp [answers, ih]
  | cons b xs ih => cases b <;> cases p <;> simp [answers, ih]

/-- A branch observation permits ruling out all later claims precisely
    when no feasible history still owes a resolution to a later path.
    This concerns the decisions, keeping actual cleanup at root return. -/
theorem cut_iff {V : Type} (runs : V → List Bool → List Bool → Prop) (skip : V → Bool) :
    (∀ v xs ys, runs v xs ys →
      answers true (xs ++ (if skip v then ys.map (fun _ => false) else ys)) =
        answers true (xs ++ ys)) ↔
    ∀ v xs ys, runs v xs ys → skip v = true → true ∉ xs → true ∉ ys := by
  apply forall_congr'
  intro v
  cases h : skip v <;> simp [suppress]

end Written

end Urex.SendReport
