/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.RouteArray

namespace Urex.RouteTable.Admission

abbrev Slot (k : Nat) := Fin (2^k)
abbrev Cells (k : Nat) (α : Type) := Slot k → Option (Nat × α)

variable {k : Nat} {α : Type}

/-- The slot reached after `d` iterations from a hash home. -/
def atStep (h : Slot k) (d : Nat) : Slot k :=
  ⟨(h.val+d) % 2^k, Nat.mod_lt _ (Nat.pow_pos (by decide))⟩

theorem step_mask (h : Slot k) (d width : Nat) (fits : k ≤ width) :
    masked width k ((atStep h d).val+1) 0 = (atStep h (d+1)).val := by
  have addr (n : Nat) : address (h.val:Int) k n = ((atStep h n).val:Int) := by
    simp [atStep,address]
  simpa [addr] using Array.next_slot (h.val:Int) width k d fits

theorem covers_lap (h i : Slot k) : ∃ d < 2^k, atStep h d = i := by
  have ih := i.isLt
  have hh := h.isLt
  by_cases order : h.val ≤ i.val
  · refine ⟨i.val-h.val,by omega,Fin.ext ?_⟩
    simp only [atStep,Nat.add_sub_of_le order,Nat.mod_eq_of_lt ih]
  · refine ⟨2^k-h.val+i.val,by omega,Fin.ext ?_⟩
    have sum : h.val + (2^k-h.val+i.val) = i.val+2^k := by omega
    simp [atStep,sum,Nat.mod_eq_of_lt ih]

def passes (skip : Nat → Nat → Bool) (t : Nat) (cell : Option (Nat × α)) :=
  cell.any fun e => skip e.1 t

/-- A finite observation of the Go loop. `none` says it passed all those
    cells. The runtime needs no fuel counter. -/
def search (p : Nat → Bool) : Nat → Nat → Option Nat
  | _, 0 => none
  | i, fuel+1 => if p i then search p (i+1) fuel else some i

theorem search_none (p : Nat → Bool) (start fuel : Nat) :
    search p start fuel = none ↔ ∀ j, start ≤ j → j < start+fuel → p j = true := by
  induction fuel generalizing start with
  | zero => simp [search]; omega
  | succ f ih =>
    simp only [search]
    cases head : p start <;> simp only [Bool.false_eq_true,↓reduceIte,reduceCtorEq,ih]
    · constructor
      · intro h; contradiction
      · intro all; have := all start (by omega) (by omega); simp_all
    · constructor
      · intro tail j lo hi
        by_cases eq : j = start
        · simpa [eq] using head
        · exact tail j (by omega) (by omega)
      · intro all j lo hi; exact all j (by omega) (by omega)

theorem search_some (p : Nat → Bool) (start fuel d : Nat) :
    search p start fuel = some d ↔ start ≤ d ∧ d < start+fuel ∧
      p d = false ∧ ∀ j, start ≤ j → j < d → p j = true := by
  induction fuel generalizing start with
  | zero => simp [search]; omega
  | succ f ih =>
    simp only [search]
    cases head : p start <;> simp only [Bool.false_eq_true,↓reduceIte,Option.some.injEq,ih]
    · constructor
      · rintro rfl; exact ⟨by omega,by omega,head,by omega⟩
      · rintro ⟨lo,_,_,prior⟩; apply Classical.byContradiction; intro ne
        have := prior start (by omega) (by omega); simp_all
    · constructor
      · rintro ⟨lo,hi,hit,prior⟩
        refine ⟨by omega,by omega,hit,?_⟩
        intro j lower upper; by_cases eq : j = start
        · simpa [eq] using head
        · exact prior j (by omega) upper
      · rintro ⟨lo,hi,hit,prior⟩
        have ne : d ≠ start := fun eq => by simp_all
        exact ⟨by omega,by omega,hit,fun j l u => prior j (by omega) u⟩

def walk (skip : Nat → Nat → Bool) (a : Cells k α) (home : Nat → Slot k) (t j : Nat) :=
  passes skip t (a (atStep (home t) j))

def findSlot (skip : Nat → Nat → Bool) (a : Cells k α) (home : Nat → Slot k) (t : Nat) : Option (Slot k) :=
  (search (walk skip a home t) 0 (2^k)).map (atStep (home t))

