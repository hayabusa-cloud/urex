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
  (rounds.filter fun r => !r.blocked).length

private def dispatchFull (h n off : Nat) : Nat :=
  let stop := Framed.sliceEnd 8192 h n off
  (Framed.written (h+n) 0 ⟨off, .running ⟨0, off, stop⟩⟩ (.bytes (stop-off))).offset

/-- Between sweeps the owner dispatches the full reply to any posted slice.
    The offset stops advancing when this head has settled. -/
def serve (code : Pump.Code) (h n : Nat) (off : Nat) : List Round → Nat
  | [] => off
  | r :: rs =>
    let sent := (target code r.supply r.earlier r.ownReceive).sent
    let next := if sent && decide (off < h+n) then dispatchFull h n off else off
    serve code h n next rs

private theorem opportunity (code : Pump.Code) (src : code = Pump.checked) (r : Round) :
    (target code r.supply r.earlier r.ownReceive).sent = !r.blocked := by
  have miss := send_missed_iff code src r.earlier r.ownReceive r.supply
  apply Bool.eq_iff_iff.mpr
  rw [Bool.not_eq_true', ← Bool.not_eq_false, miss, Round.blocked, decide_eq_false_iff_not]

private theorem service_remaining (code : Pump.Code) (src : code = Pump.checked) {h n : Nat}
    (size : n ≤ 16384) (rs : List Round) (off : Nat) (bound : off ≤ h+n) :
    serve code h n off rs ≤ h+n ∧
    pieces h n (serve code h n off rs) = pieces h n off - opportunities rs := by
  induction rs generalizing off with
  | nil => simp [serve, opportunities, bound]
  | cons r rs ih =>
    simp only [serve, opportunity code src]
    cases won : r.blocked
    · simp only [Bool.not_false, Bool.true_and, decide_eq_true_eq]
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

/-- Credit one opportunity at price t. Blocking it instead consumes
    the sweep's width, if the preceding offers can block it at all. -/
def value (t : Nat) : List Round → Nat
  | [] => 0
  | r :: rs => (if r.blocked then min t r.supply.width else t) + value t rs

private theorem lower (code : Pump.Code) (src : code = Pump.checked) (t : Nat)
    {rs as : List Round} (ok : Schedule rs as) :
    value t rs ≤ cost code as + opportunities as * t := by
  induction ok with
  | nil => simp [value, cost, opportunities]
  | @cons r a rs as head _ ih =>
    have step : cost code (a :: as) = a.spent code + cost code as := by simp [cost]
    rw [step, value]
    cases blocked : a.blocked
    · have won : opportunities (a :: as) = opportunities as + 1 := by simp [opportunities, blocked]
      rw [won, Nat.succ_mul]
      split <;> omega
    · obtain ⟨h, paid⟩ := Round.miss head code src blocked
      have lost : opportunities (a :: as) = opportunities as := by simp [opportunities, blocked]
      rw [lost, paid, ite_eq_left h]
      omega

/-- Number of rounds whose price exceeds t, including every protected round. -/
private def above (t : Nat) : List Round → Nat
  | [] => 0
  | r :: rs => (if r.blocked ∧ r.supply.width ≤ t then 0 else 1) + above t rs

private theorem above_bound (rs : List Round) (t : Nat) :
    above t rs ≤ above (t-1) rs ∧ above t rs * t ≤ value t rs := by
  induction rs with
  | nil => simp [above, value]
  | cons r rs ih =>
    simp only [above, value, Nat.add_mul]
    cases r.blocked
    · simp; omega
    · simp; (repeat' split) <;> simp <;> omega

private theorem crossing (rs : List Round) (m k : Nat) (low : above k rs ≤ m) :
    ∃ t, t ≤ k ∧ above t rs ≤ m ∧ (t = 0 ∨ m ≤ above (t-1) rs) := by
  induction k with
  | zero => exact ⟨0, Nat.le_refl _, low, Or.inl rfl⟩
  | succ k ih =>
    by_cases h : above k rs ≤ m
    · obtain ⟨t, le, cut⟩ := ih h
      exact ⟨t, Nat.le_succ_of_le le, cut⟩
    · exact ⟨k+1, Nat.le_refl _, low, Or.inr (Nat.le_of_not_ge h)⟩

/-- Spend on cheaper misses first. At the crossing price distribute
    the ties to leave at most m opportunities, preserving visit order. -/
private theorem realize (code : Pump.Code) (src : code = Pump.checked)
    (rs : List Round) (t m : Nat) (low : above t rs ≤ m)
    (high : t = 0 ∨ m ≤ above (t-1) rs) :
    ∃ as, Schedule rs as ∧ opportunities as ≤ m ∧ cost code as + m*t = value t rs := by
  induction rs generalizing m with
  | nil =>
    refine ⟨[], .nil, Nat.zero_le _, ?_⟩
    simp [above] at high
    rcases high with h | h <;> simp [value, cost, h]
  | cons r rs ih =>
    simp only [above] at low high
    have mono := (above_bound rs t).1
    -- Keep this opportunity if its price is at least t and the tail fits.
    by_cases keep : above t rs < m ∧ (r.blocked = false ∨ t ≤ r.supply.width)
    · obtain ⟨a, allowed, silent⟩ := Round.quiet r code src
      cases m with
      | zero => omega
      | succ m =>
        have cap : (if r.blocked then min t r.supply.width else t) = t := by
          split <;> simp_all
        obtain ⟨as, ok, wins, paid⟩ := ih m (by omega) (by split at high <;> omega)
        refine ⟨a :: as, .cons allowed ok, ?_, ?_⟩
        · cases h : a.blocked <;> simp [opportunities, h] at wins ⊢ <;> omega
        · rw [value, cap, Nat.succ_mul, show cost code (a :: as) = cost code as by simp [cost, silent]]
          omega
    · have block : r.blocked ∧ r.supply.width ≤ t := by
        split at low
        · assumption
        next h =>
          by_cases b : r.blocked
          · have gt := Nat.lt_of_not_ge fun le => h ⟨b, le⟩
            exact False.elim (keep ⟨by omega, Or.inr (Nat.le_of_lt gt)⟩)
          · exact False.elim (keep ⟨by omega, Or.inl (by simpa using b)⟩)
      have tail : t = 0 ∨ m ≤ above (t-1) rs := by
        split at high
        · omega
        next h =>
          have gt := Nat.lt_of_not_ge fun le => h ⟨block.1, le⟩
          omega
      obtain ⟨as, ok, wins, paid⟩ := ih m (by omega) tail
      refine ⟨r :: as, .cons r.self ok, ?_, ?_⟩
      · simpa [opportunities, block.1] using wins
      · have bill : cost code (r :: as) = r.supply.width + cost code as := by
          simp [cost, (Round.miss r.self code src block.1).2]
        rw [bill, value, ite_eq_left block.1, Nat.min_eq_right block.2]
        omega

/-- A head needing m+1 successful full slices must finish under every
    permitted schedule iff some single price certifies it. -/
theorem guaranteed_iff (code : Pump.Code) (src : code = Pump.checked)
    (rs : List Round) (budget m : Nat) :
    (∀ as, Schedule rs as → cost code as ≤ budget → m+1 ≤ opportunities as) ↔
      ∃ t, t ≤ budget + 1 ∧ budget + m*t < value t rs := by
  constructor
  · intro guarantee
    by_cases many : m < above (budget+1) rs
    · refine ⟨budget+1, Nat.le_refl _, ?_⟩
      have big := Nat.mul_le_mul_right (budget+1) many
      have small := (above_bound rs (budget+1)).2
      rw [Nat.succ_mul] at big
      omega
    obtain ⟨t, le, lo, hi⟩ := crossing rs m _ (Nat.le_of_not_gt many)
    obtain ⟨as, ok, wins, paid⟩ := realize code src rs t m lo hi
    have tooMuch : budget < cost code as :=
      Nat.lt_of_not_ge fun fits => Nat.not_lt_of_ge wins (guarantee as ok fits)
    exact ⟨t, le, by omega⟩
  · rintro ⟨t, _, cert⟩ as ok paid
    have := lower code src t ok
    apply Nat.le_of_not_gt
    intro short
    have := Nat.mul_le_mul_right t (Nat.le_of_lt_succ short)
    omega

end Urex.Receipt.Service
