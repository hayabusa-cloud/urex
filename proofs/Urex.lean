/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex

namespace Capacity

/-- One resource class. Apply pointwise to Bytes/Blocks/Records/Spans/etc. -/
structure Ledger where
  used : Nat
  promised : Nat
  control : Nat
  free : Nat
  deriving DecidableEq

def total (l : Ledger) := l.used + l.promised + l.control + l.free
def reserve (l : Ledger) (n : Nat) : Ledger :=
  { l with promised := l.promised + n, free := l.free - n }
def assign (l : Ledger) (n : Nat) : Ledger :=
  { l with used := l.used + n, promised := l.promised - n }
def release (l : Ledger) (n : Nat) : Ledger :=
  { l with used := l.used - n, free := l.free + n }
def rollback (l : Ledger) (n : Nat) : Ledger :=
  { l with promised := l.promised - n, free := l.free + n }

theorem reserve_conserves (l : Ledger) (n : Nat) (h : n ≤ l.free) :
    total (reserve l n) = total l := by simp [total, reserve]; omega
theorem assign_conserves (l : Ledger) (n : Nat) (h : n ≤ l.promised) :
    total (assign l n) = total l := by simp [total, assign]; omega
theorem release_conserves (l : Ledger) (n : Nat) (h : n ≤ l.used) :
    total (release l n) = total l := by simp [total, release]; omega
theorem rollback_conserves (l : Ledger) (n : Nat) (h : n ≤ l.promised) :
    total (rollback l n) = total l := by simp [total, rollback]; omega
theorem reserve_rollback (l : Ledger) (n : Nat) (h : n ≤ l.free) :
    rollback (reserve l n) n = l := by
  cases l
  simp_all [rollback, reserve]

/-- Independent resource classes cannot be substituted for one another. -/
theorem vector_reserve {k : Nat} (l : Fin k → Ledger) (n : Fin k → Nat)
    (h : ∀ i, n i ≤ (l i).free) :
    ∀ i, total (reserve (l i) (n i)) = total (l i) :=
  fun i => reserve_conserves _ _ (h i)
end Capacity

namespace Retention

def writeSuffix (old fresh : Nat → α) (cursor : Nat) (pos : Nat) : α :=
  if cursor ≤ pos then fresh pos else old pos

theorem prefix_immutable (old fresh : Nat → α) (cursor pos : Nat)
    (held : pos < cursor) : writeSuffix old fresh cursor pos = old pos := by
  simp [writeSuffix, Nat.not_le.mpr held]

def blocks (bytes blockSize : Nat) := (bytes + blockSize - 1) / blockSize
def envelope (header limit blockSize : Nat) :=
  blocks (blockSize - 1 + header + limit) blockSize

theorem packing_bound (offset header length maxHeader limit blockSize : Nat)
    (offsetBound : offset < blockSize) (headerBound : header ≤ maxHeader)
    (lengthBound : length ≤ limit) :
    blocks (offset + header + length) blockSize ≤ envelope maxHeader limit blockSize := by
  apply Nat.div_le_div_right
  omega

theorem sum_bound (xs : List Nat) (p : Nat) (h : ∀ x ∈ xs, x ≤ p) :
    xs.sum ≤ xs.length * p := by
  induction xs with
  | nil => simp
  | cons x xs ih =>
    have hx := h x (by simp)
    have ht : ∀ y ∈ xs, y ≤ p := fun y hy => h y (by simp [hy])
    have hi := ih ht
    simp only [List.sum_cons, List.length_cons, Nat.add_mul, Nat.one_mul]
    omega

/-- Coarse bound for a model reserving a separate active receive block.
    Urex.Packing proves the least provision for the native payload-only owner. -/
theorem completion_capacity (held total span used : Nat)
    (h : held < total) (bound : used ≤ 1 + held * span) :
    used + span ≤ 1 + total * span := by
  have hm := Nat.mul_le_mul_right span (show held + 1 ≤ total by omega)
  simp only [Nat.add_mul, Nat.one_mul] at hm
  omega
end Retention

namespace Lifetime

structure Debt where
  target : Nat
  cancel : Nat
  callback : Nat
  loan : Nat
  receipt : Nat
  deriving DecidableEq

def rank (d : Debt) := d.target + d.cancel + d.callback + d.loan + d.receipt
def reusable (stopped : Bool) (d : Debt) := stopped = true ∧ rank d = 0

