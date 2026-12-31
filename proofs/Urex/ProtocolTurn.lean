/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.ProtocolTurn

/-- Project synchronous callbacks onto one connection. A turn takes an
    eligible slot, runs its nested callbacks, then offers its next wait. -/
inductive Call (W : Type) where
  | skip
  | retire
  | seq (first rest : Call W)
  | turn (ready : Option W → Bool) (body : Call W) (next : Option W)

/-- A stable slot is absent or parked. The log records, newest first,
    whether each returning turn still owned its slot. -/
inductive State (I W : Type) where
  | stable (wait : Option W) (log : List Bool)
  | running (owner : I) (log : List Bool)

variable {I J W : Type}

def finish [DecidableEq I] (owner : I) (next : Option W) : State I W → State I W
  | .stable w log => .stable w (false :: log)
  | .running i log =>
    if i = owner then .stable next (true :: log) else .running i (false :: log)

def run [DecidableEq I] (tag : Nat → I) : Call W → Nat → State I W → State I W
  | .skip, _, s => s
  | .retire, _, .stable _ log | .retire, _, .running _ log => .stable none log
  | .seq p q, d, s => run tag q d (run tag p d s)
  | .turn _ _ _, _, .running i log => .running i log
  | .turn ready body next, d, .stable w log =>
    if ready w then finish (tag d) next (run tag body (d + 1) (.running (tag d) log))
    else .stable w log

/-- Across a callback boundary only the original running pair can survive.
    A replacement must already have parked or finished. -/
inductive Related (i : I) (j : J) : State I W → State J W → Prop where
  | stable (w log) : Related i j (.stable w log) (.stable w log)
  | running (log) : Related i j (.running i log) (.running j log)

variable [DecidableEq I] [DecidableEq J]

private theorem finish_related {i : I} {j : J} {s : State I W} {t : State J W}
    (h : Related i j s t) (a : I) (b : J) (next : Option W) :
    Related a b (finish i next s) (finish j next t) := by
  cases h with
  | stable => exact .stable _ _
  | running =>
    simp only [finish]
    exact .stable _ _

/-- Any two choices of running identities give identical return decisions
    and parked payloads. In particular, compare depth with a constant tag. -/
theorem uniform (f : Nat → I) (g : Nat → J) (p : Call W) :
    ∀ {d : Nat} {a : I} {b : J} {s t}, Related a b s t →
      Related a b (run f p d s) (run g p d t) := by
  induction p with
  | skip =>
    intro d a b s t h
    exact h
  | retire =>
    intro d a b s t h
    cases h <;> exact .stable _ _
  | seq _ _ first rest =>
    intro d a b s t h
    exact rest (first h)
  | turn ready body next ih =>
    intro d a b s t h
    cases h with
    | running => exact .running _
    | stable w log =>
      simp only [run]
      split
      · exact finish_related (ih (.running log)) a b next
      · exact .stable _ _

end Urex.ProtocolTurn
