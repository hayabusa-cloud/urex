/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Pump

namespace Urex.Receipt.Pump.Admission

/-- Directions ready to publish a request after decoding this resident. -/
structure Demand where
  recv : Bool
  send : Bool

def Demand.count (d : Demand) : Nat := d.recv.toNat + d.send.toNat

def earlierCount : List Demand → Nat
  | [] => 0
  | d :: ds => d.count + earlierCount ds

/-- Capacity at the start of a sweep. Neither contexts nor SQ positions
    return during it. Only a queued write can use the writer reserve. -/
structure Supply where
  free : Nat
  idle : Bool
  slots : Nat

def Supply.width (s : Supply) := min s.slots (s.free + s.idle.toNat)
def Supply.reads (s : Supply) := min s.slots s.free

def Supply.canRead (s : Supply) := s.slots != 0 && s.free != 0
def Supply.canSend (s : Supply) := s.slots != 0 && (s.idle || s.free != 0)

def Supply.recv (s : Supply) : Supply :=
  if !s.canRead then s else { s with free := s.free - 1, slots := s.slots - 1 }

def Supply.send (s : Supply) : Supply :=
  if !s.canSend then s else
    ⟨if s.idle then s.free else s.free - 1, false, s.slots - 1⟩

structure Visit where
  supply : Supply
  admitted : Bool := false
  sent : Bool := false
  refused : Bool := false
  readRefused : Bool := false

/-- Stable guards, available receive backing, nonempty wire sends, and
    no competing claims outside the sweep. Either refusal preserves supply. -/
def submission (d : Demand) : Semantics Visit where
  observe s a := match a with
    | .live | .drained | .multiple | .prepared => true
    | .inputEnd => !d.recv
    | .queued => d.send
    | .notBlocked => s.admitted
    | _ => false
  call s a := match a with
    | .recv => { s with supply := s.supply.recv, admitted := s.supply.canRead }
    | .send => let ok := s.supply.canSend
               {s with supply := s.supply.send, admitted := ok, sent := ok}
    | .rememberRead => {s with readRefused := true}
    | .remember => {s with refused := true}
    | _ => s

def visit (code : Code) (s : Supply) (d : Demand) :=
  (run (submission d) {supply := s} code).1

theorem visit_exact (code : Code) (source : code = checked) (s : Supply) (d : Demand) :
    let next := if d.recv then s.recv else s
    (visit code s d).supply = (if d.send then next.send else next) ∧
    (visit code s d).sent = (d.send && next.canSend) ∧
    (visit code s d).refused = (d.send && !next.canSend) ∧
    (visit code s d).readRefused = (d.recv && !s.canRead) := by
  subst code
  rcases d with ⟨rx, tx⟩
  rcases s with ⟨f, w, q⟩
  cases rx <;> cases tx <;> cases w <;> cases f <;> cases q <;>
    first | exact ⟨rfl,rfl,rfl,rfl⟩ | (rename_i n m; cases n <;> cases m <;> exact ⟨rfl,rfl,rfl,rfl⟩)

def remaining (code : Code) (s : Supply) (ds : List Demand) :=
  ds.foldl (fun a d => (visit code a d).supply) s

/-- The only capacity that can outlast ordinary demand is one reserved
    write. A single earlier send makes that credit spendable. -/
private def left (s : Supply) (n : Nat) (tx : Bool) :=
  s.width - min n (s.free + (s.idle && tx).toNat)

private theorem left_recv (s : Supply) (n : Nat) (tx : Bool) (h : tx = true → 0 < n) :
    left s.recv n tx = left s (n+1) tx := by
  rcases s with ⟨f, w, q⟩
  cases w <;> cases tx <;> unfold Supply.recv <;>
    split <;> simp [left, Supply.width, Supply.canRead] at * <;> omega

private theorem left_send (s : Supply) (n : Nat) (tx : Bool) :
    left s.send n tx = left s (n+1) true := by
  rcases s with ⟨f, w, q⟩
  cases w <;> cases tx <;> unfold Supply.send <;>
    split <;> simp [left, Supply.width, Supply.canSend] at * <;> omega

private theorem has_send {ds : List Demand} (h : ds.any Demand.send = true) :
    0 < earlierCount ds := by
  induction ds with
  | nil => contradiction
  | cons d ds ih =>
    simp only [List.any_cons, Bool.or_eq_true] at h
    unfold earlierCount Demand.count
    rcases h with yes | later
    · simp [yes]; omega
    · exact Nat.lt_of_lt_of_le (ih later) (Nat.le_add_left _ _)

