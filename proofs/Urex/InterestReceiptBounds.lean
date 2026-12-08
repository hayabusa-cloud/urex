/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Routes
import Urex.InterestReports

namespace Urex.Interest.Wire.Reports.Receipts

/-- A FIFO wire prefix ending at p has crossed this many payload bytes. The
    payload starts after the native length header and includes the interest header. -/
def payloadCount (payloadStart size p : Nat) : Nat := min size (p - payloadStart)

theorem native_count (frameStart header size p : Nat) (cause : Option Nat) :
    (Receipt.Framed.result header
      ⟨min (header + size) (p - frameStart), .finished cause⟩).written =
      Int.ofNat (payloadCount (frameStart + header) size p) := by
  simp only [Receipt.Framed.result, payloadCount]
  apply congrArg Int.ofNat
  omega

open Receipt.Framed in
private theorem ready_at {block header size closed off : Nat} (hb : 0 < block)
    (more : off < header + size) :
    ∃ w, Routed block header size closed w ⟨off, .ready⟩ .free := by
  induction off with
  | zero => exact ⟨[], .start⟩
  | succ k ih =>
    obtain ⟨_, prev⟩ := ih (by omega)
    have rem : k < header + size := by omega
    have room := (slice_bounds block header size k hb rem).1
    have head := prev.post (k+1) rem
    have step := head.target rfl rfl (.bytes 1) (by simp only [countBytes, posted]; omega)
    exact ⟨_, by simpa [written, consumeTarget, Nat.ne_of_lt more] using step⟩

open Receipt.Framed in
/-- A stopped head can settle at every byte offset, including the full
    record. Its last matching target may report progress after the stop. -/
theorem stopped_offset {block header size closed off : Nat} (hb : 0 < block)
    (within : off ≤ header + size) :
    ∃ w, Routed block header size closed w ⟨off, .finished (some closed)⟩ .free := by
  cases off with
  | zero => exact ⟨_, .stopReady .start⟩
  | succ k =>
    have rem : k < header + size := by omega
    obtain ⟨_, prev⟩ := ready_at (closed := closed) hb rem
    have room := (slice_bounds block header size k hb rem).1
    have head := (prev.post (k+1) rem).stopLive
    have step := head.target rfl rfl (.bytes 1) (by simp only [countBytes, posted]; omega)
    exact ⟨_, by simpa [written, countBytes, consumeTarget] using step⟩

/-- One final count from a nonempty interest record. Counts may be retained
    from any subset of receipts, in any order. -/
structure Sample where
  payloadStart : Nat
  size : Nat
  written : Nat
  nonempty : 0 < size
  bounded : written ≤ size

structure Interval where
  lo : Nat
  hi : Nat

def Sample.restrict (s : Sample) (b : Interval) : Interval :=
  let edge := s.payloadStart + s.written
  ⟨if s.written = 0 then b.lo else max b.lo edge,
   if s.written = s.size then b.hi else min b.hi edge⟩

/-- The admitted byte extent includes the outer headers of every record. -/
def bounds (extent : Nat) (samples : List Sample) : Interval :=
  samples.foldr Sample.restrict ⟨0, extent⟩

def Fits (extent : Nat) (samples : List Sample) (p : Nat) : Prop :=
  p ≤ extent ∧ ∀ s ∈ samples, payloadCount s.payloadStart s.size p = s.written

private theorem restrict_iff (s : Sample) (b : Interval) (p : Nat) :
    (s.restrict b).lo ≤ p ∧ p ≤ (s.restrict b).hi ↔
      (b.lo ≤ p ∧ p ≤ b.hi) ∧ payloadCount s.payloadStart s.size p = s.written := by
  have positive := s.nonempty
  have within := s.bounded
  simp only [Sample.restrict, payloadCount]
  split <;> split <;> omega

/-- Every byte prefix in the intersection produces precisely the sampled
    counts. Inconsistent samples give an empty interval. -/
theorem fits_iff (extent : Nat) (samples : List Sample) (p : Nat) :
    Fits extent samples p ↔ (bounds extent samples).lo ≤ p ∧ p ≤ (bounds extent samples).hi := by
  induction samples with
  | nil => simp [Fits, bounds]
  | cons s ss ih =>
    change _ ↔ (s.restrict (bounds extent ss)).lo ≤ p ∧ p ≤ (s.restrict (bounds extent ss)).hi
    rw [restrict_iff, ← ih]
    simp only [Fits, List.forall_mem_cons]
    exact ⟨fun ⟨within, here, rest⟩ => ⟨⟨within, rest⟩, here⟩,
      fun ⟨⟨within, rest⟩, here⟩ => ⟨within, here, rest⟩⟩

