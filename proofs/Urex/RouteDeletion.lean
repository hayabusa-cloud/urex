/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.RouteAdmission

namespace Urex.RouteTable.Deletion
open Admission

/-- Position in a lap starting at a specified physical slot. -/
def rank (base i : Slot k) : Nat :=
  if base.val ≤ i.val then i.val-base.val else 2^k-base.val+i.val

private theorem rank_lt (base i : Slot k) : rank base i < 2^k := by
  have := base.isLt; have := i.isLt
  unfold rank; split <;> omega

private theorem at_rank (base i : Slot k) : atStep base (rank base i) = i := by
  have bound := i.isLt
  have start := base.isLt
  apply Fin.ext
  by_cases le : base.val ≤ i.val
  · simp [atStep,rank,le,Nat.add_sub_of_le le,Nat.mod_eq_of_lt bound]
  · have sum : base.val+(2^k-base.val+i.val) = i.val+2^k := by omega
    simp [atStep,rank,le,sum,Nat.mod_eq_of_lt bound]

private theorem at_zero (base : Slot k) : atStep base 0 = base := by
  apply Fin.ext; simp [atStep,Nat.mod_eq_of_lt base.isLt]

private theorem at_lap (base : Slot k) : atStep base (2^k) = base := by
  apply Fin.ext; simp [atStep,Nat.mod_eq_of_lt base.isLt]

private theorem at_add (base : Slot k) (x d : Nat) :
    atStep (atStep base x) d = atStep base (x+d) := by
  apply Fin.ext; simp [atStep,Nat.mod_add_mod,Nat.add_assoc]

private theorem at_inj (base : Slot k) {x y : Nat} (hx : x < 2^k) (hy : y < 2^k) :
    atStep base x = atStep base y ↔ x = y := by
  have addr (j : Nat) : address (base.val:Int) k j = ((atStep base j).val:Int) := by simp [address,atStep]
  constructor
  · intro eq
    exact (Array.address_unique (base.val:Int) hx hy).mp (by rw [addr,addr,eq])
  · rintro rfl; rfl

private theorem from_home (base home : Slot k) (d : Nat) :
    atStep home d = atStep base (rank base home+d) := by
  rw [← at_add,at_rank]

private def Unique (a : Cells k α) : Prop :=
  ∀ i j t v w, a i = some (t,v) → a j = some (t,w) → i = j

/-- Viewed from a vacancy, each row is reachable along a linear probe
    interval. During deletion a single missing slot can be allowed. -/
private def Paths (base : Slot k) (a : Cells k α) (home : Nat → Slot k)
    (allowed : Nat → Nat → Prop) : Prop :=
  ∀ x < 2^k, ∀ t v, a (atStep base x) = some (t,v) →
    rank base (home t) ≤ x ∧ ∀ q, rank base (home t) ≤ q → q < x →
      (a (atStep base q)).isSome = true ∨ allowed q x

private theorem paths_of_valid {a : Cells k α} {home} (valid : Valid a home)
    (base : Slot k) (gap : a base = none) : Paths base a home (fun _ _ => False) := by
  intro x hx t v cell
  obtain ⟨d,hd,loc,_,before⟩ := find_spec.mp (valid _ _ _ cell)
  let h := rank base (home t)
  have hh : h < 2^k := rank_lt ..
  have linear : h+d < 2^k := by
    apply Classical.byContradiction
    intro wrap
    have back : atStep (home t) (2^k-h) = base := by
      rw [from_home]; change atStep base (h+(2^k-h)) = base
      rw [Nat.add_sub_of_le (by omega),at_lap]
    by_cases eq : d = 2^k-h
    · rw [eq,back] at loc; rw [← loc,gap] at cell; contradiction
    · have passed := before (2^k-h) (by omega)
      simp [walk,passes,back,gap] at passed
  have pos : h+d = x := (at_inj base linear hx).mp ((from_home base (home t) d).symm.trans loc)
  refine ⟨by change h ≤ x; omega,?_⟩
  intro q lo hi
  change h ≤ q at lo
  have passed := before (q-h) (by omega)
  have locQ : atStep (home t) (q-h) = atStep base q := by
    rw [from_home]; change atStep base (h+(q-h)) = _
    rw [Nat.add_sub_of_le lo]
  rw [walk,locQ] at passed
  cases hc : a (atStep base q) with
  | none => simp [hc,passes] at passed
  | some p => exact Or.inl rfl

