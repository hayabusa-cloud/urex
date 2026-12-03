/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Framed

namespace Urex.Residency
open Receipt

inductive Life where | vacant | reserved | live | stopped | settled
  deriving DecidableEq, Repr

inductive Event where | reserve | publish | stop | settle
  deriving DecidableEq, Repr

def step : Life → Event → Life
  | .vacant, .reserve => .reserved
  | .reserved, .publish => .live
  | .reserved, .stop | .live, .stop => .stopped
  | .stopped, .settle => .settled
  | phase, _ => phase

/-- A free head whose increment wraps is removed permanently. Its Go fields
    then read vacant and zero, just as they did before its very first use. -/
inductive Slot where
  | available (generation : UInt64)
  | active (generation : UInt64) (life : Life)
  | exhausted
  deriving DecidableEq, Repr

def Slot.resident : Slot → Resident
  | .available g => ⟨g,false⟩
  | .active g phase => ⟨g,phase != .vacant⟩
  | .exhausted => ⟨0,false⟩

def endpoint (owner i : Nat) (s : Slot) : Option Endpoint :=
  if s.resident.occupied && s.resident.generation != 0 then
    some ⟨some owner,i,s.resident.generation⟩ else none

theorem unique_at (owner i : Nat) (s : Slot) {a b : Endpoint}
    (left : endpoint owner i s = some a) (right : endpoint owner i s = some b) : a = b :=
  Option.some.inj (left.symm.trans right)

/-- A generation alone fails to distinguish an occupied slot from its next
    free cut. This natural-number measure also orders all cuts after wrap. -/
def rank : Slot → Nat
  | .active g _ => 2*g.toNat
  | .available g => 2*g.toNat+1
  | .exhausted => 2*UInt64.size

theorem fresh_successor (g : UInt64) (fresh : g+1 ≠ 0) : (g+1).toNat = g.toNat+1 := by
  have bound := g.toNat_lt_size
  change g.toNat < 18446744073709551616 at bound
  have value : (g+1).toNat = (g.toNat+1) % 18446744073709551616 := UInt64.toNat_add g 1
  by_cases fits : g.toNat+1 < 18446744073709551616
  · exact value.trans (Nat.mod_eq_of_lt fits)
  · have top : g.toNat+1 = 18446744073709551616 := by omega
    rw [top,Nat.mod_self] at value
    exact False.elim (fresh (UInt64.toNat_inj.mp value))

/-- Projection of resident transitions onto a single numeric slot. Operations
    on another resident stutter. Releasing a settled slot has a separate
    claim and callback gate; monotonicity holds even if those premises are erased. -/
inductive Change : Slot → Slot → Prop where
  | same (s) : Change s s
  | reserve (g : UInt64) (fresh : g+1 ≠ 0) :
      Change (.available g) (.active (g+1) (step .vacant .reserve))
  | wrap (g : UInt64) (zero : g+1 = 0) : Change (.available g) .exhausted
  | advance (g phase event) : Change (.active g phase) (.active g (step phase event))
  | release (g) : Change (.active g .settled) (.available g)

inductive Later : Slot → Slot → Prop where
  | refl (s) : Later s s
  | next {s t u} (prior : Later s t) (change : Change t u) : Later s u

theorem Change.monotone {s t} (action : Change s t) : rank s ≤ rank t := by
  cases action with
  | same => exact Nat.le_refl _
  | reserve g fresh => simp [rank,fresh_successor g fresh]; omega
  | wrap g _ =>
    have bound := g.toNat_lt_size
    change 2*g.toNat+1 ≤ 2*UInt64.size
    omega
  | advance => exact Nat.le_refl _
  | release => simp [rank]

theorem Later.monotone (h : Later s t) : rank s ≤ rank t := by
  induction h with
  | refl => exact Nat.le_refl _
  | next _ action prior => exact Nat.le_trans prior action.monotone

private theorem observed_rank (s : Slot) (occupied : s.resident.occupied = true) :
    rank s = 2*s.resident.generation.toNat := by
  cases s <;> simp_all [Slot.resident,rank]

/-- No later incarnation can validate the old stamp, even after later valid
    returns, a failed initialization, arbitrary sibling operations or wrap. -/
theorem revoked_forever {old : UInt64} {current : Slot} (later : Later (.available old) current) :
    ¬ (current.resident.occupied = true ∧ current.resident.generation = old) := by
  rintro ⟨occupied,gen⟩
  have bound := later.monotone
  rw [observed_rank current occupied,gen] at bound
  change 2*old.toNat+1 ≤ 2*old.toNat at bound
  omega

/-- A missing resident blocks the receipt even if the framed connection and
    record arrays still carry old data or already contain a payable successor. -/