private theorem remaining_eq (code : Code) (source : code = checked) (ds : List Demand)
    (s : Supply) (n : Nat) :
    left (remaining code s ds) n false =
      left s (earlierCount ds + n) (ds.any Demand.send) := by
  induction ds generalizing s with
  | nil => simp [remaining, earlierCount]
  | cons d ds ih =>
    change left (remaining code (visit code s d).supply ds) n false = _
    rw [ih, (visit_exact code source s d).1]
    have active : ds.any Demand.send = true → 0 < earlierCount ds + n :=
      fun h => Nat.add_pos_left (has_send h) _
    rcases d with ⟨rx, tx⟩
    cases rx <;> cases tx <;>
      simp [earlierCount, Demand.count, left_send, left_recv _ _ _ active,
        left_recv _ (earlierCount ds + n + 1) true (by simp)] <;>
      congr 1 <;> omega

def target (code : Code) (s : Supply) (ds : List Demand) (rx : Bool) :=
  visit code (remaining code s ds) ⟨rx, true⟩

private theorem no_credit (a : Supply) : a.canSend = false ↔ a.width = 0 := by
  rcases a with ⟨f, w, q⟩
  cases w <;> simp [Supply.canSend, Supply.width] <;> omega

/-- A miss needs enough preceding offers to consume all positions. If
    ordinary calls cannot do so alone, an earlier send is necessary too. -/
theorem send_missed_iff (code : Code) (source : code = checked) (ds : List Demand) (rx : Bool) (s : Supply) :
    (target code s ds rx).sent = false ↔
      s.width ≤ earlierCount ds + rx.toNat ∧ (s.width ≤ s.reads ∨ ds.any Demand.send) := by
  rw [target, (visit_exact code source _ _).2.1]
  have eq : (if rx then (remaining code s ds).recv else remaining code s ds).width =
      left s (earlierCount ds + rx.toNat) (ds.any Demand.send) := by
    rw [← remaining_eq code source]
    cases rx
    · simp [left]
    · simpa [show ∀ a, left a 0 false = a.width from fun a => by simp [left]] using
        left_recv (remaining code s ds) 0 false (by simp)
  rw [Bool.true_and, no_credit, eq]
  rcases s with ⟨f, w, q⟩
  cases w <;> cases ds.any Demand.send <;> simp [left, Supply.width, Supply.reads] <;> omega


private theorem unit_prefix (k : Nat) (tx : Bool) :
    earlierCount (List.replicate k ⟨!tx, tx⟩) = k ∧
    ((List.replicate k ⟨!tx, tx⟩).any Demand.send ↔ 0 < k ∧ tx) := by
  induction k with
  | zero => simp [earlierCount]
  | succ k ih =>
    simp only [List.replicate_succ, earlierCount, ih.1, List.any_cons, Bool.or_eq_true, ih.2]
    cases tx <;> simp [Demand.count, Nat.add_comm]

private theorem widths (s : Supply) : s.reads ≤ s.width ∧ s.width ≤ s.reads + 1 := by
  rcases s with ⟨f, w, q⟩
  cases w <;> simp [Supply.reads, Supply.width] <;> omega

/-- Capacities for all requests and for reads alone are exactly what a
    tagged writer can distinguish. Repeating each direction separately
    suffices, even if neither the SQ nor the ordinary pool size is known. -/
theorem observation_iff (code : Code) (source : code = checked) (s t : Supply) :
    (∀ ds rx, (target code s ds rx).sent = (target code t ds rx).sent) ↔
      s.width = t.width ∧ s.reads = t.reads := by
  constructor
  · intro same
    have shots (k : Nat) (tx : Bool) :=
      (send_missed_iff code source (List.replicate k ⟨!tx, tx⟩) false s).symm.trans
        ((iff_of_eq (congrArg (· = false) (same _ _))).trans
        (send_missed_iff code source _ _ t))
    simp only [fun k b => (unit_prefix k b).1, fun k b => (unit_prefix k b).2,
      Bool.toNat_false, Nat.add_zero] at shots
    have hs := shots s.width true
    have ht := shots t.width true
    have hr := shots s.width false
    simp at hs ht hr
    have := widths s
    have := widths t
    omega
  · rintro ⟨a, b⟩ ds rx
    apply Bool.eq_iff_iff.mpr
    simp only [← Bool.not_eq_false, send_missed_iff code source, a, b]
