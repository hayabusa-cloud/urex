/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.MixedPoll

/-- Only a delivered entry uses an output slot. The tail length identifies
    its occurrence in this visit, so even equal CQEs can have different
    visibility after an earlier entry retires a route. -/
def drain (visible : Nat → α → Bool) : List α → Nat → List α × List α
  | [], _ => ([], [])
  | x :: xs, 0 => ([], x :: xs)
  | x :: xs, n+1 =>
    if visible xs.length x then
      let (out, rest) := drain visible xs n
      (x :: out, rest)
    else drain visible xs (n+1)

theorem residual_fills (visible : Nat → α → Bool) (xs : List α) (n : Nat) :
    (drain visible xs n).2 ≠ [] → (drain visible xs n).1.length = n := by
  induction xs generalizing n with
  | nil => simp [drain]
  | cons x xs ih =>
    cases n with
    | zero => simp [drain]
    | succ n =>
      cases h : visible xs.length x
      · simpa [drain, h] using ih (n+1)
      · simpa [drain, h] using ih n

theorem no_output (visible : Nat → α → Bool) (xs : List α) (n : Nat)
    (empty : (drain visible xs (n+1)).1 = []) : (drain visible xs (n+1)).2 = [] := by
  cases eq : (drain visible xs (n+1)).2 with
  | nil => rfl
  | cons x rest =>
    have full := residual_fills visible xs (n+1) (by simp [eq])
    simp [empty] at full

private theorem residual_le (visible : Nat → α → Bool) (xs : List α) (n : Nat) :
    (drain visible xs n).2.length ≤ xs.length := by
  induction xs generalizing n with
  | nil => simp [drain]
  | cons x xs ih =>
    cases n with
    | zero => simp [drain]
    | succ n =>
      cases h : visible xs.length x <;> simp [drain, h] <;>
        first | exact Nat.le_succ_of_le (ih _) | omega

structure Queues (α : Type) where
  own : List α
  other : List α

def Queues.swap (q : Queues α) : Queues α := ⟨q.other, q.own⟩

/-- Project a visit onto storage. The foreign list is the subsequence of
    a raw batch destined for the other surface. A shorter batch, an idle
    wait, or a wait failure may contribute fewer than the available slots. -/
def visit (cap : Nat) (visible : Nat → α → Bool) (foreign : List α) (q : Queues α) :
    Nat → Queues α
  | 0 => q
  | n+1 =>
    let (out, rest) := drain visible q.own (n+1)
    if out.isEmpty then
      ⟨rest, q.other ++ foreign.take (min (n+1) (cap - q.other.length))⟩
    else ⟨rest, q.other⟩

def Valid (cap : Nat) (q : Queues α) : Prop :=
  (q.own = [] ∨ q.other = []) ∧ q.own.length ≤ cap ∧ q.other.length ≤ cap

private theorem valid_swap (h : Valid cap q) : Valid cap q.swap :=
  ⟨h.1.symm, h.2.2, h.2.1⟩

private theorem valid_visit {q : Queues α} (h : Valid cap q) (visible : Nat → α → Bool) (foreign : List α)
    (n : Nat) : Valid cap (visit cap visible foreign q n) := by
  cases n with
  | zero => exact h
  | succ n =>
    have bound := residual_le visible q.own (n+1)
    cases eq : drain visible q.own (n+1) with
    | mk out rest =>
      rw [eq] at bound
      cases out with
      | nil =>
        have exhausted := no_output visible q.own n (by simp [eq])
        simp [eq] at exhausted
        simp [Valid, visit, eq, exhausted, List.length_take]
        have := h.2.2
        omega
      | cons x xs =>
        have otherEmpty : q.other = [] := by
          rcases h.1 with empty | empty
          · simp [empty, drain] at eq
          · exact empty
        exact ⟨Or.inr (by simpa [visit, eq] using otherEmpty),
          by simpa [visit, eq] using Nat.le_trans bound h.2.1,
          by simpa [visit, eq] using h.2.2⟩

/-- Either poller can run next, with an arbitrary caller output budget.
    One-shot entries are all visible. Stream visibility can vary by event. -/
inductive History (α : Type) (cap : Nat) : Queues α → Prop
  | start : History α cap ⟨[], []⟩
  | one (prior : History α cap q) (n : Nat) (foreign : List α) :
      History α cap (visit cap (fun _ _ => true) foreign q n)
  | stream (prior : History α cap q) (n : Nat) (visible : Nat → α → Bool) (foreign : List α) :
      History α cap (visit cap visible foreign q.swap n).swap

theorem exclusive (h : History α cap q) : Valid cap q := by
  induction h with
  | start => simp [Valid]
  | one _ n foreign ih => exact valid_visit ih _ foreign n
  | stream _ n visible foreign ih => exact valid_swap (valid_visit (valid_swap ih) visible foreign n)

theorem footprint (h : History α cap q) : q.own.length + q.other.length ≤ cap := by
  obtain ⟨a | b, left, right⟩ := exclusive h
  · simpa [a] using right
  · simpa [b] using left