private theorem valid_of_paths {a : Cells k α} {home} (base : Slot k)
    (unique : Unique a) (paths : Paths base a home (fun _ _ => False)) : Valid a home := by
  intro i t v cell
  let x := rank base i
  let h := rank base (home t)
  have hx : x < 2^k := rank_lt ..
  have pos : atStep base x = i := at_rank ..
  obtain ⟨lo,prior⟩ := paths x hx t v (pos ▸ cell)
  change h ≤ x at lo
  apply find_spec.mpr
  refine ⟨x-h,by omega,?_,by simp [passes,cell],?_⟩
  · rw [from_home]; change atStep base (h+(x-h)) = i
    rw [Nat.add_sub_of_le lo,pos]
  · intro d hd
    obtain live | impossible := prior (h+d) (by change h ≤ h+d; omega) (by omega)
    · rw [walk,from_home]; change passes (· != ·) t (a (atStep base (h+d))) = true
      cases found : a (atStep base (h+d)) with
      | none => simp [found] at live
      | some pair =>
        obtain ⟨u,w⟩ := pair
        have diff : u ≠ t := by
          rintro rfl
          have same := unique _ i _ _ _ found cell
          rw [← pos] at same
          have := (at_inj base (by omega) hx).mp same; omega
        simp [passes,diff]
    · contradiction

private def Gap (base : Slot k) (a : Cells k α) (home : Nat → Slot k) (i j : Nat) :=
  Paths base a home (fun q x => q = i ∧ j ≤ x)

private theorem read_write (base : Slot k) (a : Cells k α) (v) {x i}
    (hx : x < 2^k) (hi : i < 2^k) :
    write a (atStep base i) v (atStep base x) = if x=i then v else a (atStep base x) := by
  simp only [write,at_inj base hx hi]

private theorem open_gap {a : Cells k α} {home} (base : Slot k)
    (ok : Paths base a home (fun _ _ => False)) {i} (hi : i < 2^k) :
    Gap base (write a (atStep base i) none) home i (i+1) := by
  intro x hx t v hit
  rw [read_write base a _ hx hi] at hit
  split at hit
  · contradiction
  · obtain ⟨lo,before⟩ := ok x hx t v hit
    refine ⟨lo,?_⟩
    intro q hq qx
    rw [read_write base a _ (by omega) hi]
    by_cases eq : q = i
    · exact Or.inr ⟨eq,by omega⟩
    · simpa [eq] using before q hq qx

private theorem pass_gap {a : Cells k α} {home} {base : Slot k} {i j t v}
    (gap : Gap base a home i j) (cell : a (atStep base j) = some (t,v))
    (keep : i < rank base (home t)) : Gap base a home i (j+1) := by
  intro x hx u w hit
  obtain ⟨lo,before⟩ := gap x hx u w hit
  refine ⟨lo,?_⟩
  intro q hq qx
  obtain present | ⟨rfl,bound⟩ := before q hq qx
  · exact Or.inl present
  · apply Or.inr; refine ⟨rfl,?_⟩
    by_cases eq : x = j
    · subst x
      have names := (Prod.mk.inj (Option.some.inj (cell.symm.trans hit))).1
      subst u; omega
    · omega

/-- In the masked table a copy exchanges a live row and a vacancy. -/
private def shift (a : Cells k α) (dst src : Slot k) (p : Nat × α) :=
  write (write a dst (some p)) src none

