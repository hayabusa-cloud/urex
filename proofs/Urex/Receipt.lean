/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.Receipt

inductive Phase where | vacant | draft | sealed | queued | receipt
  deriving DecidableEq, Repr

def Phase.number : Phase → Nat
  | .vacant => 0 | .draft => 1 | .sealed => 2 | .queued => 3 | .receipt => 4

structure Endpoint where
  owner : Option Nat
  slot : Nat
  generation : UInt64
  deriving DecidableEq, Repr

structure Handle where
  provider : Option Nat
  endpoint : Endpoint
  slot : Nat
  generation : UInt64
  deriving DecidableEq, Repr

/-- Error identities and byte counts pass through Observe without conversion. -/
structure SendResult where
  done : Bool
  released : Bool
  written : Int
  error : Option Nat
  deriving DecidableEq, Repr

structure Reservation where
  owner : Option Nat
  slot : Int
  generation : UInt64

/-- The committed length counts payload bytes. The offset also counts the compact header. -/
structure FrameCursor where
  length : Nat
  offset : Nat
  deriving DecidableEq

structure Record where
  generation : UInt64
  phase : Phase
  result : SendResult
  next : Int
  charge : Reservation
  host : Bool
  cursor : FrameCursor

structure Conn where
  endpoint : Endpoint
  records : Array Record
  freeHead : Int

structure Provider where
  policy : Option Nat
  connections : Array Conn

structure Resident where
  generation : UInt64
  occupied : Bool

structure Heap where
  providers : Nat → Provider
  residents : Nat → Array Resident

/-- Provisioning fixes both lengths across reuse of a resident or record slot. -/
structure Layout where
  residents : Nat → Nat
  records : Nat → Nat

structure Shaped (l : Layout) (w : Heap) : Prop where
  connections : ∀ f, (w.providers f).connections.size = l.residents f
  residents : ∀ f p, (w.providers f).policy = some p → (w.residents p).size = l.residents f
  records : ∀ (f i : Nat) (c : Conn), (w.providers f).connections[i]? = some c → c.records.size = l.records f

def Issued (l : Layout) (h : Handle) : Prop :=
  ∀ f, h.provider = some f → h.endpoint.slot < l.residents f ∧ h.slot < l.records f

theorem issued_at {f : Nat} {e : Endpoint} {c : Conn} (shape : Shaped l w) (atConn : (w.providers f).connections[e.slot]? = some c)
    (slot : Fin c.records.size) (generation : UInt64) :
    Issued l ⟨some f, e, slot.val, generation⟩ := by
  intro g hg
  cases hg
  have inRange : e.slot < (w.providers f).connections.size := by
    by_cases h : e.slot < (w.providers f).connections.size
    · exact h
    · simp [h] at atConn
  exact ⟨shape.connections f ▸ inRange, shape.records f _ _ atConn ▸ slot.isLt⟩

inductive Fault where | connections | residents | records
  deriving DecidableEq, Repr

def index (atFault : Fault) (items : Array α) (i : Nat) : Except Fault α :=
  match items[i]? with
  | some v => .ok v
  | none => .error atFault

/-- Read order of the common identity checks in Draft.lookup and Receipt.Observe.
    A missing pointer and a Go slice-bounds fault have different outcomes. -/
def lookupGo (w : Heap) (h : Handle) : Except Fault (Option Record) := do
  let some f := h.provider | return none
  let some p := (w.providers f).policy | return none
  if h.endpoint.owner != some p || h.endpoint.generation == 0 then return none
  let c ← index .connections (w.providers f).connections h.endpoint.slot
  if c.endpoint != h.endpoint then return none
  let s ← index .residents (w.residents p) h.endpoint.slot
  if s.generation != h.endpoint.generation || !s.occupied then return none
  let r ← index .records c.records h.slot
  if r.generation != h.generation then return none
  return some r

/-- Specification at one owner cut. Select the three named slots and require
    every identity to agree, independently of the order of the concrete reads. -/
def matching (w : Heap) (h : Handle) : Option Record := do
  let f ← h.provider
  let p ← (w.providers f).policy
  let c ← (w.providers f).connections[h.endpoint.slot]?
  let s ← (w.residents p)[h.endpoint.slot]?
  let r ← c.records[h.slot]?
  if h.endpoint.owner == some p && h.endpoint.generation != 0 && c.endpoint == h.endpoint &&
      s.generation == h.endpoint.generation && s.occupied && r.generation == h.generation then
    return r
  none

