/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.InterestWire

namespace Urex.Interest.Wire.SendParts

/-- While the same nonempty offer is pinned, count the accepted bytes and
    unreturned receipts. Refusals preserve both counts. A final admission
    leaves this offer. A retirement represents a completed, released send. -/
inductive Pending (total room : Nat) : Nat → Nat → Prop where
  | start : Pending total room 0 0
  | accept {offset held stop} : Pending total room offset held →
      nextOffset total offset (41 + room) = some stop → stop < total →
      Pending total room stop (held + 1)
  | retire {offset held} : Pending total room offset (held + 1) → Pending total room offset held

/-- Number of positions in a positive value before its final frame. -/
def positions (total room : Nat) : Nat := (total - 1) / room + 1

private theorem rank_iff (nonempty : 0 < total) (positive : 0 < room) :
    k < positions total room ↔ k * room < total := by
  simp only [positions, Nat.lt_succ_iff, Nat.le_div_iff_mul_le positive]
  omega

private theorem next (wire : total < 2^32) (positive : 0 < room)
    (fits : 41 + room ≤ 16384) (before : offset < total) :
    nextOffset total offset (41 + room) = some (min (offset + room) total) := by
  unfold nextOffset
  rw [ite_eq_left (by omega), show 41 + room - 41 = room by omega]
  congr 1
  omega

private theorem multiple (nonempty : 0 < total) (wire : total < 2^32) (positive : 0 < room)
    (fits : 41 + room ≤ 16384) (h : Pending total room offset held) :
    ∃ k, offset = k * room ∧ offset < total := by
  induction h with
  | start => exact ⟨0, by simp, nonempty⟩
  | accept _ step proper ih =>
    obtain ⟨k, same, before⟩ := ih
    rw [next wire positive fits before] at step
    have stop := Option.some.inj step
    refine ⟨k + 1, ?_, proper⟩
    rw [Nat.succ_mul, ← same]
    omega
  | retire _ ih => exact ih

private theorem reach (wire : total < 2^32) (positive : 0 < room)
    (fits : 41 + room ≤ 16384) (k : Nat) (before : k * room < total) :
    Pending total room (k * room) 0 := by
  induction k with
  | zero => simpa using (Pending.start : Pending total room 0 0)
  | succ k ih =>
    rw [Nat.succ_mul] at before ⊢
    have prior : k * room < total := by omega
    apply Pending.retire
    apply Pending.accept (ih prior) _ before
    rw [next wire positive fits prior, Nat.min_eq_left (by omega)]

/-- Every reachable cursor is attainable with all earlier receipts returned. -/
theorem empty_ledger (h : Pending total room offset held) : Pending total room offset 0 := by
  induction held with
  | zero => exact h
  | succ n ih => exact ih (Pending.retire h)

theorem cursor_iff (nonempty : 0 < total) (wire : total < 2^32) (positive : 0 < room)
    (fits : 41 + room ≤ 16384) : Pending total room offset 0 ↔
      ∃ k : Fin (positions total room), offset = k.val * room := by
  constructor
  · intro h
    obtain ⟨k, rfl, before⟩ := multiple nonempty wire positive fits h
    exact ⟨⟨k, (rank_iff nonempty positive).mpr before⟩, rfl⟩
  · rintro ⟨k, rfl⟩
    exact reach wire positive fits k.val ((rank_iff nonempty positive).mp k.isLt)

/-- Even at an empty receipt ledger, an exact restart summary for this
    fixed value and frame limit needs and suffices with this many codes. -/
theorem restart_capacity_iff (nonempty : 0 < total) (wire : total < 2^32) (positive : 0 < room)
    (fits : 41 + room ≤ 16384) :
    (∃ (save : Nat → Fin codes) (resume : Fin codes → Nat),
      ∀ o, Pending total room o 0 → resume (save o) = o) ↔ positions total room ≤ codes := by
  constructor
  · rintro ⟨save, resume, exactAt⟩
    let key (i : Fin (positions total room)) := save (i.val * room)
    have distinct : ((List.finRange (positions total room)).map key).Nodup := by
      apply (List.nodup_finRange _).map
      intro i j ne eq
      apply ne
      apply Fin.ext
      apply Nat.eq_of_mul_eq_mul_right positive
      have atRank (r : Fin (positions total room)) := exactAt (r.val * room)
        ((cursor_iff nonempty wire positive fits).mpr ⟨r, rfl⟩)
      exact (atRank i).symm.trans ((congrArg resume eq).trans (atRank j))
    have bound := distinct.length_le_of_subset (l₂ := List.finRange codes) (fun k _ => List.mem_finRange k)
    simpa only [List.length_map, List.length_finRange] using bound
  · intro enough
    have available : 0 < codes := Nat.lt_of_lt_of_le (Nat.zero_lt_succ _) enough
    let save (o : Nat) : Fin codes :=
      if h : o / room < codes then ⟨o / room, h⟩ else ⟨0, available⟩
    refine ⟨save, fun i => i.val * room, ?_⟩
    intro o h
    obtain ⟨k, rfl⟩ := (cursor_iff nonempty wire positive fits).mp h
    simp [save, Nat.mul_div_cancel _ positive, Nat.lt_of_lt_of_le k.isLt enough]

/-- The bytes of the next frame for a fixed identity and pinned value. -/
def frame (base : Header) (value : List UInt8) (room offset : Nat) : List UInt8 :=
  encode {base with total := .ofNat value.length, offset := .ofNat offset} ++ (value.drop offset).take room

private def readOffset (bytes : List UInt8) : Nat :=
  match decode bytes with
  | some (h, _) => h.offset.toNat
  | none => 0

/-- The same bound follows when the only observable is the next wire message,
    even if every payload byte is identical. No cursor is requested by the observer. -/
theorem wire_capacity_iff (base : Header) (value : List UInt8) (nonempty : 0 < value.length)
    (wire : value.length < 2^32) (positive : 0 < room) (fits : 41 + room ≤ 16384) :
    (∃ (save : Nat → Fin codes) (emit : Fin codes → List UInt8), ∀ o,
      Pending value.length room o 0 → emit (save o) = frame base value room o) ↔
      positions value.length room ≤ codes := by
  rw [← restart_capacity_iff nonempty wire positive fits]
  constructor
  · rintro ⟨save, emit, correct⟩
    refine ⟨save, fun code => readOffset (emit code), ?_⟩
    intro o h
    obtain ⟨_, _, before⟩ := multiple nonempty wire positive fits h
    simp [correct o h, frame, readOffset, decode_encode, UInt32.toNat_ofNat_of_lt' (Nat.lt_trans before wire)]
  · rintro ⟨save, resume, correct⟩
    exact ⟨save, fun code => frame base value room (resume code), fun o h => congrArg (frame base value room) (correct o h)⟩

end Urex.Interest.Wire.SendParts