theorem all_discharged (d : Debt) : rank d = 0 ↔
    d.target = 0 ∧ d.cancel = 0 ∧ d.callback = 0 ∧ d.loan = 0 ∧ d.receipt = 0 := by
  simp [rank, and_assoc]
theorem loan_blocks_reuse (d : Debt) (h : 0 < d.loan) : ¬ reusable stopped d := by
  simp [reusable, rank]; omega
theorem target_blocks_reuse (d : Debt) (h : 0 < d.target) : ¬ reusable stopped d := by
  simp [reusable, rank]; omega

/-- A nonwrapping incarnation must strictly advance. Descriptor equality alone
    is intentionally absent from this identity theorem. -/
theorem fresh_generation {old fresh : Nat} (h : old < fresh) : old ≠ fresh := by omega
end Lifetime

namespace Trace

/-- An edge may emit a finite ordered batch, including no observations. -/
inductive Exec (step : X → List O → X → Prop) : X → List O → X → Prop
  | refl (x) : Exec step x [] x
  | cons : step x first y → Exec step y rest z → Exec step x (first ++ rest) z

theorem append (a : Exec step x first y) (b : Exec step y rest z) :
    Exec step x (first ++ rest) z := by
  induction a with
  | refl => simpa using b
  | cons h _ ih => simpa [List.append_assoc] using Exec.cons h (ih b)

/-- A concrete step may refine a batch of abstract steps or stutter. The
    actual Go-to-model correspondence remains outside this theorem. -/
theorem simulation (map : C → A)
    (one : ∀ x events y, concrete x events y → Exec abstract (map x) events (map y))
    (run : Exec concrete x events y) : Exec abstract (map x) events (map y) := by
  induction run with
  | refl => exact .refl _
  | cons h _ ih => exact append (one _ _ _ h) ih

theorem invariant (I : X → Prop)
    (preserves : ∀ x events y, I x → step x events y → I y)
    (run : Exec step x events y) (start : I x) : I y := by
  induction run with
  | refl => exact start
  | cons h _ ih => exact ih (preserves _ _ _ start h)

/-- Both components act on the same state and must preserve the same invariant
    across each other's steps. Independent local invariants do not suffice. -/
theorem interleaved_invariant (I : X → Prop) (a b : X → List O → X → Prop)
    (left : ∀ x events y, I x → a x events y → I y)
    (right : ∀ x events y, I x → b x events y → I y)
    (run : Exec (fun x events y => a x events y ∨ b x events y) x events y)
    (start : I x) : I y := by
  apply invariant I (fun u es v h step => ?_) run start
  cases step with
  | inl hstep => exact left u es v h hstep
  | inr hstep => exact right u es v h hstep

def cost (weight : O → Nat) (events : List O) := (events.map weight).sum
theorem cost_append (weight : O → Nat) (a b : List O) :
    cost weight (a ++ b) = cost weight a + cost weight b := by
  simp [cost]
end Trace

namespace Progress

/-- An obligation can stutter, but each positive rank eventually has a strictly
    smaller successor. Apply only after proving that property from the named
    owner/host/client service contracts. No successful application outcome is
    inferred from retirement. -/
theorem eventual_zero (rank : Nat → Nat)
    (service : ∀ n, 0 < rank n → ∃ m, n ≤ m ∧ rank m < rank n) :
    ∀ n, ∃ m, n ≤ m ∧ rank m = 0 := by
  intro n
  generalize h : rank n = k
  induction k using Nat.strongRecOn generalizing n with
  | ind k ih =>
    by_cases zero : k = 0
    · exact ⟨n, Nat.le_refl _, by omega⟩
    · obtain ⟨m, after, lower⟩ := service n (by omega)
      obtain ⟨z, hz, done⟩ := ih (rank m) (by omega) m rfl
      exact ⟨z, Nat.le_trans after hz, done⟩

/-- For each exact request identity, the descent argument applies from any
    trigger position. New requests do not discharge the old identity. -/
theorem recurring (rank : Request → Nat → Nat)
    (service : ∀ id n, 0 < rank id n → ∃ m, n ≤ m ∧ rank id m < rank id n) :
    ∀ id n, ∃ m, n ≤ m ∧ rank id m = 0 := by
  intro id
  exact eventual_zero (rank id) (service id)