theorem lookup_refines (shape : Shaped l w) (issued : Issued l h) :
    lookupGo w h = .ok (matching w h) := by
  cases owner : h.provider with
  | none => simp [lookupGo, matching, owner]; rfl
  | some f =>
    cases binding : (w.providers f).policy with
    | none => simp [lookupGo, matching, owner, binding]; rfl
    | some p =>
      obtain ⟨hi, hj⟩ := issued f owner
      have ic : h.endpoint.slot < (w.providers f).connections.size := by simpa [shape.connections] using hi
      have ip : h.endpoint.slot < (w.residents p).size := by simpa [shape.residents f p binding] using hi
      let c := (w.providers f).connections[h.endpoint.slot]'ic
      let s := (w.residents p)[h.endpoint.slot]'ip
      have hc : (w.providers f).connections[h.endpoint.slot]? = some c := by simp [c,ic]
      have hs : (w.residents p)[h.endpoint.slot]? = some s := by simp [s,ip]
      have ir : h.slot < c.records.size := by simpa [shape.records f _ _ hc] using hj
      let r := c.records[h.slot]'ir
      have hr : c.records[h.slot]? = some r := by simp [r,ir]
      simp only [lookupGo, matching, owner, binding, index, hc, hs, hr,
        Option.bind_some, pure, Except.bind, Bind.bind, Except.pure]
      cases op : (h.endpoint.owner == some p) <;> cases zero : (h.endpoint.generation == 0) <;>
        cases ep : (c.endpoint == h.endpoint) <;> cases gen : (s.generation == h.endpoint.generation) <;>
        cases live : s.occupied <;> cases recGen : (r.generation == h.generation) <;>
        simp [op, zero, ep, gen, recGen, bne]

inductive Guard where
  | done | released | neg (g : Guard) | either (a b : Guard) | both (a b : Guard)
  deriving Repr

def Guard.eval (done released : Bool) : Guard → Bool
  | .done => done | .released => released
  | .neg g => !(g.eval done released)
  | .either a b => a.eval done released || b.eval done released
  | .both a b => a.eval done released && b.eval done released

inductive Reply where | closed | pending | success
  deriving DecidableEq, Repr

structure Decision where
  observable : Bool
  reply : Reply
  reclaim : Bool
  deriving DecidableEq, Repr

/-- The verifier extracts these operands and checks the surrounding Go statements. -/
structure Program where
  observeFrom : Phase
  returnPhase : Phase
  refuse : Guard
  callsReclaim : Bool

def Program.step (p : Program) (phase : Phase) (done released : Bool) : Decision :=
  let visible := decide (p.observeFrom.number ≤ phase.number)
  if phase = p.returnPhase then
    if p.refuse.eval done released then ⟨visible, .pending, false⟩
    else ⟨visible, .success, p.callsReclaim⟩
  else ⟨visible, if visible then .pending else .closed, false⟩

def contract (phase : Phase) (done released : Bool) : Decision :=
  match phase with
  | .vacant | .draft | .sealed => ⟨false, .closed, false⟩
  | .queued => ⟨true, .pending, false⟩
  | .receipt =>
    if done && released then ⟨true, .success, true⟩ else ⟨true, .pending, false⟩

def Certified (p : Program) := ∀ ph d r, p.step ph d r = contract ph d r

structure Observation where
  observed : Option SendResult
  returned : Reply
  reclaim : Option Handle
  deriving DecidableEq, Repr

def observeWith (step : Phase → Bool → Bool → Decision) (h : Handle) :
    Option Record → Observation
  | none => ⟨none, .closed, none⟩
  | some r =>
    let d := step r.phase r.result.done r.result.released
    ⟨if d.observable then some r.result else none, d.reply, if d.reclaim then some h else none⟩

/-- Observe and Return queried against the same entry heap. A successful Return
    calls the helper on this exact incarnation; its internal actions are separate. -/
theorem methods_refine (p : Program) (valid : Certified p) (shape : Shaped l w)
    (issued : Issued l h) :
    (lookupGo w h).map (observeWith p.step h) =
      .ok (observeWith contract h (matching w h)) := by
  rw [lookup_refines shape issued]
  cases matching w h with
  | none => rfl
  | some r => simp only [Except.map, observeWith, valid r.phase r.result.done r.result.released]