def Present (a : Cells k α) (t : Nat) := ∃ i v, a i = some (t,v)

/-- Even a full table can find an existing name. A missing name and no
    vacancy make the unbounded Go loop traverse the same cells forever. -/
theorem search_terminates (a : Cells k α) (home : Nat → Slot k) (t : Nat) :
    (findSlot (· != ·) a home t).isSome = true ↔ (∃ i, a i = none) ∨ Present a t := by
  let p := walk (· != ·) a home t
  have eq : (findSlot (· != ·) a home t).isSome = true ↔ ¬ search p 0 (2^k) = none := by
    change ((search p 0 (2^k)).map _).isSome = true ↔ _
    cases search p 0 (2^k) <;> simp
  rw [eq,search_none]
  constructor
  · intro n; apply Classical.byContradiction; intro absent
    apply n
    intro j _ _
    cases slot : a (atStep (home t) j) with
    | none => exact False.elim (absent (Or.inl ⟨_,slot⟩))
    | some e =>
      have ne : e.1 ≠ t := fun hit => absent (Or.inr ⟨_,e.2,by simpa [← hit] using slot⟩)
      simp [p,walk,passes,slot,ne]
  · intro existsStop all
    obtain ⟨i,stop⟩ : ∃ i, passes (· != ·) t (a i) = false := by
      rcases existsStop with ⟨i,gap⟩ | ⟨i,v,hit⟩
      · exact ⟨i,by simp [gap,passes]⟩
      · exact ⟨i,by simp [hit,passes]⟩
    obtain ⟨d,lt,pos⟩ := covers_lap (home t) i
    have through := all d (by omega) (by omega)
    simp [p,walk,pos,stop] at through

/-- The physical occurrence of each entry is the first stopping slot of its
    own probe. This single invariant implies uniqueness of live names. -/
def Valid (a : Cells k α) (home : Nat → Slot k) : Prop :=
  ∀ i t v, a i = some (t,v) → findSlot (· != ·) a home t = some i

theorem unique_slot {a : Cells k α} {home} (valid : Valid a home) {i j t v w}
    (one : a i = some (t,v)) (two : a j = some (t,w)) : i = j ∧ v = w := by
  have same := Option.some.inj ((valid i t v one).symm.trans (valid j t w two))
  subst j; exact ⟨rfl, (Prod.mk.inj (Option.some.inj (one.symm.trans two))).2⟩

def write (a : Cells k α) (i : Slot k) (v : Option (Nat × α)) : Cells k α :=
  fun j => if j = i then v else a j

theorem find_spec {a : Cells k α} {home : Nat → Slot k} {t i} :
    findSlot (· != ·) a home t = some i ↔ ∃ d < 2^k,
      atStep (home t) d = i ∧ passes (· != ·) t (a i) = false ∧
      ∀ j < d, walk (· != ·) a home t j = true := by
  simp only [findSlot,Option.map_eq_some_iff,search_some,Nat.zero_le,Nat.zero_add,true_and,true_implies]
  constructor
  · rintro ⟨d,⟨lt,stop,prior⟩,rfl⟩; exact ⟨d,lt,rfl,stop,prior⟩
  · rintro ⟨d,lt,rfl,stop,prior⟩; exact ⟨d,⟨lt,stop,prior⟩,rfl⟩

theorem store_valid {a : Cells k α} {home : Nat → Slot k} (valid : Valid a home) {t i}
    (found : findSlot (· != ·) a home t = some i) (v : α) :
    Valid (write a i (some (t,v))) home := by
  obtain ⟨d,lt,pos,stop,prior⟩ := find_spec.mp found
  intro j u w isLive
  by_cases changed : j = i
  · subst j
    obtain ⟨rfl,rfl⟩ : t = u ∧ v = w := by simpa [write] using isLive
    apply find_spec.mpr; refine ⟨d,lt,pos,by simp [write,passes],?_⟩
    intro s earlier
    have old := prior s earlier
    have diff : atStep (home t) s ≠ i := by
      intro same
      have : passes (· != ·) t (a i) = true := by simpa [walk,same] using old
      simp_all
    simpa [walk,write,diff] using old
  · have old : a j = some (u,w) := by simpa [write,changed] using isLive
    have other := valid j u w old
    have ne : t ≠ u := by
      rintro rfl; exact changed (Option.some.inj (other.symm.trans found))
    obtain ⟨m,room,loc,last,previous⟩ := find_spec.mp other
    apply find_spec.mpr; refine ⟨m,room,loc,by simpa [write,changed] using last,?_⟩
    intro s earlier
    by_cases same : atStep (home u) s = i
    · simp [walk,write,same,passes,ne]
    · simpa [walk,write,same] using previous s earlier

