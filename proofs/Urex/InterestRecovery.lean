/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.InterestWire

namespace Urex.Interest.Wire

/-- Acceptance of complete, ordered control messages. A successful reset clears
    partial assembly. A successful checkpoint already required it to be clear. -/
def acceptsMarkers (r : Receiver K V) (assembling : Bool) : List Marker → Bool
  | [] => true
  | m :: tail => match m.advance r assembling with
    | none => false
    | some next => acceptsMarkers next false tail

/-- Each input is the ordered callbacks of one complete 41-byte message. -/
def acceptsMarkerBytes (r : Receiver K V) (assembling : Bool) : List (List (List UInt8)) → Bool
  | [] => true
  | chunks :: tail => match applyMarker r assembling true 41 chunks with
    | none => false
    | some next => acceptsMarkerBytes next false tail

theorem marker_partitions (messages : List (Marker × List (List UInt8))) (r : Receiver K V)
    (a : Bool) (encoded : ∀ p ∈ messages, p.2.flatten = encode p.1.header) :
    acceptsMarkerBytes r a (messages.map Prod.snd) = acceptsMarkers r a (messages.map Prod.fst) := by
  induction messages generalizing r a with
  | nil => rfl
  | cons p tail ih =>
    have head := encoded p (by simp)
    have rest := fun q (hq : q ∈ tail) => encoded q (List.mem_cons_of_mem _ hq)
    simp only [List.map_cons, acceptsMarkerBytes, acceptsMarkers, marker_at_end r a p.1 p.2 head]
    cases p.1.advance r a with
    | none => rfl
    | some next => exact ih next false rest

theorem one_marker (r : Receiver K V) (a : Bool) (m : Marker) :
    acceptsMarkers r a [m] = (m.advance r a).isSome := by
  cases h : m.advance r a <;> simp [acceptsMarkers, h]

private theorem reset_cons (r : Receiver K V) (a : Bool) (g : UInt64) (tail : List Marker) :
    acceptsMarkers r a (.reset g :: tail) =
      (if g.toNat = r.epoch + 1 then acceptsMarkers (gap r) false tail else false) := by
  by_cases successor : g.toNat = r.epoch + 1 <;> simp [acceptsMarkers, Marker.advance, successor]

private theorem some_if (p : Prop) [Decidable p] (x y : Option α) :
    (if p then x else y).isSome = (if p then x.isSome else y.isSome) := by
  split <;> rfl

private theorem checkpoint_state {r next : Receiver K V} {a : Bool} {g v : UInt64}
    (ok : (Marker.checkpoint g v).advance r a = some next) :
    g.toNat = r.epoch ∧ next = publish r v.toNat := by
  by_cases enabled : g ≠ 0 ∧ a = false
  · simp only [Marker.advance, ite_eq_left enabled, receive] at ok
    split at ok
    · rename_i admitted
      exact ⟨admitted.1, (Option.some.inj ok).symm⟩
    · contradiction
  · simp [Marker.advance, enabled] at ok

theorem reset_checkpoint (r : Receiver K V) (a : Bool) (g v : UInt64) :
    acceptsMarkers r a [.reset g, .checkpoint g v] = true ↔
      g.toNat = r.epoch + 1 ∧ 0 < v.toNat ∧ r.lastRevision ≤ v.toNat := by
  by_cases successor : g.toNat = r.epoch + 1
  · have nonzero : g ≠ 0 := by rintro rfl; simp at successor
    rw [reset_cons, ite_eq_left successor, one_marker]
    simpa [Marker.advance, nonzero, successor] using recovery_baseline_iff r v.toNat (.checkpoint : CutEvent K V)
  · simp [reset_cons, successor]

/-- After a common checkpoint, both receivers have the same control position.
    After a common reset, only the positive revision floor can separate them. -/
private theorem same_suffix (word : List Marker) (r : Receiver K V) (s : Receiver L W) (a b : Bool)
    (now : ∀ g v, ((Marker.checkpoint g v).advance r a).isSome =
      ((Marker.checkpoint g v).advance s b).isSome)
    (reset : ∀ g : UInt64, g.toNat = r.epoch + 1 ↔ g.toNat = s.epoch + 1)
    (floor : ∀ g : UInt64, g.toNat = r.epoch + 1 → ∀ v : UInt64, 0 < v.toNat →
      (r.lastRevision ≤ v.toNat ↔ s.lastRevision ≤ v.toNat)) :
    acceptsMarkers r a word = acceptsMarkers s b word := by
  induction word generalizing r s a b with
  | nil => rfl
  | cons m tail ih =>
    cases m with
    | checkpoint g v =>
      have hit := now g v
      cases left : (Marker.checkpoint g v).advance r a <;>
        cases right : (Marker.checkpoint g v).advance s b <;>
        simp [acceptsMarkers, left, right] at hit ⊢
      obtain ⟨gr, rfl⟩ := checkpoint_state left
      obtain ⟨gs, rfl⟩ := checkpoint_state right
      have epoch := gr.symm.trans gs
      apply ih
      · intro h q
        simp [Marker.advance, receive, publish, epoch, some_if]
      · simp [publish, epoch]
      · simp [publish]
    | reset g =>
      by_cases left : g.toNat = r.epoch + 1
      · have right := (reset g).mp left
        have epoch : r.epoch = s.epoch := by omega
        have lower := floor g left
        simp only [reset_cons, ite_eq_left left, ite_eq_left right]
        apply ih
        · intro h q
          by_cases pos : 0 < q.toNat
          · simp [Marker.advance, receive, gap, epoch, pos, lower q pos, some_if]
          · simp [Marker.advance, receive, gap, epoch, pos]
        · simp [gap, epoch]
        · intro _ _ q pos
          exact lower q pos
      · have right := mt (reset g).mpr left
        simp [reset_cons, left, right]