theorem stale_receipt {h : Handle} {w : Heap} {f owner : Nat} {current : Slot}
    (provider : h.provider = some f) (policy : (w.providers f).policy = some owner)
    (cell : (w.residents owner)[h.endpoint.slot]? = some current.resident)
    (later : Later (.available h.endpoint.generation) current) :
    matching w h = none := by
  have no := revoked_forever later
  cases conn : (w.providers f).connections[h.endpoint.slot]? with
  | none => simp [matching,provider,policy,conn]
  | some c =>
    cases rec : c.records[h.slot]? with
    | none => simp [matching,provider,policy,conn,rec]
    | some r =>
      by_cases occupied : current.resident.occupied = true
      · have different : current.resident.generation ≠ h.endpoint.generation := fun eq => no ⟨occupied,eq⟩
        simp [matching,provider,policy,conn,cell,rec,different]
      · simp [matching,provider,policy,conn,cell,rec,Bool.eq_false_iff.mpr occupied]

theorem stale_return (p : Program) (shape : Shaped l w) (issued : Issued l h)
    (provider : h.provider = some f) (policy : (w.providers f).policy = some owner)
    (cell : (w.residents owner)[h.endpoint.slot]? = some current.resident)
    (later : Later (.available h.endpoint.generation) current) :
    (lookupGo w h).map (observeWith p.step h) = .ok ⟨none,.closed,none⟩ := by
  rw [lookup_refines shape issued,stale_receipt provider policy cell later]
  rfl

private theorem zero_counts (f : Nat → Int) (nonnegative : ∀ i, 0 ≤ f i) (n : Nat) :
    Ledger.sum f n = 0 ↔ ∀ i, i < n → f i = 0 := by
  have lower (m : Nat) : 0 ≤ Ledger.sum f m := by
    induction m with
    | zero => exact Int.le_refl 0
    | succ m ih => exact Int.add_nonneg ih (nonnegative m)
  induction n with
  | zero => simp [Ledger.sum]
  | succ n ih =>
    simp only [Ledger.sum]
    constructor
    · intro eq i hi
      have h := lower n
      have nn := nonnegative n
      by_cases same : i = n
      · subst i; omega
      · exact ih.mp (by omega) i (by omega)
    · intro h
      rw [ih.mpr (fun i hi => h i (by omega)),h n (by omega)]; decide

/-- The Go resident counter includes even external tickets with a zero
    resource vector. Coverage depends on physical bookings of either class. -/
theorem no_claims_iff (s : Ledger.State) (balanced : Ledger.Balanced s) (slot : Nat) :
    s.claims slot = 0 ↔
      ∀ i, i < s.bound → (s.cells i).live = true → (s.cells i).endpoint.slot ≠ slot := by
  rw [balanced.claims]
  have nn (i : Nat) : 0 ≤ Ledger.count (s.cells i) slot := by unfold Ledger.count; split <;> decide
  rw [zero_counts _ nn]
  constructor
  · intro zero i bound live eq
    have h := zero i bound
    simp [Ledger.count,live,eq] at h
  · intro absent i bound
    cases live : (s.cells i).live with
    | false => simp [Ledger.count,live]
    | true => simp [Ledger.count,live,absent i bound live]

theorem held_pins (s : Ledger.State) (balanced : Ledger.Balanced s)
    (held : Ledger.Held t s) (slot : Nat) (whereAt : (s.cells t.slot.toNat).endpoint.slot = slot) :
    (∀ queued busy, Framed.tryRetire true queued (s.claims slot) busy ≠ .release) ∧
    (∀ depth, Framed.finishQueued true depth (s.claims slot) = false) := by
  have valid := (Ledger.held_facts held).2
  have nz : s.claims slot ≠ 0 := fun eq =>
    ((no_claims_iff s balanced slot).mp eq t.slot.toNat valid.2.2.1 valid.2.2.2.1) whereAt
  constructor
  · intro queued busy; simp [Framed.tryRetire,nz]
  · intro depth; simp [Framed.finishQueued,nz]

namespace Admission

/-- Observe repeated policy admissions in one direction. Each success keeps
    its permit. Filters, initialization and admission rules all succeed. -/
structure Program where
  denies : Nat → Nat → Bool → Bool
  advance : UInt64 → UInt64
  keepsWrapped : Bool

structure State where
  used : Nat
  free : List UInt64

def checked : Program := ⟨fun used limit free => decide (limit ≤ used) || !free, (· + 1), false⟩

def attempt (p : Program) (limit : Nat) (s : State) : Bool × State :=
  if p.denies s.used limit (!s.free.isEmpty) then (false, s) else
    match s.free with
    | [] => (false, s)
    | g :: rest =>
      if p.advance g = 0 then (false, if p.keepsWrapped then s else ⟨s.used, rest⟩)
      else (true, ⟨s.used + 1, rest⟩)

