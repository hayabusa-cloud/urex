/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.PumpRotation

namespace Urex.Receipt.Pump.Cycle
open Admission Rotation

/-- Aligned orders use one visit per resident plus an input-only visit
    on a send start. Each direction has one rank in [0,2n). -/
def resident (n b step : Nat) :=
  if b/2 + step ≥ n then b/2 + step - n else b/2 + step

theorem positions {n b step : Nat} (base : b < 2*n) (part : step < n + b%2) :
    let i := resident n b step
    i < n ∧
    ((step ≠ 0 ∨ b%2 = 0) ↔ b%2 ≤ 2*step ∧ 2*step < 2*n+b%2 ∧
      slot (2*n-1) b (2*step-b%2) = 2*i) ∧
    (step < n ↔ b%2 ≤ 2*step+1 ∧ 2*step+1 < 2*n+b%2 ∧
      slot (2*n-1) b (2*step+1-b%2) = 2*i+1) := by
  simp only [resident, slot]
  (repeat' split) <;> omega

theorem covers {n b j : Nat} (valid : j < 2*n) :
    let step := (j+b%2)/2
    let part := (j+b%2)%2
    step < n + b%2 ∧ 2*step + part = j+b%2 ∧
      ∀ i k : Nat, k < 2 → 2*i + k = j+b%2 → i = step ∧ k = part := by
  dsimp
  refine ⟨by omega, by omega, ?_⟩
  intros
  omega

/-- Under the admission hypotheses, masking a direction is equivalent
    to omitting its offer. Only the full turn runs both operations. -/
theorem segment_eq (rx tx : Bool) (s : Supply) (d : Demand) :
    visit (segment rx tx) s d = visit checked s ⟨rx && d.recv, tx && d.send⟩ := by
  rcases d with ⟨r,w⟩
  cases rx <;> cases tx <;> cases r <;> cases w <;> rfl

theorem pair (code : Code) (src : code = checked) (s : Supply) (r w : Bool) :
    let both := visit code s ⟨r,w⟩
    let a := visit code s ⟨r,false⟩
    let b := visit code a.supply ⟨false,w⟩
    both.supply = b.supply ∧ both.readRefused = a.readRefused ∧
      both.sent = b.sent ∧ both.refused = b.refused := by
  simp only [fun s d => (visit_exact code src s d).1, fun s d => (visit_exact code src s d).2.1,
    fun s d => (visit_exact code src s d).2.2.1, fun s d => (visit_exact code src s d).2.2.2,
    Bool.false_eq_true, ↓reduceIte, and_self]

/-- Expanding a joint visit into two positions preserves the restart
    fold. Only the rank-zero receive can be held at the front. -/
theorem pair_record (a : Scan) (step i : Nat) (r p w : Bool) :
    record (record a step (2*i) r false false) (step+1) (2*i+1) false p w =
      let first := r && a.pick.isNone
      let picked := if first && step != 0 then some (2*i) else a.pick
      ⟨picked.or (if w then some (2*i+1) else none),
       a.front || (first && step == 0), a.posted || p, a.waiting || w⟩ := by
  cases a with
  | mk pick front posted waiting =>
    cases pick <;> cases r <;> cases step <;> simp [record, Option.or]

def offer (b : Nat) (on : Nat → Bool) (j : Nat) : Demand :=
  if (b+j)%2 = 0 then ⟨on j,false⟩ else ⟨false,on j⟩

def sweep (m b : Nat) (on : Nat → Bool) : List Demand :=
  (List.range m).map (offer b on)

@[simp] theorem length (m b on) : (sweep m b on).length = m := by simp [sweep]

theorem at_rank {m j : Nat} (lt : j < m) (b on) :
    (sweep m b on)[j]? = some (offer b on j) := by
  simp [sweep, List.getElem?_range lt]

private theorem take {m j : Nat} (le : j ≤ m) (b on) :
    (sweep m b on).take j = sweep j b on := by
  simp only [sweep, ← List.map_take, List.take_range, Nat.min_eq_left le]

private theorem total (ds : List Demand) :
    earlierCount ds = (ds.filter Demand.recv).length + (ds.filter Demand.send).length := by
  induction ds with
  | nil => rfl
  | cons d ds ih =>
    rcases d with ⟨r,w⟩
    cases r <;> cases w <;> simp [earlierCount, Demand.count, ih] <;> omega

private theorem offers_eq (j b : Nat) (on : Nat → Bool) :
    earlierCount (sweep j b on) = ((List.range j).filter on).length := by
  induction j with
  | zero => rfl
  | succ j ih =>
    simp only [total, sweep, List.range_succ, List.map_append, List.map_singleton,
      List.filter_append, List.length_append] at *
    simp only [offer] at *
    split <;> cases e : on j <;> simp [e] <;> omega

def lost (code : Code) (s : Supply) (ds : List Demand) (i : Nat) :=
  readRefused code s ds i || refused code s ds i

/-- At most one direction is offered at a position. -/
theorem lost_iff (code : Code) (src : code = checked) (s : Supply)
    {m i : Nat} (valid : i < m) (b on) :
    lost code s (sweep m b on) i ↔
    on i ∧ let ds := sweep i b on
           if (b+i)%2 = 0 then
             s.reads ≤ (ds.filter Demand.recv).length ∨ s.width ≤ earlierCount ds
           else s.width ≤ earlierCount ds ∧ (s.width ≤ s.reads ∨ ds.any Demand.send) := by
  have get := at_rank valid b on
  rw [lost, Bool.or_eq_true, refused_at code src get]
  simp only [readRefused, get, fun s d => (visit_exact code src s d).2.2.2, take (Nat.le_of_lt valid)]
  simp only [Bool.and_eq_true, Bool.not_eq_true', Reader.missed_iff code src, send_missed_iff code src]
  unfold offer
  split <;> simp [total]

/-- The exceptional supply is a usable reserve with no ordinary credit. -/
def Shared (s : Supply) := s.width = 0 ∨ 0 < s.reads

private theorem predecessor {i b : Nat} (prior : 0 < i) (read : (b+i)%2 = 0) (on) :
    ((sweep i b on).filter Demand.recv).length < i := by
  have len := length i b on
  conv => rhs; rw [← len]
  apply List.length_filter_lt_length_iff_exists.mpr
  refine ⟨offer b on (i-1), List.mem_map.mpr ⟨i-1, List.mem_range.mpr (by omega), rfl⟩, ?_⟩
  simp [offer, show (b+(i-1))%2 ≠ 0 by omega]

private theorem earlier_write {i b : Nat} (write : (b+i)%2 ≠ 0)
    (many : 1 < i) : (sweep i b (fun _ => true)).any Demand.send := by
  apply List.any_eq_true.mpr
  refine ⟨offer b (fun _ => true) (i-2), List.mem_map.mpr ⟨i-2, List.mem_range.mpr (by omega), rfl⟩, ?_⟩
  simp [offer, show (b+(i-2))%2 ≠ 0 by omega]

/-- Each missed offer costs at least width positions. Even the last
    protected read has a preceding write position or is the first read. -/
theorem protects (code : Code) (src : code = checked) {s : Supply} (shared : Shared s)
    {m b i on} (valid : i < m) (miss : lost code s (sweep m b on) i) : s.width ≤ i := by
  have cnt : earlierCount (sweep i b on) ≤ i := by
    rw [offers_eq]
    simpa using List.length_filter_le on (List.range i)
  have cap := capacities s
  have h := ((lost_iff code src s valid b on).mp miss).2
  dsimp only at h
  split at h
  next read =>
    by_cases zero : i = 0
    · subst i
      simp [sweep, earlierCount] at h
      unfold Shared at shared
      omega
    have := predecessor (Nat.pos_of_ne_zero zero) read on
    omega
  next => omega

theorem saturated (code : Code) (src : code = checked) {s : Supply} (shared : Shared s)
    {m i : Nat} (valid : i < m) (b : Nat) (used : s.width ≤ i) :
    lost code s (sweep m b (fun _ => true)) i := by
  rw [lost_iff code src s valid]
  have full : earlierCount (sweep i b (fun _ => true)) = i := by
    rw [offers_eq, List.filter_eq_self.mpr (by simp), List.length_range]
  refine ⟨rfl, ?_⟩
  dsimp only
  split
  · exact Or.inr (by omega)
  next write =>
    refine ⟨by omega, ?_⟩
    by_cases all : s.width ≤ s.reads
    · exact Or.inl all
    unfold Shared at shared
    exact Or.inr (earlier_write write (by omega))

private theorem front_iff (code : Code) (src : code = checked) {s : Supply} (shared : Shared s)
    (ds : List Demand) : hold code s ds = readRefused code s ds 0 := by
  cases eq : readRefused code s ds 0
  · simp [hold, eq]
  have no : posted code s ds = false := by
    apply Bool.eq_false_iff.mpr
    intro h
    have := Reader.positive code src h
    cases get : ds[0]? with
    | none => simp [readRefused, get] at eq
    | some d =>
      simp only [readRefused, get, fun a e => (visit_exact code src a e).2.2.2,
        Bool.and_eq_true, Bool.not_eq_true', Reader.missed_iff code src] at eq
      simp at eq
      unfold Shared at shared
      omega
  simp [hold, eq, no]

/-- Both projections keep the first refusal. When a posted write and a
    waiting write coincide with a refused front read, only writers move.
    Even tags use the read projection, odd tags the write projection. -/
def rotate (code : Code) (s : Supply) (ds : List Demand) :=
  readRefused code s ds 0 && posted code s ds && (first code s ds).isSome

def movement (code : Code) (s : Supply) (ds : List Demand) (x : Nat) :=
  if rotate code s ds then some (if x%2 = 0 then 0 else 2) else cut code s ds

/-- Writers keep the logical position. Reader positions lag by h
    residents. Both projections start with the same direction. -/
def project (n b h x : Nat) :=
  if x%2 = 0 then rank (2*n-1) (2*h) b else b

theorem project_valid {n b h : Nat} (base : b < 2*n) (lag : h < n) (x : Nat) :
    project n b h x < 2*n ∧ project n b h x % 2 = b%2 := by
  unfold project rank
  (repeat' split) <;> omega

def separate (n b j : Nat) :=
  if (b+j)/2 ≥ n then (b+j)/2 - n else (b+j)/2

def reader (n i h : Nat) := if i < h then i+n-h else i-h

/-- A separated visit uses the logical index when recording a refusal
    and the physical index when checking eligibility. The inverse rank
    in each projection is unique by Rotation.cyclic. -/
theorem separate_position {n b h j : Nat} (base : b < 2*n) (lag : h < n) (step : j < 2*n) :
    let i := separate n b j
    let d := (b+j)%2
    let r := if d = 0 then reader n i h else i
    i < n ∧ r < n ∧ slot (2*n-1) b j = 2*i+d ∧
      slot (2*n-1) (project n b h d) j = 2*r+d := by
  dsimp only [separate, reader, project, rank, slot]
  (repeat' split) <;> omega

def resume (n b h : Nat) (a : Scan) : Nat × Nat :=
  if a.front then
    if a.posted && a.waiting then
      (if b+2 = 2*n then 0 else b+2, if h+1 = n then 0 else h+1)
    else (b,h)
  else match a.pick with
    | none => (0,0)
    | some i => (i,h)

private theorem shift_both {n b h} (base : b < 2*n) (lag : h < n)
    (even : b%2 = 0) (x : Nat) :
    let v := if b+2 = 2*n then 0 else b+2
    let u := if h+1 = n then 0 else h+1
    v < 2*n ∧ u < n ∧ project n v u x =
      slot (2*n-1) (project n b h x) (if x%2 = 0 then 0 else 2) := by
  dsimp only [project, rank, slot]
  (repeat' split) <;> omega

private theorem shift {n b h j : Nat} (base : b < 2*n) (lag : h < n) (step : j < 2*n) (x : Nat) :
    project n (slot (2*n-1) b j) h x = slot (2*n-1) (project n b h x) j := by
  unfold project rank slot
  (repeat' split) <;> omega

/-- The owner fold implements both movements in one scan. No earlier
    projection of an endpoint or connection is needed for the next turn. -/
theorem project_scan (code : Code) (src : code = checked) (s : Supply)
    {n b h : Nat} (base : b < 2*n) (lag : h < n) (on : Nat → Bool) (x : Nat) :
    let ds := sweep (2*n) b on
    let a := (List.range ds.length).foldl (fun a i => record a i (slot (2*n-1) b i)
      (readRefused code s ds i) (sent code s ds i) (refused code s ds i)) {}
    let p := resume n b h a
    p.1 < 2*n ∧ p.2 < n ∧ project n p.1 p.2 x =
      restart (2*n-1) (project n b h x) (movement code s ds x) := by
  dsimp only
  rw [fold_scan]
  let ds := sweep (2*n) b on
  have size : ds.length = 2*n := length _ _ _
  by_cases front : readRefused code s ds 0
  · have even : b%2 = 0 := by
      have e := front
      simp only [ds, readRefused, at_rank (show 0 < 2*n by omega), (visit_exact code src _ _).2.2.2] at e
      unfold offer at e
      split at e <;> simp_all
    by_cases contention : posted code s ds && (first code s ds).isSome
    · simpa [resume, movement, rotate, restart, front, contention, ds] using shift_both base lag even x
    · have pv := project_valid base lag x
      have quiet := Bool.eq_false_iff.mpr contention
      unfold ds at front quiet
      simp [resume, movement, rotate, cut, hold, restart, front, quiet, base, lag, slot]
      omega
  · have no := Bool.eq_false_iff.mpr front
    unfold ds at no
    simp only [resume, movement, rotate, cut, hold, restart, no, Bool.false_and,
      Bool.false_eq_true, ↓reduceIte]
    cases eq : (List.range (sweep (2*n) b on).length).find? (pending code s (sweep (2*n) b on)) with
    | none => simp [project, rank]; omega
    | some j =>
      have hj := List.mem_range.mp (List.find?_range_eq_some.mp eq).2.1
      rw [length] at hj
      simp only [Option.map_some, Option.getD_some]
      refine ⟨?_, lag, shift base lag hj x⟩
      unfold slot
      split <;> omega

theorem project_sweep {n b h : Nat} (base : b < 2*n) (lag : h < n) (x m : Nat) (on) :
    sweep m (project n b h x) on = sweep m b on := by
  unfold sweep
  have same : offer (project n b h x) on = offer b on := by
    funext j
    have := (project_valid base lag x).2
    unfold offer
    split <;> split <;> first | rfl | omega
  rw [same]

private theorem no_rotation (code : Code) (src : code = checked) {s : Supply} (shared : Shared s)
    (ds : List Demand) : rotate code s ds = false := by
  have h := front_iff code src shared ds
  unfold hold at h
  unfold rotate
  revert h
  cases readRefused code s ds 0 <;> cases posted code s ds <;> cases (first code s ds).isSome <;> decide

theorem first_lost (code : Code) (src : code = checked) {s : Supply}
    {x : Nat} (ordinary : Shared s ∨ x%2 = 0) (ds : List Demand) :
    movement code s ds x = (List.range ds.length).find? (lost code s ds) := by
  by_cases yes : readRefused code s ds 0
  · have len : 0 < ds.length := by cases ds <;> simp_all [readRefused]
    have picked : (List.range ds.length).find? (lost code s ds) = some 0 :=
      List.find?_range_eq_some.mpr ⟨by simp [lost, yes], List.mem_range.mpr len, by simp⟩
    rw [picked, movement]
    split
    next h =>
      have even := ordinary.resolve_left (fun shared => by simp [no_rotation code src shared] at h)
      rw [ite_eq_left even]
    next h =>
      simp [rotate, yes] at h
      have held : hold code s ds := by
        cases post : posted code s ds <;> simp_all [hold]
      simp [cut, held]
  · have eq : pending code s ds = lost code s ds := by
      funext i
      cases i <;> simp [pending, lost, yes]
    simp [movement, rotate, cut, hold, yes, eq]

/-- One missed turn. The tag is offered and refused at its current
    direction. The resulting position is computed by the same restart
    fold as for the resident code. -/
def Miss (code : Code) (last x b : Nat) (s : Supply) (next : Nat) :=
  ∃ on, let ds := sweep (last+1) b on
        lost code s ds (rank last b x) ∧ next = restart last b (movement code s ds x)

theorem step_bound (code : Code) (src : code = checked) {s : Supply} (shared : Shared s)
    {last x b next} (live : x ≤ last) (base : b ≤ last) (miss : Miss code last x b s next) :
    next ≤ last ∧ rank last next x + s.width ≤ rank last b x := by
  obtain ⟨on, h, rfl⟩ := miss
  have dist := (cyclic base base live).2.2.1
  obtain ⟨k, first, failed, le⟩ := find_le (Nat.lt_succ_of_le dist) h
  have wk := protects code src shared (by omega) failed
  rw [first_lost code src (.inl shared), length, first]
  exact ⟨(cyclic base (Nat.le_trans le dist) live).1, by
    simp only [restart, Option.map_some, Option.getD_some]
    have := advance base live le
    omega⟩

theorem step_sharp (code : Code) (src : code = checked) {s : Supply} (shared : Shared s)
    {last x b} (live : x ≤ last) (base : b ≤ last) (le : s.width ≤ rank last b x) :
    Miss code last x b s (slot last b s.width) := by
  have dist := (cyclic base base live).2.2.1
  refine ⟨fun _ => true, saturated code src shared (Nat.lt_succ_of_le dist) b le, ?_⟩
  rw [first_lost code src (.inl shared), length]
  have eq : (List.range (last+1)).find? (lost code s (sweep (last+1) b (fun _ => true))) = some s.width := by
    apply List.find?_range_eq_some.mpr
    refine ⟨saturated code src shared (by omega) b (Nat.le_refl _), List.mem_range.mpr (by omega), ?_⟩
    intro j lt
    simp only [Bool.not_eq_true']
    exact Bool.eq_false_iff.mpr (fun h => Nat.not_le_of_lt lt (protects code src shared (by omega) h))
  rw [eq]
  rfl

def Misses (code : Code) (last x : Nat) : Nat → List Supply → Prop
  | _, [] => True
  | b, s::ss => ∃ next, Miss code last x b s next ∧ Misses code last x next ss

/-- For either direction, the whole capacity counts, including every
    odd credit. There is no rounding down at a resident boundary. -/
theorem window_iff (code : Code) (src : code = checked) {last x b}
    (live : x ≤ last) (base : b ≤ last) (ss : List Supply) (supply : ∀ s ∈ ss, Shared s) :
    Misses code last x b ss ↔ (ss.map Supply.width).sum ≤ rank last b x := by
  induction ss generalizing b with
  | nil => simp [Misses]
  | cons s ss ih =>
    have ok := supply s (by simp)
    have tail : ∀ t ∈ ss, Shared t := fun t h => supply t (by simp [h])
    rw [Misses, List.map_cons, List.sum_cons]
    constructor
    · rintro ⟨next, miss, rest⟩
      obtain ⟨bound, le⟩ := step_bound code src ok live base miss
      have := (ih bound tail).mp rest
      omega
    · intro enough
      have le : s.width ≤ rank last b x := by omega
      have dist := (cyclic base base live).2.2.1
      refine ⟨_, step_sharp code src ok live base le,
        (ih (cyclic base (Nat.le_trans le dist) live).1 tail).mpr ?_⟩
      have := advance base live le
      omega

/-- The parity of the distance tells which direction starts a sweep. -/
private theorem parity {last x b : Nat} (size : last%2 = 1) (base : b ≤ last) :
    (b + rank last b x)%2 = x%2 := by
  unfold rank
  split <;> omega

private theorem reserve {s : Supply} (sole : ¬Shared s) : s.width = 1 ∧ s.reads = 0 := by
  have := capacities s
  unfold Shared at sole
  omega

private theorem write_iff (code : Code) (src : code = checked) {s : Supply} (sole : ¬Shared s)
    {m i : Nat} (valid : i < m) (b on) :
    refused code s (sweep m b on) i ↔
    (b+i)%2 ≠ 0 ∧ on i ∧ (sweep i b on).any Demand.send := by
  rw [refused_at code src (at_rank valid b on), send_missed_iff code src,
    take (Nat.le_of_lt valid), (reserve sole).1, (reserve sole).2]
  have enough : (sweep i b on).any Demand.send → 1 ≤ earlierCount (sweep i b on) := by
    intro earlier
    obtain ⟨w, mem, yes⟩ := List.any_eq_true.mp earlier
    have := List.length_pos_of_mem (List.mem_filter.mpr ⟨mem, yes⟩)
    rw [total]
    omega
  unfold offer
  split
  next h => simp [h]
  · simp only [Bool.toNat_false, Nat.add_zero, ne_eq]
    grind

private theorem read_iff (code : Code) (src : code = checked) {s : Supply} (sole : ¬Shared s)
    {m i : Nat} (valid : i < m) (b on) :
    readRefused code s (sweep m b on) i ↔ (b+i)%2 = 0 ∧ on i := by
  simp only [readRefused, at_rank valid b on, fun a e => (visit_exact code src a e).2.2.2,
    Bool.and_eq_true, Bool.not_eq_true', Reader.missed_iff code src, (reserve sole).2]
  unfold offer
  split <;> simp_all

private theorem write_late (code : Code) (src : code = checked) {s : Supply} (sole : ¬Shared s)
    {m b i on} (valid : i < m) (miss : refused code s (sweep m b on) i) : 2 ≤ i := by
  obtain ⟨odd, _, prior⟩ := (write_iff code src sole valid b on).mp miss
  obtain ⟨w, mem, yes⟩ := List.any_eq_true.mp prior
  obtain ⟨j, lt, rfl⟩ := List.mem_map.mp mem
  rw [List.mem_range] at lt
  unfold offer at yes
  split at yes <;> simp at yes <;> omega

/-- With the reserve alone, the first write is protected. Starting
    at a read, even the write at rank one cannot be a restart. -/
private theorem after_first (code : Code) (src : code = checked) {s : Supply} (sole : ¬Shared s)
    {m b k on} (valid : k < m) (wait : pending code s (sweep m b on) k) :
    2 - b%2 ≤ k := by
  simp only [pending, Bool.or_eq_true, Bool.and_eq_true, bne_iff_ne] at wait
  rcases wait with ⟨nz, read⟩ | write
  · have := ((read_iff code src sole valid b on).mp read).1
    omega
  · have := write_late code src sole valid write
    omega

private theorem busy_cut (code : Code) (src : code = checked) {s : Supply} (sole : ¬Shared s)
    {m b i : Nat} (valid : i < m) (miss : refused code s (sweep m b (fun _ => true)) i) :
    cut code s (sweep m b (fun _ => true)) = some (2 - b%2) := by
  have two := write_late code src sole valid miss
  obtain ⟨j, eq, le, _⟩ := writer_cut code src (by simpa using valid) miss
  rw [weight, (reserve sole).1, (reserve sole).2] at le
  unfold cut at eq ⊢
  split at eq
  · simp at eq le
    omega
  next held =>
    rw [ite_eq_right held, length]
    apply List.find?_range_eq_some.mpr
    refine ⟨?_, List.mem_range.mpr (by omega), ?_⟩
    · rw [pending, Bool.or_eq_true]
      left
      rw [Bool.and_eq_true, bne_iff_ne, read_iff code src sole (by omega)]
      exact ⟨by omega, by omega, rfl⟩
    · intro k lt
      simp only [Bool.not_eq_true']
      exact Bool.eq_false_iff.mpr (fun h => Nat.not_le_of_lt lt (after_first code src sole (by omega) h))

/-- A writer can miss a reserve-only sweep precisely if a previous
    writer can take that credit. Charge one direction from a send start
    and two from a receive start. -/
def cost (s : Supply) (d : Nat) :=
  if s.reads = 0 ∧ 0 < s.width then 1 + d%2 else s.width

theorem writer_bound (code : Code) (src : code = checked) {s : Supply}
    {last x b next} (size : last%2 = 1) (live : x ≤ last) (write : x%2 = 1) (base : b ≤ last)
    (miss : Miss code last x b s next) :
    next ≤ last ∧ rank last next x + cost s (rank last b x) ≤ rank last b x := by
  by_cases shared : Shared s
  · rw [cost, ite_eq_right (by unfold Shared at shared; omega)]
    exact step_bound code src shared live base miss
  obtain ⟨on, h, rfl⟩ := miss
  have d := (cyclic base base live).2.2.1
  have odd := parity size base (x := x)
  rw [lost, Bool.or_eq_true, read_iff code src shared (Nat.lt_succ_of_le d)] at h
  have wait := h.resolve_left (by omega)
  obtain ⟨k, pick, lo, le⟩ := writer_cut code src (by simpa using Nat.lt_succ_of_le d) wait
  have lower : 2-b%2 ≤ k := by
    rw [weight, (reserve shared).1, (reserve shared).2] at lo
    unfold cut at pick
    split at pick
    · simp at pick lo
      omega
    exact after_first code src shared (by omega) (List.find?_range_eq_some.mp pick).1
  have cap := reserve shared
  rw [movement]
  split
  next h =>
    have front := ((Bool.and_eq_true _ _).mp ((Bool.and_eq_true _ _).mp h).1).1
    have even := ((read_iff code src shared (by omega) b on).mp front).1
    have hi := write_late code src shared (Nat.lt_succ_of_le d) wait
    simp only [write, Nat.one_ne_zero, ↓reduceIte, restart, Option.map_some, Option.getD_some]
    refine ⟨(cyclic base (by omega : 2 ≤ last) live).1, ?_⟩
    have := advance base live hi
    unfold cost
    split <;> omega
  simp only [restart, pick, Option.map_some, Option.getD_some]
  refine ⟨(cyclic base (Nat.le_trans le d) live).1, ?_⟩
  have := advance base live le
  unfold cost
  split <;> omega

theorem writer_sharp (code : Code) (src : code = checked) {s : Supply}
    {last x b} (size : last%2 = 1) (live : x ≤ last) (write : x%2 = 1) (base : b ≤ last)
    (le : cost s (rank last b x) ≤ rank last b x) :
    Miss code last x b s (slot last b (cost s (rank last b x))) := by
  by_cases shared : Shared s
  · have eq : cost s (rank last b x) = s.width := by
      rw [cost, ite_eq_right (by unfold Shared at shared; omega)]
    rw [eq] at le ⊢
    exact step_sharp code src shared live base le
  have d := (cyclic base base live).2.2.1
  have odd := parity size base (x := x)
  have cap := reserve shared
  have eq : cost s (rank last b x) = 2-b%2 := by unfold cost; split <;> omega
  rw [eq] at le ⊢
  have wait : refused code s (sweep (last+1) b (fun _ => true)) (rank last b x) :=
    (write_iff code src shared (Nat.lt_succ_of_le d) _ _).mpr
      ⟨by omega, rfl, earlier_write (by omega) (by omega)⟩
  exact ⟨fun _ => true, by simp [lost, wait], by
    rw [movement]
    split
    next h =>
      have front := ((Bool.and_eq_true _ _).mp ((Bool.and_eq_true _ _).mp h).1).1
      have even := ((read_iff code src shared (by omega) b (fun _ => true)).mp front).1
      simp [write, restart, show b%2 = 0 by omega]
    simp [restart, busy_cut code src shared (Nat.lt_succ_of_le d) wait]⟩

/-- Worst-case number of local submissions by a continuously ready
    writer. A grant starts the next slice at worst distance. -/
def grants (last d : Nat) : List Supply → Nat
  | [] => 0
  | s::ss => if d < cost s d then 1 + grants last last ss else grants last (d-cost s d) ss

/-- Each sweep uses its actual offers and restart, including on a grant. -/
def Window (code : Code) (last x : Nat) : Nat → List Supply → List Round → Prop
  | _, [], rs => rs = []
  | b, s::ss, rs => ∃ on tail,
      let d := rank last b x
      let ds := sweep (last+1) b on
      on d ∧ rs = ⟨s, sweep d b on, false⟩ :: tail ∧
        Window code last x (restart last b (movement code s ds x)) ss tail

private theorem opportunity (code : Code) (src : code = checked) (s : Supply)
    {last x b : Nat} (size : last%2 = 1) (live : x ≤ last) (write : x%2 = 1) (base : b ≤ last)
    {on : Nat → Bool} (enabled : on (rank last b x)) (tail : List Round) :
    let d := rank last b x
    Service.opportunities (⟨s, sweep d b on, false⟩ :: tail) =
      (if lost code s (sweep (last+1) b on) d then 0 else 1) + Service.opportunities tail := by
  have valid := Nat.lt_succ_of_le (cyclic base base live).2.2.1
  have odd := (parity size base).trans write
  have eq : lost code s (sweep (last+1) b on) (rank last b x) =
      Round.blocked ⟨s, sweep (rank last b x) b on, false⟩ := by
    apply Bool.eq_iff_iff.mpr
    rw [lost_iff code src s valid]
    simp [enabled, odd, Round.blocked]
  dsimp only
  rw [eq]
  cases h : Round.blocked ⟨s, sweep (rank last b x) b on, false⟩ <;>
    simp [Service.opportunities, h, Nat.add_comm]

private theorem monotone (s : Supply) {a b : Nat} (le : a ≤ b) (enough : cost s a ≤ a) :
    cost s b ≤ b ∧ a - cost s a ≤ b - cost s b := by
  unfold cost at *
  split at enough <;> split <;> omega

private theorem compare {last d e : Nat} (ss : List Supply) (hd : d ≤ last) (he : e ≤ last) :
    grants last d ss ≤ grants last e ss + if d < e then 1 else 0 := by
  induction ss generalizing d e with
  | nil => simp [grants]
  | cons s ss ih =>
    have a := ih (Nat.le_refl last) (Nat.le_trans (Nat.sub_le e (cost s e)) he)
    have b := ih (Nat.le_trans (Nat.sub_le d (cost s d)) hd) (Nat.le_refl last)
    have c := ih (Nat.le_trans (Nat.sub_le d (cost s d)) hd) (Nat.le_trans (Nat.sub_le e (cost s e)) he)
    by_cases ok : cost s e ≤ e ∧ e ≤ d
    · have := monotone s ok.2 ok.1
      simp only [grants]
      (repeat' first | split | split at a | split at b | split at c) <;> omega
    simp only [grants]
    (repeat' first | split | split at a | split at b | split at c) <;> omega

private theorem least (code : Code) (src : code = checked) {last x b}
    (size : last%2 = 1) (live : x ≤ last) (write : x%2 = 1) (base : b ≤ last)
    {ss rs} (hist : Window code last x b ss rs) : grants last (rank last b x) ss ≤ Service.opportunities rs := by
  induction ss generalizing b rs with
  | nil => simp [grants]
  | cons s ss ih =>
    obtain ⟨on, tail, enabled, rfl, rest⟩ := hist
    rw [opportunity code src s size live write base enabled tail]
    let ds := sweep (last+1) b on
    let next := restart last b (movement code s ds x)
    have valid : next ≤ last := by
      unfold next movement
      split
      · simp only [write, Nat.one_ne_zero, ↓reduceIte, restart, Option.map_some, Option.getD_some]
        unfold slot
        split <;> omega
      exact restart_bound code s base (length _ _ _)
    have bound : grants last (rank last next x) ss ≤ Service.opportunities tail := ih valid rest
    have d := (cyclic base base live).2.2.1
    have e := (cyclic valid valid live).2.2.1
    have a := compare ss (Nat.le_refl last) e
    have b' := compare ss (Nat.le_trans (Nat.sub_le (rank last b x) (cost s (rank last b x))) d) e
    change _ ≤ (if lost code s ds (rank last b x) then 0 else 1) + Service.opportunities tail
    rw [grants]
    by_cases missed : lost code s ds (rank last b x)
    · have h := (writer_bound code src size live write base
        (show Miss code last x b s next from ⟨on, missed, rfl⟩)).2
      rw [ite_eq_left missed]
      (repeat' first | split | split at b') <;> omega
    rw [ite_eq_right missed]
    (repeat' first | split | split at a | split at b') <;> omega

private theorem reset (code : Code) (src : code = checked) {s : Supply}
    {last b : Nat} (size : last%2 = 1) (base : b ≤ last) (grant : rank last b last < cost s (rank last b last)) :
    let d := rank last b last
    let ds := sweep (last+1) b (fun j => j == d)
    lost code s ds d = false ∧ restart last b (movement code s ds last) = 0 := by
  let d := rank last b last
  let ds := sweep (last+1) b (fun j => j == d)
  have dist : d ≤ last := (cyclic base base (Nat.le_refl _)).2.2.1
  have no (j : Nat) (hj : j < last+1) : lost code s ds j = false := by
    apply Bool.eq_false_iff.mpr
    unfold ds
    rw [Ne, lost_iff code src s hj]
    rintro ⟨enabled, h⟩
    have eq : j = d := by simpa using enabled
    subst j
    have odd : (b+d)%2 = 1 := (parity size base).trans size
    have pos : 0 < s.width := by unfold cost at grant; split at grant <;> omega
    have zero : earlierCount (sweep d b (fun j => j == d)) = 0 := by
      rw [offers_eq, List.filter_eq_nil_iff.mpr]
      · rfl
      intro i mem
      simpa using Nat.ne_of_lt (List.mem_range.mp mem)
    simp [odd, zero] at h
    omega
  have none (j : Nat) (hj : j ∈ List.range ds.length) :
      ¬pending code s ds j := by
    have h := no j (by simpa [ds] using List.mem_range.mp hj)
    simp [lost] at h
    simp [pending,h]
  have h := no 0 (by omega)
  simp [lost] at h
  exact ⟨no d (by omega), by
    change restart last b (movement code s ds last) = 0
    simp [movement, rotate, cut, hold, h, List.find?_eq_none.mpr none, restart]⟩

private theorem attain (code : Code) (src : code = checked) {last b}
    (size : last%2 = 1) (base : b ≤ last) (ss : List Supply) :
    ∃ rs, Window code last last b ss rs ∧ Service.opportunities rs = grants last (rank last b last) ss := by
  induction ss generalizing b with
  | nil => exact ⟨[],rfl,rfl⟩
  | cons s ss ih =>
    simp only [grants, Window]
    split
    next grant =>
      have h := reset code src size base grant
      obtain ⟨tail, win, total⟩ := ih (Nat.zero_le _)
      let on := fun j => j == rank last b last
      have active : on (rank last b last) := by simp [on]
      refine ⟨_, ⟨on, tail, active, rfl, ?_⟩, ?_⟩
      · rw [h.2]
        exact win
      rw [opportunity code src s size (Nat.le_refl _) size base active tail]
      rw [h.1, total]
      simp [rank]
    next miss =>
      have le := Nat.le_of_not_gt miss
      obtain ⟨on, fail, eq⟩ := writer_sharp code src size (Nat.le_refl _) size base le
      have d := (cyclic base base (Nat.le_refl _)).2.2.1
      have active := ((lost_iff code src s (Nat.lt_succ_of_le d) b on).mp fail).1
      obtain ⟨tail, win, total⟩ := ih (cyclic base (Nat.le_trans le d) base).1
      refine ⟨_, ⟨on, tail, active, rfl, ?_⟩, ?_⟩
      · rw [← eq]
        exact win
      have adv := advance base (Nat.le_refl _) le
      rw [opportunity code src s size (Nat.le_refl _) size base active tail, fail, total,
        show rank last b last - cost s (rank last b last) =
          rank last (slot last b (cost s (rank last b last))) last by omega]
      simp

/-- Exact, for every supply word and initial distance, over varying
    offers and all physical placements of the continuously ready head. -/
theorem grants_iff (code : Code) (src : code = checked) {last d : Nat}
    (size : last%2 = 1) (bound : d ≤ last) (ss : List Supply) (m : Nat) :
    (∀ x b rs, x ≤ last → x%2 = 1 → b ≤ last → rank last b x = d →
      Window code last x b ss rs → m ≤ Service.opportunities rs) ↔ m ≤ grants last d ss := by
  constructor
  · intro all
    have base := Nat.sub_le last d
    have pos : rank last (last-d) last = d := by simp [rank, base]; omega
    obtain ⟨rs, win, h⟩ := attain code src size base ss
    have := all last _ rs (Nat.le_refl _) size base pos win
    rwa [h, pos] at this
  · intro le x b rs live write base pos hist
    rw [← pos] at le
    exact Nat.le_trans le (least code src size live write base hist)

namespace Input

/-- A reserve-only turn spends at most the leading send position for a
    read. Its rank rounds down to even. Other capacities spend full width. -/
def cost (s : Supply) (d : Nat) :=
  if s.reads = 0 ∧ 0 < s.width then d%2 else s.width

private theorem lower (code : Code) (src : code = checked) {s : Supply} (sole : ¬Shared s)
    {m b i on} (valid : i < m) (miss : lost code s (sweep m b on) i) : b%2 ≤ i := by
  rw [lost, Bool.or_eq_true, read_iff code src sole valid] at miss
  rcases miss with ⟨even,_⟩ | write
  · omega
  · have := write_late code src sole valid write
    omega

theorem read_bound (code : Code) (src : code = checked) {s : Supply}
    {last x b next} (size : last%2 = 1) (live : x ≤ last) (read : x%2 = 0) (base : b ≤ last)
    (miss : Miss code last x b s next) :
    next ≤ last ∧ rank last next x + cost s (rank last b x) ≤ rank last b x := by
  by_cases shared : Shared s
  · rw [cost, ite_eq_right (by unfold Shared at shared; omega)]
    exact step_bound code src shared live base miss
  obtain ⟨on, h, rfl⟩ := miss
  have d := (cyclic base base live).2.2.1
  obtain ⟨k, pick, fail, le⟩ := find_le (Nat.lt_succ_of_le d) h
  have lo := lower code src shared (by omega) fail
  have even := (parity size base).trans read
  have cap := reserve shared
  rw [first_lost code src (.inr read), length, pick]
  simp only [restart, Option.map_some, Option.getD_some]
  refine ⟨(cyclic base (Nat.le_trans le d) live).1, ?_⟩
  have := advance base live le
  unfold cost
  split <;> omega

theorem read_sharp (code : Code) (src : code = checked) {s : Supply}
    {last x b} (size : last%2 = 1) (live : x ≤ last) (read : x%2 = 0) (base : b ≤ last)
    (le : cost s (rank last b x) ≤ rank last b x) :
    Miss code last x b s (slot last b (cost s (rank last b x))) := by
  by_cases shared : Shared s
  · have eq : cost s (rank last b x) = s.width := by
      rw [cost, ite_eq_right (by unfold Shared at shared; omega)]
    rw [eq] at le ⊢
    exact step_sharp code src shared live base le
  have d := (cyclic base base live).2.2.1
  have even := (parity size base).trans read
  have cap := reserve shared
  have eq : cost s (rank last b x) = b%2 := by unfold cost; split <;> omega
  rw [eq] at le ⊢
  let ds := sweep (last+1) b (fun _ => true)
  have refusedRead (j : Nat) (valid : j ≤ last) (rx : (b+j)%2 = 0) : lost code s ds j := by
    rw [lost, Bool.or_eq_true]
    exact Or.inl ((read_iff code src shared (Nat.lt_succ_of_le valid) _ _).mpr ⟨rx,rfl⟩)
  refine ⟨fun _ => true, refusedRead _ d even, ?_⟩
  have pick : (List.range (last+1)).find? (lost code s ds) = some (b%2) := by
    apply List.find?_range_eq_some.mpr
    refine ⟨refusedRead _ (by omega) (by omega), List.mem_range.mpr (by omega), ?_⟩
    intro j lt
    simp only [Bool.not_eq_true']
    exact Bool.eq_false_iff.mpr (fun h => Nat.not_le_of_lt lt (lower code src shared (by omega) h))
  rw [first_lost code src (.inr read), length, pick]
  rfl

/-- Forward remaining rank and backward minimum initial rank are dual.
    A reserve-only sweep rounds the former down and the latter up. -/
def fits : Nat → List Supply → Prop
  | _, [] => True
  | d, s::ss => cost s d ≤ d ∧ fits (d - cost s d) ss

def need : List Supply → Nat
  | [] => 0
  | s::ss =>
    let t := need ss
    if s.reads = 0 ∧ 0 < s.width then t + t%2 else s.width + t

theorem fits_iff (d : Nat) (ss : List Supply) :
    fits d ss ↔ need ss ≤ d := by
  induction ss generalizing d with
  | nil => simp [fits, need]
  | cons s ss ih =>
    simp only [fits, need, ih, cost]
    split <;> omega

theorem mixed_iff (code : Code) (src : code = checked) {last x b}
    (size : last%2 = 1) (live : x ≤ last) (read : x%2 = 0) (base : b ≤ last) (ss : List Supply) :
    Misses code last x b ss ↔ need ss ≤ rank last b x := by
  induction ss generalizing b with
  | nil => simp [Misses, need]
  | cons s ss ih =>
    rw [Misses, ← fits_iff, fits, fits_iff]
    constructor
    · rintro ⟨next, miss, rest⟩
      obtain ⟨valid, le⟩ := read_bound code src size live read base miss
      have := (ih valid).mp rest
      omega
    · rintro ⟨le, tail⟩
      have d := (cyclic base base live).2.2.1
      refine ⟨_, read_sharp code src size live read base le, (ih (cyclic base (Nat.le_trans le d) live).1).mpr ?_⟩
      have := advance base live le
      omega

theorem any_start_iff (code : Code) (src : code = checked) {last x}
    (size : last%2 = 1) (live : x ≤ last) (read : x%2 = 0) (ss : List Supply) :
    (∃ b ≤ last, Misses code last x b ss) ↔ need ss ≤ last := by
  constructor
  · rintro ⟨b, base, miss⟩
    exact Nat.le_trans ((mixed_iff code src size live read base ss).mp miss) (cyclic base base live).2.2.1
  · intro h
    have base : x+1 ≤ last := by omega
    have pos : rank last (x+1) x = last := by unfold rank; split <;> omega
    exact ⟨x+1, base, (mixed_iff code src size live read base ss).mpr (by rwa [pos])⟩

/-- No amount of reserve-only work can erase shared service. -/
theorem cumulative (ss : List Supply) :
    (ss.map (fun s => if s.reads = 0 then 0 else s.width)).sum ≤ need ss := by
  induction ss with
  | nil => simp [need]
  | cons s ss ih =>
    simp only [need, List.map_cons, List.sum_cons]
    (repeat' split) <;> omega

end Input

end Urex.Receipt.Pump.Cycle
