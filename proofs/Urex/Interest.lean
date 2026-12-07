/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.Interest

/-- A world cut provides geometry and a retained, eligible payload together. -/
def view (inside : K → Bool) (eligible : K → Option V) (k : K) : Option V :=
  if inside k then eligible k else none

/-- Within one spatial version each crossing changes one subject exactly once. -/
def during (prior next visited : K → Bool) (k : K) : Bool :=
  if visited k then next k else prior k

/-- Processing all entries before any exit attains the union of the two cuts. -/
theorem entries_first (prior next : K → Bool) :
    during prior next next = fun k => prior k || next k := by
  funext k
  cases h : next k <;> simp [during, h]

/-- The union is the least envelope containing every permissible partial
    membership. A distinct-slot capacity bound follows by counting its keys. -/
theorem spatial_envelope_iff (prior next room : K → Bool) :
    (∀ visited k, during prior next visited k = true → room k = true) ↔
      ∀ k, (prior k || next k) = true → room k = true := by
  constructor
  · intro fit k h
    apply fit next k
    rw [entries_first]
    exact h
  · intro fit seen k h
    apply fit k
    cases hs : seen k <;> simp_all [during]

/-- An edit carries a key and either a replacement value or a removal. -/
def writeEdit [DecidableEq K] (old : K → Option V) (e : K × Option V) (k : K) :=
  if k = e.1 then e.2 else old k

def replay [DecidableEq K] (old : K → Option V) (es : List (K × Option V)) :=
  es.foldl writeEdit old

def replacements (target : K → Option V) (ks : List K) :=
  ks.map fun k => (k, target k)

theorem replay_at [DecidableEq K] (old target : K → Option V) (ks : List K) (k : K) :
    replay old (replacements target ks) k = if k ∈ ks then target k else old k := by
  induction ks generalizing old with
  | nil => simp [replay, replacements]
  | cons h t ih =>
    change replay (writeEdit old (h, target h)) (replacements target t) k = _
    rw [ih]
    by_cases seen : k ∈ t <;> by_cases hit : k = h <;> simp [seen, hit, writeEdit]

/-- A checkpoint determines the exact observer view iff the completed
    operations cover every key whose projected value differs at this cut. -/
theorem checkpoint_iff [DecidableEq K] (old target : K → Option V) (ks : List K) :
    replay old (replacements target ks) = target ↔ ∀ k, old k ≠ target k → k ∈ ks := by
  constructor
  · intro h k diff
    apply Classical.byContradiction
    intro missing
    have hk := congrFun h k
    rw [replay_at, ite_eq_right missing] at hk
    exact diff hk
  · intro cover
    funext k
    rw [replay_at]
    by_cases member : k ∈ ks
    · simp [member]
    · simp only [member, ite_false]
      exact Classical.byContradiction fun diff => member (cover k diff)

/-- Remove departures, then replace each visible value the source did not reuse. -/
def edits (target : K → Option V) (prior next : List K) (reuse : K → Bool) :=
  prior.filter (fun k => (target k).isNone) ++ next.filter (fun k => !(reuse k))

/-- With complete membership, a reuse decision is sound exactly when every
    skipped visible value agrees with its predecessor. Payload equality need
    not be decidable, and a source may replace a value with identical bytes. -/
theorem projection_exact [DecidableEq K] (old target : K → Option V)
    (prior next : List K) (reuse : K → Bool) (oldKeys : ∀ k, old k ≠ none → k ∈ prior)
    (newKeys : ∀ k, target k ≠ none → k ∈ next) :
    replay old (replacements target (edits target prior next reuse)) = target ↔
      ∀ k, target k ≠ none → reuse k = true → old k = target k := by
  rw [checkpoint_iff]
  constructor
  · intro cover k present kept
    apply Classical.byContradiction
    intro diff
    have listed := cover k diff
    simp [edits, present, kept] at listed
  · intro sound k diff
    by_cases absent : target k = none
    · have oldMem := oldKeys k (fun gone => diff (gone.trans absent.symm))
      simp [edits, oldMem, absent]
    · have replace : reuse k = false := by
        cases h : reuse k with
        | false => rfl
        | true => exact (diff (sound k absent h)).elim
      simp [edits, newKeys k absent, replace]