/-- Component debts can settle at different times. Monotonicity after stop
    lets the last return discharge the whole finite obligation set. Service
    is required per component (host target, cancel, callback, loan, receipt),
    rather than assuming eventual endpoint retirement. -/
theorem components (count : Nat → Nat → Nat)
    (mono : ∀ i n m, n ≤ m → count i m ≤ count i n)
    (service : ∀ i n, 0 < count i n → ∃ m, n ≤ m ∧ count i m < count i n) :
    ∀ k n, ∃ m, n ≤ m ∧ ∀ i, i < k → count i m = 0 := by
  intro k
  induction k with
  | zero => intro n; exact ⟨n, Nat.le_refl _, by omega⟩
  | succ k ih =>
    intro n
    obtain ⟨m, hnm, hm⟩ := ih n
    obtain ⟨z, hmz, hz⟩ := eventual_zero (count k) (service k) m
    refine ⟨z, Nat.le_trans hnm hmz, ?_⟩
    intro i hi
    by_cases eq : i = k
    · simpa [eq] using hz
    · have old := hm i (by omega)
      have decrease := mono i m z hmz
      omega

/-- A cofinal observation clock rules out infinite invisible administrative
    steps. Stable exact-identity discharge then transfers response to the
    concrete run. Safety simulation alone cannot supply cofinality. -/
theorem response_transport (clock : Nat → Nat)
    (cofinal : ∀ k, ∃ n, k ≤ clock n)
    (mono : ∀ n m, n ≤ m → clock n ≤ clock m)
    (pending done : Nat → Prop)
    (response : ∀ k, pending k → ∃ j, k ≤ j ∧ done j)
    (stable : ∀ j k, j ≤ k → done j → done k)
    (trigger : pending (clock start)) :
    ∃ finish, start ≤ finish ∧ done (clock finish) := by
  obtain ⟨j, _, hj⟩ := response _ trigger
  obtain ⟨m, hm⟩ := cofinal j
  refine ⟨max start m, Nat.le_max_left _ _, ?_⟩
  exact stable _ _ (Nat.le_trans hm (mono _ _ (Nat.le_max_right _ _))) hj

end Progress

namespace Service

/-- The native pump visits every resident on each completed full round. -/
theorem visits (slot residents : Nat) (h : slot < residents) :
    slot ∈ List.range residents := by simpa using h

theorem round_cost (costs : List Nat) (bound : Nat)
    (h : ∀ c ∈ costs, c ≤ bound) : costs.sum ≤ costs.length * bound :=
  Retention.sum_bound costs bound h

/-- A completed cyclic round visits each index exactly at the stated turn.
    Infinite completed rounds and finite callback durations are premises of
    the physical driver, not consequences of finite storage. -/
theorem cyclic_visit (round residents slot : Nat) (h : slot < residents) :
    (round * residents + slot) % residents = slot := by
  simp [Nat.add_mod, Nat.mod_eq_of_lt h]

/-- Physical time only follows when per-round service, scheduler lateness and
    requested parking bounds have been supplied. -/
theorem physical_bound (rounds : List Nat) (work park late : Nat)
    (h : ∀ elapsed ∈ rounds, elapsed ≤ work + park + late) :
    rounds.sum ≤ rounds.length * work + rounds.length * park + rounds.length * late := by
  simpa [Nat.mul_add, Nat.add_assoc] using round_cost rounds (work + park + late) h
end Service

namespace Workflow

inductive Owned where | empty | message | record | receipt
  deriving DecidableEq, Repr

/-- The finite authoring row. Targets are checked graph indices in the emitter. -/
inductive Node where
  | receive (next eof : Nat)
  | length (limit yes no : Nat)
  | build (next : Nat)
  | send (next : Nat)
  | receipt (next : Nat)
  | finish
  | abort
  deriving DecidableEq

/-- First-order instruction image; operands have no captured environment. -/
structure Instruction where
  opcode : Fin 7
  a : Nat := 0
  b : Nat := 0
  c : Nat := 0

def lower : Node → Instruction
  | .receive n e => ⟨0, n, e, 0⟩
  | .length limit yes no => ⟨1, limit, yes, no⟩
  | .build n => ⟨2, n, 0, 0⟩
  | .send n => ⟨3, n, 0, 0⟩
  | .receipt n => ⟨4, n, 0, 0⟩
  | .finish => ⟨5, 0, 0, 0⟩
  | .abort => ⟨6, 0, 0, 0⟩

