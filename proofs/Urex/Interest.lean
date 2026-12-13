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

/-- A carry observes the old evidence. A fresh decision reserves an unused
    key before allocating a new observation number. -/
def resolve (old : I → Option (K × V)) (held : K → Prop) (i : I) (k : K) : Option V → Prop
  | some v => old i = some (k, v)
  | none => old i = none ∧ ¬held k

/-- A pair extends the previous partial bijection iff it agrees in both
    directions with every old pair and avoids the other arrivals. -/
theorem resolve_iff (old : I → Option (K × V)) (arrived : K → Prop) (i : I) (k : K)
    (unique : ∀ a b name v w, old a = some (name, v) → old b = some (name, w) → a = b)
    (disjoint : ∀ a name v, old a = some (name, v) → ¬arrived name) :
    (∃ result, resolve old (fun x => arrived x ∨ ∃ a v, old a = some (x, v)) i k result) ↔
      ¬arrived k ∧ ∀ b name w, old b = some (name, w) → (i = b ↔ k = name) := by
  constructor
  · rintro ⟨_ | v, h⟩
    · obtain ⟨absent, free⟩ := h
      refine ⟨fun taken => free (.inl taken), fun b name w prior => ⟨?_, ?_⟩⟩
      · rintro rfl
        simp [absent] at prior
      · rintro rfl
        exact (free (.inr ⟨b, w, prior⟩)).elim
    · refine ⟨disjoint i k v h, fun b name w prior => ⟨?_, ?_⟩⟩
      · rintro rfl
        exact congrArg Prod.fst (Option.some.inj (Eq.trans (Eq.symm h) prior))
      · rintro rfl
        exact unique i b k v w h prior
  · rintro ⟨fresh, agrees⟩
    cases binding : old i with
    | none =>
      refine ⟨none, binding, ?_⟩
      rintro (taken | ⟨b, w, prior⟩)
      · exact fresh taken
      · have eq := (agrees b k w prior).mpr rfl
        simp [← eq, binding] at prior
    | some pair =>
      obtain ⟨name, v⟩ := pair
      have eq := (agrees i name v binding).mp rfl
      exact ⟨some v, eq.symm ▸ binding⟩

/-- Ordered continuations of the name checks. Geometry visits each
    available entity at most once. -/
def captures (old : I → Option (K × V)) (held : K → Prop) (available : I → Prop) :
    List (I × K × Option V) → Prop
  | [] => True
  | (i, k, v) :: xs => available i ∧ resolve old held i k v ∧
      captures old (fun x => x = k ∨ held x) (fun j => available j ∧ j ≠ i) xs

/-- Geometry can fix the order or exclude joint visits. If each remaining
    entity can be eligible alone, the same distinctions survive. -/
