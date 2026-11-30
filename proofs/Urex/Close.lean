/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Owner

namespace Urex.Receipt.Close

inductive Kind where | recv | send | connect | cancel | other deriving DecidableEq, Repr
structure Route where
  fd : Int
  kind : Kind
  deriving DecidableEq

def target (k : Kind) : Bool := k == .recv || k == .send || k == .connect

def holds (fd : Int) (r : Route) := r.fd == fd && (r.kind == .cancel || target r.kind)

/-- An assignment to hasTargets replaces its previous value. Each invocation
    receives the live route observed at that iteration of the owner scan. -/
structure Scan where
  cancelSeen : Bool
  targetSeen : Bool
  targetKinds : List Kind

def visit (p : Scan) (fd : Int) (seen : Bool) (r : Route) : Bool :=
  if r.kind == .cancel && r.fd == fd then p.cancelSeen
  else if r.fd == fd && p.targetKinds.contains r.kind then p.targetSeen
  else seen

def permits (p : Scan) (closing : Bool) (fd : Int) (rows : List Route) :=
  closing && !(rows.foldl (visit p fd) false)

def checked : Scan := ⟨true,true,[.recv,.send,.connect]⟩

theorem visit_refines (fd : Int) (seen : Bool) (r : Route) :
    visit checked fd seen r = (seen || holds fd r) := by
  cases r with
  | mk f k =>
    cases k <;> cases seen <;> by_cases eq : f = fd <;> simp [visit,checked,holds,target,eq]

theorem scan_refines (fd : Int) (seen : Bool) (rows : List Route) :
    rows.foldl (visit checked fd) seen = (seen || rows.any (holds fd)) := by
  induction rows generalizing seen with
  | nil => simp
  | cons r rows ih => simp [ih,visit_refines,Bool.or_assoc]

theorem close_iff (closing : Bool) (fd : Int) (rows : List Route) :
    permits checked closing fd rows = true ↔ closing = true ∧ ∀ r ∈ rows, holds fd r = false := by
  simp [permits,scan_refines]

/-- A submitted cancel may be visited later in this scan or at the next turn.
    Its target has already been observed and is retained until a separate CQE. -/
theorem after_target (fd : Int) (r : Route) (matching : holds fd r = true) (pre post : List Route) :
    permits checked true fd (pre ++ r::post) = false := by
  simp [permits,scan_refines,visit_refines,matching]

def cancelOnly (p : Scan) := permits p true 7 [⟨7,.cancel⟩]
theorem pending_cancel_blocks : cancelOnly checked = false := by decide
theorem dropped_cancel_closes : cancelOnly {checked with cancelSeen := false} = true := by decide

/-- Tokens and kernel extension identities are distinct values. The actual Go
    routes store zero for an absent peer and nil for an absent extension. -/
structure Entry where
  route : Route
  peer : Nat
  retired : Option Nat
  deriving DecidableEq

abbrev Table := Nat → Option Entry

def request (table : Table) (tok ctl : Nat) (x : Entry) : Table :=
  if x.peer != 0 then table
  else Ledger.change (Ledger.change table tok (some {x with peer := ctl})) ctl
    (some ⟨⟨x.route.fd,.cancel⟩,tok,none⟩)

structure PeerTest where
  kind : Bool
  reciprocal : Bool

def checkPeer (p : PeerTest) (control : Entry) (tok : Nat) : Bool :=
  (!p.kind || control.route.kind == .cancel) && (!p.reciprocal || control.peer == tok)

def exactPeer : PeerTest := ⟨true,true⟩

structure Retired where
  table : Table
  recycle : List Nat

/-- Remove the terminal row before settling its extension. A control
    returns its previously saved target before its own extension. -/
def releaseExt (p : PeerTest) (remaining : Table) (r : Entry) (tok ext : Nat) : Retired :=
  if r.peer != 0 && r.route.kind != .cancel then
    match remaining r.peer with
    | some ctl => if checkPeer p ctl tok then
        ⟨Ledger.change remaining r.peer (some {ctl with retired := some ext}),r.retired.toList⟩
      else ⟨remaining,r.retired.toList ++ [ext]⟩
    | none => ⟨remaining,r.retired.toList ++ [ext]⟩
  else ⟨remaining,r.retired.toList ++ [ext]⟩

def dispatch (p : PeerTest) (table : Table) (tok ext : Nat) : Retired :=
  match table tok with
  | none => ⟨table,[ext]⟩
  | some route => releaseExt p (Ledger.change table tok none) route tok ext

theorem paired (table : Table) (fd : Int) (t c : Nat) (different : t ≠ c) :
    let table' := request table t c ⟨⟨fd,.send⟩,0,none⟩
    table' t = some ⟨⟨fd,.send⟩,c,none⟩ ∧ table' c = some ⟨⟨fd,.cancel⟩,t,none⟩ := by
  simp [request,Ledger.change,different]

theorem target_first (table : Table) (fd : Int) (t c ext ctlExt : Nat) (ne : t ≠ c) (nz : c ≠ 0) :
    let active := request table t c ⟨⟨fd,.send⟩,0,none⟩
    let first := dispatch exactPeer active t ext
    let last := dispatch exactPeer first.table c ctlExt
    first.table t = none ∧ first.table c = some ⟨⟨fd,.cancel⟩,t,some ext⟩ ∧
      first.recycle = [] ∧ last.table t = none ∧ last.table c = none ∧ last.recycle = [ext,ctlExt] := by
  simp [dispatch,releaseExt,request,Ledger.change,checkPeer,exactPeer,ne,Ne.symm ne,nz]

theorem control_first (table : Table) (fd : Int) (t c ext ctlExt : Nat) (ne : t ≠ c) :
    let active := request table t c ⟨⟨fd,.send⟩,0,none⟩
    let first := dispatch exactPeer active c ctlExt
    let last := dispatch exactPeer first.table t ext
    first.table t = some ⟨⟨fd,.send⟩,c,none⟩ ∧ first.table c = none ∧
      first.recycle = [ctlExt] ∧ last.table t = none ∧ last.table c = none ∧ last.recycle = [ext] := by
  by_cases nz : c = 0
  · subst c; simp [dispatch,releaseExt,request,Ledger.change,ne,Ne.symm ne]
  · simp [dispatch,releaseExt,request,Ledger.change,ne,Ne.symm ne,nz]

theorem reused_control (table : Table) (fd : Int) (t c ext : Nat) (other : Entry)
    (atPeer : table c = some other) (unrelated : other.route.kind ≠ .cancel ∨ other.peer ≠ t) :
    let doneNow := releaseExt exactPeer table ⟨⟨fd,.send⟩,c,none⟩ t ext
    doneNow.table = table ∧ doneNow.recycle = [ext] := by
  rcases unrelated with h | h <;> by_cases zero : c = 0 <;> simp [releaseExt,exactPeer,checkPeer,zero,atPeer,h]

def keepsForeign (p : PeerTest) : Bool :=
  let other := ⟨⟨8,.cancel⟩,9,none⟩
  let table := Ledger.change (fun _ => none) 2 (some other)
  let doneNow := releaseExt p table ⟨⟨7,.send⟩,2,none⟩ 1 42
  doneNow.table 2 == some other && doneNow.recycle == [42]

theorem unrelated_peer_preserved : keepsForeign exactPeer = true := by decide
theorem unchecked_peer_fails : keepsForeign ⟨true,false⟩ = false := by decide

end Urex.Receipt.Close