private theorem earlier_bound (ds : List Demand) : earlierCount ds ≤ 2 * ds.length := by
  induction ds with
  | nil => decide
  | cons d ds ih =>
    rcases d with ⟨rx, tx⟩
    cases rx <;> cases tx <;> simp [earlierCount, Demand.count, Nat.mul_succ] <;> omega

theorem all_ready (n : Nat) : earlierCount (List.replicate n ⟨true, true⟩) = 2 * n := by
  induction n with
  | zero => rfl
  | succ n ih => simp [List.replicate_succ, earlierCount, Demand.count, ih, Nat.mul_succ, Nat.add_comm]

/-- Worst-case demand is both directions at every earlier slot. At
    slot zero there is no earlier writer to take a protected credit. -/
theorem slot_miss_iff (code : Code) (source : code = checked) (i : Nat) (s : Supply) :
    (∃ (ds : List Demand) (rx : Bool), ds.length = i ∧ (target code s ds rx).sent = false) ↔
      s.width < 2 * (i + 1) ∧ (s.width ≤ s.reads ∨ 0 < i) := by
  constructor
  · rintro ⟨ds, rx, rfl, miss⟩
    have count := earlier_bound ds
    obtain ⟨short, used⟩ := (send_missed_iff code source ds rx s).1 miss
    constructor
    · cases rx <;> simp only [Bool.toNat_false, Bool.toNat_true, Nat.mul_succ] at * <;> omega
    · exact used.imp_right fun h => by have := has_send h; omega
  · rintro ⟨short, used⟩
    refine ⟨List.replicate i ⟨true, true⟩, true, List.length_replicate .., ?_⟩
    apply (send_missed_iff code source _ _ _).2
    rw [all_ready]
    constructor
    · simp only [Bool.toNat_true]; omega
    · exact used.imp_right fun h => by cases i <;> simp_all [List.replicate_succ]

/-- Each round bounds which preceding offers may be active. The target send stays ready. -/
structure Round where
  supply : Supply
  earlier : List Demand
  ownReceive : Bool

def Round.blocked (r : Round) : Bool :=
  decide (r.supply.width ≤ earlierCount r.earlier + r.ownReceive.toNat ∧
    (r.supply.width ≤ r.supply.reads ∨ r.earlier.any Demand.send))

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

private theorem fits_send {as bs : List Demand} (h : fits as bs) :
    as.any Demand.send → bs.any Demand.send := by
  induction as generalizing bs with
  | nil => simp
  | cons a as ih =>
    cases bs with
    | nil => contradiction
    | cons b bs =>
      obtain ⟨_, tx, rest⟩ := h
      simp only [List.any_cons, Bool.or_eq_true]
      exact Or.imp (by cases ha : a.send <;> cases hb : b.send <;> simp_all) (ih rest)

def Round.Allows (r a : Round) : Prop :=
  a.supply = r.supply ∧ fits a.earlier r.earlier ∧ a.ownReceive.toNat ≤ r.ownReceive.toNat

theorem Round.self (r : Round) : r.Allows r := ⟨rfl, fits_self _, Nat.le_refl _⟩

/-- Width consumed before the tagged write. Count only successful posts. -/
def Round.spent (code : Code) (r : Round) :=
  let rem := remaining code r.supply r.earlier
  r.supply.width - (if r.ownReceive then rem.recv else rem).width

theorem Round.miss {r a : Round} (ok : r.Allows a) (code : Code) (src : code = checked)
    (miss : a.blocked) : r.blocked ∧ a.spent code = r.supply.width := by
  obtain ⟨same, fit, own⟩ := ok
  rw [Round.blocked, decide_eq_true_eq] at miss ⊢
  constructor
  · rw [← same]
    have count := fits_count fit
    exact ⟨by omega, miss.2.imp_right (fits_send fit)⟩
  · have lost := (send_missed_iff code src a.earlier a.ownReceive a.supply).2 miss
    rw [target, (visit_exact code src _ _).2.1, Bool.true_and, no_credit] at lost
    rw [← same]
    simp only [Round.spent]
    rw [lost, Nat.sub_zero]

/-- Silence is permitted independently in every slot. It costs zero
    even in a sweep that has no submission capacity. -/
