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
  binding : Binding
  phase : Phase
  active : Nat
  cursor : Int
  length : Int
  ends : Nat → Int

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
