/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Pump

namespace Urex.Receipt.Pump.Admission

/-- Directions ready to issue an ordinary request after decoding this resident. -/
structure Demand where
  recv : Bool
  send : Bool

def Demand.count (d : Demand) : Nat := d.recv.toNat + d.send.toNat

def earlierCount : List Demand → Nat
  | [] => 0
  | d :: ds => d.count + earlierCount ds

structure Visit where
  free : Nat
  admitted : Bool := false
  sent : Bool := false

/-- The owner does not reap during this sweep. Each successful ordinary submission
    takes one context. Guards are stable, receive storage and SQ entries are available,
    and a ready send has a nonempty wire range. Depleted contexts cause refusal. -/
def submission (d : Demand) : Semantics Visit where
  observe s a := match a with
    | .live | .drained | .multiple => true
    | .inputEnd => !d.recv
    | .queued => d.send
    | .notBlocked => s.admitted
    | _ => false
  call s a := match a with
    | .recv => { s with free := s.free - 1, admitted := decide (0 < s.free) }
    | .send => { free := s.free - 1, admitted := decide (0 < s.free), sent := decide (0 < s.free) }
    | _ => s

def visit (code : Code) (k : Nat) (d : Demand) :=
  (run (submission d) {free := k} code).1

private theorem visit_exact (code : Code) (source : code = checked) (k : Nat) (d : Demand) :
    (visit code k d).free = k - d.count ∧
    (visit code k d).sent = (d.send && decide (d.recv.toNat < k)) := by
  subst code
  rcases d with ⟨rx, tx⟩
  cases rx <;> cases tx <;> cases k with
  | zero => constructor <;> rfl
  | succ n => cases n <;> constructor <;> rfl

def remaining (code : Code) (free : Nat) (ds : List Demand) :=
  ds.foldl (fun k d => (visit code k d).free) free

private theorem remaining_eq (code : Code) (source : code = checked) (ds : List Demand) (k : Nat) :
    remaining code k ds = k - earlierCount ds := by
  induction ds generalizing k with
  | nil => rfl
  | cons d ds ih =>
    change remaining code (visit code k d).free ds = k - (d.count + earlierCount ds)
    rw [ih, (visit_exact code source k d).1, Nat.sub_sub]

def target (code : Code) (k : Nat) (ds : List Demand) (rx : Bool) :=
  visit code (remaining code k ds) ⟨rx, true⟩

/-- Earlier residents are visited in order and the target's own receive precedes its send. -/
theorem send_missed_iff (code : Code) (source : code = checked) (ds : List Demand) (rx : Bool) (k : Nat) :
    (target code k ds rx).sent = false ↔ k ≤ earlierCount ds + rx.toNat := by
  rw [target, (visit_exact code source _ _).2, remaining_eq code source]
  simp only [Bool.true_and, decide_eq_false_iff_not]
  omega

private theorem earlier_bound (ds : List Demand) : earlierCount ds ≤ 2 * ds.length := by
  induction ds with
  | nil => decide
  | cons d ds ih =>
    rcases d with ⟨rx, tx⟩
    cases rx <;> cases tx <;> simp [earlierCount, Demand.count, Nat.mul_succ] <;> omega

private theorem all_ready (n : Nat) : earlierCount (List.replicate n ⟨true, true⟩) = 2 * n := by
  induction n with
  | zero => rfl
  | succ n ih => simp [List.replicate_succ, earlierCount, Demand.count, ih, Nat.mul_succ, Nat.add_comm]

/-- With arbitrary readiness at earlier slots, twice the one-based slot index is the
    least initial capacity that guarantees admission of the named send in this sweep. -/
theorem slot_miss_iff (code : Code) (source : code = checked) (i k : Nat) :
    (∃ (ds : List Demand) (rx : Bool), ds.length = i ∧ (target code k ds rx).sent = false) ↔
      k < 2 * (i + 1) := by
  constructor
  · rintro ⟨ds, rx, rfl, miss⟩
    have count := earlier_bound ds
    have short := (send_missed_iff code source ds rx k).1 miss
    cases rx <;> simp only [Bool.toNat_false, Bool.toNat_true, Nat.mul_succ] at * <;> omega
  · intro short
    refine ⟨List.replicate i ⟨true, true⟩, true, List.length_replicate .., ?_⟩
    apply (send_missed_iff code source _ _ _).2
    rw [all_ready]
    simp only [Bool.toNat_true, Nat.mul_succ] at *
    omega