private theorem shift_gap {a : Cells k α} {home} (base : Slot k) {i j t v}
    (ij : i < j) (hj : j < 2^k) (gap : Gap base a home i j)
    (cell : a (atStep base j) = some (t,v)) (move : rank base (home t) ≤ i) :
    Gap base (shift a (atStep base i) (atStep base j) (t,v)) home j (j+1) := by
  have hi : i < 2^k := by omega
  have read {x} (hx : x < 2^k) :
      shift a (atStep base i) (atStep base j) (t,v) (atStep base x) =
        if x=j then none else if x=i then some (t,v) else a (atStep base x) := by
    simp only [shift,read_write base _ _ hx hi,read_write base _ _ hx hj]
  intro x hx u w hit
  rw [read hx] at hit
  split at hit
  · contradiction
  · split at hit
    · rename_i eq
      subst x
      obtain ⟨rfl,rfl⟩ := Prod.mk.inj (Option.some.inj hit)
      refine ⟨move,?_⟩
      intro q hq qi
      have prior := (gap j hj _ _ cell).2 q hq (by omega)
      rw [read (by omega),ite_eq_right (by omega),ite_eq_right (by omega)]
      exact Or.inl (prior.resolve_right (by rintro ⟨rfl,_⟩; omega))
    · obtain ⟨lo,before⟩ := gap x hx u w hit
      refine ⟨lo,?_⟩
      intro q hq qx
      rw [read (by omega)]
      by_cases atJ : q=j
      · exact Or.inr ⟨atJ,by omega⟩
      · by_cases atI : q=i
        · subst q; simp [Nat.ne_of_lt ij]
        · have prior := before q hq qx
          exact Or.inl (by simpa [atI,atJ] using prior.resolve_right (fun z => atI z.1))

private theorem close_gap {a : Cells k α} {home} (base : Slot k) {i j}
    (ij : i < j) (gap : Gap base a home i j) (blank : a (atStep base j) = none) :
    Paths base a home (fun _ _ => False) := by
  intro x hx t v hit
  obtain ⟨lo,before⟩ := gap x hx t v hit
  refine ⟨lo,?_⟩
  intro q hq qx
  obtain present | ⟨rfl,bound⟩ := before q hq qx
  · exact Or.inl present
  · by_cases eq : x=j
    · subst x; rw [blank] at hit; contradiction
    · have blocked := before j (by omega) (by omega)
      simp [blank,Nat.ne_of_gt ij] at blocked

private theorem overwrite (a : Cells k α) (i : Slot k) (x y) :
    write (write a i x) i y = write a i y := by
  funext j; by_cases eq : j=i <;> simp [write,eq]

private theorem count_clear {a : Cells k α} {i t v} (cell : a i = some (t,v)) :
    occupied (write a i none)+1 = occupied a := by
  have restore : write a i (some (t,v)) = a := by
    funext j; by_cases eq : j=i <;> simp [write,eq,cell]
  have count := count_store (write a i none) i t v
  rw [overwrite,restore] at count
  simpa [write] using count.symm

private structure Contents (a : Cells k α) (count : Nat) (model : Nat → Option α) : Prop where
  unique : Unique a
  entries : ∀ t v, (∃ i, a i = some (t,v)) ↔ model t = some v
  size : occupied a = count

private def except (model : Nat → Option α) (t q : Nat) := if q=t then none else model q

