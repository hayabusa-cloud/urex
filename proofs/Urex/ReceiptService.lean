/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.PumpAdmission
import Urex.Framed
import Urex.OutputIssue

namespace Urex.Receipt.Service
open Pump.Admission

/-- Physical SEND slices remaining at a wire offset of a framed FIFO head. -/
def pieces (header payload off : Nat) : Nat :=
  if off < header then 1 + OutputIssue.blocks payload
  else if off < header + payload then
    if off - header < 8192 ∧ 8192 < payload then 2 else 1
  else 0

private theorem one_piece {h n off : Nat} (size : n ≤ 16384) (live : off < h+n) :
    pieces h n (Framed.sliceEnd 8192 h n off) + 1 = pieces h n off := by
  simp only [pieces, Framed.sliceEnd, OutputIssue.blocks, Nat.min_def]
  (repeat' split) <;> omega

/-- A short successful reply leaves the current slice outstanding. -/
theorem short_target {h n off next : Nat} (progress : off ≤ next)
    (short : next < Framed.sliceEnd 8192 h n off) : pieces h n next = pieces h n off := by
  simp only [Framed.sliceEnd, Nat.min_def] at short
  unfold pieces
  (repeat' first | split at short | split) <;> omega

/-- Dispatch of a full successful reply advances exactly to the selected slice end.
    Only the last slice reaches the successful terminal stage. -/
theorem full_target {h n off : Nat} (live : off < h+n) (token closed : Nat) :
    let stop := Framed.sliceEnd 8192 h n off
    Framed.written (h+n) closed ⟨off, .running ⟨token, off, stop⟩⟩ (.bytes (stop-off)) =
      ⟨stop, if stop = h+n then .finished none else .ready⟩ := by
  dsimp only
  have bound := (Framed.slice_bounds 8192 h n off (by decide) live).1
  cases reply : Framed.sliceEnd 8192 h n off - off with
  | zero => omega
  | succ k =>
    have endOfReply : off + (k+1) = Framed.sliceEnd 8192 h n off := by omega
    simp [Framed.written, endOfReply]

/-- Supply and actual preceding demand on each eligible sweep. Count opportunities
    even after the observed head finishes, so the count is independent of its size. -/
def opportunities (rounds : List Round) : Nat :=
  (rounds.filter fun r => decide (r.ahead < r.capacity)).length

private def dispatchFull (h n off : Nat) : Nat :=
  let stop := Framed.sliceEnd 8192 h n off
  (Framed.written (h+n) 0 ⟨off, .running ⟨0, off, stop⟩⟩ (.bytes (stop-off))).offset

/-- Between sweeps the owner dispatches the full reply to any posted slice.
    The offset stops advancing when this head has settled. -/
def serve (code : Pump.Code) (h n : Nat) (off : Nat) : List Round → Nat
  | [] => off
  | r :: rs =>
    let sent := (target code r.capacity r.earlier r.ownReceive).sent
    let next := if sent && decide (off < h+n) then dispatchFull h n off else off
    serve code h n next rs

private theorem opportunity (code : Pump.Code) (src : code = Pump.checked) (r : Round) :
    (target code r.capacity r.earlier r.ownReceive).sent = decide (r.ahead < r.capacity) := by
  have miss := send_missed_iff code src r.earlier r.ownReceive r.capacity
  unfold Round.ahead
  cases h : (target code r.capacity r.earlier r.ownReceive).sent <;> simp_all

private theorem service_remaining (code : Pump.Code) (src : code = Pump.checked) {h n : Nat}
    (size : n ≤ 16384) (rs : List Round) (off : Nat) (bound : off ≤ h+n) :
    serve code h n off rs ≤ h+n ∧
    pieces h n (serve code h n off rs) = pieces h n off - opportunities rs := by
  induction rs generalizing off with
  | nil => simp [serve, opportunities, bound]
  | cons r rs ih =>
    simp only [serve, opportunity code src]
    by_cases won : r.ahead < r.capacity
    · simp only [won, decide_true, Bool.true_and, decide_eq_true_eq]
      have count : opportunities (r :: rs) = opportunities rs + 1 := by
        simp [opportunities, won]
      rw [count]
      split
      next live =>
        simp only [dispatchFull, full_target live]
        have step := one_piece size live
        obtain ⟨endBound, rem⟩ := ih _ (Framed.slice_bounds 8192 h n off (by decide) live).2
        exact ⟨endBound, by omega⟩
      next ended =>
        have doneNow : pieces h n off = 0 := by simp [pieces, show ¬off < h by omega, ended]
        simpa [doneNow] using ih off bound
    · simpa [opportunities, won] using ih off bound

/-- At the observation after dispatch of the last window's CQE, the named head has
    finished exactly when enough sweeps admitted its remaining header and blocks. -/
theorem window_iff (code : Pump.Code) (src : code = Pump.checked) {h n off : Nat}
    (size : n ≤ 16384) (bound : off ≤ h+n) (rounds : List Round) :
    serve code h n off rounds = h+n ↔ pieces h n off ≤ opportunities rounds := by
  obtain ⟨lastBound, rem⟩ := service_remaining code src size rounds off bound
  have zero_iff (pos : Nat) (valid : pos ≤ h+n) : pieces h n pos = 0 ↔ pos = h+n := by
    unfold pieces
    (repeat' split) <;> omega
  rw [← zero_iff _ lastBound, rem, Nat.sub_eq_zero_iff_le]

end Urex.Receipt.Service
