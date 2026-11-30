/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Turns

namespace Urex.Receipt.Pump

inductive Atom where
  | noOwner | stale | live | pending | stopping | inputEnd | drained | multiple | noLoans
  | reading | queued | host | outputEnd | outputDone | emptyQueue | decoded | notBlocked | failed
  deriving DecidableEq

inductive Guard where
  | read (a : Atom) | neg (g : Guard) | both (a b : Guard) | either (a b : Guard)
  deriving DecidableEq

inductive Action where
  | decode | recv | send | shutdown | abort | progress | markOutput | endNotice
  deriving DecidableEq, Repr

inductive Code where
  | done | act (a : Action) (tail : Code) | branch (g : Guard) (yes no : Code)
  deriving DecidableEq

structure Semantics (σ : Type) where
  observe : σ → Atom → Bool
  call : σ → Action → σ

def Guard.evalM [Monad m] (read : Atom → m Bool) : Guard → m Bool
  | .read a => read a
  | .neg g => return !(← g.evalM read)
  | .both a b => do if ← a.evalM read then b.evalM read else return false
  | .either a b => do if ← a.evalM read then return true else b.evalM read

abbrev Guard.eval (read : Atom → Bool) (g : Guard) : Bool := g.evalM (m := Id) read

def run (ops : Semantics σ) (s : σ) : Code → σ × List Action
  | .done => (s,[])
  | .act a tail => let next := run ops (ops.call s a) tail; (next.1,a :: next.2)
  | .branch g yes no => if g.eval (ops.observe s) then run ops s yes else run ops s no

open Urex.Receipt.Pump.Guard Code
def recvGuard := both (both (both (neg (read .inputEnd)) (read .drained))
  (either (read .multiple) (read .noLoans))) (neg (read .reading))
def sendGuard := both (read .queued) (neg (read .host))
def endGuard := both (both (both (both (read .outputEnd) (neg (read .outputDone))) (read .emptyQueue))
  (read .live)) (neg (read .stopping))

/-- An error aborts this connection's turn. SQ pressure continues with the
    next enabled direction. Re-read every guard after each effectful call. -/
def attempt (a : Action) (next : Code) : Code :=
  act a (branch (read .notBlocked)
    (act .progress (branch (read .failed) (act .abort done) next)) next)

def checked : Code :=
  let finish := branch endGuard
    (act .shutdown (branch (read .failed) (act .abort (act .progress done))
      (act .markOutput (act .endNotice (act .progress done))))) done
  let send := branch sendGuard (attempt .send finish) finish
  let receive := branch recvGuard (attempt .recv send) send
  let resume := branch (either (neg (read .live)) (read .stopping)) done receive
  branch (either (either (read .noOwner) (read .stale)) (neg (read .live))) done
    (branch (read .pending) done (act .decode (branch (read .decoded) (act .progress resume) resume)))

theorem refused_continues (ops : Semantics σ) (s : σ) (a : Action) (next : Code)
    (blocked : ops.observe (ops.call s a) .notBlocked = false) :
    run ops s (attempt a next) =
      let later := run ops (ops.call s a) next; (later.1,a :: later.2) := by
  simp [attempt,run,Guard.eval,Guard.evalM,blocked]

theorem fault_leaves_turn (ops : Semantics σ) (s : σ) (a : Action) (next : Code)
    (passed : ops.observe (ops.call s a) .notBlocked = true)
    (failed : ops.observe (ops.call (ops.call s a) .progress) .failed = true) :
    (run ops s (attempt a next)).2 = [a,.progress,.abort] := by simp [attempt,run,Guard.eval,Guard.evalM,passed,failed]

/-- The concrete lowering reads these observations on demand. A stopped owner
    may decode and update progress, then cannot start either host operation. -/
theorem post_decode_stop (ops : Semantics σ) (s : σ)
    (own : ops.observe s .noOwner = false) (valid : ops.observe s .stale = false)
    (live : ops.observe s .live = true) (ready : ops.observe s .pending = false)
    (stopped : ∀ t, t = ops.call s .decode ∨ t = ops.call (ops.call s .decode) .progress →
      ops.observe t .stopping = true) :
    (run ops s checked).2 = if ops.observe (ops.call s .decode) .decoded then [.decode,.progress] else [.decode] := by
  have one := stopped _ (Or.inl rfl)
  have two := stopped _ (Or.inr rfl)
  cases decoded : ops.observe (ops.call s .decode) .decoded <;>
    simp [checked,run,Guard.eval,Guard.evalM,Bind.bind,Pure.pure,own,valid,live,ready,decoded,one,two]

/-- A connected endpoint has both directions ready and both submissions
    encounter SQ pressure. The pending output must receive its turn. -/
def pressureTrace (c : Code) : List Action :=
  let ops : Semantics Unit := ⟨fun _ a => match a with
    | .live | .drained | .multiple | .queued | .failed => true
    | _ => false, fun s _ => s⟩
  (run ops () c).2

theorem send_after_recv_pressure : pressureTrace checked = [.decode,.recv,.send] := by decide

/-- Completing an empty send publishes its receipt synchronously. The callback
    requests shutdown with the output queue empty and graceful end pending. -/
def receiptStopTrace (c : Code) : List Action :=
  let ops : Semantics Bool := ⟨fun stopped a => match a with
    | .live | .outputEnd | .notBlocked => true
    | .emptyQueue | .stopping => stopped
    | .queued => !stopped
    | _ => false, fun stopped a => stopped || a == .send⟩
  (run ops false c).2

end Urex.Receipt.Pump
