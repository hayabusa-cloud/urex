/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.InterestWire

namespace Urex.Interest.Wire.Reports

abbrev Position := UInt64 × UInt64

/-- Checkpoints in application order on a single binding. An edit updates
    staged values. A reset clears the published view. Only a checkpoint
    extends the history. See `marker_at_end` for the wire transition. -/
inductive History (start : Receiver K V) : List Position → Receiver K V → Prop where
  | initial : History start [] start
  | edit : History start ps r → receive r g v (.edit f) = some next → History start ps next
  | checkpoint : History start ps r → (Marker.checkpoint g v).advance r part = some next →
      History start (ps ++ [(g,v)]) next
  | reset : History start ps r → (Marker.reset g).advance r part = some next → History start ps next

private def earlier (p : Position) (r : Receiver K V) : Prop :=
  p.1.toNat < r.epoch ∨
    (p.1.toNat = r.epoch ∧ r.published.isSome = true ∧ p.2.toNat ≤ r.lastRevision)

private theorem bounds (h : History start ps r) :
    ps.Nodup ∧ ∀ p ∈ ps, earlier p r := by
  induction h with
  | initial => simp
  | edit _ ok ih =>
    unfold receive at ok
    split at ok
    · cases ok
      exact ih
    · contradiction
  | @reset ps r g part next _ ok ih =>
    simp only [Marker.advance] at ok
    split at ok
    · cases ok
      refine ⟨ih.1, fun p hp => Or.inl ?_⟩
      have prior := ih.2 p hp
      simp only [earlier, gap] at prior ⊢
      omega
    · contradiction
  | @checkpoint ps r g v part next _ ok ih =>
    simp only [Marker.advance] at ok
    split at ok <;> try contradiction
    unfold receive at ok
    split at ok <;> try contradiction
    rename_i legal
    cases ok
    obtain ⟨gen, _, floor, successor, _⟩ := legal
    have fresh : (g,v) ∉ ps := by
      intro member
      rcases ih.2 (g,v) member with older | ⟨_, published, prior⟩
      · change g.toNat < r.epoch at older
        omega
      · have := successor published
        change v.toNat ≤ r.lastRevision at prior
        omega
    have distinct : (ps ++ [(g,v)]).Nodup := by
      apply List.nodup_append.mpr
      refine ⟨ih.1, by simp, ?_⟩
      rintro p hp _ last rfl
      exact fresh ((List.mem_singleton.mp last) ▸ hp)
    refine ⟨distinct, ?_⟩
    intro p hp
    rcases List.mem_append.mp hp with old | latest
    · rcases ih.2 p old with older | ⟨epoch, _, revision⟩
      · exact Or.inl older
      · exact Or.inr ⟨epoch, rfl, Nat.le_trans revision floor⟩
    · obtain rfl := List.mem_singleton.mp latest
      exact Or.inr ⟨gen, rfl, Nat.le_refl _⟩

theorem positions_unique (h : History start ps r) : ps.Nodup := (bounds h).1

/-- Labels of the checkpoints in one valid admitted stream. The peer may
    pause after any prefix. A delayed report names an applied checkpoint. -/
def possible (labels : List α) (report : Option α) (applied : Nat) : Prop :=
  applied ≤ labels.length ∧ match report with
  | none => True
  | some label => label ∈ labels.take applied

/-- An absent label puts the lower bound beyond the end of the stream. -/
def firstConfirmed [DecidableEq α] (labels : List α) : Option α → Nat
  | none => 0
  | some label => labels.idxOf label + 1

private theorem in_prefix [DecidableEq α] (labels : List α) (label : α) (n : Nat)
    (within : n ≤ labels.length) : label ∈ labels.take n ↔ labels.idxOf label < n := by
  induction labels generalizing n with
  | nil => simp_all
  | cons x xs ih =>
    cases n with
    | zero => simp
    | succ n =>
      have fits : n ≤ xs.length := Nat.le_of_succ_le_succ within
      by_cases same : x = label
      · subst x; simp
      · simp [List.idxOf_cons, same, Ne.symm same, ih n fits]

/-- Exact range of historical publication counts compatible with the report. -/
theorem possible_iff [DecidableEq α] (labels : List α) (report : Option α) (n : Nat) :
    possible labels report n ↔ firstConfirmed labels report ≤ n ∧ n ≤ labels.length := by
  cases report with
  | none => simp [possible, firstConfirmed]
  | some label =>
    constructor
    · rintro ⟨within, seen⟩
      exact ⟨(in_prefix labels label n within).mp seen, within⟩
    · rintro ⟨lower, within⟩
      exact ⟨within, (in_prefix labels label n within).mpr lower⟩