/-- With the generation and assembly state fixed, two revision words suffice
    for every recovering receiver, regardless of its keys or value storage. -/
theorem same_recovery_fields (r : Receiver K V) (s : Receiver L W) (a : Bool) (word : List Marker)
    (epoch : r.epoch = s.epoch) (prior : r.lastRevision = s.lastRevision)
    (pending : r.pendingRevision = s.pendingRevision) (rf : r.published = none)
    (sf : s.published = none) : acceptsMarkers r a word = acceptsMarkers s a word := by
  apply same_suffix
  · intro g v
    simp [Marker.advance, receive, some_if, epoch, prior, pending, rf, sf]
  · simp [epoch]
  · simp [prior]

/-- For wire-sized revision floors, these two families of experiments determine
    acceptance of every finite marker sequence, even at counter exhaustion. -/
theorem marker_experiments_iff (r : Receiver K V) (s : Receiver L W) (a b : Bool)
    (rBound : r.lastRevision < 2^64) (sBound : s.lastRevision < 2^64) :
    (∀ word, acceptsMarkers r a word = acceptsMarkers s b word) ↔
      (∀ g v, acceptsMarkers r a [.checkpoint g v] = acceptsMarkers s b [.checkpoint g v]) ∧
      (∀ g v, acceptsMarkers r a [.reset g, .checkpoint g v] =
        acceptsMarkers s b [.reset g, .checkpoint g v]) := by
  constructor
  · exact fun all => ⟨fun _ _ => all _, fun _ _ => all _⟩
  · rintro ⟨now, recovered⟩ word
    have floors (g v : UInt64) :
        (g.toNat = r.epoch + 1 ∧ 0 < v.toNat ∧ r.lastRevision ≤ v.toNat) ↔
        (g.toNat = s.epoch + 1 ∧ 0 < v.toNat ∧ s.lastRevision ≤ v.toNat) := by
      rw [← reset_checkpoint r a g v, ← reset_checkpoint s b g v, recovered]
    have successor (g : UInt64) : g.toNat = r.epoch + 1 ↔ g.toNat = s.epoch + 1 := by
      have top : (-1 : UInt64).toNat = 2^64 - 1 := by decide
      have both := floors g (-1)
      rw [top] at both
      omega
    apply same_suffix word r s a b
    · simpa only [one_marker] using now
    · exact successor
    · intro g accepted v pos
      exact ⟨fun le => ((floors g v).mp ⟨accepted, pos, le⟩).2.2,
        fun le => ((floors g v).mpr ⟨(successor g).mp accepted, pos, le⟩).2.2⟩

private def initial : Receiver Unit Unit := ⟨1, 0, 0, none, fun _ => none⟩

/-- Publish an empty baseline, reset, and optionally enter and leave the same
    key in one pending cut. Both views end empty on every successful history. -/
def recoverEmpty (v : UInt64) (edit : Option UInt64) : Option (Receiver Unit Unit) := do
  let prior ← (Marker.checkpoint 1 v).advance initial false
  let fresh ← (Marker.reset 2).advance prior false
  match edit with
  | none => some fresh
  | some q =>
    let entered ← receive fresh 2 q.toNat (.edit fun _ _ => some ())
    receive entered 2 q.toNat (.edit fun _ _ => none)

/-- Control state after the empty-view history, with zero for an unchosen cut. -/
def emptyRecovery (prior pending : Nat) : Receiver Unit Unit := ⟨2, prior, pending, none, fun _ => none⟩

theorem recover_empty_state (v : UInt64) (positive : 0 < v.toNat) :
    recoverEmpty v none = some (emptyRecovery v.toNat 0) := by
  simp [recoverEmpty, initial, Marker.advance, receive, publish, gap, emptyRecovery, positive]

theorem recover_pinned_state (v q : UInt64) (positive : 0 < v.toNat) (ordered : v.toNat ≤ q.toNat) :
    recoverEmpty v (some q) = some (emptyRecovery v.toNat q.toNat) := by
  have nextPos : 0 < q.toNat := by omega
  simp [recoverEmpty, initial, Marker.advance, receive, publish, gap, stage, emptyRecovery,
    positive, nextPos, ordered]

/-- Two reachable receivers have identical views and agree on every single
    marker. Reset followed by a checkpoint distinguishes their old revisions. -/
theorem two_markers_necessary :
    ∃ r s, recoverEmpty 9 (some 12) = some r ∧ recoverEmpty 11 (some 12) = some s ∧
      r.staged = s.staged ∧ r.published = s.published ∧
      (∀ m, acceptsMarkers r false [m] = acceptsMarkers s false [m]) ∧
      acceptsMarkers r false [.reset 3, .checkpoint 3 10] = true ∧
      acceptsMarkers s false [.reset 3, .checkpoint 3 10] = false := by
  refine ⟨emptyRecovery 9 12, emptyRecovery 11 12, rfl, rfl, rfl, rfl, ?_, rfl, rfl⟩
  intro m
  cases m with
  | reset g => simp [one_marker, Marker.advance, emptyRecovery, some_if]
  | checkpoint g v =>
    by_cases same : v.toNat = 12 <;> simp [one_marker, Marker.advance, receive, emptyRecovery, same, some_if]

end Urex.Interest.Wire