private theorem clear_contents {a : Cells k α} {home} (valid : Valid a home) {i t v}
    (cell : a i = some (t,v)) :
    Contents (write a i none) (occupied a-1) (except (lookup a home) t) := by
  have old {j u w} (found : write a i none j = some (u,w)) : a j = some (u,w) ∧ j ≠ i := by
    by_cases eq : j=i
    · simp [write,eq] at found
    · exact ⟨by simpa [write,eq] using found,eq⟩
  refine ⟨fun j l _ _ _ one two => (unique_slot valid (old one).1 (old two).1).1,?_,?_⟩
  · intro u w
    constructor
    · rintro ⟨j,hit⟩
      obtain ⟨present,diff⟩ := old hit
      have ne : u ≠ t := by rintro rfl; exact diff (unique_slot valid present cell).1
      simpa [except,ne] using (lookup_iff valid u w).mpr ⟨j,present⟩
    · intro named
      by_cases eq : u=t
      · simp [except,eq] at named
      · obtain ⟨j,present⟩ := (lookup_iff valid u w).mp (by simpa [except,eq] using named)
        have diff : j ≠ i := by
          rintro rfl; exact eq (Prod.mk.inj (Option.some.inj (present.symm.trans cell))).1
        exact ⟨j,by simpa [write,diff] using present⟩
  · have := count_clear cell; omega

private def exchange (i j x : Slot k) := if x=i then j else if x=j then i else x

private theorem exchange_twice (i j x : Slot k) :
    exchange i j (exchange i j x) = x := by
  by_cases atI : x=i <;> by_cases atJ : x=j <;> simp_all [exchange]

private theorem shift_contents {a : Cells k α} {count model} (before : Contents a count model)
    {dst src t v} (empty : a dst = none) (found : a src = some (t,v)) :
    Contents (shift a dst src (t,v)) count model := by
  have apart : dst ≠ src := by rintro rfl; rw [empty] at found; contradiction
  have read (x) : shift a dst src (t,v) x = a (exchange dst src x) := by
    by_cases atDst : x=dst <;> by_cases atSrc : x=src <;>
      simp_all [shift,write,exchange]
  refine ⟨?_,?_,?_⟩
  · intro i j u v w one two
    rw [read] at one two
    have same := congrArg (exchange dst src) (before.unique _ _ _ _ _ one two)
    simpa only [exchange_twice] using same
  · intro u w; rw [← before.entries]; constructor
    · rintro ⟨x,hit⟩; exact ⟨_,(read x).symm.trans hit⟩
    · rintro ⟨x,hit⟩
      exact ⟨exchange dst src x,by rw [read,exchange_twice,hit]⟩
  · have filled := count_store a dst t v
    rw [empty] at filled
    have atSrc : write a dst (some (t,v)) src = some (t,v) := by simpa [write,Ne.symm apart] using found
    have cleared := count_clear atSrc
    change occupied (write (write a dst (some (t,v))) src none) = count
    simp only [Option.isSome_none, Bool.false_eq_true, ↓reduceIte] at filled
    have := before.size; omega

/-- Two unsigned masked distances in the physical table, in Go operand order. -/
def moves (width : Nat) (order : Nat → Nat → Bool) (h i j : Slot k) :=
  order (masked width k j.val h.val) (masked width k j.val i.val)

private theorem move_iff (width : Nat) (order : Nat → Nat → Bool)
    (compares : ∀ x y, order x y = decide (y ≤ x)) (fits : k ≤ width)
    (base h : Slot k) {i j} (homeBound : rank base h ≤ j) (ij : i < j) (hj : j < 2^k) :
    moves width order h (atStep base i) (atStep base j) = decide (rank base h ≤ i) := by
  have addr (q : Nat) : address (base.val:Int) k q = ((atStep base q).val:Int) := by simp [atStep,address]
  have eq := crossing (base.val:Int) width k (rank base h) i j fits homeBound ij hj
  simp only [addr,at_rank] at eq
  exact (compares ..).trans (decide_eq_decide.mpr eq)

/-- The physical machine copies into the hole and clears just its last
    position. Exhausting fuel before the terminating read is observable. -/
def run (width : Nat) (order : Nat → Nat → Bool) (pick : Slot k → Slot k → Slot k)
    (home : Nat → Slot k) : Nat → Cells k α → Slot k → Slot k → Option (Cells k α)
  | 0, _, _, _ => none
  | fuel+1, a, hole, cursor =>
    match a cursor with
    | none => some (write a hole none)
    | some p =>
      if moves width order (home p.1) hole cursor then
        run width order pick home fuel (write a hole (some p)) (pick hole cursor) (atStep cursor 1)
      else run width order pick home fuel a hole (atStep cursor 1)