theorem matching_slot {w : Heap} {h : Handle} {r : Record} (found : matching w h = some r) :
    ∃ f c, h.provider = some f ∧ (w.providers f).connections[h.endpoint.slot]? = some c ∧
      c.records[h.slot]? = some r := by
  cases owner : h.provider with
  | none => simp [matching, owner] at found
  | some f =>
    cases binding : (w.providers f).policy with
    | none => simp [matching, owner, binding] at found
    | some p =>
      cases conn : (w.providers f).connections[h.endpoint.slot]? with
      | none => simp [matching, owner, binding, conn] at found
      | some c =>
        cases resident : (w.residents p)[h.endpoint.slot]? with
        | none => simp [matching, owner, binding, conn, resident] at found
        | some s =>
          cases record : c.records[h.slot]? with
          | none => simp [matching, owner, binding, conn, record] at found
          | some old =>
            simp [matching, owner, binding, conn, resident, record] at found
            exact ⟨f, c, rfl, conn, found.2 ▸ record⟩

/-- The overwrite saves the old successor head and generation. Every other
    receipt field in the Go composite literal takes its zero value. -/
def vacateRecord (freeHead : Int) (old : Record) : Record :=
  ⟨old.generation, .vacant, ⟨false, false, 0, none⟩, freeHead, ⟨none, 0, 0⟩, false, ⟨0,0⟩⟩

def vacated (c : Conn) (old : Record) : Record := vacateRecord c.freeHead old

structure ReturnCut where
  connection : Conn
  ticket : Reservation

/-- State at the call to charge.Return on the already-released path, before
    retirement can enter user code. Other callers may first release blocks. -/
def returnCut (c : Conn) (slot : Fin c.records.size) : Option ReturnCut :=
  let old := c.records[slot.val]'slot.isLt
  if old.result.released then
    some ⟨{c with records := c.records.set slot.val (vacated c old) slot.isLt,
                  freeHead := slot.val}, old.charge⟩
  else none

structure Published (p : Program) (h : Handle) (c : Conn) (old : Record) (cut : ReturnCut) : Prop where
  ticket : cut.ticket = old.charge
  endpoint : cut.connection.endpoint = c.endpoint
  head : cut.connection.freeHead = h.slot
  size : cut.connection.records.size = c.records.size
  slot : cut.connection.records[h.slot]? = some (vacated c old)
  others : ∀ j, h.slot ≠ j → cut.connection.records[j]? = c.records[j]?
  aliasClosed : observeWith p.step h (some (vacated c old)) = ⟨none, .closed, none⟩

def ReturnsSavedTicket (p : Program) : Prop :=
  ∀ (w : Heap) (h : Handle) (old : Record), matching w h = some old →
    (p.step old.phase old.result.done old.result.released).reclaim = true →
    ∃ (f : Nat) (c : Conn) (hi : h.slot < c.records.size) (cut : ReturnCut),
      h.provider = some f ∧ (w.providers f).connections[h.endpoint.slot]? = some c ∧
      returnCut c ⟨h.slot, hi⟩ = some cut ∧ Published p h c old cut

theorem selected_return_cut (p : Program) (valid : Certified p) : ReturnsSavedTicket p := by
  intro w h old found reclaim
  obtain ⟨f, c, owner, conn, slot⟩ := matching_slot found
  obtain ⟨hi, read⟩ := Array.getElem?_eq_some_iff.mp slot
  have ready : old.result.released = true := by
    rw [valid] at reclaim
    have releasedOfReclaim (ph : Phase) (done released : Bool) :
        (contract ph done released).reclaim = true → released = true := by
      cases ph <;> cases done <;> cases released <;> decide
    exact releasedOfReclaim _ _ _ reclaim
  let cut : ReturnCut := ⟨{c with records := c.records.set h.slot (vacated c old) hi,
                                  freeHead := h.slot}, old.charge⟩
  refine ⟨f, c, hi, cut, owner, conn, ?_, ?_⟩
  · simp [returnCut, read, ready, cut]
  · refine ⟨rfl, rfl, rfl, Array.size_set hi, Array.getElem?_set_self hi,
      fun _ ne => Array.getElem?_set_ne hi ne, ?_⟩
    simp only [observeWith, vacated, vacateRecord, valid .vacant false false]
    rfl

end Urex.Receipt