def lookup (a : Cells k α) (home : Nat → Slot k) (t : Nat) : Option α := do
  let i ← findSlot (· != ·) a home t
  let x ← a i
  return x.2

theorem lookup_iff {a : Cells k α} {home} (valid : Valid a home) (t : Nat) (v : α) :
    lookup a home t = some v ↔ ∃ i, a i = some (t,v) := by
  constructor
  · intro result
    cases hit : findSlot (· != ·) a home t with
    | none => simp [lookup,hit] at result
    | some i =>
      obtain ⟨_,_,_,stop,_⟩ := find_spec.mp hit
      cases slot : a i with
      | none => simp [lookup,hit,slot] at result
      | some e =>
        obtain ⟨u,w⟩ := e
        have name : u = t := by simpa [slot,passes] using stop
        have value : w = v := by simpa [lookup,hit,slot] using result
        exact ⟨i,by simpa [← name,← value] using slot⟩
  · rintro ⟨i,slot⟩; simp [lookup,valid _ _ _ slot,slot]

theorem store_lookup {a : Cells k α} {home} (valid : Valid a home) {t i}
    (found : findSlot (· != ·) a home t = some i) (v : α) (q : Nat) :
    lookup (write a i (some (t,v))) home q = if q = t then some v else lookup a home q := by
  have future := store_valid valid found v
  by_cases eq : q = t
  · subst q; simp only [↓reduceIte]; exact (lookup_iff future ..).mpr ⟨i,by simp [write]⟩
  · simp only [eq,↓reduceIte]
    apply Option.ext; intro w; rw [lookup_iff future,lookup_iff valid]
    constructor
    · rintro ⟨j,cell⟩; by_cases same : j = i
      · simp [write,same,Ne.symm eq] at cell
      · exact ⟨j,by simpa [write,same] using cell⟩
    · rintro ⟨j,cell⟩
      have different : j ≠ i := by
        rintro rfl; obtain ⟨_,_,_,stop,_⟩ := find_spec.mp found
        simp [passes,cell,eq] at stop
      exact ⟨j,by simpa [write,different] using cell⟩

def occupied (a : Cells k α) := (List.ofFn a).countP Option.isSome

theorem vacancy {a : Cells k α} : occupied a < 2^k ↔ ∃ i, a i = none := by
  have len : (List.ofFn a).length = 2^k := by simp
  have bound := List.countP_le_length (p := Option.isSome) (l := List.ofFn a)
  unfold occupied
  constructor
  · intro lt; apply Classical.byContradiction; intro full
    have eq := (List.countP_eq_length (l := List.ofFn a) (p := Option.isSome)).mpr (by
      intro cell mem; obtain ⟨i,rfl⟩ := List.mem_ofFn.mp mem
      cases h : a i with
      | none => exact False.elim (full ⟨i,h⟩)
      | some => rfl)
    omega
  · rintro ⟨i,gap⟩
    have ne : (List.ofFn a).countP Option.isSome ≠ (List.ofFn a).length := by
      intro eq; have h := List.countP_eq_length.mp eq none (List.mem_ofFn.mpr ⟨i,gap⟩); contradiction
    omega

private theorem cells_write (a : Cells k α) (i : Slot k) (value) :
    List.ofFn (write a i value) = (List.ofFn a).set i.val value := by
  apply List.ext_getElem (by simp); intro j _ rhs
  rw [List.getElem_set rhs]; simp only [List.getElem_ofFn,write]
  by_cases same : i.val = j
  · subst j; simp
  · have diff : (⟨j,by simpa using rhs⟩ : Slot k) ≠ i := fun eq => same (congrArg Fin.val eq).symm
    simp [diff,same]