private theorem run_complete (width : Nat) (order : Nat → Nat → Bool) (pick : Slot k → Slot k → Slot k)
    (compares : ∀ x y, order x y = decide (y ≤ x)) (advance : ∀ i j, pick i j = j)
    (fits : k ≤ width) (base : Slot k) (home : Nat → Slot k) (fuel : Nat) (a : Cells k α)
    (i j : Nat) (emptyBase : a base = none) (start : 0 < i) (ij : i < j) (bound : j ≤ 2^k)
    (room : 2^k+1 ≤ j+fuel)
    (gap : Gap base (write a (atStep base i) none) home i j)
    (contents : Contents (write a (atStep base i) none) count model) :
    ∃ post, run width order pick home fuel a (atStep base i) (atStep base j) = some post ∧
      Valid post home ∧ Contents post count model := by
  induction fuel generalizing a i j with
  | zero => omega
  | succ fuel ih =>
    let hole := atStep base i
    let cur := atStep base j
    let logical := write a hole none
    have hi : i < 2^k := by omega
    cases cell : a cur with
    | none =>
      have blank : logical cur = none := by
        unfold logical write; split <;> simp_all only
      exact ⟨logical,by change run width order pick home (fuel+1) a hole cur = some logical; rw [run,cell],
        valid_of_paths base contents.unique (close_gap base ij gap blank),contents⟩
    | some p =>
      obtain ⟨t,v⟩ := p
      have hj : j < 2^k := by
        by_cases eq : j=2^k
        · simp [cur,eq,at_lap,emptyBase] at cell
        · omega
      have apart : hole ≠ cur := fun e => Nat.ne_of_lt ij ((at_inj base hi hj).mp e)
      have maskedRow : logical cur = some (t,v) := by simpa [logical,write,apart.symm] using cell
      have homeBound := (gap j hj _ _ maskedRow).1
      have decideMove := move_iff width order compares fits base (home t) homeBound ij hj
      change moves width order (home t) hole cur = _ at decideMove
      have next : atStep cur 1 = atStep base (j+1) := at_add ..
      have fuelLeft : 2^k+1 ≤ (j+1)+fuel := by omega
      change ∃ post, run width order pick home (fuel+1) a hole cur = some post ∧ _
      simp only [run,cell,decideMove,next,advance]
      by_cases moving : rank base (home t) ≤ i
      · simp only [moving,decide_true,↓reduceIte]
        have h0 : base ≠ hole := by
          intro same
          have z := (at_inj base (x := 0) (Nat.pow_pos (by decide)) hi).mp ((at_zero base).trans same)
          omega
        have changed : shift logical hole cur (t,v) = write (write a hole (some (t,v))) cur none := by
          unfold shift logical; rw [overwrite]
        have g := shift_gap base ij hj gap maskedRow moving
        have c := shift_contents contents (by simp [logical,write] : logical hole = none) maskedRow
        rw [changed] at g c
        exact ih _ j (j+1) (by simpa [write,h0] using emptyBase) (by omega)
          (by omega) (by omega) fuelLeft g c
      · simp only [moving,decide_false]
        exact ih a i (j+1) emptyBase start (by omega) (by omega) fuelLeft
          (pass_gap gap maskedRow (by omega)) contents

/-- A finite observation of the fixed Go Delete branch. The query on a
    vacant stopping slot succeeds without changing the table. -/
def erase (width : Nat) (skip order : Nat → Nat → Bool) (pick : Slot k → Slot k → Slot k)
    (debit : Nat → Nat) (s : Table k α) (home : Nat → Slot k) (t : Nat) : Option (Table k α) := do
  let i ← findSlot skip s.cells home t
  match s.cells i with
  | none => return s
  | some _ =>
    let cells ← run width order pick home (2^k) s.cells i (atStep i 1)
    return ⟨cells,debit s.count⟩