/-- One all-foreign batch attains the bound for every capacity. Slot count
    is for verbatim pending CQEs and excludes the separate raw wait slab. -/
theorem least_slots (x : α) (cap slots : Nat) :
    (∀ q, History α cap q → q.own.length + q.other.length ≤ slots) ↔ cap ≤ slots := by
  constructor
  · intro fits
    have full := fits _ (History.one (.start : History α cap ⟨[], []⟩) cap (List.replicate cap x))
    cases cap with
    | zero => exact Nat.zero_le slots
    | succ cap => simpa [visit, drain] using full
  · intro h q run
    exact Nat.le_trans (footprint run) h

/-- The two circular heads can differ. Each side may use its own slot
    address for an offset in its FIFO. One physical image can preserve all
    occupied cells of both separate banks at once. -/
theorem live_cells (h : History α cap q) (left right : Fin cap → β)
    (leftSlot rightSlot : Nat → Fin cap) :
    ∃ shared : Fin cap → β,
      (∀ i < q.own.length, shared (leftSlot i) = left (leftSlot i)) ∧
      (∀ i < q.other.length, shared (rightSlot i) = right (rightSlot i)) := by
  rcases (exclusive h).1 with empty | empty
  · exact ⟨right, by simp [empty], by simp⟩
  · exact ⟨left, by simp, by simp [empty]⟩

private def overlay (left right : ι → Option α) (i : ι) : Option α :=
  (left i).or (right i)

private def write [DecidableEq ι] (bank : ι → Option α) (slot : ι) (value : Option α)
    (i : ι) : Option α := if i = slot then value else bank i

/-- A push or clearing pop requires exactly the same slot update in the
    shared array. When a side is empty, all its slots are clear. This
    applies in either direction independently of the two circular heads. -/
theorem shared_write [DecidableEq ι] (active idle : ι → Option α) (clear : ∀ i, idle i = none)
    (slot : ι) (value : Option α) :
    overlay (write active slot value) idle = write (overlay active idle) slot value ∧
    overlay idle (write active slot value) = write (overlay idle active) slot value := by
  constructor <;> funext i <;> by_cases h : i = slot <;> simp [overlay, write, h, clear]

namespace FixedWait

/-- One enqueue followed by its delivery leaves the queue empty and moves
    its head one slot. Repeating it can choose the next enqueue address. -/
def headAfter (cap : Nat) : Nat → Nat
  | 0 => 0
  | n+1 =>
    let next := headAfter cap n + 1
    if next = cap then 0 else next

theorem choose_head (turns : Nat) (inside : turns < cap) : headAfter cap turns = turns := by
  induction turns with
  | zero => rfl
  | succ n ih =>
    have earlier : n < cap := by omega
    simp [headAfter, ih earlier, Nat.ne_of_lt inside]

inductive Cell (cap : Nat)
  | queued (slot : Fin cap)
  | raw (slot : Fin cap)
  deriving DecidableEq

/-- Observe a held entry across a one-entry wait, or an unread raw entry
    across dispatch of the first foreign CQE. The other entries in that
    batch are local and do not write the pending FIFO. -/
def probe [DecidableEq ι] (layout : Cell cap → ι) (queued raw : Fin cap) : Option Bool :=
  let p := layout (.queued queued)
  let r := layout (.raw raw)
  let blank := fun _ : ι => (none : Option Bool)
  if raw.val = 0 then
    if 0 < cap - 1 then write (write blank p (some false)) r (some true) p else none
  else write (write blank r (some true)) p (some false) r

theorem probe_agrees_iff [DecidableEq ι] (large : 2 ≤ cap) (layout : Cell cap → ι)
    (queued raw : Fin cap) :
    probe layout queued raw = probe id queued raw ↔
      layout (.queued queued) ≠ layout (.raw raw) := by
  have room : 0 < cap - 1 := by omega
  by_cases zero : raw.val = 0 <;>
    by_cases same : layout (.queued queued) = layout (.raw raw) <;>
    simp_all [probe, write, eq_comm]

/-- With fixed wait and queue addresses and unchanged copy order, all
    2*cap positions must remain distinct to preserve these observations. -/
theorem separate_banks [DecidableEq ι] (large : 2 ≤ cap) (layout : Cell cap → ι)
    (queuedDistinct : Function.Injective (fun i => layout (.queued i)))
    (rawDistinct : Function.Injective (fun i => layout (.raw i)))
    (preserves : ∀ i j, probe layout i j = probe id i j) : Function.Injective layout := by
  intro a b eq
  cases a with
  | queued i =>
    cases b with
    | queued j => exact congrArg Cell.queued (queuedDistinct eq)
    | raw j => exact False.elim (((probe_agrees_iff large layout i j).mp (preserves i j)) eq)
  | raw j =>
    cases b with
    | raw i => exact congrArg Cell.raw (rawDistinct eq)
    | queued i => exact False.elim (((probe_agrees_iff large layout i j).mp (preserves i j)) eq.symm)

end FixedWait
end Urex.MixedPoll
