/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.RouteTable

namespace Urex.RouteTable.Array

/-- A direct slot machine for Go's deletion loop after cutting at a vacancy.
    The old value at the moving hole stays in memory until the final clear. -/
def run (move : Nat → Nat → Nat → Bool) : Nat → List (Option Entry) → Nat → Nat → List (Option Entry)
  | 0, a, hole, _ => a.set hole none
  | fuel+1, a, hole, j =>
    match a[j]? with
    | some (some e) =>
      if move e.home hole j then run move fuel (a.set hole (some e)) j (j+1)
      else run move fuel a hole (j+1)
    | _ => a.set hole none

private theorem set_here (pre post : List α) (old new : α) :
    (pre ++ old :: post).set pre.length new = pre ++ new :: post := by
  induction pre with
  | nil => rfl
  | cons x pre ih => simp [ih]

private theorem read_here (pre post : List α) (head : α) :
    (pre ++ head :: post)[pre.length]? = some head := by simp

private theorem get_cursor (pre tail : List (Option Entry)) (ghost : Option Entry)
    (kept : List Entry) (x : Option Entry) :
    (pre ++ ghost :: (kept.map some ++ x :: tail))[pre.length+1+kept.length]? = some x := by
  have row := read_here (pre ++ ghost :: kept.map some) tail x
  simpa [List.append_assoc,Nat.add_assoc,Nat.add_comm,Nat.add_left_comm] using row

theorem in_place (move) (xs : List Entry) (pre tail : List (Option Entry))
    (ghost : Option Entry) (kept : List Entry) :
    run move (xs.length+1) (pre ++ ghost :: (kept.map some ++ xs.map some ++ none::tail))
      pre.length (pre.length+1+kept.length) =
      pre ++ compact move pre.length kept xs ++ none::tail := by
  induction xs generalizing pre ghost kept with
  | nil =>
    simp only [List.map_nil,List.append_nil,run,get_cursor,compact]
    simp [List.append_assoc]
  | cons x xs ih =>
    have read := get_cursor pre (xs.map some ++ none::tail) ghost kept (some x)
    simp only [List.length_cons,List.map_cons,List.append_assoc,List.cons_append] at read ⊢
    rw [run,read]
    simp only [compact]
    split
    · rename_i moving
      rw [set_here]
      have next := ih (pre ++ some x :: kept.map some) (some x) []
      simpa [List.append_assoc,Nat.add_assoc,Nat.add_comm,Nat.add_left_comm] using next
    · rename_i staying
      have next := ih pre ghost (kept++[x])
      simpa [List.append_assoc,Nat.add_assoc,Nat.add_comm,Nat.add_left_comm] using next

/-- Memory is indexed by the physical address. A cut after a vacancy
    enumerates the array from any chosen rotation. -/
abbrev Memory := Int → Option Entry

def image (base : Int) (k : Nat) (a : Memory) : List (Option Entry) :=
  List.ofFn fun i : Fin (2^k) => a (address base k i)

def writeSlot (a : Memory) (i : Int) (value : Option Entry) : Memory :=
  fun j => if j = i then value else a j

theorem address_unique (base : Int) {k i j : Nat} (inI : i < 2^k) (inJ : j < 2^k) :
    address base k i = address base k j ↔ i = j := by
  simp only [address,Int.emod_add_cancel_left]
  rw [Int.emod_eq_of_lt (by omega) (by omega),Int.emod_eq_of_lt (by omega) (by omega)]
  omega

theorem next_slot (base : Int) (width k j : Nat) (word : k ≤ width) :
    masked width k (address base k j + 1) 0 = (address base k (j+1)).toNat := by
  unfold masked
  rw [masked_distance _ _ _ word]
  simp [address,← Int.add_assoc,Int.emod_add_emod]

theorem image_write (base : Int) (k i : Nat) (a : Memory) (value : Option Entry) (inside : i < 2^k) :
    image base k (writeSlot a (address base k i) value) = (image base k a).set i value := by
  apply List.ext_getElem (by simp [image])
  intro j lhs _
  have inJ : j < 2^k := by simpa [image] using lhs
  by_cases eq : j = i
  · subst j; simp [image,writeSlot]
  · have ne : address base k j ≠ address base k i := fun same => eq ((address_unique base inJ inside).mp same)
    simp [image,writeSlot,Ne.symm eq,ne]

def runRing (base : Int) (k : Nat) (move : Nat → Nat → Nat → Bool) (nextHole : Nat → Nat → Nat) : Nat → Memory → Nat → Nat → Memory
  | 0, a, hole, _ => writeSlot a (address base k hole) none
  | fuel+1, a, hole, j =>
    match a (address base k j) with
    | none => writeSlot a (address base k hole) none
    | some e =>
      if move e.home hole j then
        runRing base k move nextHole fuel (writeSlot a (address base k hole) (some e)) (nextHole hole j) (j+1)
      else runRing base k move nextHole fuel a hole (j+1)

theorem ring_view (base : Int) (k : Nat) (move nextHole) (advance : ∀ i j, nextHole i j = j)
    (fuel : Nat) (a : Memory) (i j : Nat)
    (hole : i < 2^k) (room : j+fuel ≤ 2^k) :
    image base k (runRing base k move nextHole fuel a i j) = run move fuel (image base k a) i j := by
  induction fuel generalizing a i j with
  | zero => exact image_write base k i a none hole
  | succ fuel ih =>
    have slot : j < 2^k := by omega
    have next : j+1+fuel ≤ 2^k := by omega
    have read : (image base k a)[j]? = some (a (address base k j)) := by
      simp [image,slot]
    simp only [runRing,run,read]
    cases atJ : a (address base k j) with
    | none => simp [image_write, hole]
    | some e =>
      cases moving : move e.home i j with
      | false => simpa [moving] using ih a i (j+1) hole next
      | true => simp [moving,advance,ih _ _ _ slot next,image_write _ _ i _ _ hole]

theorem physical_erase (base : Int) (k : Nat) (move nextHole) (advance : ∀ i j, nextHole i j = j)
    (a : Memory)
    (left right : List Entry) (old : Entry) (tail : List (Option Entry))
    (before : image base k a = left.map some ++ some old :: (right.map some ++ none::tail)) :
    image base k (runRing base k move nextHole (right.length+1) a left.length (left.length+1)) =
      eraseAt move left right ++ none::tail := by
  have size := congrArg List.length before
  simp [image] at size
  rw [ring_view _ _ _ _ advance _ _ _ _ (by omega) (by omega),before]
  simpa [eraseAt] using in_place move right (left.map some) tail (some old) []

private theorem probe_append (t : Nat) (e : Entry) (cells tail : List (Option Entry))
    (found : probe t cells = some e) : probe t (cells++tail) = some e := by
  induction cells with
  | nil => contradiction
  | cons cell cells ih =>
    cases cell with
    | none => contradiction
    | some x =>
      by_cases hit : x.token = t <;> simp_all [probe]

theorem probe_tail (t h : Nat) (e : Entry) (cells tail : List (Option Entry))
    (found : probe t (cells.drop h) = some e) : probe t ((cells++tail).drop h) = some e := by
  have inRange : h ≤ cells.length := by
    apply Nat.le_of_not_gt
    intro past
    rw [List.drop_eq_nil_of_le (by omega)] at found
    contradiction
  rw [List.drop_append_of_le_length inRange]
  exact probe_append t e _ tail found

end Urex.RouteTable.Array