theorem erase_refines (width : Nat) (order : Nat → Nat → Bool) (pick : Slot k → Slot k → Slot k)
    (compares : ∀ x y, order x y = decide (y ≤ x)) (advance : ∀ i j, pick i j = j)
    (fits : k ≤ width) (s : Table k α) (home : Nat → Slot k) (t : Nat)
    (good : Good s home) (slack : s.count < 2^k) :
    ∃ post, erase width (· != ·) order pick (·-1) s home t = some post ∧ Good post home ∧
      (∀ q, lookup post.cells home q = if q=t then none else lookup s.cells home q) ∧
      post.count = if (lookup s.cells home t).isSome then s.count-1 else s.count := by
  obtain ⟨base,emptyBase⟩ := vacancy.mp (good.2 ▸ slack)
  have total := (search_terminates s.cells home t).mpr (Or.inl ⟨base,emptyBase⟩)
  cases hit : findSlot (· != ·) s.cells home t with
  | none => simp [hit] at total
  | some i =>
    cases slot : s.cells i with
    | none =>
      have absent : lookup s.cells home t = none := by simp [lookup,hit,slot]
      refine ⟨s,by simp [erase,hit,slot],good,?_,by simp [absent]⟩
      intro q; by_cases eq : q=t <;> simp [eq,absent]
    | some pair =>
      obtain ⟨u,v⟩ := pair
      obtain ⟨_,_,_,stop,_⟩ := find_spec.mp hit
      have eq : u=t := by simpa [passes,slot] using stop
      subst u
      let idx := rank base i
      have inside : idx < 2^k := rank_lt ..
      have pos : atStep base idx = i := at_rank ..
      have positive : 0 < idx := by
        by_cases eq : idx=0
        · rw [eq,at_zero] at pos; rw [← pos,emptyBase] at slot; contradiction
        · omega
      have g := open_gap base (paths_of_valid good.1 base emptyBase) inside
      have c := clear_contents good.1 slot
      rw [← pos] at c
      obtain ⟨a,ran,valid,inventory⟩ := run_complete width order pick compares advance fits base home
        (2^k) s.cells idx (idx+1) emptyBase positive (by omega) (by omega) (by omega) g c
      rw [← at_add,pos] at ran
      let post : Table k α := ⟨a,s.count-1⟩
      have named : lookup s.cells home t = some v := (lookup_iff good.1 ..).mpr ⟨i,slot⟩
      refine ⟨post,by simp [erase,hit,slot,ran,post],
        ⟨valid,by change s.count-1 = occupied a; rw [inventory.size,good.2]⟩,?_,by simp [post,named]⟩
      intro q
      apply Option.ext
      intro w
      exact (lookup_iff valid q w).trans (inventory.entries q w)

private theorem full_run (width order) (pick : Slot k → Slot k → Slot k) (home : Nat → Slot k)
    (fuel : Nat) (a : Cells k α) (full : ∀ i, a i ≠ none) (i j : Slot k) :
    run width order pick home fuel a i j = none := by
  induction fuel generalizing a i j with
  | zero => rfl
  | succ fuel ih =>
    rw [run]
    cases cell : a j with
    | none => exact False.elim (full j cell)
    | some p =>
      dsimp only
      split
      · apply ih; intro q; by_cases eq : q=i <;> simp [write,eq,full]
      · exact ih _ full _ _

/-- Even a present token requires a pre-existing vacancy for backward
    shifting: the physical copy leaves its source live until the final clear. -/