theorem certain_iff [DecidableEq α] (labels : List α) (report : Option α) (k : Nat)
    (consistent : ∃ n, possible labels report n) :
    (∀ n, possible labels report n → k ≤ n) ↔ k ≤ firstConfirmed labels report := by
  obtain ⟨n, h⟩ := consistent
  obtain ⟨low, high⟩ := (possible_iff ..).mp h
  exact ⟨fun all => all _ ((possible_iff ..).mpr ⟨Nat.le_refl _, Nat.le_trans low high⟩),
    fun before _ admissible => Nat.le_trans before ((possible_iff ..).mp admissible).1⟩

/-- A truthful report with two possible originating bindings. Each binding
    consumes its own ordered prefix independently. -/
def eitherBinding (left right : List α) (label : α) (l r : Nat) : Prop :=
  (possible left (some label) l ∧ possible right none r) ∨
  (possible left none l ∧ possible right (some label) r)

/-- A delayed report that could have come from another binding gives no
    positive lower bound for this one. If the other cannot supply its label,
    the first matching position on this binding is the sharp lower bound. -/
theorem binding_certain_iff [DecidableEq α] (left right : List α) (label : α) (k : Nat)
    (origin : label ∈ left ∨ label ∈ right) :
    (∀ l r, eitherBinding left right label l r → k ≤ l) ↔
      k ≤ (if label ∈ right then 0 else firstConfirmed left (some label)) := by
  by_cases other : label ∈ right
  · rw [ite_eq_left other]
    have may : eitherBinding left right label 0 right.length :=
      Or.inr ⟨by simp [possible], by simp [possible, other]⟩
    exact ⟨fun all => all 0 right.length may, fun zero l _ _ => Nat.le_trans zero (Nat.zero_le l)⟩
  · rw [ite_eq_right other]
    have found := origin.resolve_right other
    have consistent : possible left (some label) left.length := by simp [possible, found]
    rw [← certain_iff left (some label) k ⟨_, consistent⟩]
    constructor
    · exact fun all l ok => all l 0 (Or.inl ⟨ok, by simp [possible]⟩)
    · rintro all l r (⟨ok, _⟩ | ⟨_, bad⟩)
      · exact all l ok
      · have ⟨low, high⟩ := (possible_iff ..).mp bad
        rw [firstConfirmed, List.idxOf_eq_length other] at low
        omega

/-- The report from each publication identifies the prefix ending exactly
    there, even if more checkpoints are admitted before the report arrives. -/
def Exact [DecidableEq α] (labels : List α) : Prop :=
  ∀ (i : Nat) (h : i < labels.length), firstConfirmed labels (some labels[i]) = i + 1

theorem exact_iff [DecidableEq α] (labels : List α) : Exact labels ↔ labels.Nodup := by
  constructor
  · intro all
    apply List.pairwise_iff_getElem.mpr
    intro i j hi hj lt same
    have eq := congrArg (fun label => firstConfirmed labels (some label)) same
    rw [all i hi, all j hj] at eq
    omega
  · intro distinct i hi
    simp [firstConfirmed, distinct.idxOf_getElem i hi]

theorem position_report_exact (h : History start ps r) : Exact ps :=
  (exact_iff ps).mpr (positions_unique h)

/-- One empty baseline at the same revision in each successive generation. -/
def repeated (v : UInt64) (count : Nat) : List Position :=
  (List.range count).map fun i => (UInt64.ofNat (i+1), v)

private def initialView : Receiver Unit Unit := ⟨1, 0, 0, none, fun _ => none⟩

private def publishedView (g : Nat) (v : UInt64) : Receiver Unit Unit :=
  ⟨g, v.toNat, 0, some (fun _ => none), fun _ => none⟩