def observe (p : Program) (limit : Nat) (s : State) : Nat → List Bool
  | 0 => []
  | n + 1 =>
    let (ok, t) := attempt p limit s
    ok :: observe p limit t n

def capacity (room : Nat) (free : List UInt64) (n : Nat) : Nat :=
  min room ((free.take n).countP fun g => decide (g + 1 ≠ 0))

/-- A wrapped generation consumes one attempt and one slot, even when a
    subsequent slot can be issued. A full directional quota consumes neither. -/
theorem successes (limit : Nat) (s : State) (n : Nat) :
    (observe checked limit s n).count true = capacity (limit - s.used) s.free n := by
  induction n generalizing s with
  | zero => simp [observe, capacity]
  | succ n ih =>
    obtain ⟨used, free⟩ := s
    simp only [checked] at ih
    cases free with
    | nil => simp [observe, attempt, checked, ih, capacity]
    | cons g tail =>
      by_cases full : limit ≤ used
      · simp [observe, attempt, checked, full, ih, capacity, Nat.sub_eq_zero_of_le full]
      · by_cases wrap : g + 1 = 0
        · simp [observe, attempt, checked, full, wrap, ih, capacity]
        · simp [observe, attempt, checked, full, wrap, ih, capacity]
          omega

theorem take_observe (p : Program) (limit : Nat) (s : State) {k n : Nat} (within : k ≤ n) :
    (observe p limit s n).take k = observe p limit s k := by
  induction k generalizing n s with
  | zero => simp [observe]
  | succ k ih =>
    cases n with
    | zero => omega
    | succ n => simp [observe, ih _ (Nat.le_of_succ_le_succ within)]

private theorem bools_of_counts (xs ys : List Bool) (size : xs.length = ys.length)
    (counts : ∀ k ≤ xs.length, (xs.take k).count true = (ys.take k).count true) : xs = ys := by
  induction xs generalizing ys with
  | nil => simpa using size.symm
  | cons x xs ih =>
    cases ys with
    | nil => simp at size
    | cons y ys =>
      have head := counts 1 (by simp)
      have same : x = y := by cases x <;> cases y <;> simp_all
      subst y
      congr 1
      apply ih _ (by simpa using size)
      intro k hk
      have h := counts (k+1) (by simpa using hk)
      cases x <;> simpa [List.count_cons] using h

private theorem observed_length (p : Program) (limit : Nat) (s : State) (n : Nat) :
    (observe p limit s n).length = n := by
  induction n generalizing s with
  | zero => rfl
  | succ n ih => simp [observe, ih]

/-- Exact observational equivalence for a caller that sees each admission
    result. Checking totals at the end alone would lose the order of refusals. -/
theorem same_results_iff (l r : Nat) (a b : State) (n : Nat) :
    observe checked l a n = observe checked r b n ↔
    ∀ k ≤ n, capacity (l - a.used) a.free k = capacity (r - b.used) b.free k := by
  constructor
  · intro eq k hk
    have h := congrArg (fun xs : List Bool => (xs.take k).count true) eq
    simpa only [take_observe _ _ _ hk, successes] using h
  · intro counts
    apply bools_of_counts _ _ (by simp only [observed_length])
    intro k hk
    rw [observed_length] at hk
    simpa only [take_observe _ _ _ hk, successes] using counts k hk

/-- Trying as many times as the longer free list also decides equivalence
    for arbitrarily many later attempts, including permanently full policies. -/
theorem finite_observation (l r : Nat) (a b : State) :
    let bound := max a.free.length b.free.length
    (∀ n, observe checked l a n = observe checked r b n) ↔
      observe checked l a bound = observe checked r b bound := by
  dsimp only
  refine ⟨fun h => h _, fun eq n => (same_results_iff ..).2 ?_⟩
  have prefixCounts := (same_results_iff ..).1 eq
  intro k _
  let m := max a.free.length b.free.length
  by_cases within : k ≤ m
  · exact prefixCounts k within
  · have ha : a.free.length ≤ m := Nat.le_max_left ..
    have hb : b.free.length ≤ m := Nat.le_max_right ..
    have last := prefixCounts m (Nat.le_refl m)
    simpa only [capacity, List.take_of_length_le ha, List.take_of_length_le hb,
      List.take_of_length_le (show a.free.length ≤ k by omega),
      List.take_of_length_le (show b.free.length ≤ k by omega)] using last

/-- Returning a healthy last slot can turn refusal into success. Returning
    an exhausted slot ahead of a spare can delay the same success by one call. -/
theorem callback_examples :
    observe checked 1 ⟨0, []⟩ 1 = [false] ∧
    observe checked 1 ⟨0, [0]⟩ 2 = [true, false] ∧
    observe checked 1 ⟨0, [(-1 : UInt64), 0]⟩ 2 = [false, true] := by decide

end Admission

end Urex.Residency