/-- The last published application revision survives a reset of both views. -/
structure Receiver (K V : Type) where
  epoch : Nat
  lastRevision : Nat
  pendingRevision : Nat
  published : Option (K → Option V)
  staged : K → Option V

def stage (r : Receiver K V) (f : (K → Option V) → K → Option V) :
    Receiver K V := {r with staged := f r.staged}

def gap (r : Receiver K V) : Receiver K V :=
  {r with epoch := r.epoch + 1, pendingRevision := 0, published := none, staged := fun _ => none}

theorem unpublished (r : Receiver K V) (es : List ((K → Option V) → K → Option V)) :
    (es.foldl stage r).published = r.published := by
  induction es generalizing r with
  | nil => rfl
  | cons f fs ih =>
    simp [ih, stage]

def applyEdit [DecidableEq K] (r : Receiver K V) (e : K × Option V) :=
  stage r (fun values => writeEdit values e)

theorem staged_replay [DecidableEq K] (r : Receiver K V) (es : List (K × Option V)) :
    (es.foldl applyEdit r).staged = replay r.staged es := by
  induction es generalizing r with
  | nil => rfl
  | cons e es ih => exact ih (applyEdit r e)

def publish (r : Receiver K V) (revision : Nat) : Receiver K V :=
  {r with lastRevision := revision, pendingRevision := 0, published := some r.staged}

/-- A completed cut publishes the target when reused observations keep their values. -/
theorem published_cut [DecidableEq K] (r : Receiver K V) (revision : Nat)
    (target : K → Option V) (prior next : List K) (reuse : K → Bool)
    (oldKeys : ∀ k, r.staged k ≠ none → k ∈ prior) (newKeys : ∀ k, target k ≠ none → k ∈ next)
    (sound : ∀ k, target k ≠ none → reuse k = true → r.staged k = target k) :
    (publish ((replacements target (edits target prior next reuse)).foldl applyEdit r) revision).published =
      some target := by
  simp only [publish, staged_replay, (projection_exact _ _ _ _ _ oldKeys newKeys).mpr sound]

inductive CutEvent (K V : Type) where
  | edit (f : (K → Option V) → K → Option V)
  | checkpoint

/-- Revision checks shared by well-formed edits and checkpoint markers. -/
def receive (r : Receiver K V) (epoch revision : Nat) (event : CutEvent K V) :
    Option (Receiver K V) :=
  if epoch = r.epoch ∧ 0 < revision ∧ r.lastRevision ≤ revision ∧
      (r.published.isSome = true → revision = r.lastRevision + 1) ∧
      (r.pendingRevision = 0 ∨ revision = r.pendingRevision) then
    some (match event with
      | .edit f => {stage r f with pendingRevision := revision}
      | .checkpoint => publish r revision)
  else none

theorem stale_after_gap (r : Receiver K V) (revision : Nat) (event : CutEvent K V) :
    receive (gap r) r.epoch revision event = none := by simp [receive, gap]

theorem edit_preserves_revision (r next : Receiver K V) (epoch revision : Nat)
    (f : (K → Option V) → K → Option V) (h : receive r epoch revision (.edit f) = some next) :
    next.lastRevision = r.lastRevision := by
  unfold receive at h
  split at h
  · rw [← Option.some.inj h]
    rfl
  · cases h

theorem recovery_baseline_iff (r : Receiver K V) (revision : Nat) (event : CutEvent K V) :
    (receive (gap r) (r.epoch + 1) revision event).isSome = true ↔
      0 < revision ∧ r.lastRevision ≤ revision := by
  by_cases h : 0 < revision ∧ r.lastRevision ≤ revision <;> simp [receive, gap, h]

end Urex.Interest