theorem repeated_reachable (v : UInt64) (positive : 0 < v.toNat) (n : Nat) (fits : n+1 < 2^64) :
    History initialView (repeated v (n+1)) (publishedView (n+1) v) := by
  induction n with
  | zero =>
    exact History.checkpoint (part := false) History.initial (by
      simp [Marker.advance, receive, initialView, publishedView, publish, positive])
  | succ n ih =>
    let g := UInt64.ofNat (n+2)
    have word : g.toNat = n+2 := UInt64.toNat_ofNat_of_lt' fits
    have nonzero : g ≠ 0 := by rintro eq; rw [eq] at word; simp at word
    have reset : (Marker.reset g).advance (publishedView (n+1) v) false =
        some (gap (publishedView (n+1) v)) := by simp [Marker.advance, word, publishedView]
    have checkpoint : (Marker.checkpoint g v).advance (gap (publishedView (n+1) v)) false =
        some (publishedView (n+2) v) := by
      simp [Marker.advance, nonzero, receive, gap, publishedView, publish, word, positive]
    have run := History.checkpoint (History.reset (ih (by omega)) reset) checkpoint
    simpa only [repeated, List.range_succ (n := n+1), List.map_append, List.map_cons,
      List.map_nil, g] using run

/-- A revision-only report cannot locate the second or any later publication
    in this reachable family. -/
theorem revision_report (v : UInt64) (n : Nat) :
    firstConfirmed ((repeated v (n+1)).map Prod.snd) (some v) = 1 := by
  simp [repeated, List.range_succ_eq_map, firstConfirmed]

/-- For k occurrences of the same revision, an exact one-report encoding
    needs k distinguishable tags. Assigning them in stream order suffices. -/
theorem tag_capacity_iff (k codes : Nat) :
    (∃ labels : List (Fin codes), labels.length = k ∧ Exact labels) ↔ k ≤ codes := by
  constructor
  · rintro ⟨labels, rfl, exactAt⟩
    have bound := ((exact_iff labels).mp exactAt).length_le_of_subset (l₂ := List.finRange codes)
      (fun x _ => List.mem_finRange x)
    simpa using bound
  · intro room
    let tag (i : Fin k) : Fin codes := ⟨i.val, Nat.lt_of_lt_of_le i.isLt room⟩
    refine ⟨(List.finRange k).map tag, by simp, (exact_iff _).mpr ?_⟩
    exact (List.nodup_finRange k).map _ fun _ _ ne eq =>
      ne (Fin.ext (congrArg (fun x : Fin codes => x.val) eq))

/-- On a fixed nonempty receiver history, each tag is a function of the actual
    published position. Indexing those positions in publication order attains
    the bound. -/
theorem history_tag_capacity_iff (h : History start ps r) (nonempty : 0 < ps.length) (codes : Nat) :
    (∃ tag : Position → Fin codes, Exact (ps.map tag)) ↔ ps.length ≤ codes := by
  constructor
  · rintro ⟨tag, exactAt⟩
    exact (tag_capacity_iff ps.length codes).mp ⟨ps.map tag, by simp, exactAt⟩
  · intro room
    let tag (p : Position) : Fin codes :=
      if fit : ps.idxOf p < codes then ⟨ps.idxOf p, fit⟩ else ⟨0, Nat.lt_of_lt_of_le nonempty room⟩
    refine ⟨tag, (exact_iff _).mpr (List.pairwise_iff_getElem.mpr ?_)⟩
    intro i j hi hj lt same
    simp only [List.length_map] at hi hj
    have values := congrArg (fun x : Fin codes => x.val) same
    simp [tag, (positions_unique h).idxOf_getElem, Nat.lt_of_lt_of_le hi room,
      Nat.lt_of_lt_of_le hj room] at values
    omega

/-- Every positive wire generation can publish the same positive revision.
    Distinguishing those occurrences in a single delayed report requires
    a fixed-width tag of at least 64 bits at that revision. -/
theorem generation_bits (v : UInt64) (positive : 0 < v.toNat) (bits : Nat) :
    (∃ tag : Position → Fin (2^bits), Exact ((repeated v (2^64-1)).map tag)) ↔ 64 ≤ bits := by
  have run := repeated_reachable v positive (2^64-2) (by decide)
  have len (n : Nat) : (repeated v n).length = n := by simp [repeated]
  rw [history_tag_capacity_iff run (by rw [len]; decide), len]
  constructor
  · intro enough
    apply Classical.byContradiction
    intro short
    have small := Nat.pow_le_pow_right (by decide : 0 < 2) (by omega : bits ≤ 63)
    omega
  · intro enough
    exact Nat.le_trans (by decide) (Nat.pow_le_pow_right (by decide : 0 < 2) enough)

end Urex.Interest.Wire.Reports
