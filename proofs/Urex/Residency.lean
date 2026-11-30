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

end Urex.Residency