theorem count_store (a : Cells k α) (i : Slot k) (t : Nat) (v : α) :
    occupied (write a i (some (t,v))) = occupied a + if (a i).isSome then 0 else 1 := by
  unfold occupied
  rw [cells_write,List.countP_set (by simp)]
  simp only [List.getElem_ofFn,Fin.eta,Option.isSome_some,↓reduceIte]
  cases slot : a i with
  | none => simp
  | some e =>
    have pos := (List.countP_pos_iff (p := Option.isSome) (l := List.ofFn a)).mpr
      ⟨some e,List.mem_ofFn.mpr ⟨i,slot⟩,rfl⟩
    simp only [Option.isSome_some,↓reduceIte,Nat.add_zero]; omega

structure Table (k : Nat) (α : Type) where
  cells : Cells k α
  count : Nat

def Good (s : Table k α) (home : Nat → Slot k) := Valid s.cells home ∧ s.count = occupied s.cells

def empty : Table k α := ⟨fun _ => none,0⟩

theorem empty_good (home : Nat → Slot k) : Good (empty : Table k α) home := by
  constructor
  · intro i t v h; contradiction
  · apply Eq.symm; apply List.countP_eq_zero.mpr
    intro x mem; obtain ⟨i,rfl⟩ := List.mem_ofFn.mp mem; simp [empty]

/-- The fixed Go branch computes the slot, increments only on a vacancy, and
    publishes a live record. The model makes the extracted operands explicit. -/
def store (skip : Nat → Nat → Bool) (increment : Bool → Bool) (live : Bool)
    (s : Table k α) (home : Nat → Slot k) (t : Nat) (v : α) : Option (Table k α) := do
  let i ← findSlot skip s.cells home t
  let count := s.count + if increment (s.cells i).isSome then 1 else 0
  return ⟨write s.cells i (if live then some (t,v) else none),count⟩

theorem store_refines {s : Table k α} {home} (valid : Good s home) (t : Nat) (v : α)
    (canStop : s.count < 2^k ∨ Present s.cells t) :
    ∃ post, store (· != ·) Bool.not true s home t v = some post ∧ Good post home ∧
      ∀ q, lookup post.cells home q = if q = t then some v else lookup s.cells home q := by
  have total := (search_terminates s.cells home t).mpr (canStop.imp_left (by
    intro room; exact vacancy.mp (by simpa [← valid.2] using room)))
  cases hit : findSlot (· != ·) s.cells home t with
  | none => simp [hit] at total
  | some i =>
    let post : Table k α := ⟨write s.cells i (some (t,v)),s.count + if (s.cells i).isSome then 0 else 1⟩
    refine ⟨post,?_,⟨store_valid valid.1 hit v,?_⟩,store_lookup valid.1 hit v⟩
    · cases slot : s.cells i <;> simp [post,store,hit,slot]
    · change s.count + _ = occupied (write s.cells i (some (t,v)))
      rw [count_store,valid.2]

/-- The actual fixed-table loop starts at eight, doubles at every taken
    guard and stops at the first sufficient power. -/
inductive Sizing (budget : Nat) : Nat → Nat → Prop
  | stop {n} (enough : 2*budget ≤ n) : Sizing budget n n
  | grow {n final} (small : n < 2*budget) (next : Sizing budget (2*n) final) : Sizing budget n final

theorem sizing_total (budget n : Nat) (pos : 0 < n) : ∃ final, Sizing budget n final := by
  by_cases room : 2*budget ≤ n
  · exact ⟨n,.stop room⟩
  · obtain ⟨final,next⟩ := sizing_total budget (2*n) (by omega)
    exact ⟨final,.grow (by omega) next⟩
termination_by 2*budget-n

theorem sizing_exact {budget n final} (run : Sizing budget n final) {k : Nat} (power : n = 2^k) :
    (∃ j ≥ k, final = 2^j) ∧ 2*budget ≤ final ∧ final ≤ max n (4*budget) := by
  induction run generalizing k with
  | stop enough => exact ⟨⟨k,by omega,power⟩,enough,by omega⟩
  | @grow n final small next ih =>
    obtain ⟨⟨j,up,last⟩,fits,cap⟩ := ih (k := k+1) (by simp [power,Nat.pow_succ,Nat.mul_comm])
    exact ⟨⟨j,by omega,last⟩,fits,by omega⟩