structure State where
  pc : Nat := 0
  owns : Owned := .empty
  stopping : Bool := false
  terminal : Bool := false
  reason : Nat := 0
  deriving DecidableEq

/-- One owner-turn observation. A receipt is ready only at Done AND Released.
    Ordinary refusal is pending; reason zero means no terminal error. -/
structure Input where
  allowed : Bool
  ready : Bool
  eof : Bool
  reason : Nat
  endInputReason : Nat
  length : Nat

inductive Primitive where
  | dispatch | guard | take | branch | borrow | copy (bytes : Nat) | commit
  | returnMessage | send | observe | returnReceipt | endOutput | endInput | abort
  | returnRecord
  deriving DecidableEq

abbrev Result := State × List Primitive

def cleanup (s : State) (i : Input) : Result :=
  match s.owns with
  | .empty => ({s with terminal := true}, [])
  | .message => ({s with terminal := true, owns := .empty}, [.returnMessage])
  | .record => ({s with terminal := true, owns := .empty}, [.returnRecord])
  | .receipt =>
    if i.ready then ({s with terminal := true, owns := .empty}, [.returnReceipt])
    else (s, [.returnReceipt])

def stop (s : State) (i : Input) (reason : Nat) : Result :=
  let r := cleanup {s with stopping := true, reason := reason} i
  (r.1, .abort :: r.2)

def received (s : State) (i : Input) (next eof : Nat) : Result :=
  let r := if i.eof then ({s with pc := eof}, [])
    else if i.reason != 0 then stop s i i.reason
    else if i.ready then ({s with pc := next, owns := .message}, []) else (s, [])
  (r.1, .take :: r.2)
def branched (s : State) (i : Input) (limit yes no : Nat) : Result :=
  ({s with pc := if i.length ≤ limit then yes else no}, [.branch])
def built (s : State) (i : Input) (next : Nat) : Result :=
  let r := if i.reason != 0 then stop s i i.reason
    else if i.ready then ({s with pc := next, owns := .record},
      [.copy i.length, .commit, .returnMessage]) else (s, [])
  (r.1, .borrow :: r.2)
def sent (s : State) (i : Input) (next : Nat) : Result :=
  let r := if i.reason != 0 then stop s i i.reason
    else if i.ready then ({s with pc := next, owns := .receipt}, []) else (s, [])
  (r.1, .send :: r.2)
def acknowledged (s : State) (i : Input) (next : Nat) : Result :=
  if !i.ready then (s, [.observe]) else
    let done := {s with pc := next, owns := Owned.empty}
    let r := if i.reason != 0 then stop done i i.reason else (done, [])
    (r.1, .observe :: .returnReceipt :: r.2)
def finished (s : State) (i : Input) : Result :=
  if i.reason != 0 then
    let r := stop s i i.reason
    (r.1, .endOutput :: r.2)
  else if i.endInputReason != 0 then
    let r := stop s i i.endInputReason
    (r.1, .endOutput :: .endInput :: r.2)
  else ({s with terminal := true}, [.endOutput, .endInput])

def sourceNode (n : Node) (s : State) (i : Input) : Result :=
  match n with
  | .receive next eof => received s i next eof
  | .length limit yes no => branched s i limit yes no
  | .build next => built s i next
  | .send next => sent s i next
  | .receipt next => acknowledged s i next
  | .finish => finished s i
  | .abort => stop s i 1

/-- Target control dispatch is defined separately. The same host primitives
    are the admitted boundary on both sides, not a proof of those primitives. -/
def targetNode (code : Instruction) (s : State) (i : Input) : Result :=
  match code.opcode.val with
  | 0 => received s i code.a code.b
  | 1 => branched s i code.a code.b code.c
  | 2 => built s i code.a
  | 3 => sent s i code.a
  | 4 => acknowledged s i code.a
  | 5 => finished s i
  | _ => stop s i 1

def turn (body : State → Input → Result) (s : State) (i : Input) : Result :=
  if s.terminal then (s, []) else
  if s.stopping then cleanup s i else
    let r := if i.allowed then body s i else stop s i (if i.reason = 0 then 2 else i.reason)
    (r.1, .dispatch :: .guard :: r.2)

theorem node_lowering (n : Node) (s : State) (i : Input) :
    targetNode (lower n) s i = sourceNode n s i := by cases n <;> rfl