theorem termination_iff (width : Nat) (order : Nat → Nat → Bool) (pick : Slot k → Slot k → Slot k)
    (compares : ∀ x y, order x y = decide (y ≤ x)) (advance : ∀ i j, pick i j = j)
    (fits : k ≤ width) (s : Table k α) (home : Nat → Slot k) (t : Nat) (good : Good s home) :
    (erase width (· != ·) order pick (·-1) s home t).isSome = true ↔ s.count < 2^k := by
  constructor
  · intro finished
    apply Classical.byContradiction
    intro noRoom
    have full (i) : s.cells i ≠ none := fun gap => noRoom (good.2 ▸ vacancy.mpr ⟨i,gap⟩)
    cases hit : findSlot (· != ·) s.cells home t with
    | none => simp [erase,hit] at finished
    | some i =>
      cases slot : s.cells i with
      | none => exact full i slot
      | some p => simp [erase,hit,slot,full_run width order pick home _ _ full] at finished
  · intro room
    obtain ⟨_,ran,_⟩ := erase_refines width order pick compares advance fits s home t good room
    simp [ran]

/-- The abstract table records only token ownership and logical size. -/
structure Dictionary (α : Type) where
  read : Nat → Option α
  count : Nat

inductive Edit (α : Type) where
  | put (token : Nat) (value : α)
  | remove (token : Nat)

def dictionaryStep (capacity : Nat) (m : Dictionary α) : Edit α → Option (Dictionary α)
  | .put t v =>
    if (m.read t).isSome || decide (m.count < capacity) then
      some ⟨fun q => if q=t then some v else m.read q,if (m.read t).isSome then m.count else m.count+1⟩
    else none
  | .remove t =>
    if m.count < capacity then
      some ⟨except m.read t,if (m.read t).isSome then m.count-1 else m.count⟩
    else none

def tableStep (width : Nat) (skip : Nat → Nat → Bool) (increment : Bool → Bool) (live : Bool)
    (order : Nat → Nat → Bool) (pick : Slot k → Slot k → Slot k) (debit : Nat → Nat)
    (home : Nat → Slot k) (s : Table k α) : Edit α → Option (Table k α)
  | .put t v => store skip increment live s home t v
  | .remove t => erase width skip order pick debit s home t

/-- Either both executions have reached a state, or the physical table
    cannot complete the requested probe or backshift. -/
inductive Represents (home : Nat → Slot k) : Option (Table k α) → Option (Dictionary α) → Prop
  | exhausted : Represents home none none
  | table {s m} (valid : Good s home) (count : s.count = m.count) (read : lookup s.cells home = m.read) :
      Represents home (some s) (some m)

private theorem present_iff {a : Cells k α} {home} (valid : Valid a home) (t : Nat) :
    (lookup a home t).isSome = true ↔ Present a t := by
  constructor
  · intro live
    cases found : lookup a home t with
    | none => simp [found] at live
    | some v =>
      obtain ⟨i,atI⟩ := (lookup_iff valid t v).mp found
      exact ⟨i,v,atI⟩
  · rintro ⟨i,v,atI⟩
    simp [(lookup_iff valid t v).mpr ⟨i,atI⟩]

private theorem stored_size {s post : Table k α} {home t v}
    (written : store (· != ·) Bool.not true s home t v = some post) :
    post.count = if (lookup s.cells home t).isSome then s.count else s.count+1 := by
  cases found : findSlot (· != ·) s.cells home t with
  | none => simp [store,found] at written
  | some i =>
    cases value : s.cells i <;> simp [store,found,value] at written <;>
      subst post <;> simp [lookup,found,value]

