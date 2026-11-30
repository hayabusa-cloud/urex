/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.ChunkLoans
import Urex.Receive

namespace Urex.Callback

/-- Ordinary deliveries whose callback transforms the owner's state. The
    observation includes the callback that requested shutdown. -/
def scan (stop : σ → Bool) (visit : σ → α → σ) (s : σ) : List α → σ × List α
  | [] => (s, [])
  | x :: xs => if stop s then (s, []) else
      let rest := scan stop visit (visit s x) xs
      (rest.1, x :: rest.2)

theorem stopped (h : stop s = true) (xs : List α) :
    scan stop visit s xs = (s, []) := by cases xs <;> simp [scan,h]

theorem append (xs ys : List α) (s : σ) :
    scan stop visit s (xs ++ ys) =
      let first := scan stop visit s xs
      let tail := scan stop visit first.1 ys
      (tail.1, first.2 ++ tail.2) := by
  induction xs generalizing s with
  | nil => simp [scan]
  | cons x xs ih =>
    cases h : stop s <;> simp [scan,h,ih,stopped]

theorem stopped_suffix (xs ys : List α) (s : σ) (h : stop (scan stop visit s xs).1 = true) :
    scan stop visit s (xs ++ ys) = scan stop visit s xs := by
  simp [append,stopped h]

/-- The inner decoder tests immediately after each callback. The enclosing
    resident scan tests before entry, including for an empty decoder quantum. -/
def dispatch (after : σ → Bool) (visit : σ → α → σ) (s : σ) : List α → σ × List α
  | [] => (s, [])
  | x :: xs =>
    let t := visit s x
    if after t then (t, [x]) else
      let rest := dispatch after visit t xs
      (rest.1, x :: rest.2)

theorem dispatch_eq (xs : List α) (s : σ) (openAtEntry : stop s = false) :
    dispatch stop visit s xs = scan stop visit s xs := by
  induction xs generalizing s with
  | nil => rfl
  | cons x xs ih =>
    cases h : stop (visit s x) <;> simp [dispatch,scan,openAtEntry,h,ih,stopped]

def residents (entry after : σ → Bool) (visit : σ → α → σ) (s : σ) :
    List (List α) → σ × List α
  | [] => (s, [])
  | xs :: rest => if entry s then (s, []) else
      let here := dispatch after visit s xs
      let tail := residents entry after visit here.1 rest
      (tail.1, here.2 ++ tail.2)

theorem residents_eq (groups : List (List α)) (s : σ) :
    residents stop stop visit s groups = scan stop visit s groups.flatten := by
  induction groups generalizing s with
  | nil => rfl
  | cons xs more ih =>
    cases h : stop s
    · simp only [residents,h,Bool.false_eq_true,ite_false,dispatch_eq xs s h,ih,List.flatten_cons,append]
    · simp [residents,h,stopped h]

structure Chunk where
  provider : Nat
  endpoint : Receipt.Endpoint
  block : Nat
  generation : UInt64
  view : Receive.View

structure Loan where
  chunk : Chunk
  charge : Receipt.Reservation

def Loan.block (l : Loan) := l.chunk.block
def Loan.binding (l : Loan) : Receipt.Custody.Binding :=
  ⟨l.charge, l.chunk.endpoint, ChunkLoans.waiterAmount, false⟩

structure Block where
  generation : UInt64
  stop : Int
  byte : Int → UInt8

abbrev Arena := Nat → Block

/-- The host writes only the admitted suffix of this block. Other physical
    blocks and all positions below the old high-water mark retain their bytes. -/
def writeSuffix (a : Arena) (b : Nat) (hi : Int) (data : Int → UInt8) : Arena :=
  Receipt.Ledger.change a b {a b with stop := hi, byte := fun i =>
    if (a b).stop ≤ i ∧ i < hi then data i else (a b).byte i}

structure Intact (loan : Loan) (snapshot : Int → UInt8) (a : Arena) : Prop where
  generation : (a loan.block).generation = loan.chunk.generation
  bound : loan.chunk.view.stop ≤ (a loan.block).stop
  bytes : ∀ i, loan.chunk.view.first ≤ i → i < loan.chunk.view.stop → (a loan.block).byte i = snapshot i

private theorem Intact.transport {a b : Arena} (h : Intact loan snapshot a)
    (same : b loan.block = a loan.block) : Intact loan snapshot b :=
  ⟨same ▸ h.generation, same ▸ h.bound, same ▸ h.bytes⟩

/-- Histories between issue and the holder's return. A rotation may install
    arbitrary new contents, but requires the actual pin count to be zero. -/
inductive Writes (loan : Loan) : Arena → Arena → Prop where
  | nil : Writes loan a a
  | append (prior : Writes loan start a) (b : Nat) (hi : Int) (data : Int → UInt8)
      (extendsEnd : (a b).stop ≤ hi) : Writes loan start (writeSuffix a b hi data)
  | rotate (prior : Writes loan start a) (b : Nat) (replacement : Block)
      (history : ChunkLoans.History Loan.block ChunkLoans.pin ChunkLoans.unpin held count)
      (heldHere : loan ∈ held) (free : count.onBlock b = 0) :
      Writes loan start (Receipt.Ledger.change a b replacement)

theorem Writes.intact (steps : Writes loan start finish) (atIssue : Intact loan snapshot start) :
    Intact loan snapshot finish := by
  induction steps with
  | nil => exact atIssue
  | append prior b hi data room ih =>
    by_cases same : loan.block = b
    · subst b
      refine ⟨by simpa [writeSuffix,Receipt.Ledger.change] using ih.generation, ?_, ?_⟩
      · simpa [writeSuffix,Receipt.Ledger.change] using Int.le_trans ih.bound room
      · intro i lo lt
        have before : ¬ ( _ ≤ i) := Int.not_le.mpr (Int.lt_of_lt_of_le lt ih.bound)
        simpa [writeSuffix,Receipt.Ledger.change,before] using ih.bytes i lo lt
    · exact ih.transport (by simp [writeSuffix,Receipt.Ledger.change,same])
  | rotate prior b replacement history present free ih =>
    rw [history.exact] at free
    simp only [ChunkLoans.inventory, Int.natCast_eq_zero, List.count_eq_zero] at free
    have other : loan.block ≠ b := fun e => free (List.mem_map.mpr ⟨loan,present,e⟩)
    exact ih.transport (Receipt.Ledger.change_other _ _ _ _ other)

end Urex.Callback
