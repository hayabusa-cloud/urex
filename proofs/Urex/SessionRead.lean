/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.SessionRead

inductive Decision where
  | hold | permit | reject

inductive Answer (O : Type) where
  | deliver (value : O)
  | discard

/-- Each opportunity has a current observation and a decision about that value.
    The caller chooses the opportunities. A held read owns no external action. -/
def poll (observe : Nat → O) (decide : Nat → O → Decision) (t : Nat) : Option (Answer O) :=
  let o := observe t
  match decide t o with
  | .hold => none
  | .permit => some (.deliver o)
  | .reject => some .discard

variable {T A : Type} (attempt : T → Option A)

/-- One pending continuation. The suffix belongs to other invocations. -/
theorem first_iff (xs : List T) (a : A) :
    xs.findSome? attempt = some a ↔
      ∃ pre x post, xs = pre ++ x :: post ∧
        (∀ y ∈ pre, attempt y = none) ∧ attempt x = some a := by
  constructor
  · induction xs with
    | nil => simp
    | cons x xs ih =>
      cases h : attempt x with
      | some b =>
        intro eq
        exact ⟨[], x, xs, rfl, by simp, by simpa [h] using eq⟩
      | none =>
        intro eq
        obtain ⟨pre, y, post, rfl, wait, hit⟩ := ih (by simpa [h] using eq)
        exact ⟨x :: pre, y, post, rfl, by simpa [h] using wait, hit⟩
  · rintro ⟨pre, x, post, rfl, wait, hit⟩
    induction pre with
    | nil => simp [hit]
    | cons y ys ih =>
      have h := wait y (by simp)
      simpa [h] using ih (fun z hz => wait z (by simp [hz]))

/-- Compare the peer identity as well as the connection. A replacement can
    use the same connection number while old notifications remain queued. -/
theorem matching_only {I : Type} [DecidableEq I] (peer : I) (xs : List (I × T)) :
    xs.findSome? (fun e => if e.1 = peer then attempt e.2 else none) =
      (xs.filter (fun e => e.1 = peer)).findSome? (fun e => attempt e.2) := by
  induction xs with
  | nil => rfl
  | cons x xs ih =>
    cases hx : attempt x.2 <;> by_cases h : x.1 = peer <;> simp [h, hx, ih]

/-- The delivered value comes from the same sample that earned permission.
    Every earlier matching attempt held, so a refusal precludes delivery. -/
theorem deliver_iff (observe : Nat → O) (decide : Nat → O → Decision)
    (ts : List Nat) (o : O) :
    ts.findSome? (poll observe decide) = some (.deliver o) ↔
      ∃ pre t post, ts = pre ++ t :: post ∧
        (∀ s ∈ pre, decide s (observe s) = .hold) ∧
        decide t (observe t) = .permit ∧ observe t = o := by
  have wait (s : Nat) : poll observe decide s = none ↔ decide s (observe s) = .hold := by
    unfold poll
    cases h : decide s (observe s) <;> simp [h]
  have hit (t : Nat) : poll observe decide t = some (.deliver o) ↔
      decide t (observe t) = .permit ∧ observe t = o := by
    unfold poll
    cases h : decide t (observe t) <;> simp [h]
  simp only [first_iff, wait, hit]

/-- When can the owner replace a batch of eligible wakes by the last one?
    Stability concerns the entire answer, including the particular value
    authorized for delivery. Each earlier opportunity is at most the last. -/
theorem coalesce_iff (read : Nat → Option A) :
    (∀ t (xs : List Nat), (∀ s ∈ xs, s ≤ t) →
      (xs ++ [t]).findSome? read = read t) ↔
    (∀ s t a, s ≤ t → read s = some a → read t = some a) := by
  constructor
  · intro all s t a le hit
    simpa [hit] using (all t [s] (by simpa using le)).symm
  · intro stable t xs
    induction xs with
    | nil => simp
    | cons s xs ih =>
      intro bound
      cases h : read s with
      | none => simpa [h] using ih (fun x hx => bound x (by simp [hx]))
      | some a => simp [h, stable s t a (bound s (by simp)) h]

section Transition

variable {R E : Type} (step : R → E → R) (observe : R → O)
  (propose : R → R) (decide : R → Decision)

/-- Compare residuals by everything a future sequence of updates can reveal. -/
def future (r : R) (events : List E) : O := observe (events.foldl step r)

/-- A proposal publishes its candidate and replies with the same observation.
    Only a live permit can match an earlier delivery. -/
def delivery (r : R) : Option (O × (List E → O)) :=
  match decide r with
  | .permit => some (observe (propose r), future step observe (propose r))
  | _ => none

/-- Delaying an already permitted proposal past any finite sequence of updates
    preserves its reply and subsequent behavior iff each single update preserves
    permission and reply, and commutes with the proposal up to observation. -/
theorem delay_permit_iff :
    (∀ r, decide r = .permit → ∀ w : List E,
      delivery step observe propose decide (w.foldl step r) =
        some (observe (propose r), future step observe (w.foldl step (propose r)))) ↔
    (∀ r, decide r = .permit → ∀ e,
      decide (step r e) = .permit ∧
      observe (propose (step r e)) = observe (propose r) ∧
      future step observe (propose (step r e)) = future step observe (step (propose r) e)) := by
  constructor
  · intro all r permit e
    have h := all r permit [e]
    cases d : decide (step r e) <;> simp_all only [List.foldl_cons, List.foldl_nil,
      delivery, Option.some.injEq, Prod.mk.injEq, reduceCtorEq, true_and]
  · intro one r permit w
    induction w generalizing r with
    | nil => simp [delivery, permit]
    | cons e w ih =>
      obtain ⟨allowed, reply, commute⟩ := one r permit e
      have suffix : future step observe (w.foldl step (propose (step r e))) =
          future step observe (w.foldl step (step (propose r) e)) := by
        funext tail
        simpa [future, List.foldl_append] using congrFun commute (w ++ tail)
      rw [List.foldl_cons, List.foldl_cons, ih _ allowed, reply, suffix]

end Transition

end Urex.SessionRead