private theorem step_represents (width : Nat) (order : Nat → Nat → Bool) (pick : Slot k → Slot k → Slot k)
    (compares : ∀ x y, order x y = decide (y ≤ x)) (advance : ∀ i j, pick i j = j)
    (fits : k ≤ width) (home : Nat → Slot k) {s : Table k α} {m : Dictionary α}
    (good : Good s home) (count : s.count = m.count) (read : lookup s.cells home = m.read) (edit : Edit α) :
    Represents home (tableStep width (· != ·) Bool.not true order pick (·-1) home s edit)
      (dictionaryStep (2^k) m edit) := by
  cases edit with
  | put t v =>
    by_cases room : (m.read t).isSome = true ∨ m.count < 2^k
    · have canStop : s.count < 2^k ∨ Present s.cells t := by
        rcases room with named | free
        · exact Or.inr ((present_iff good.1 t).mp (read ▸ named))
        · exact Or.inl (count ▸ free)
      obtain ⟨post,written,valid,effect⟩ := store_refines good t v canStop
      have size := stored_size written
      simp only [tableStep,written,dictionaryStep,Bool.or_eq_true,decide_eq_true_eq,room,↓reduceIte]
      exact .table valid (by simpa [read,count] using size) (funext fun q => by simpa [read] using effect q)
    · have noSlot : findSlot (· != ·) s.cells home t = none := by
        cases hit : findSlot (· != ·) s.cells home t with
        | none => rfl
        | some i =>
          have stop := (search_terminates s.cells home t).mp (by simp [hit])
          apply False.elim; apply room
          rcases stop with spare | present
          · exact Or.inr (count ▸ good.2 ▸ vacancy.mpr spare)
          · exact Or.inl (read ▸ (present_iff good.1 t).mpr present)
      have failed : store (· != ·) Bool.not true s home t v = none := by simp [store,noSlot]
      simpa only [tableStep,failed,dictionaryStep,Bool.or_eq_true,decide_eq_true_eq,room,↓reduceIte] using
          (show Represents home (none : Option (Table k α)) none from .exhausted)
  | remove t =>
    by_cases room : m.count < 2^k
    · obtain ⟨post,ran,valid,effect,size⟩ := erase_refines width order pick compares advance fits s home t good (count ▸ room)
      simp only [tableStep,ran,dictionaryStep,room,↓reduceIte]
      exact .table valid (by simpa [read,count] using size) (funext fun q => by simpa [read,except] using effect q)
    · have iff := termination_iff width order pick compares advance fits s home t good
      rw [count] at iff
      cases ran : erase width (· != ·) order pick (·-1) s home t with
      | none => simpa [tableStep,dictionaryStep,room,ran] using
          (show Represents home (none : Option (Table k α)) none from .exhausted)
      | some post => exact False.elim (room (iff.mp (by simp [ran])))

def evaluate (step : σ → Edit α → Option σ) (initial : Option σ) (word : List (Edit α)) :=
  word.foldl (fun s e => s.bind (fun q => step q e)) initial

/-- Exact lookup, occupancy and termination on every finite mixed history,
    starting at the zero-filled constructor. Full tables are included. -/
theorem from_empty (width : Nat) (order : Nat → Nat → Bool) (pick : Slot k → Slot k → Slot k)
    (compares : ∀ x y, order x y = decide (y ≤ x)) (advance : ∀ i j, pick i j = j)
    (fits : k ≤ width) (home : Nat → Slot k) (word : List (Edit α)) :
    Represents home (evaluate (tableStep width (· != ·) Bool.not true order pick (·-1) home) (some empty) word)
      (evaluate (dictionaryStep (2^k)) (some ⟨fun _ => none,0⟩) word) := by
  have across (xs : List (Edit α)) {s m} (start : Represents home s m) :
      Represents home (evaluate (tableStep width (· != ·) Bool.not true order pick (·-1) home) s xs)
        (evaluate (dictionaryStep (2^k)) m xs) := by
    induction xs generalizing s m with
    | nil => exact start
    | cons e xs ih =>
      apply ih
      cases start with
      | exhausted => exact .exhausted
      | table g count read => exact step_represents width order pick compares advance fits home g count read e
  apply across
  refine .table (empty_good home) rfl ?_
  funext t
  apply Option.ext; intro v
  rw [lookup_iff (empty_good home).1]
  simp [empty]

end Urex.RouteTable.Deletion