theorem turn_lowering (n : Node) (s : State) (i : Input) :
    turn (targetNode (lower n)) s i = turn (sourceNode n) s i := by
  have eq : targetNode (lower n) = sourceNode n := by
    funext a b; exact node_lowering n a b
  rw [eq]

/-- Runtime execution has one instruction per turn even for cyclic graphs. -/
def run (step : State → Input → Result) : State → List Input → Result
  | s, [] => (s, [])
  | s, i :: rest =>
    let first := step s i
    let later := run step first.1 rest
    (later.1, first.2 ++ later.2)

def sourceStep (program : Nat → Node) (s : State) (i : Input) :=
  turn (sourceNode (program s.pc)) s i
def targetStep (image : Nat → Instruction) (s : State) (i : Input) :=
  turn (targetNode (image s.pc)) s i

/-- All finite observation prefixes, not just one echo graph. Resource and
    session state, error code, cleanup state and primitive order are preserved. -/
theorem run_lowering (program : Nat → Node) (s : State) (inputs : List Input) :
    run (targetStep (fun pc => lower (program pc))) s inputs =
    run (sourceStep program) s inputs := by
  have eq : targetStep (fun pc => lower (program pc)) = sourceStep program := by
    funext a b; exact turn_lowering _ a b
  rw [eq]

/-- A structural stepping realization may carry affine frontier bookkeeping in
    addition to the resource state. One common projection must justify both its
    successor state and ordered primitive observations. This is an admission
    contract for a realization, not an axiom about Go. -/
structure Interpreter (S : Type) (program : Nat → Node) where
  erase : S → State
  step : S → Input → S × List Primitive
  corresponds : ∀ s i,
    let r := step s i
    (erase r.1, r.2) = sourceStep program (erase s) i

def runInterpreter (step : S → Input → S × List Primitive) : S → List Input → S × List Primitive
  | s, [] => (s, [])
  | s, i :: rest =>
    let first := step s i
    let later := runInterpreter step first.1 rest
    (later.1, first.2 ++ later.2)

/-- A state projection preserves the ordered calls and final view on all finite
    input words exactly when it preserves both on one turn from equal views. -/
theorem step_view_iff_run_view (view : S → V) (step : S → Input → S × List Primitive) :
    (∀ s t, view s = view t → ∀ i,
      Prod.map view id (step s i) = Prod.map view id (step t i)) ↔
    (∀ s t, view s = view t → ∀ inputs,
      Prod.map view id (runInterpreter step s inputs) =
      Prod.map view id (runInterpreter step t inputs)) := by
  constructor
  · intro one s t same inputs
    induction inputs generalizing s t with
    | nil => exact Prod.ext same rfl
    | cons i rest ih =>
      have first := one s t same i
      have later := ih (s := (step s i).1) (t := (step t i).1) (congrArg Prod.fst first)
      have calls := congrArg (fun r : V × List Primitive => r.2) first
      change (step s i).2 = (step t i).2 at calls
      simpa only [runInterpreter, Prod.map, id_eq, calls] using
        congrArg (fun r : V × List Primitive => (r.1, (step t i).2 ++ r.2)) later
  · intro words s t same i
    simpa [runInterpreter, Prod.map] using words s t same [i]

theorem interpreter_source (m : Interpreter S program) (s : S) (inputs : List Input) :
    let r := runInterpreter m.step s inputs
    (m.erase r.1, r.2) = run (sourceStep program) (m.erase s) inputs := by
  induction inputs generalizing s with
  | nil => rfl
  | cons i rest ih =>
    have first := m.corresponds s i
    have later := ih (m.step s i).1
    simp only [runInterpreter, run] at *
    rw [← first]
    simp only at *
    rw [← later]

theorem interpreter_lowering (m : Interpreter S program) (s : S) (inputs : List Input) :
    let r := runInterpreter m.step s inputs
    (m.erase r.1, r.2) =
      run (targetStep (fun pc => lower (program pc))) (m.erase s) inputs := by
  rw [run_lowering]
  exact interpreter_source m s inputs

/-- A live worker change is admitted by the relation between its actual
    residual states. Equal observations from empty states would be insufficient. -/
