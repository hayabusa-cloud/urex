/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.ReceiptService

namespace Urex.Receipt.Pump.Rotation
open Admission

/- The scan and rank lemmas work at either granularity. The service
   calculations in this module take a whole resident as one position.
   PumpCycle uses individual directions for the native owner. -/

/-- Slots are numbered from zero through last. Only the start of the
    next sweep changes. Every position in this one uses the same base. -/
def slot (last base step : Nat) :=
  if base + step ≥ last + 1 then base + step - (last + 1) else base + step

def rank (last base x : Nat) :=
  if base ≤ x then x - base else last + 1 + x - base

theorem cyclic {last b i x : Nat} (base : b ≤ last) (step : i ≤ last) (live : x ≤ last) :
    slot last b i ≤ last ∧ rank last b (slot last b i) = i ∧
    rank last b x ≤ last ∧ slot last b (rank last b x) = x := by
  unfold slot rank
  (repeat' split) <;> omega

theorem advance {last b x i : Nat} (base : b ≤ last) (live : x ≤ last)
    (le : i ≤ rank last b x) : rank last (slot last b i) x + i = rank last b x := by
  unfold rank at le
  unfold rank slot
  split at le <;> (repeat' split) <;> omega

/-- Among restarts that never demote the first refused writer k,
    restarting at k uniquely minimizes every waiting writer's rank. -/
theorem restart_optimal {last b k j x : Nat}
    (base : b ≤ last) (alt : j ≤ last) (live : x ≤ last)
    (later : k ≤ rank last b x)
    (safe : rank last (slot last b j) (slot last b k) ≤ k) :
    rank last (slot last b k) x + k = rank last b x ∧
    rank last (slot last b k) x ≤ rank last (slot last b j) x ∧
    (rank last (slot last b k) x = rank last (slot last b j) x ↔ j = k) := by
  have jk : j ≤ k := by
    unfold rank slot at safe
    (repeat' split at safe) <;> omega
  have := advance base live (Nat.le_trans jk later)
  have := advance base live later
  omega

/-- Index of the first position at which some readiness pattern can
    refuse a writer. A writer credit can protect position zero. -/
def weight (s : Supply) := max (s.width / 2) (if s.reads < s.width then 1 else 0)

theorem possible_iff (code : Code) (src : code = checked) (s : Supply) (i : Nat) :
    (∃ (ds : List Demand) (rx : Bool), ds.length = i ∧ (target code s ds rx).sent = false) ↔
      weight s ≤ i := by
  rw [slot_miss_iff code src]
  unfold weight
  split <;> omega

def refused (code : Code) (s : Supply) (ds : List Demand) (i : Nat) : Bool :=
  match ds[i]? with
  | none => false
  | some d => (visit code (remaining code s (ds.take i)) d).refused

theorem refused_at (code : Code) (src : code = checked) {s : Supply} {ds : List Demand} {i : Nat} {d : Demand}
    (get : ds[i]? = some d) :
    refused code s ds i = true ↔ d.send ∧ (target code s (ds.take i) d.recv).sent = false := by
  simp only [refused, get]
  rw [(visit_exact code src _ _).2.2.1, target, (visit_exact code src _ _).2.1]
  simp

private theorem lower (code : Code) (src : code = checked) {s ds i}
    (h : refused code s ds i) : weight s ≤ i := by
  cases eq : ds[i]? with
  | none => simp [refused, eq] at h
  | some d =>
    obtain ⟨valid, _⟩ := List.getElem?_eq_some_iff.mp eq
    exact (possible_iff code src s i).mp ⟨ds.take i, d.recv,
      by simp [Nat.min_eq_left (Nat.le_of_lt valid)], ((refused_at code src eq).mp h).2⟩

def first (code : Code) (s : Supply) (ds : List Demand) :=
  (List.range ds.length).find? (refused code s ds)

def readRefused (code : Code) (s : Supply) (ds : List Demand) (i : Nat) : Bool :=
  match ds[i]? with
  | none => false
  | some d => (visit code (remaining code s (ds.take i)) d).readRefused

def firstRead (code : Code) (s : Supply) (ds : List Demand) :=
  (List.range ds.length).find? (readRefused code s ds)

/-- A front read yields only when a real write posted and a writer waited.
    Every other refusal competes in visit order. -/
def sent (code : Code) (s : Supply) (ds : List Demand) (i : Nat) : Bool :=
  match ds[i]? with
  | none => false
  | some d => (visit code (remaining code s (ds.take i)) d).sent

def pending (code : Code) (s : Supply) (ds : List Demand) (i : Nat) :=
  (i != 0 && readRefused code s ds i) || refused code s ds i

def posted (code : Code) (s : Supply) (ds : List Demand) :=
  (List.range ds.length).any (sent code s ds)

def hold (code : Code) (s : Supply) (ds : List Demand) :=
  readRefused code s ds 0 && !(posted code s ds && (first code s ds).isSome)

def cut (code : Code) (s : Supply) (ds : List Demand) :=
  if hold code s ds then some 0 else (List.range ds.length).find? (pending code s ds)

theorem cut_no_write {code s ds} (wins : first code s ds = none) :
    cut code s ds = firstRead code s ds := by
  unfold cut hold
  cases front : readRefused code s ds 0 with
  | true =>
    have valid : 0 < ds.length := by cases ds <;> simp_all [readRefused]
    simp only [wins, Option.isSome_none, Bool.and_false, Bool.not_false, Bool.and_true, ↓reduceIte]
    exact (List.find?_range_eq_some.mpr ⟨front, List.mem_range.mpr valid, by simp⟩).symm
  | false =>
    have eq : pending code s ds = readRefused code s ds := by
      funext i
      have no : refused code s ds i = false := by
        by_cases hi : i < ds.length
        · exact Bool.eq_false_iff.mpr (List.find?_eq_none.mp wins i (List.mem_range.mpr hi))
        · simp [refused, List.getElem?_eq_none (Nat.le_of_not_gt hi)]
      rw [pending, no, Bool.or_false]
      by_cases h : i = 0 <;> simp [h, front]
    simp [eq, firstRead]

theorem find_le {n i : Nat} {p : Nat → Bool} (valid : i < n) (h : p i) :
    ∃ k, (List.range n).find? p = some k ∧ p k ∧ k ≤ i := by
  cases eq : (List.range n).find? p with
  | none => exact False.elim (List.find?_eq_none.mp eq i (List.mem_range.mpr valid) h)
  | some k =>
    obtain ⟨lost, _, early⟩ := List.find?_range_eq_some.mp eq
    exact ⟨k, rfl, lost, Nat.le_of_not_lt fun lt => by have := early i lt; simp [h] at this⟩

namespace Reader

private def full (s : Supply) (r w : Nat) := s.reads ≤ r ∨ s.width ≤ r+w

private theorem recv (s : Supply) (r w : Nat) :
    full s.recv r w ↔ full s (r+1) w := by
  rcases s with ⟨f, idle, q⟩
  cases idle <;> unfold Supply.recv <;> split <;>
    simp [full, Supply.canRead, Supply.reads, Supply.width] at * <;> omega

private theorem send (s : Supply) (r w : Nat) :
    full s.send r w ↔ full s r (w+1) := by
  rcases s with ⟨f, idle, q⟩
  cases idle <;> unfold Supply.send <;> split <;>
    simp [full, Supply.canSend, Supply.reads, Supply.width] at * <;> omega

/-- Either reads alone exhaust their capacity or all posts exhaust total
    capacity. Which of the preceding slots offered both is immaterial. -/
theorem missed_iff (code : Code) (src : code = checked) (s : Supply) (ds : List Demand) :
    (remaining code s ds).canRead = false ↔
      s.reads ≤ (ds.filter Demand.recv).length ∨
      s.width ≤ (ds.filter Demand.recv).length + (ds.filter Demand.send).length := by
  change _ ↔ full s _ _
  induction ds generalizing s with
  | nil =>
    rcases s with ⟨f, idle, q⟩
    simp [remaining, full, Supply.canRead, Supply.reads, Supply.width]
    omega
  | cons d ds ih =>
    change (remaining code (visit code s d).supply ds).canRead = false ↔ _
    rw [ih, (visit_exact code src _ _).1]
    rcases d with ⟨r,w⟩
    cases r <;> cases w <;> simp [send, recv]

/-- At most B sends compete for positions. Each earlier slot can offer
    one read and one send, and sends spend the writer reserve first. -/
def weight (s : Supply) (B : Nat) :=
  min s.reads (max ((s.width + 1) / 2) (s.width - B))

theorem reads_only (s : Supply) : weight s 0 = s.reads := by
  unfold weight Supply.width Supply.reads
  omega

private theorem lower (code : Code) (src : code = checked) {s ds i B}
    (budget : (List.filter Demand.send ds).length ≤ B) (miss : readRefused code s ds i) :
    weight s B ≤ i := by
  cases eq : ds[i]? with
  | none => simp [readRefused, eq] at miss
  | some d =>
    simp only [readRefused, eq, (visit_exact code src _ _).2.2.2, Bool.and_eq_true,
      Bool.not_eq_true', missed_iff code src] at miss
    have := List.length_filter_le Demand.recv (ds.take i)
    have := List.length_filter_le Demand.send (ds.take i)
    have := List.length_take_le i ds
    rw [← List.take_append_drop i ds, List.filter_append, List.length_append] at budget
    unfold weight
    omega

end Reader

theorem capacities (s : Supply) : s.reads ≤ s.width ∧ s.width ≤ s.reads + 1 := by
  unfold Supply.width Supply.reads
  cases s.idle <;> simp <;> omega

private theorem read_lower (code : Code) (src : code = checked) {s ds i}
    (lost : readRefused code s ds i) : min s.reads ((s.width+1)/2) ≤ i := by
  have := Reader.lower code src (List.length_filter_le Demand.send ds) lost
  unfold Reader.weight at this
  omega

private theorem pending_lower (code : Code) (src : code = checked) {s ds i}
    (lost : pending code s ds i) : weight s ≤ i := by
  simp only [pending, Bool.or_eq_true, Bool.and_eq_true, bne_iff_ne] at lost
  rcases lost with ⟨later, read⟩ | write
  · have := read_lower code src read
    have := capacities s
    unfold weight
    split <;> omega
  · exact lower code src write

private theorem sent_at (code : Code) (src : code = checked) {s : Supply} {ds : List Demand}
    {i : Nat} {d : Demand} (get : ds[i]? = some d) :
    sent code s ds i = true ↔ d.send ∧ (!refused code s ds i) = true := by
  simp only [sent, refused, get, (visit_exact code src _ _).2.1, (visit_exact code src _ _).2.2.1]
  cases d.send <;> simp

/-- A refused front read rules out ordinary capacity. If capacity remains,
    some write must have posted before the first refused write. -/
private theorem held_width (code : Code) (src : code = checked) {s ds k}
    (front : hold code s ds) (write : first code s ds = some k) : s.width = 0 := by
  simp [hold, write] at front
  have h := read_lower code src front.1
  obtain ⟨lost, valid, early⟩ := List.find?_range_eq_some.mp write
  cases eq : ds[k]? with
  | none => simp [refused, eq] at lost
  | some d =>
    have used := ((refused_at code src eq).mp lost).2
    rw [send_missed_iff code src] at used
    rcases used.2 with ordinary | prior
    · omega
    obtain ⟨e, mem, tx⟩ := List.any_eq_true.mp prior
    obtain ⟨j, lt, atJ⟩ := List.mem_iff_getElem.mp mem
    have get : ds[j]? = some e := by
      rw [← atJ, List.getElem_take]
      exact List.getElem?_eq_getElem _
    rw [List.length_take] at lt
    have post : posted code s ds := List.any_eq_true.mpr
      ⟨j, List.mem_range.mpr (by omega), (sent_at code src get).mpr ⟨tx, early j (by omega)⟩⟩
    simp [front.2] at post

theorem writer_cut (code : Code) (src : code = checked) {s ds d}
    (valid : d < List.length ds) (miss : refused code s ds d) :
    ∃ k, cut code s ds = some k ∧ weight s ≤ k ∧ k ≤ d := by
  unfold cut
  split
  next front =>
    obtain ⟨k, found, _⟩ := find_le valid miss
    have := held_width code src front found
    exact ⟨0, rfl, by simp [weight, this], Nat.zero_le _⟩
  next =>
    obtain ⟨k, found, lost, le⟩ := find_le valid (show pending code s ds d by simp [pending, miss])
    exact ⟨k, found, pending_lower code src lost, le⟩

def restart (last b : Nat) (cut : Option Nat) :=
  (cut.map (slot last b)).getD 0

/-- The slot is carried between sweeps. The three bits live only in the
    current sweep. A completed empty record contributes no post. -/
structure Scan where
  pick : Option Nat := none
  front : Bool := false
  posted : Bool := false
  waiting : Bool := false

def record (a : Scan) (step i : Nat) (read post write : Bool) : Scan :=
  let first := read && a.pick.isNone
  let candidate := if first && step != 0 then some i else a.pick
  ⟨candidate.or (if write then some i else none),
    a.front || (first && step == 0), a.posted || post, a.waiting || write⟩

def finish (a : Scan) (base : Nat) :=
  if a.front && !(a.posted && a.waiting) then base else a.pick.getD 0

/-- The joint fold computes the earliest pending position, the front
    read refusal and the two independent observations of writes. -/
theorem fold_scan (code : Code) (s : Supply) (ds : List Demand) (last b : Nat) :
    (List.range ds.length).foldl (fun a i => record a i (slot last b i)
      (readRefused code s ds i) (sent code s ds i) (refused code s ds i)) {} =
      ⟨((List.range ds.length).find? (pending code s ds)).map (slot last b),
        readRefused code s ds 0, posted code s ds, (first code s ds).isSome⟩ := by
  let step := fun a i => record a i (slot last b i)
    (readRefused code s ds i) (sent code s ds i) (refused code s ds i)
  have fold (n : Nat) :
      (List.range n).foldl step {} =
        ⟨((List.range n).find? (pending code s ds)).map (slot last b),
          n != 0 && readRefused code s ds 0, (List.range n).any (sent code s ds),
          ((List.range n).find? (refused code s ds)).isSome⟩ := by
    induction n with
    | zero => rfl
    | succ n ih =>
      rw [List.range_succ, List.foldl_append, ih, List.foldl_cons, List.foldl_nil]
      cases n with
      | zero =>
        cases read : readRefused code s ds 0 <;> cases write : refused code s ds 0 <;>
          simp [step, record, pending, read, write, Option.or]
      | succ n =>
        simp only [List.find?_append, List.any_append, List.any_cons, List.any_nil, Bool.or_false]
        cases (List.range (n+1)).find? (pending code s ds) <;>
          cases (List.range (n+1)).find? (refused code s ds) <;>
          cases read : readRefused code s ds (n+1) <;> cases write : refused code s ds (n+1) <;>
          simp [step, record, Option.or, read, write, pending]
  have front : (ds.length != 0 && readRefused code s ds 0) = readRefused code s ds 0 := by
    cases ds <;> simp [readRefused]
  simpa only [front, step, posted, first] using fold ds.length

theorem fold_first (code : Code) (s : Supply) (ds : List Demand) {last b : Nat} (base : b ≤ last) :
    finish ((List.range ds.length).foldl (fun a i => record a i (slot last b i)
      (readRefused code s ds i) (sent code s ds i) (refused code s ds i)) {}) b =
      restart last b (cut code s ds) := by
  rw [fold_scan]
  have start : slot last b 0 = b := by simp [slot, Nat.not_le.mpr (Nat.lt_succ_of_le base)]
  simp only [finish, cut, restart, hold]
  split <;> rename_i h <;> simp only [h, Bool.false_eq_true, ↓reduceIte, Option.map_some, Option.getD_some, start]

def offers (r : Round) (tail : List Demand) :=
  r.earlier ++ ⟨r.ownReceive, true⟩ :: tail

def next (code : Code) (last b : Nat) (r : Round) (tail : List Demand) :=
  restart last b (cut code r.supply (offers r tail))

/-- All slots are visited, with a continuously eligible writer at x.
    Other offers and the starting supply can change on every sweep. -/
inductive Window (code : Code) (last x : Nat) : Nat → List Supply → List Round → Prop where
  | nil {b} : Window code last x b [] []
  | cons {b : Nat} {r : Round} {ss rs} (tail : List Demand)
      (pos : r.earlier.length = rank last b x)
      (span : r.earlier.length + tail.length = last)
      (more : Window code last x (next code last b r tail) ss rs) :
      Window code last x b (r.supply :: ss) (r :: rs)

theorem restart_bound (code : Code) (s : Supply) {last b : Nat} {ds : List Demand}
    (base : b ≤ last) (size : ds.length = last+1) : restart last b (cut code s ds) ≤ last := by
  unfold restart cut
  split
  · exact (cyclic base (Nat.zero_le _) base).1
  · cases eq : (List.range ds.length).find? (pending code s ds) with
    | some k =>
      have valid := List.mem_range.mp (List.find?_range_eq_some.mp eq).2.1
      exact (cyclic base (show k ≤ last by omega) base).1
    | none => exact Nat.zero_le _

private theorem next_bound {last b : Nat} (code : Code) (r : Round) (tail : List Demand)
    (base : b ≤ last) (span : r.earlier.length + tail.length = last) :
    next code last b r tail ≤ last :=
  restart_bound code r.supply base (ds := offers r tail) (by simp [offers]; omega)

private theorem miss_bound {last b x : Nat} (code : Code) (src : code = checked)
    (r : Round) (tail : List Demand) (base : b ≤ last) (live : x ≤ last)
    (pos : r.earlier.length = rank last b x) (miss : r.blocked) :
    rank last (next code last b r tail) x + weight r.supply ≤ rank last b x := by
  have get : (offers r tail)[r.earlier.length]? = some ⟨r.ownReceive, true⟩ := by simp [offers]
  have lost : refused code r.supply (offers r tail) r.earlier.length := by
    rw [refused_at code src get, send_missed_iff code src]
    simpa [Round.blocked, offers] using miss
  obtain ⟨k, found, lo, hi⟩ := writer_cut code src
    (by simp [offers] : r.earlier.length < (offers r tail).length) lost
  have := advance base live (Nat.le_trans hi (Nat.le_of_eq pos))
  simp only [next, restart, found, Option.map_some, Option.getD_some]
  omega

/-- Discard surplus on a grant. One sweep can post only one slice of x. -/
def count (last d : Nat) : List Supply → Nat
  | [] => 0
  | s :: ss => if d < weight s then 1 + count last last ss else count last (d - weight s) ss

/-- Starting closer can buy at most one extra grant. After that grant
    the other scan is at least as close as this one. -/
private theorem compare {last d e : Nat} (ss : List Supply) (hd : d ≤ last) (he : e ≤ last) :
    count last d ss ≤ count last e ss + if d < e then 1 else 0 := by
  induction ss generalizing d e with
  | nil => simp [count]
  | cons s ss ih =>
    have a := ih (Nat.le_refl last) (Nat.le_trans (Nat.sub_le e (weight s)) he)
    have b := ih (Nat.le_trans (Nat.sub_le d (weight s)) hd) (Nat.le_refl last)
    have c := ih (Nat.le_trans (Nat.sub_le d (weight s)) hd) (Nat.le_trans (Nat.sub_le e (weight s)) he)
    simp only [count]
    (repeat' first | split | split at a | split at b | split at c) <;> omega

theorem lower_bound {code : Code} {last x b : Nat} {ss rs}
    (win : Window code last x b ss rs) (src : code = checked) (base : b ≤ last) (live : x ≤ last) :
    count last (rank last b x) ss ≤ Service.opportunities rs := by
  induction win with
  | nil => simp [count, Service.opportunities]
  | @cons b r ss rs tail pos span more ih =>
    have ready := next_bound code r tail base span
    have rest := ih ready
    have le := (cyclic base base live).2.2.1
    have le' := (cyclic ready ready live).2.2.1
    have a := compare ss (Nat.le_refl last) le'
    have b' := compare ss (Nat.le_trans (Nat.sub_le (rank last b x) (weight r.supply)) le) le'
    cases miss : r.blocked with
    | false =>
      simp [Service.opportunities, miss, count] at rest ⊢
      (repeat' first | split | split at a | split at b') <;> omega
    | true =>
      have := miss_bound code src r tail base live pos miss
      simp [Service.opportunities, miss, count] at rest ⊢
      (repeat' first | split | split at a | split at b') <;> omega

private def busy (s : Supply) (d : Nat) : Round :=
  ⟨s, List.replicate d ⟨true, true⟩, true⟩

private theorem busy_miss (s : Supply) (d : Nat) :
    (busy s d).blocked = true ↔ weight s ≤ d := by
  have any : (List.replicate d (Demand.mk true true)).any Demand.send = true ↔ 0 < d := by
    cases d <;> simp [List.replicate_succ]
  simp only [busy, Round.blocked, decide_eq_true_eq, all_ready, any, Bool.toNat_true, weight]
  split <;> omega

private theorem busy_first (code : Code) (src : code = checked) (s : Supply) (d n : Nat)
    (miss : weight s ≤ d) :
    cut code s (offers (busy s d) (List.replicate n ⟨false, false⟩)) = some (weight s) := by
  let ds := List.replicate (d + 1) (Demand.mk true true) ++ List.replicate n ⟨false, false⟩
  have eq : offers (busy s d) (List.replicate n ⟨false, false⟩) = ds := by
    simp [ds, offers, busy, List.replicate_succ']
  rw [eq]
  have lost : refused code s ds (weight s) := by
    have get : ds[weight s]? = some ⟨true, true⟩ := by
      unfold ds
      rw [List.getElem?_append_left (by simp; omega)]
      simp [List.getElem?_replicate]
      omega
    have take : ds.take (weight s) = List.replicate (weight s) ⟨true, true⟩ := by
      unfold ds
      rw [List.take_append_of_le_length (by simp; omega), List.take_replicate, Nat.min_eq_left (by omega)]
    rw [refused_at code src get, take, send_missed_iff code src]
    simpa [busy, Round.blocked] using (busy_miss s (weight s)).mpr (Nat.le_refl _)
  obtain ⟨k, found, lo, hi⟩ := writer_cut code src (by simp [ds]; omega) lost
  rwa [Nat.le_antisymm hi lo] at found

private def quiet (s : Supply) (d : Nat) : Round :=
  ⟨s, List.replicate d ⟨false, false⟩, false⟩

private theorem quiet_reset (code : Code) (src : code = checked) (s : Supply) (d n : Nat)
    (win : d < weight s) :
    (quiet s d).blocked = false ∧
    cut code s (offers (quiet s d) (List.replicate n ⟨false, false⟩)) = none := by
  let ds := offers (quiet s d) (List.replicate n ⟨false, false⟩)
  have get {i} (mem : i ∈ List.range ds.length) :
      ∃ tx, ds[i]? = some ⟨false, tx⟩ ∧ (tx → i = d) := by
    replace mem := List.mem_range.mp mem
    simp [ds, offers, quiet] at mem
    rcases Nat.lt_trichotomy i d with lt | eq | gt
    · exact ⟨false, by simp [ds, offers, quiet, List.getElem?_append_left, lt], by simp⟩
    · exact ⟨true, by simp [ds, offers, quiet, eq], fun _ => eq⟩
    · refine ⟨false, ?_, by simp⟩
      unfold ds offers quiet
      dsimp only
      rw [List.getElem?_append_right (by simp; omega), List.length_replicate]
      rw [show i - d = (i - d - 1) + 1 by omega, List.getElem?_cons_succ]
      simp [show i - d - 1 < n by omega]
  have tx : first code s ds = none := by
    refine List.find?_eq_none.mpr ?_
    intro i mem lost
    obtain ⟨_, atI, here⟩ := get mem
    have := here ((refused_at code src atI).mp lost).1
    have := lower code src lost
    omega
  have rx : firstRead code s ds = none := by
    refine List.find?_eq_none.mpr ?_
    intro i mem lost
    obtain ⟨_, atI, _⟩ := get mem
    simp [readRefused, atI, (visit_exact code src _ _).2.2.2] at lost
  refine ⟨?_, (cut_no_write tx).trans rx⟩
  have hit := mt (possible_iff code src s d).mp (Nat.not_le.mpr win)
  have ok := fun h => hit ⟨(quiet s d).earlier, false, List.length_replicate .., h⟩
  rw [send_missed_iff code src] at ok
  exact decide_eq_false ok

/-- One fixed location attains the bound. On a miss use both directions
    through x. On a forced grant offer only x, so neither direction waits. -/
theorem sharp (code : Code) (src : code = checked) {last b : Nat} (base : b ≤ last)
    (ss : List Supply) : ∃ rs, Window code last last b ss rs ∧
      Service.opportunities rs = count last (rank last b last) ss := by
  induction ss generalizing b with
  | nil => exact ⟨[], .nil, rfl⟩
  | cons s ss ih =>
    let d := rank last b last
    let r := if weight s ≤ d then busy s d else quiet s d
    let tail := List.replicate (last - d) (Demand.mk false false)
    have le : d ≤ last := (cyclic base base (Nat.le_refl last)).2.2.1
    have pos : r.earlier.length = d := by unfold r; split <;> simp [busy, quiet]
    have span : r.earlier.length + tail.length = last := by
      simp [pos, tail]
      omega
    obtain ⟨rs, win, eq⟩ := ih (next_bound code r tail base span)
    have supply : r.supply = s := by unfold r; split <;> rfl
    refine ⟨r :: rs, ?_, ?_⟩
    · rw [← supply]
      exact .cons tail pos span win
    change Service.opportunities (r :: rs) = count last d (s :: ss)
    by_cases miss : weight s ≤ d
    · have busyR : r = busy s d := ite_eq_left miss
      have moved : rank last (next code last b r tail) last = d - weight s := by
        have adv := advance base (Nat.le_refl last) miss
        rw [next, supply, busyR, busy_first code src s d (last-d) miss]
        exact Nat.eq_sub_of_add_eq adv
      rw [moved] at eq
      simp [Service.opportunities, busyR, (busy_miss s d).mpr miss, count, Nat.not_lt_of_ge miss] at eq ⊢
      exact eq
    · have quietR : r = quiet s d := ite_eq_right miss
      obtain ⟨won, found⟩ := quiet_reset code src s d (last - d) (Nat.lt_of_not_ge miss)
      have reset : rank last (next code last b r tail) last = last := by
        rw [next, supply, quietR, found]
        simp [restart, rank]
      rw [reset] at eq
      simp [Service.opportunities, quietR, won, count, Nat.lt_of_not_ge miss] at eq ⊢
      omega

/-- Exact criterion independent of the physical location or competing offers. -/
theorem guaranteed_iff (code : Code) (src : code = checked) {last d : Nat} (bound : d ≤ last)
    (ss : List Supply) (m : Nat) :
    (∀ x b rs, x ≤ last → b ≤ last → rank last b x = d →
      Window code last x b ss rs → m ≤ Service.opportunities rs) ↔ m ≤ count last d ss := by
  constructor
  · intro all
    have base := Nat.sub_le last d
    have pos : rank last (last - d) last = d := by
      simp [rank, base]
      omega
    obtain ⟨rs, win, eq⟩ := sharp code src base ss
    rw [pos] at eq
    exact eq ▸ all last _ rs (Nat.le_refl _) base pos win
  · intro le x b rs live base pos win
    rw [← pos] at le
    exact Nat.le_trans le (lower_bound win src base live)

namespace Reader

/-- Put the competing sends first. After the guaranteed prefix,
    leave a gap to place the first refused reader at any k through d. -/
private theorem sharp (code : Code) (src : code = checked) (s : Supply) (B last d k : Nat)
    (le : weight s B ≤ k) (kd : k ≤ d) (bound : d ≤ last) :
    ∃ ds : List Demand, ds.length = last+1 ∧ (ds.filter Demand.send).length ≤ B ∧
      first code s ds = none ∧ readRefused code s ds d ∧ firstRead code s ds = some k := by
  let n := min B (s.width / 2)
  have cap : s.width ≤ s.reads + 1 := by
    unfold Supply.width Supply.reads
    cases s.idle <;> simp <;> omega
  have enough : n ≤ weight s B ∧ (s.reads ≤ weight s B ∨ s.width ≤ weight s B + n) := by
    unfold n weight
    omega
  let g := weight s B
  let ds := List.replicate n (Demand.mk true true) ++ (List.replicate (g-n) ⟨true,false⟩ ++
    (List.replicate (k-g) ⟨false,false⟩ ++ List.replicate (last+1-k) ⟨true,false⟩))
  have size : ds.length = last + 1 := by simp [ds]; omega
  have budget : (ds.filter Demand.send).length ≤ B := by
    simp [ds, n]
    omega
  have atI (i : Nat) (lo : n ≤ i) (hi : i ≤ last) :
      ds[i]? = some ⟨decide (i < g ∨ k ≤ i), false⟩ := by
    unfold ds
    rw [List.getElem?_append_right (by simp; omega), List.length_replicate]
    by_cases before : i < g
    · rw [List.getElem?_append_left (by simp; omega)]
      simp [before, show i - n < g - n by omega]
    rw [List.getElem?_append_right (by simp; omega), List.length_replicate]
    by_cases gap : i < k
    · rw [List.getElem?_append_left (by simp; omega)]
      simp [before, Nat.not_le_of_gt gap, show i - n - (g-n) < k-g by omega]
    rw [List.getElem?_append_right (by simp; omega), List.length_replicate]
    simp [Nat.le_of_not_lt gap, show i - n - (g-n) - (k-g) < last+1-k by omega]
  have wins : first code s ds = none := by
    refine List.find?_eq_none.mpr ?_
    intro i mem lost
    have lo := Rotation.lower code src lost
    have hi := List.mem_range.mp mem
    have ge : n ≤ i := Nat.le_trans (Nat.min_le_right ..)
      (Nat.le_trans (Nat.le_max_left ..) lo)
    simp [refused_at code src (atI i ge (by omega))] at lost
  have misses (i : Nat) (lo : k ≤ i) (hi : i ≤ last) : readRefused code s ds i := by
    simp only [readRefused, atI i (by omega) hi, lo, or_true, decide_true, (visit_exact code src _ _).2.2.2, Bool.true_and,
      Bool.not_eq_true', missed_iff code src]
    simp [ds, List.take_append, List.take_replicate]
    omega
  obtain ⟨j, found, lost, hi⟩ := find_le (by omega : k < ds.length)
    (misses _ (Nat.le_refl _) (by omega))
  have lo := lower code src budget lost
  have eq : j = k := by
    apply Nat.le_antisymm hi
    apply Nat.le_of_not_gt
    intro ne
    simp [readRefused, atI j (by omega) (by omega), (visit_exact code src _ _).2.2.2,
      Nat.not_lt.mpr lo, g, show ¬ k ≤ j by omega] at lost
  exact ⟨ds, size, budget, wins, misses d kd bound, by rwa [eq] at found⟩

/-- A continuous reader misses every sweep. Supplies and the upper bound
    on competing sends may change. This window excludes
    sweeps with a refused writer. -/
def Misses (code : Code) (last x : Nat) : Nat → List (Supply × Nat) → Prop
  | _, [] => True
  | b, (s, B) :: rest => ∃ ds : List Demand,
    ds.length = last+1 ∧ (ds.filter Demand.send).length ≤ B ∧
    first code s ds = none ∧ readRefused code s ds (rank last b x) ∧
    Misses code last x (restart last b (cut code s ds)) rest

/-- The bound is sharp at every physical location and starting distance. -/
theorem window_iff (code : Code) (src : code = checked) {last x b : Nat}
    (live : x ≤ last) (base : b ≤ last) (ss : List (Supply × Nat)) :
    Misses code last x b ss ↔
      (ss.map fun p => weight p.1 p.2).sum ≤ rank last b x := by
  induction ss generalizing b with
  | nil => simp [Misses]
  | cons p ss ih =>
    rcases p with ⟨s,B⟩
    have dist := (cyclic base base live).2.2.1
    simp only [Misses, List.map_cons, List.sum_cons]
    constructor
    · rintro ⟨ds, size, budget, wins, miss, more⟩
      obtain ⟨k, found, lost, hi⟩ := find_le (by omega : rank last b x < ds.length) miss
      have lo := lower code src budget lost
      change firstRead _ _ _ = some k at found
      simp only [restart, cut_no_write wins, found, Option.map_some, Option.getD_some] at more
      have := (ih (cyclic base (show k ≤ last by omega) live).1).mp more
      have := advance base live hi
      omega
    · intro le
      obtain ⟨ds, size, budget, wins, miss, found⟩ :=
        sharp code src s B last _ (weight s B) (Nat.le_refl _) (by omega) dist
      refine ⟨ds, size, budget, wins, miss, ?_⟩
      simp only [restart, cut_no_write wins, found, Option.map_some, Option.getD_some]
      apply (ih (cyclic base (show weight s B ≤ last by omega) live).1).mpr
      have := advance base live (show weight s B ≤ rank last b x by omega)
      omega

/-- With one SQ entry the front receive can consume it before the queued
    send. Repeating this offer pins the cursor despite the waiting reader. -/
theorem pinned (code : Code) (src : code = checked) :
    let s : Supply := ⟨1,true,1⟩
    let ds : List Demand := [⟨true,true⟩, ⟨true,false⟩]
    firstRead code s ds = some 1 ∧ first code s ds = some 0 ∧
      restart 1 0 (cut code s ds) = 0 := by
  subst code
  decide

/-- A mixed sweep protects this many read positions. -/
def guard (s : Supply) := min s.reads ((s.width + 1) / 2)

/-- For any ordinary miss, the next distance is at most d - floor(width/2).
    The reserve alone can send a front reader around the ring. -/
def farthest (last d : Nat) (s : Supply) :=
  if d = 0 ∧ s.reads = 0 ∧ 0 < s.width then last else d - s.width / 2

theorem positive (code : Code) (src : code = checked) {s ds}
    (post : posted code s ds) : 0 < s.width := by
  obtain ⟨j, _, yes⟩ := List.any_eq_true.mp post
  cases eq : ds[j]? with
  | none => simp [sent, eq] at yes
  | some e =>
    obtain ⟨send, no⟩ := (sent_at code src eq).mp yes
    apply Nat.pos_of_ne_zero
    intro zero
    have lost : refused code s ds j := (refused_at code src eq).mpr ⟨send, by rw [send_missed_iff code src]; simp [zero]⟩
    simp [lost] at no

private theorem upper (code : Code) (src : code = checked) (s : Supply) {last b x : Nat}
    (base : b ≤ last) (live : x ≤ last) {ds : List Demand} (size : ds.length = last+1)
    (lost : readRefused code s ds (rank last b x)) :
    rank last (restart last b (cut code s ds)) x ≤ farthest last (rank last b x) s := by
  have dist := (cyclic base base live).2.2.1
  have cap := capacities s
  have guardD := read_lower code src lost
  have bound := (cyclic (restart_bound code s base size) base live).2.2.1
  unfold cut at bound ⊢
  split
  next front =>
    have := read_lower code src ((Bool.and_eq_true _ _).mp front).1
    have adv := advance base live (Nat.zero_le _)
    simp only [restart, Option.map_some, Option.getD_some, farthest]
    split <;> omega
  next off =>
    by_cases zero : rank last b x = 0
    · rw [zero] at lost
      simp [hold, lost] at off
      have := positive code src off.1
      have reset : farthest last (rank last b x) s = last := ite_eq_left ⟨zero, by omega, this⟩
      rw [reset]
      simpa [off, hold, lost] using bound
    · obtain ⟨k, found, wait, hi⟩ := find_le (by omega : rank last b x < ds.length)
        (show pending code s ds (rank last b x) by simp [pending, zero, lost])
      have lo := pending_lower code src wait
      unfold Rotation.weight at lo
      have adv := advance base live hi
      simp [restart, found, farthest, zero]
      omega

/-- A gap realizes every cut from the protected prefix through d.
    An odd final position can instead be spent on a read at the cut,
    leaving a refused write there one position before the first read miss. -/
private theorem ordinary (code : Code) (src : code = checked) (s : Supply) {last d k : Nat}
    (bound : d ≤ last) (miss : guard s ≤ d) (lo : s.width / 2 ≤ k) (hi : k ≤ d) :
    ∃ ds : List Demand, ds.length = last+1 ∧ readRefused code s ds d ∧ cut code s ds = some k := by
  by_cases after : guard s ≤ k
  · have le : weight s s.width ≤ k := by simpa [weight, guard] using after
    obtain ⟨ds, size, _, wins, lost, found⟩ := sharp code src s _ _ _ _ le hi bound
    exact ⟨ds, size, lost, (cut_no_write wins).trans found⟩
  unfold guard at miss after
  have eq : Rotation.weight s = k := by unfold Rotation.weight; split <;> omega
  let ds := offers (busy s d) (List.replicate (last-d) ⟨false,false⟩)
  refine ⟨ds, by simp [ds, offers, busy]; omega, ?_, ?_⟩
  · have get : ds[d]? = some ⟨true,true⟩ := by simp [ds, offers, busy]
    simp only [readRefused, get, (visit_exact code src _ _).2.2.2, Bool.true_and,
      Bool.not_eq_true', missed_iff code src]
    simp [ds, offers, busy]
    omega
  · rw [← eq]
    exact busy_first code src s d _ (by omega)

/-- With no ordinary capacity, a write at zero can take the reserve.
    A second write at k then forces the front reader to wrap. -/
private theorem wrap (code : Code) (src : code = checked) (s : Supply) {last k : Nat}
    (empty : s.reads = 0) (one : s.width = 1) (pos : 0 < k) (bound : k ≤ last) :
    ∃ ds : List Demand, ds.length = last+1 ∧ readRefused code s ds 0 ∧ cut code s ds = some k := by
  obtain ⟨m, rfl⟩ := Nat.exists_eq_succ_of_ne_zero (Nat.ne_of_gt pos)
  let pre := Demand.mk true true :: List.replicate m ⟨false,false⟩
  let ds := pre ++ (Demand.mk false true :: List.replicate (last-(m+1)) ⟨false,false⟩)
  have size : ds.length = last+1 := by simp [ds, pre]; omega
  have get : ds[0]? = some ⟨true,true⟩ := by simp [ds, pre]
  have read : readRefused code s ds 0 := by
    simp only [readRefused, get, (visit_exact code src _ _).2.2.2, Bool.true_and,
      Bool.not_eq_true', missed_iff code src]
    simp [empty]
  have ok : ¬ refused code s ds 0 = true := by
    simp [refused_at code src get, send_missed_iff code src, one, empty]
  have post : posted code s ds := List.any_eq_true.mpr ⟨0, List.mem_range.mpr (by omega),
    (sent_at code src get).mpr ⟨rfl, by simpa using ok⟩⟩
  have getK : ds[m+1]? = some ⟨false,true⟩ := by simp [ds, pre]
  have write : refused code s ds (m+1) := by
    rw [refused_at code src getK, send_missed_iff code src]
    simp [ds, pre, one, earlierCount, Demand.count]
    omega
  obtain ⟨_, found, _⟩ := find_le (by omega : m+1 < ds.length) write
  change first _ _ _ = _ at found
  refine ⟨ds, size, read, ?_⟩
  simp only [cut, hold, post, found, Option.isSome_some, Bool.and_true,
    Bool.not_true, Bool.and_false, Bool.false_eq_true, ↓reduceIte]
  refine List.find?_range_eq_some.mpr ⟨by simp [pending, write], List.mem_range.mpr (by omega), ?_⟩
  intro j lt
  cases j with
  | zero => simp [pending, ok]
  | succ j =>
    have idle : ds[j+1]? = some ⟨false,false⟩ := by
      unfold ds
      rw [List.getElem?_append_left (by simp [pre]; omega)]
      simp [pre, show j < m by omega]
    simp [pending, readRefused, refused, idle, (visit_exact code src _ _).2.2.1,
      (visit_exact code src _ _).2.2.2]

/-- The image of a missed read is an exact initial segment of positions,
    even when a writer is refused. Every distance in that segment occurs. -/
theorem mixed_step (code : Code) (src : code = checked) (s : Supply) {last x b : Nat}
    (live : x ≤ last) (base : b ≤ last) (r : Nat) :
    (∃ ds : List Demand, ds.length = last+1 ∧ readRefused code s ds (rank last b x) ∧
      rank last (restart last b (cut code s ds)) x = r) ↔
    guard s ≤ rank last b x ∧ r ≤ farthest last (rank last b x) s := by
  constructor
  · rintro ⟨ds, size, miss, rfl⟩
    exact ⟨read_lower code src miss, upper code src s base live size miss⟩
  rintro ⟨miss, le⟩
  have dist := (cyclic base base live).2.2.1
  have cap := capacities s
  unfold farthest at le
  by_cases near : r + s.width/2 ≤ rank last b x
  · obtain ⟨ds, size, lost, found⟩ := ordinary code src s dist miss
      (show s.width / 2 ≤ rank last b x - r by omega) (Nat.sub_le _ _)
    refine ⟨ds, size, lost, ?_⟩
    rw [restart, found, Option.map_some, Option.getD_some]
    have := advance base live (Nat.sub_le (rank last b x) r)
    omega
  split at le
  next reset =>
    obtain ⟨ds, size, lost, found⟩ := wrap code src s reset.2.1 (by omega)
      (show 0 < last+1-r by omega) (by omega : last+1-r ≤ last)
    refine ⟨ds, size, by rwa [reset.1], ?_⟩
    rw [restart, found, Option.map_some, Option.getD_some]
    have zero := reset.1
    unfold rank at zero
    unfold rank slot
    split at zero <;> (repeat' split) <;> omega
  next =>
    unfold guard at miss
    omega

/-- Smallest starting rank that can miss the whole word. A value above
    last means every rank must receive service. Fold the supplies from
    the right because the reserve can move a front reader to any rank. -/
def need (last : Nat) : List Supply → Nat
  | [] => 0
  | s :: ss =>
    let n := need last ss
    if s.reads = 0 ∧ 0 < s.width ∧ n ≤ last then 0 else max (guard s) (s.width/2 + n)

/-- Test a specified starting rank. Only the first rank is fixed.
    After one miss every rank through the upper bound is attainable. -/
def survives (last d : Nat) : List Supply → Prop
  | [] => True
  | s :: ss => guard s ≤ d ∧ need last ss ≤ farthest last d s

private theorem interval {last m : Nat} (bound : m ≤ last) (ss : List Supply) :
    (∃ r, r ≤ m ∧ survives last r ss) ↔ need last ss ≤ m := by
  cases ss with
  | nil => exact ⟨fun _ => Nat.zero_le _, fun _ => ⟨0, Nat.zero_le _, trivial⟩⟩
  | cons s ss =>
    have := capacities s
    simp only [survives, need, farthest, guard]
    constructor
    · rintro ⟨r, le, miss, rest⟩
      split at rest <;> split <;> omega
    · split
      · intro _
        exact ⟨0, Nat.zero_le _, by (repeat' split) <;> omega⟩
      · intro le
        exact ⟨m, Nat.le_refl _, by (repeat' split) <;> omega⟩

def Mixed (code : Code) (last x : Nat) : Nat → List Supply → Prop
  | _, [] => True
  | b, s :: ss => ∃ ds : List Demand,
    ds.length = last+1 ∧ readRefused code s ds (rank last b x) ∧
    Mixed code last x (restart last b (cut code s ds)) ss

/-- Exact service test for unrestricted competing reads and writes,
    variable supplies, any fixed target and any initial position. -/
theorem mixed_iff (code : Code) (src : code = checked) {last x b : Nat}
    (live : x ≤ last) (base : b ≤ last) (ss : List Supply) :
    Mixed code last x b ss ↔ survives last (rank last b x) ss := by
  induction ss generalizing b with
  | nil => rfl
  | cons s ss ih =>
    have dist := (cyclic base base live).2.2.1
    have bound : farthest last (rank last b x) s ≤ last := by unfold farthest; split <;> omega
    simp only [Mixed, survives, ← interval bound]
    constructor
    · rintro ⟨ds, size, lost, more⟩
      have tail := (ih (restart_bound code s base size)).mp more
      exact ⟨read_lower code src lost, _, upper code src s base live size lost, tail⟩
    · rintro ⟨miss, r, le, tail⟩
      obtain ⟨ds, size, lost, pos⟩ := (mixed_step code src s live base r).mpr ⟨miss, le⟩
      exact ⟨ds, size, lost, (ih (restart_bound code s base size)).mpr (pos.symm ▸ tail)⟩

/-- At fixed positive read supply, the first sweep protects the read
    prefix. Every additional sweep buys exactly floor(width/2) positions. -/
theorem constant_iff (code : Code) (src : code = checked) {last x b : Nat}
    (live : x ≤ last) (base : b ≤ last) (s : Supply) (ready : 0 < s.reads) (t : Nat) :
    Mixed code last x b (List.replicate (t+1) s) ↔
      guard s + t * (s.width/2) ≤ rank last b x := by
  have cap := capacities s
  have lo : s.width/2 ≤ guard s := by unfold guard; omega
  have nz := Nat.ne_of_gt ready
  have exactNeed (n : Nat) :
      need last (List.replicate (n+1) s) = guard s + n * (s.width/2) := by
    induction n with
    | zero => simp [need, nz, Nat.max_eq_left lo]
    | succ n ih =>
      rw [List.replicate_succ, need, Nat.succ_mul]
      simp [nz, ih]
      omega
  rw [mixed_iff code src live base, List.replicate_succ, survives]
  cases t with
  | zero => simp [need]
  | succ t =>
    rw [exactNeed, Nat.succ_mul]
    simp [farthest, nz]
    omega

end Reader
end Urex.Receipt.Pump.Rotation
