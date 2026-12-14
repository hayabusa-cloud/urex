/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.Receive

inductive Phase where | idle | prepared | inFlight
  deriving DecidableEq

structure Binding where
  block : Nat
  offset : Int

/-- Projection of one connection. Each index denotes its own physical block. -/
structure State where
  phase : Phase
  active : Nat
  cursor : Int
  length : Int
  ends : Nat → Int

/-- Only fresh preparation can select a different block. The decoder's
    cursor may be cleared independently while a target is outstanding. -/
def State.binding (s : State) : Binding := ⟨s.active, s.ends s.active⟩

def State.offer (s : State) (fresh : Option Binding) : Option Binding :=
  match s.phase with
  | .idle => fresh
  | .prepared => some s.binding
  | .inFlight => none

def State.loan (s : State) : Option Binding :=
  if s.phase = .inFlight then some s.binding else none

/-- Exact information needed by the next receive offer and the host.
    A failed fresh allocation distinguishes a retry from a new offer. -/
theorem observation_iff (s t : State) :
    (s.loan = t.loan ∧ ∀ fresh, s.offer fresh = t.offer fresh) ↔
      s.phase = t.phase ∧ (s.phase ≠ .idle → s.binding = t.binding) := by
  cases hs : s.phase <;> cases ht : t.phase <;>
    simp [State.loan, State.offer, hs, ht] <;> exact ⟨none, by simp⟩

/-- Given the host loan, which possible fresh allocations distinguish all
    receive decisions? No single successful binding can cover every retry. -/
theorem probes_iff (probe : Option Binding → Prop) :
    (∀ s t : State, s.loan = t.loan →
      (∀ x, probe x → s.offer x = t.offer x) → ∀ x, s.offer x = t.offer x) ↔
      ∀ b : Binding, ∃ x, probe x ∧ x ≠ some b := by
  constructor
  · intro detects b
    let s : State := ⟨.idle, b.block, b.offset, b.offset, fun _ => b.offset⟩
    have disjoint : ¬∀ x, probe x → x = some b := by
      intro agree
      have bad := detects s {s with phase := .prepared} rfl agree none
      contradiction
    simpa using disjoint
  · intro separates s t loan agree x
    obtain ⟨u, hu, us⟩ := separates s.binding
    obtain ⟨v, hv, vt⟩ := separates t.binding
    have left := agree u hu
    have right := agree v hv
    cases hs : s.phase <;> cases ht : t.phase <;>
      simp [State.loan, State.offer, hs, ht] at loan left right ⊢ <;> grind

theorem single_probe_iff (x : Option Binding) :
    (∀ s t : State, s.loan = t.loan → s.offer x = t.offer x →
      ∀ y, s.offer y = t.offer y) ↔ x = none := by
  simpa using (probes_iff (· = x)).trans (by cases x <;> simp : _ ↔ x = none)

def State.setEnd (s : State) (block : Nat) (stop : Int) : State :=
  {s with ends := fun i => if i = block then stop else s.ends i}

structure Span where
  block : Nat
  first : Int
  stop : Int
  deriving DecidableEq, Repr

/-- Absolute upper reslice bound in the same backing block. -/
structure View extends Span where
  limit : Int
  deriving DecidableEq, Repr

def Span.view (r : Span) : View := ⟨r,r.stop⟩
def State.unread (s : State) : Span := ⟨s.active,s.cursor,s.length⟩

def complete (s : State) (res : Int) : State :=
  if res ≤ 0 then {s with phase := .prepared}
  else
    let stop := s.binding.offset + res
    {s.setEnd s.binding.block stop with
      phase := .idle, active := s.binding.block, cursor := s.binding.offset, length := stop}

/-- One preparation until the first positive completion. Refusal leaves
    the state unchanged. Discard can intervene on either side of issue. -/
inductive Pending (initial : State) : State → Prop where
  | start (ready : initial.phase = .prepared) : Pending initial initial
  | issue {s} (prior : Pending initial s) (ready : s.phase = .prepared) :
      Pending initial {s with phase := .inFlight}
  | retry {s} (prior : Pending initial s) (held : s.phase = .inFlight)
      (res : Int) (empty : res ≤ 0) : Pending initial (complete s res)
  | discard {s} (prior : Pending initial s) : Pending initial {s with cursor := 0, length := 0}