theorem interpreter_handoff (m : Interpreter S program) (old fresh : S)
    (same : m.erase old = m.erase fresh) (inputs : List Input) :
    let a := runInterpreter m.step old inputs
    let b := runInterpreter m.step fresh inputs
    (m.erase a.1, a.2) = (m.erase b.1, b.2) := by
  dsimp only
  rw [interpreter_source, interpreter_source, same]

theorem accepted_debt_survives_stop (s : State) (i : Input)
    (receipt : s.owns = .receipt) (pending : i.ready = false) :
    (stop s i reason).1.owns = .receipt ∧ (stop s i reason).1.terminal = s.terminal := by
  simp [stop, cleanup, receipt, pending]

/-- Cleanup attempts one ownership-specific return, or none. Receipt readiness
    changes whether that call succeeds. Its name is observable in either case. -/
theorem cleanup_trace_eq_iff (s t : State) (i j : Input) :
    (cleanup s i).2 = (cleanup t j).2 ↔ s.owns = t.owns := by
  let calls : Owned → List Primitive
    | .empty => []
    | .message => [.returnMessage]
    | .record => [.returnRecord]
    | .receipt => [.returnReceipt]
  have trace (frame : State) (input : Input) : (cleanup frame input).2 = calls frame.owns := by
    cases owned : frame.owns <;> cases ready : input.ready <;> simp_all [cleanup, calls]
  rw [trace, trace]
  cases s.owns <;> cases t.owns <;> decide

/-- An observer asking only whether this cleanup turn finishes needs a coarser
    distinction. The frame is live at entry to mandatory cleanup. -/
theorem cleanup_finishes_iff (s : State) (i : Input) (live : s.terminal = false) :
    (cleanup s i).1.terminal = true ↔ s.owns ≠ .receipt ∨ i.ready = true := by
  cases hs : s.owns <;> cases hi : i.ready <;> simp_all [cleanup]

/-- A fixed return sequence at each program counter exists exactly when the
    admitted states agree on ownership there. The Go emitter computes a label
    by propagating ownership through the graph. -/
theorem cleanup_at_pc_iff (admitted : State → Prop) :
    (∃ dispatch : Nat → List Primitive, ∀ s, admitted s → ∀ i,
      dispatch s.pc = (cleanup s i).2) ↔
    (∀ s t, admitted s → admitted t → s.pc = t.pc → s.owns = t.owns) := by
  classical
  let sample : Input := ⟨false, false, false, 0, 0, 0⟩
  constructor
  · rintro ⟨dispatch, h⟩ s t hs ht eq
    apply (cleanup_trace_eq_iff s t sample sample).mp
    rw [← h s hs, ← h t ht, eq]
  · intro agree
    let dispatch := fun pc =>
      if h : ∃ s, admitted s ∧ s.pc = pc then (cleanup h.choose sample).2 else []
    refine ⟨dispatch, ?_⟩
    intro s hs i
    have reached : ∃ t, admitted t ∧ t.pc = s.pc := ⟨s, hs, rfl⟩
    simp only [dispatch, dite_eq_left reached]
    exact (cleanup_trace_eq_iff _ s sample i).mpr
      (agree _ s reached.choose_spec.1 hs reached.choose_spec.2)

/-- Several program counters may share a cleanup action exactly when their
    admitted states agree on the owned kind. The action operates on each
    original frame, preserving its full successor and ordered calls. -/
theorem cleanup_partition_iff {Class : Type} (key : Nat → Class) (admitted : State → Prop) :
    (∃ action : Class → Owned, ∀ s, admitted s → ∀ i,
      cleanup {s with owns := action (key s.pc)} i = cleanup s i) ↔
    (∀ s t, admitted s → admitted t → key s.pc = key t.pc → s.owns = t.owns) := by
  classical
  have exactKind (s : State) (k : Owned) (i : Input) :
      cleanup {s with owns := k} i = cleanup s i ↔ k = s.owns := by
    constructor
    · intro eq
      exact (cleanup_trace_eq_iff _ _ i i).mp (congrArg Prod.snd eq)
    · rintro rfl
      rfl
  constructor
  · rintro ⟨action, h⟩ s t hs ht eq
    let i : Input := ⟨false, false, false, 0, 0, 0⟩
    rw [← (exactKind s _ i).mp (h s hs i), ← (exactKind t _ i).mp (h t ht i), eq]
  · intro agree
    let action := fun k =>
      if h : ∃ s, admitted s ∧ key s.pc = k then h.choose.owns else .empty
    refine ⟨action, ?_⟩
    intro s hs i
    apply (exactKind s _ i).mpr
    have reached : ∃ t, admitted t ∧ key t.pc = key s.pc := ⟨s, hs, rfl⟩
    simpa only [action, dite_eq_left reached] using
      agree _ s reached.choose_spec.1 hs reached.choose_spec.2