private theorem miss_uses_all (code : Code) (source : code = checked) (ds : List Demand) (rx : Bool) (k : Nat)
    (miss : (target code k ds rx).sent = false) : (target code k ds rx).free = 0 := by
  have h := (send_missed_iff code source ds rx k).1 miss
  rw [target, (visit_exact code source _ _).1, remaining_eq code source]
  simp only [Demand.count, Bool.toNat_true]
  omega

/-- Each round bounds which preceding offers may be active. The target send stays ready. -/
structure Round where
  capacity : Nat
  earlier : List Demand
  ownReceive : Bool

def Round.ahead (r : Round) := earlierCount r.earlier + r.ownReceive.toNat

def fits : List Demand → List Demand → Prop
  | [], [] => True
  | a :: as, b :: bs => a.recv.toNat ≤ b.recv.toNat ∧ a.send.toNat ≤ b.send.toNat ∧ fits as bs
  | _, _ => False

private theorem fits_self (ds : List Demand) : fits ds ds := by
  induction ds with
  | nil => trivial
  | cons d ds ih => exact ⟨Nat.le_refl _, Nat.le_refl _, ih⟩

private theorem fits_count {as bs : List Demand} (h : fits as bs) : earlierCount as ≤ earlierCount bs := by
  induction as generalizing bs with
  | nil => simp [earlierCount]
  | cons a as ih =>
    cases bs with
    | nil => contradiction
    | cons b bs =>
      obtain ⟨rx, tx, rest⟩ := h
      have tail := ih rest
      simp only [earlierCount, Demand.count]
      omega

/-- Contexts available at the start of each sweep, counted once per sweep. -/
def capacitySum : List Round → Nat
  | [] => 0
  | r :: rs => r.capacity + capacitySum rs

/-- Some allowed choices prevent the named send from being posted throughout the
    window, with at most `budget` successful admissions to preceding operations. -/
def canMiss (code : Code) : List Round → Nat → Prop
  | [], _ => True
  | r :: rs, budget =>
    ∃ (ds : List Demand) (rx : Bool), fits ds r.earlier ∧ rx.toNat ≤ r.ownReceive.toNat ∧
      let result := target code r.capacity ds rx
      let spent := r.capacity - result.free
      result.sent = false ∧ spent ≤ budget ∧ canMiss code rs (budget - spent)

/-- Sharp for independently selectable readiness in each round and at most the given
    total competing admissions. Taking every permitted offer attains the losing trace. -/
theorem window_miss_iff (code : Code) (source : code = checked) (rs : List Round) (budget : Nat) :
    canMiss code rs budget ↔ capacitySum rs ≤ budget ∧ ∀ r ∈ rs, r.capacity ≤ r.ahead := by
  induction rs generalizing budget with
  | nil => simp [canMiss, capacitySum]
  | cons r rs ih =>
    constructor
    · rintro ⟨ds, rx, fit, own, miss, used, rest⟩
      have le := (send_missed_iff code source ds rx r.capacity).1 miss
      have empty := miss_uses_all code source ds rx r.capacity miss
      rw [empty, Nat.sub_zero] at used rest
      obtain ⟨tailBudget, tailCapacity⟩ := (ih _).1 rest
      have maxCount := fits_count fit
      have first : r.capacity ≤ r.ahead := by
        unfold Round.ahead
        omega
      exact ⟨by simp only [capacitySum]; omega, (List.forall_mem_cons.2 ⟨first, tailCapacity⟩)⟩
    · rintro ⟨total, bounds⟩
      obtain ⟨first, tail⟩ := List.forall_mem_cons.1 bounds
      have miss := (send_missed_iff code source r.earlier r.ownReceive r.capacity).2 first
      refine ⟨r.earlier, r.ownReceive, fits_self _, Nat.le_refl _, miss, ?_, ?_⟩
      · simp only [capacitySum] at total
        omega
      · rw [miss_uses_all code source _ _ _ miss, Nat.sub_zero]
        apply (ih _).2
        exact ⟨by simp only [capacitySum] at total; omega, tail⟩

/-- A single resident's repeated receive can consume the only free context on
    arbitrarily many completed sweeps; rotating the first resident cannot help here. -/
theorem one_resident (turns : Nat) :
    canMiss checked (List.replicate turns ⟨1, [], true⟩) turns := by
  apply (window_miss_iff _ rfl _ _).2
  constructor
  · induction turns with
    | zero => decide
    | succ n ih => simp only [List.replicate_succ, capacitySum]; omega
  · intro r mem
    have eq := List.eq_of_mem_replicate mem
    subst r
    decide

end Urex.Receipt.Pump.Admission