theorem Round.quiet (r : Round) (code : Code) (src : code = checked) :
    ∃ a, r.Allows a ∧ a.spent code = 0 := by
  refine ⟨⟨r.supply, List.replicate r.earlier.length ⟨false, false⟩, false⟩, ⟨rfl, ?_, Nat.zero_le _⟩, ?_⟩
  · induction r.earlier with
    | nil => trivial
    | cons d ds ih => exact ⟨Nat.zero_le _, Nat.zero_le _, ih⟩
  · have idle (n : Nat) :
        remaining code r.supply (List.replicate n ⟨false,false⟩) = r.supply := by
      induction n with
      | zero => rfl
      | succ n ih =>
        rw [List.replicate_succ]
        change remaining code (visit code r.supply ⟨false,false⟩).supply _ = _
        simpa [(visit_exact code src _ _).1] using ih
    simp [Round.spent, idle]

/-- Each sweep may suppress any subset of the preceding offers, with
    the same physical supply and position of the tagged resident. -/
inductive Schedule : List Round → List Round → Prop where
  | nil : Schedule [] []
  | cons {r a : Round} {rs as} : r.Allows a → Schedule rs as → Schedule (r :: rs) (a :: as)

def cost (code : Code) (rs : List Round) := (rs.map (Round.spent code)).sum

/-- Total possible posts, counted once per sweep. -/
def capacitySum (rs : List Round) := (rs.map fun r => r.supply.width).sum

/-- Some allowed choices prevent the named send from being posted throughout the
    window, with at most `budget` successful admissions to preceding operations. -/
def canMiss (code : Code) (rs : List Round) (budget : Nat) : Prop :=
  ∃ actual, Schedule rs actual ∧ cost code actual ≤ budget ∧
    ∀ a ∈ actual, (target code a.supply a.earlier a.ownReceive).sent = false

private theorem all_miss (code : Code) (src : code = checked) {rs actual : List Round}
    (ok : Schedule rs actual) (lost : ∀ a ∈ actual, a.blocked) :
    cost code actual = capacitySum rs ∧ ∀ r ∈ rs, r.blocked := by
  induction ok with
  | nil => simp [cost, capacitySum]
  | cons head _ ih =>
    obtain ⟨first, rest⟩ := List.forall_mem_cons.1 lost
    obtain ⟨blocked, paid⟩ := Round.miss head code src first
    obtain ⟨total, tail⟩ := ih rest
    exact ⟨by simp [cost, capacitySum, paid] at total ⊢; rw [total],
      List.forall_mem_cons.2 ⟨blocked, tail⟩⟩

/-- Sharp for independently selectable readiness in each round and at most the given
    total competing admissions. Taking every permitted offer attains the losing trace. -/
theorem window_miss_iff (code : Code) (source : code = checked) (rs : List Round) (budget : Nat) :
    canMiss code rs budget ↔ capacitySum rs ≤ budget ∧ ∀ r ∈ rs, r.blocked := by
  have miss (a : Round) :
      (target code a.supply a.earlier a.ownReceive).sent = false ↔ a.blocked := by
    rw [send_missed_iff code source, Round.blocked, decide_eq_true_eq]
  simp only [canMiss, miss]
  constructor
  · rintro ⟨as, ok, paid, lost⟩
    obtain ⟨total, blocked⟩ := all_miss code source ok lost
    exact ⟨total ▸ paid, blocked⟩
  · rintro ⟨total, blocked⟩
    have ok : Schedule rs rs := by
      clear total blocked
      induction rs with
      | nil => exact .nil
      | cons r rs ih => exact .cons r.self ih
    exact ⟨rs, ok, by rw [(all_miss code source ok blocked).1]; exact total, blocked⟩

/-- A single ready receive can consume the only SQ position on every
    sweep, even when the writer has its own context. -/
theorem one_resident (turns : Nat) :
    canMiss checked (List.replicate turns ⟨⟨1, true, 1⟩, [], true⟩) turns := by
  apply (window_miss_iff _ rfl _ _).2
  constructor
  · induction turns with
    | zero => decide
    | succ n ih => simp [capacitySum, List.replicate_succ, Supply.width] at ih ⊢; omega
  · intro r mem
    have eq := List.eq_of_mem_replicate mem
    subst r
    decide

end Urex.Receipt.Pump.Admission