/-- Every unready visit to a stopped frame retries the held receipt and
    preserves the complete frame, including its recorded reason. -/
theorem receipt_cleanup_pending (program : Nat → Node) (s : State) (visits : List Input)
    (live : s.terminal = false) (stopping : s.stopping = true) (receipt : s.owns = .receipt)
    (pending : ∀ i ∈ visits, i.ready = false) :
    run (sourceStep program) s visits = (s, List.replicate visits.length .returnReceipt) := by
  induction visits with
  | nil => rfl
  | cons i rest ih =>
    have tail := ih (fun j hj => pending j (List.mem_cons_of_mem i hj))
    simp [run, sourceStep, turn, live, stopping, cleanup, receipt,
      pending i (by simp), tail, List.replicate_succ]

/-- The first ready visit retires the stopped frame. Later visits emit no
    calls. The inputs count visits performed by the owner. -/
theorem receipt_cleanup_first_ready (program : Nat → Node) (s : State)
    (before : List Input) (ready : Input) (after : List Input)
    (live : s.terminal = false) (stopping : s.stopping = true) (receipt : s.owns = .receipt)
    (pending : ∀ i ∈ before, i.ready = false) (joint : ready.ready = true) :
    run (sourceStep program) s (before ++ ready :: after) =
      ({s with terminal := true, owns := .empty}, List.replicate (before.length + 1) .returnReceipt) := by
  have terminal (t : State) (done : t.terminal = true) (visits : List Input) :
      run (sourceStep program) t visits = (t, []) := by
    induction visits with
    | nil => rfl
    | cons i rest ih => simp [run, sourceStep, turn, done, ih]
  induction before with
  | nil =>
    simp [run, sourceStep, turn, live, stopping, cleanup, receipt, joint, terminal]
  | cons i rest ih =>
    have tail := ih (fun j hj => pending j (List.mem_cons_of_mem i hj))
    simp [run, sourceStep, turn, live, stopping, cleanup, receipt,
      pending i (by simp), tail, List.replicate_succ]

/-- Each cost coordinate can use its own primitive weights: bytes copied,
    dispatches, resource operations, host calls, or selected observations.
    Host implementation and compiler machine costs are separate boundaries. -/
theorem cost_lowering (program : Nat → Node) (s : State) (inputs : List Input)
    (weight : Primitive → Nat) :
    Trace.cost weight (run (targetStep (fun pc => lower (program pc))) s inputs).2 =
    Trace.cost weight (run (sourceStep program) s inputs).2 := by
  rw [run_lowering]

end Workflow

namespace Composition

/-- A finite admitted fragment couples semantic observations, invariant and
    resource preservation, primitive costs and a conditional service bound.
    The realization relation may include internal/silent concrete steps. -/
structure Evidence (abstract : X → List O → X → Prop) (I : X → Prop)
    (ledger : X → Capacity.Ledger) (weight : O → Nat)
    (start finish : X) (events : List O) (cost elapsed bound : Nat) : Prop where
  path : Trace.Exec abstract start events finish
  invariant : I start → I finish
  conservation : Capacity.total (ledger finish) = Capacity.total (ledger start)
  exactCost : cost = Trace.cost weight events
  service : elapsed ≤ bound

/-- Ordered composition preserves the conjunction. Each second fragment must
    be admissible at the exact first frontier, including shared invariant and
    resource state; this is not a commutativity or unrestricted parallel rule. -/
theorem joint
    (a : Evidence abstract I ledger weight x y first ca ta ba)
    (b : Evidence abstract I ledger weight y z rest cb tb bb) :
    Evidence abstract I ledger weight x z (first ++ rest) (ca+cb) (ta+tb) (ba+bb) := by
  refine ⟨Trace.append a.path b.path, fun h => b.invariant (a.invariant h),
    b.conservation.trans a.conservation, ?_, Nat.add_le_add a.service b.service⟩
  rw [Trace.cost_append, a.exactCost, b.exactCost]

end Composition

end Urex