theorem Pending.stable {initial s : State} (h : Pending initial s) :
    s.binding = initial.binding := by
  induction h with
  | start => rfl
  | issue _ _ ih | discard _ ih => exact ih
  | retry _ _ _ empty ih =>
    rw [complete, ite_eq_left empty]
    exact ih

theorem Pending.completed {initial s : State} (h : Pending initial s)
    (held : s.phase = .inFlight) (res : Int) (positive : 0 < res) :
    s.loan = some initial.binding ∧
    (complete s res).unread =
      ⟨initial.binding.block, initial.binding.offset, initial.binding.offset + res⟩ := by
  simp [State.loan, held, complete, Int.not_le.mpr positive, State.unread, h.stable]

def advance (s : State) (n : Int) : State := {s with cursor := s.cursor+n}

def payload (s : State) (n size : Int) : Span :=
  let stop := s.cursor+n
  ⟨s.active,stop-size,stop⟩

theorem advance_prefix (step : State → Int → State) (correct : ∀ s n, step s n = advance s n)
    (s : State) (ns : List Nat) :
    ns.foldl (fun t (k : Nat) => step t k) s = {s with cursor := s.cursor + (ns.sum : Int)} := by
  induction ns generalizing s with
  | nil => simp
  | cons k ks ih =>
    rw [List.foldl_cons,ih,correct]
    simp [advance,Int.add_assoc]

/-- The same host binding supplies both block identity and byte coordinates for
    every decoder visit within this CQE. The host may deliver a short result. -/
theorem after_prefix (step : State → Int → State) (correct : ∀ s n, step s n = advance s n)
    (s : State) (res : Int) (positive : 0 < res) (ns : List Nat) :
    let next := ns.foldl (fun t (k : Nat) => step t k) (complete s res)
    next.unread.view = (⟨⟨s.binding.block,s.binding.offset+(ns.sum : Int),s.binding.offset+res⟩,
      s.binding.offset+res⟩ : View) := by
  rw [advance_prefix step correct]
  simp [complete,Int.not_le.mpr positive,State.unread,Span.view]

/-- A decoder can consume header and payload together. The stored payload is
    the suffix of that step, and each of its bytes has a unique backing index. -/
theorem payload_within (s : State) (capacity n size : Int)
    (first : 0 ≤ s.cursor) (bounded : s.length ≤ capacity)
    (fits : s.cursor+n ≤ s.length) (nonneg : 0 ≤ size) (consumed : size ≤ n) :
    let r := payload s n size
    r.block = s.active ∧ s.cursor ≤ r.first ∧ r.first ≤ r.stop ∧ r.stop ≤ s.length ∧
      r.stop - r.first = size ∧ r.view.limit ≤ capacity ∧
      ∀ j : Int, 0 ≤ j → j < size → 0 ≤ r.first+j ∧ r.first+j < r.stop := by
  simp only [payload,Span.view]
  exact ⟨trivial,by omega,by omega,fits,by omega,by omega,by intros; constructor <;> omega⟩

/-- Refining host completions inside one block preserves the application
    segment. Its first byte stays fixed and its stop advances by the sum of
    the adjacent pieces, including when the previous segment is already held
    by the assembling record. -/
theorem coalesce_prefix (join : Span → Span → Span)
    (adjacent : ∀ a b, a.block = b.block → a.stop = b.first → join a b = {a with stop := b.stop})
    (saved : Span) (ns : List Nat) :
    ns.foldl (fun r (n : Nat) => join r ⟨r.block,r.stop,r.stop+(n : Int)⟩) saved =
      {saved with stop := saved.stop+(ns.sum : Int)} := by
  induction ns generalizing saved with
  | nil => simp
  | cons n ns ih =>
    rw [List.foldl_cons,ih,adjacent saved ⟨saved.block,saved.stop,saved.stop+(n : Int)⟩ rfl rfl]
    simp [Int.add_assoc]

end Urex.Receive