/-- The framed constructor admits at most one listener target and two
    target lanes per resident. Each lane can also retain its one control. -/
theorem framed_capacity {residents final : Nat} (run : Sizing (4*residents+2) 8 final) :
    (∃ k ≥ 3, final = 2^k) ∧ 4*residents+2 < final ∧ final ≤ 16*residents+8 := by
  obtain ⟨power,lo,hi⟩ := sizing_exact run (k := 3) (by decide)
  exact ⟨power,by omega,by omega⟩

theorem found_live {a : Cells k α} {home t i}
    (found : findSlot (· != ·) a home t = some i) :
    (a i).isSome = (lookup a home t).isSome := by
  cases row : a i <;> simp [lookup,found,row]

/-- An abstract publication carries the current partial map and cardinality.
    The credit on a fresh key is independent of table layout. -/
def publish (m : Nat → Option α) (t : Nat) (v : α) := fun q => if q = t then some v else m q

def nextCount (m : Nat → Option α) (n t : Nat) := n + if (m t).isSome then 0 else 1

inductive Funded (limit : Nat) : (Nat → Option α) → Nat → List (Nat × α) → Prop
  | nil {m n} : Funded limit m n []
  | cons {m n t v tail} (credit : (m t).isSome = true ∨ n < limit)
      (rest : Funded limit (publish m t v) (nextCount m n t) tail) : Funded limit m n ((t,v)::tail)

def replay (home : Nat → Slot k) : Table k α → List (Nat × α) → Option (Table k α)
  | s, [] => some s
  | s, (t,v)::rest => (store (· != ·) Bool.not true s home t v).bind fun next => replay home next rest

def latest : (Nat → Option α) → List (Nat × α) → (Nat → Option α)
  | m, [] => m
  | m, (t,v)::rest => latest (publish m t v) rest

/-- No assumed unique keys, starting cluster, or successful concrete
    probe in the history. Repeated metadata changes spend no extra credit. -/
theorem funded_replay {limit n} {home : Nat → Slot k} {m : Nat → Option α} {xs}
    (space : limit ≤ 2^k) (funded : Funded limit m n xs) (s : Table k α)
    (good : Good s home) (size : s.count = n) (agrees : lookup s.cells home = m) :
    ∃ post, replay home s xs = some post ∧ Good post home ∧ lookup post.cells home = latest m xs := by
  induction funded generalizing s with
  | nil => exact ⟨s,rfl,good,agrees⟩
  | @cons m n t v tail credit rest ih =>
    have ready : s.count < 2^k ∨ Present s.cells t := by
      rcases credit with prior | spare
      · right; rw [← agrees] at prior
        cases h : lookup s.cells home t with
        | none => simp [h] at prior
        | some old => obtain ⟨i,live⟩ := (lookup_iff good.1 t old).mp h; exact ⟨i,old,live⟩
      · left; omega
    obtain ⟨next,step,nextGood,keys⟩ := store_refines good t v ready
    have card : next.count = nextCount m n t := by
      cases h : findSlot (· != ·) s.cells home t with
      | none => simp [store,h] at step
      | some i =>
        have atI := found_live h
        rw [agrees] at atI
        simp [store,h] at step; subst next
        simp only [nextCount,← size,← atI]; cases s.cells i <;> simp
    have state : lookup next.cells home = publish m t v := by funext q; simpa [publish,agrees] using keys q
    obtain ⟨post,run,holds,obs⟩ := ih next nextGood card state
    exact ⟨post,by simp [replay,step,run],holds,obs⟩

theorem from_constructor {limit : Nat} (home : Nat → Slot k) {xs : List (Nat × α)}
    (space : limit ≤ 2^k) (funded : Funded limit (fun _ => none) 0 xs) :
    ∃ post, replay home empty xs = some post ∧ Good post home ∧
      lookup post.cells home = latest (fun _ => none) xs := by
  apply funded_replay space funded empty (empty_good home) rfl
  funext q; apply Option.ext; intro v; rw [lookup_iff (empty_good home).1]
  simp [empty]

end Urex.RouteTable.Admission