theorem captures_on_iff (a b : I → Option (K × V)) (p q : K → Prop) (left : I → Prop)
    (allowed : List I → Prop) (single : ∀ i, left i → allowed [i]) :
    (∀ xs, allowed (xs.map Prod.fst) → (captures a p left xs ↔ captures b q left xs)) ↔
      (∀ i, left i → a i = b i) ∧
      ((∃ i, left i ∧ a i = none) → ∀ k, p k ↔ q k) := by
  constructor
  · intro same
    have agree : ∀ i, left i → a i = b i := by
      intro i live
      have carry (k : K) (v : V) : a i = some (k, v) ↔ b i = some (k, v) := by
        simpa [captures, resolve, live] using same [(i, k, some v)] (single i live)
      cases ha : a i with
      | some x => exact ((carry x.1 x.2).mp ha).symm
      | none =>
        cases hb : b i with
        | none => rfl
        | some x => exact ha.symm.trans ((carry x.1 x.2).mpr hb)
    refine ⟨agree, ?_⟩
    rintro ⟨i, live, fresh⟩ k
    have fresh' := (agree i live).symm.trans fresh
    have invalid : ¬p k ↔ ¬q k := by
      simpa [captures, resolve, live, fresh, fresh'] using same [(i, k, none)] (single i live)
    simpa only [Classical.not_not] using not_congr invalid
  · rintro ⟨agree, free⟩ xs order
    clear order single
    induction xs generalizing p q left with
    | nil => simp [captures]
    | cons e xs ih =>
      obtain ⟨i, k, v⟩ := e
      simp only [captures]
      apply and_congr_right
      intro live
      apply and_congr
      · cases v with
        | some _ => simp [resolve, agree i live]
        | none =>
          simp only [resolve, ← agree i live]
          exact and_congr_right fun fresh => not_congr (free ⟨i, live, fresh⟩ k)
      · apply ih
        · exact fun j hj => agree j hj.1
        · rintro ⟨j, hj, fresh⟩ name
          exact or_congr Iff.rfl (free ⟨j, hj.1, fresh⟩ name)

/-- All remaining bindings are observable. Reservations are observable
    exactly while some fresh entity can still request a key. -/
theorem captures_iff (a b : I → Option (K × V)) (p q : K → Prop) (left : I → Prop) :
    (∀ xs, captures a p left xs ↔ captures b q left xs) ↔
      (∀ i, left i → a i = b i) ∧
      ((∃ i, left i ∧ a i = none) → ∀ k, p k ↔ q k) := by
  simpa using captures_on_iff a b p q left (fun _ => True) (fun _ _ => trivial)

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

/- A cell holds the descriptor of a physical slot, including any links
   followed during lookup. One cut can write a slot many times. -/
structure Cell (V : Type) where
  revision : Nat
  before : Option V
  current : Option V

def image (t : Nat) (rows : I → Cell V) (i : I) : Option V :=
  if (rows i).revision ≤ t then (rows i).current else (rows i).before

def store [DecidableEq I] (q : Nat) (rows : I → Cell V)
    (e : I × Option V) (i : I) : Cell V :=
  if i = e.1 then
    ⟨q, if (rows i).revision = q then (rows i).before else (rows i).current, e.2⟩
  else rows i

/-- Read at either the previous checkpoint or the pending revision. The
    only stamps above the reader's horizon come from this very cut. -/
theorem image_writes [DecidableEq I] (rows : I → Cell V) (t q : Nat)
    (es : List (I × Option V)) (valid : ∀ i, (rows i).revision ≤ t ∨ (rows i).revision = q) :
    image t (es.foldl (store q) rows) =
      if q ≤ t then replay (image t rows) es else image t rows := by
  induction es generalizing rows with
  | nil => simp [replay]
  | cons e es ih =>
    have next : ∀ i, (store q rows e i).revision ≤ t ∨ (store q rows e i).revision = q := by
      intro i
      by_cases h : i = e.1 <;> simp [store, h, valid i]
    rw [List.foldl_cons, ih _ next]
    by_cases h : q ≤ t
    · have visible : image t (store q rows e) = writeEdit (image t rows) e := by
        funext i
        by_cases hit : i = e.1 <;> simp [image, store, writeEdit, hit, h]
      simp [h, visible, replay]
    · have hidden : image t (store q rows e) = image t rows := by
        funext i
        by_cases hit : i = e.1
        · subst i
          rcases valid e.1 with old | fresh
          · have ne : (rows e.1).revision ≠ q := fun eq => h (eq ▸ old)
            simp [image, store, h, old, ne]
          · simp [image, store, fresh, h]
        · simp [image, store, hit]
      simp [h, hidden]

/-- A read can depend on an entire path of descriptors. A repeated revision
    is safe exactly when every prefix preserves the old observation. An
    empty root after reset makes that observation constant. -/
theorem read_prefixes_iff [DecidableEq I] (rows : I → Cell V) (p q : Nat)
    (read : (I → Option V) → A) (es : List (I × Option V))
    (old : ∀ i, (rows i).revision ≤ p) :
    (∀ xs ys, es = xs ++ ys →
      read (image p (xs.foldl (store q) rows)) = read (image p rows)) ↔
    p < q ∨ ∀ xs ys, es = xs ++ ys →
      read (replay (image p rows) xs) = read (image p rows) := by
  have valid : ∀ i, (rows i).revision ≤ p ∨ (rows i).revision = q :=
    fun i => .inl (old i)
  by_cases h : p < q
  · simp [image_writes rows p q _ valid, Nat.not_le.mpr h, h]
  · simp [image_writes rows p q _ valid, Nat.le_of_not_gt h, h]

end Urex.Interest