/-- Each entry pairs an exclusive wire end offset with its checkpoint label.
    Intervening edits and resets contribute to the offsets. -/
def labelsThrough (p : Nat) : List (Nat × α) → List α
  | [] => []
  | (stop, label) :: ms => if stop ≤ p then label :: labelsThrough p ms else []

private theorem labels_extend (ms : List (Nat × α)) {p q : Nat} (le : p ≤ q) :
    ∃ tail, labelsThrough q ms = labelsThrough p ms ++ tail := by
  induction ms with
  | nil => exact ⟨[], rfl⟩
  | cons m ms ih =>
    obtain ⟨stop, label⟩ := m
    by_cases before : stop ≤ p
    · obtain ⟨tail, same⟩ := ih
      exact ⟨tail, by simp [labelsThrough, before, Nat.le_trans before le, same]⟩
    · exact ⟨labelsThrough q ((stop, label) :: ms), by simp [labelsThrough, before]⟩

private theorem possible_extend (labels tail : List α) (report : Option α) (n : Nat)
    (h : possible labels report n) : possible (labels ++ tail) report n := by
  obtain ⟨within, seen⟩ := h
  refine ⟨by simp; omega, ?_⟩
  cases report with
  | none => trivial
  | some label => exact (List.take_append_of_le_length within).symm ▸ seen

structure Binding (α : Type u) where
  extent : Nat
  samples : List Sample
  markers : List (Nat × α)

def Binding.interval (b : Binding α) := bounds b.extent b.samples

def Binding.labels (b : Binding α) := labelsThrough b.interval.hi b.markers

/-- The host credits one FIFO prefix. The peer can independently pause after
    any complete checkpoint and can delay a truthful report. -/
def Binding.Compatible (b : Binding α) (report : Option α) (applied : Nat) : Prop :=
  ∃ p, Fits b.extent b.samples p ∧ possible (labelsThrough p b.markers) report applied

/-- For peer observations the upper endpoint suffices once the samples are
    consistent. A positive host lower bound alone confirms no application. -/
theorem compatible_iff (b : Binding α) (report : Option α) (n : Nat) :
    b.Compatible report n ↔ b.interval.lo ≤ b.interval.hi ∧ possible b.labels report n := by
  constructor
  · rintro ⟨p, fits, applied⟩
    obtain ⟨lo, hi⟩ := (fits_iff ..).mp fits
    obtain ⟨tail, eq⟩ := labels_extend b.markers hi
    refine ⟨Nat.le_trans lo hi, ?_⟩
    rw [Binding.labels, Binding.interval, eq]
    exact possible_extend _ tail report n applied
  · rintro ⟨consistent, applied⟩
    exact ⟨_, (fits_iff ..).mpr ⟨consistent, Nat.le_refl _⟩, applied⟩

theorem publication_range [DecidableEq α] (b : Binding α) (report : Option α) (n : Nat) :
    b.Compatible report n ↔ b.interval.lo ≤ b.interval.hi ∧
      firstConfirmed b.labels report ≤ n ∧ n ≤ b.labels.length := by
  simp only [compatible_iff, possible_iff]

/-- If both bindings admitted the same marker, a short final count on one
    can still force the other to have issued the delayed report. -/
theorem binding_bound [DecidableEq α] (left right : Binding α) (label : α) (k : Nat)
    (hl : left.interval.lo ≤ left.interval.hi) (hr : right.interval.lo ≤ right.interval.hi)
    (origin : label ∈ left.labels ∨ label ∈ right.labels) :
    (∀ l r, (left.Compatible (some label) l ∧ right.Compatible none r ∨
        left.Compatible none l ∧ right.Compatible (some label) r) → k ≤ l) ↔
      k ≤ (if label ∈ right.labels then 0 else firstConfirmed left.labels (some label)) := by
  simp only [compatible_iff, hl, hr, true_and]
  exact binding_certain_iff left.labels right.labels label k origin

end Urex.Interest.Wire.Reports.Receipts
