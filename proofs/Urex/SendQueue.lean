/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Retirement

namespace Urex.SendQueue
open Receipt Receipt.Custody Retirement
open Receipt.Ledger (change)

structure Ends where
  head : Int
  tail : Int
  deriving DecidableEq

def last : List Entry → Int
  | [] => -1
  | [x] => x.slot
  | _ :: y :: ys => last (y :: ys)

private theorem last_mem (x : Entry) (xs : List Entry) :
    ∃ y ∈ x :: xs, last (x :: xs) = (y.slot : Int) := by
  induction xs generalizing x with
  | nil => exact ⟨x,List.mem_cons_self,rfl⟩
  | cons y ys ih =>
    obtain ⟨z,mem,slot⟩ := ih y
    exact ⟨z,List.mem_cons_of_mem _ mem,slot⟩

private theorem last_snoc (xs : List Entry) (x : Entry) : last (xs ++ [x]) = (x.slot : Int) := by
  induction xs with
  | nil => rfl
  | cons y ys ih => cases ys with
    | nil => rfl
    | cons z zs => exact ih

def Ends.push (ends : Ends) (i : Nat) : Ends :=
  ⟨if ends.tail < 0 then (i : Int) else ends.head, i⟩

def Ends.pop (ends : Ends) (next : Int) : Ends :=
  ⟨next, if next < 0 then -1 else ends.tail⟩

/-- The selected sealed cell is marked queued and unlinked. A nonnegative
    old tail then acquires a link to the selected slot. Both stores use the
    same record table and leave each reservation in its original field. -/
def enqueue (tail : Int) (i : Nat) (s : State) (link : Int := i) : State :=
  {s with record := fun j =>
    let r := if j = i then {s.record i with phase := .queued, next := -1} else s.record j
    if (j : Int) = tail then {r with next := link} else r}

theorem enqueue_host (s : State) (tail : Int) (i j : Nat) :
    ((enqueue tail i s).record j).host = (s.record j).host := by
  by_cases same : j = i <;> by_cases last : (j : Int) = tail <;> simp_all [enqueue]

theorem enqueue_accounted (ok : Accounted o s) (sealed : (s.record i).phase = .sealed) (tail : Int) :
    Accounted o (enqueue tail i s) := by
  let t := enqueue tail i s
  have phase (j : Nat) : (t.record j).phase = if j = i then .queued else (s.record j).phase := by
    by_cases same : j = i <;> by_cases last : (j : Int) = tail <;> simp_all [t,enqueue]
  have fields (j : Nat) : (t.record j).charge = (s.record j).charge ∧ (t.record j).result = (s.record j).result := by
    by_cases same : j = i <;> by_cases last : (j : Int) = tail <;> simp_all [t,enqueue]
  change Accounted o t
  refine {ok with outputs := ?_, empty := ?_}
  · intro j live
    have old : (s.record j).phase ≠ .vacant := by
      by_cases eq : j = i
      · simp [eq,sealed]
      · simpa [phase,eq] using live
    obtain ⟨b,field,charge,ep,cls,count⟩ := ok.outputs j old
    exact ⟨b,field,charge.trans (fields j).1.symm,ep,cls,fun unreleased => count ((fields j).2 ▸ unreleased)⟩
  · intro j empty
    apply ok.empty
    rw [phase,(fields j).2] at empty
    by_cases eq : j = i
    · simp [eq] at empty
      exact .inr (.inr (eq ▸ empty))
    · simpa [eq] using empty

def finishHead (s : State) (i : Nat) (result : SendResult) : State :=
  {s with
    record := change s.record i {s.record i with next := -1, phase := .receipt, result := result, host := false}
    backing := s.backing.release i}

theorem finishHead_accounted (ok : Accounted o s) (live : (s.record i).phase = .queued)
    (released : result.released = true) : Accounted o (finishHead s i result) :=
  released_accounted ok live false released

structure Represents (bound : Nat) (ends : Ends) (s : State) (xs : List Entry) : Prop where
  chain : Queue bound s xs
  head : ends.head = first xs
  tail : ends.tail = last xs
  covers : ∀ i < bound, (s.record i).phase = .queued → i ∈ xs.map Entry.slot

theorem Represents.tail_queued (r : Represents bound ends s xs) (atTail : ends.tail = Int.ofNat i) :
    (s.record i).phase = .queued := by
  cases xs with
  | nil => have impossible := r.tail.symm.trans atTail; cases impossible
  | cons x xs =>
    obtain ⟨y,mem,slot⟩ := last_mem x xs
    have eq : y.slot = i := Int.ofNat_inj.mp (slot.symm.trans (r.tail.symm.trans atTail))
    exact eq ▸ r.chain.phase mem

theorem Represents.queued_iff (r : Represents bound ends s xs) (inside : i < bound) :
    (s.record i).phase = .queued ↔ i ∈ xs.map Entry.slot := by
  refine ⟨r.covers i inside,?_⟩
  intro mem
  obtain ⟨x,hx,rfl⟩ := List.mem_map.mp mem
  exact r.chain.phase hx

private theorem enqueue_chain (q : Queue bound s xs) (x : Entry) (inside : x.slot < bound)
    (fresh : (s.record x.slot).phase = .sealed) (gen : (s.record x.slot).generation = x.generation)
    (field : s.custody.fields (.output x.slot) = some x.binding)
    (charge : (s.record x.slot).charge = x.binding.ticket) :
    Queue bound (enqueue (last xs) x.slot s) (xs ++ [x]) := by
  have away (y : Entry) (mem : y ∈ xs) : y.slot ≠ x.slot := by
    intro eq
    have phase := q.phase mem
    simp [eq,fresh] at phase
  have tail_ne : (x.slot : Int) ≠ last xs := by
    cases xs with
    | nil => simp [last]
    | cons y ys =>
      obtain ⟨t,mem,eq⟩ := last_mem y ys
      rw [eq]
      exact_mod_cast (away t mem).symm
  have single : Queue bound (enqueue (last xs) x.slot s) [x] := by
    have cell : (enqueue (last xs) x.slot s).record x.slot = {s.record x.slot with phase := .queued, next := -1} := by
      simp [enqueue,tail_ne]
    exact .cons inside (by rw [cell]) (by rw [cell]; exact gen) (by rw [cell]; rfl)
      field (by rw [cell]; exact charge) (by simp) .nil
  induction q with
  | nil => exact single
  | @cons ys y yi phase generation next binding paid different tail ih =>
    have yi_ne := away y List.mem_cons_self
    cases ys with
    | nil =>
      refine .cons yi ?_ ?_ ?_ binding ?_ ?_ single
      · simpa [enqueue,last,yi_ne] using phase
      · simpa [enqueue,last,yi_ne] using generation
      · simp [enqueue,last,first]
      · simpa [enqueue,last,yi_ne] using paid
      · simpa using yi_ne.symm
    | cons z zs =>
      obtain ⟨t,mem,eq⟩ := last_mem z zs
      have yt : (y.slot : Int) ≠ last (y :: z :: zs) := by
        change (y.slot : Int) ≠ last (z :: zs)
        rw [eq]
        exact_mod_cast (different t mem).symm
      have node : (enqueue (last (y::z::zs)) x.slot s).record y.slot = s.record y.slot := by
        simp [enqueue,yt,yi_ne]
      refine .cons yi (by rw [node]; exact phase) (by rw [node]; exact generation)
        (by rw [node]; exact next) binding (by rw [node]; exact paid) ?_ ?_
      · intro a ha
        rcases List.mem_append.mp ha with old | added
        · exact different a old
        · simpa using (List.mem_singleton.mp added ▸ yi_ne.symm)
      · exact ih (fun a h => away a (List.mem_cons_of_mem _ h)) tail_ne single

theorem Represents.enqueue (r : Represents bound ends s xs) (x : Entry) (inside : x.slot < bound)
    (fresh : (s.record x.slot).phase = .sealed) (gen : (s.record x.slot).generation = x.generation)
    (field : s.custody.fields (.output x.slot) = some x.binding)
    (charge : (s.record x.slot).charge = x.binding.ticket) :
    Represents bound (ends.push x.slot) (SendQueue.enqueue ends.tail x.slot s) (xs ++ [x]) := by
  refine ⟨r.tail ▸ enqueue_chain r.chain x inside fresh gen field charge, ?_, (last_snoc xs x).symm, ?_⟩
  · cases xs with
    | nil => simp [Ends.push,r.tail,last,first]
    | cons y ys =>
      obtain ⟨t,_,eq⟩ := last_mem y ys
      have nn : ¬ (t.slot : Int) < 0 := by omega
      simp [Ends.push,r.tail,eq,r.head,first,nn]
  · intro j inRange active
    by_cases eq : j = x.slot
    · simp [eq]
    · apply List.mem_map.mpr
      have prior : (s.record j).phase = .queued := by
        by_cases atTail : (j : Int) = ends.tail <;> simpa [SendQueue.enqueue,eq,atTail] using active
      obtain ⟨y,mem,id⟩ := List.mem_map.mp (r.covers j inRange prior)
      exact ⟨y,List.mem_append_left _ mem,id⟩

theorem Represents.complete (r : Represents bound ends s (x :: xs)) (result : SendResult) :
    let next := (s.record ends.head.toNat).next
    Represents bound (ends.pop next) (finishHead s ends.head.toNat result) xs := by
  have head : ends.head = (x.slot : Int) := r.head
  cases r.chain with
  | cons _ _ _ next _ _ different tail =>
    simp only [head,Int.toNat_natCast,next]
    refine ⟨tail.transport ?_,rfl,?_,?_⟩
    · intro y mem
      exact ⟨by simp [finishHead,change,different y mem],rfl⟩
    · cases xs with
      | nil => simp [Ends.pop,first,last]
      | cons y ys =>
        have nn : ¬ (y.slot : Int) < 0 := by omega
        simpa [Ends.pop,first,nn,last.eq_3] using r.tail
    · intro j inRange pending
      by_cases eq : j = x.slot
      · simp [eq,finishHead,change] at pending
      · have prior := r.covers j inRange (by simpa [finishHead,change,eq] using pending)
        simpa [eq] using prior

/-- The FIFO starts empty. Admission links a sealed incarnation and its ticket.
    A SEND can update the host mark and byte cursor without moving the head. -/
inductive History (bound : Nat) : Ends → State → List Entry → Prop where
  | prepared (s) (clear : ∀ i < bound, (s.record i).phase ≠ .queued) : History bound ⟨-1,-1⟩ s []
  | accept (prior : History bound e s xs) (x : Entry) (inside : x.slot < bound)
      (sealed : (s.record x.slot).phase = .sealed) (generation : (s.record x.slot).generation = x.generation)
      (field : s.custody.fields (.output x.slot) = some x.binding)
      (charge : (s.record x.slot).charge = x.binding.ticket) :
      History bound (e.push x.slot) (enqueue e.tail x.slot s) (xs ++ [x])
  | complete (prior : History bound e s (x :: xs)) (result : SendResult) :
      History bound (e.pop (s.record e.head.toNat).next) (finishHead s e.head.toNat result) xs
  | mark (prior : History bound e s (x :: xs)) (value : Bool) :
      History bound e (markHost s e.head.toNat value) (x :: xs)
  | offset (prior : History bound e s (x :: xs)) (off : Nat) :
      History bound e (setOffset s e.head.toNat off) (x :: xs)
  | other (prior : History bound e s xs) (frame : ∀ x ∈ xs, Preserves s t x.slot)
      (noNew : ∀ i < bound, (t.record i).phase = .queued → (s.record i).phase = .queued) :
      History bound e t xs

theorem History.represents (history : History bound e s xs) : Represents bound e s xs := by
  induction history with
  | prepared _ clear => exact ⟨.nil,rfl,rfl,fun i hi ph => (clear i hi ph).elim⟩
  | accept _ x hi ph gen field charge ih => exact ih.enqueue x hi ph gen field charge
  | complete _ result ih => exact ih.complete result
  | mark _ _ ih | offset _ _ ih =>
    refine ⟨?_,ih.head,ih.tail,ih.covers⟩
    have chain := ih.chain
    generalize _ :: _ = ys at chain ⊢
    induction chain with
    | nil => exact .nil
    | cons hi ph gen link field paid apart _ tail => exact .cons hi ph gen link field paid apart tail
  | other _ frame noNew ih =>
    exact ⟨ih.chain.transport frame,ih.head,ih.tail,fun i hi ph => ih.covers i hi (noNew i hi ph)⟩

/-- IDs in acceptance order, with each record's own array in Go loop order. -/
def blocks (a : OutputBacking.Arena) (xs : List Entry) := xs.flatMap fun x => a.held x.slot

private theorem same_blocks {a b : OutputBacking.Arena} (xs : List Entry)
    (same : ∀ x ∈ xs, a.held x.slot = b.held x.slot) : blocks a xs = blocks b xs := by
  induction xs with
  | nil => rfl
  | cons x xs ih =>
    change a.held x.slot ++ blocks a xs = b.held x.slot ++ blocks b xs
    rw [same x List.mem_cons_self,ih (fun y hy => same y (List.mem_cons_of_mem _ hy))]

theorem free_order (a : OutputBacking.Arena) (xs : List Entry) (distinct : (xs.map Entry.slot).Nodup) :
    (releaseQueue a xs).free = (blocks a xs).reverse ++ a.free := by
  induction xs generalizing a with
  | nil => rfl
  | cons x xs ih =>
    obtain ⟨away,tail⟩ := List.nodup_cons.mp distinct
    have rest : blocks (a.release x.slot) xs = blocks a xs := same_blocks xs (by
      intro y hy
      apply OutputBacking.other_slot
      exact fun eq => away (List.mem_map.mpr ⟨y,hy,eq⟩))
    change (releaseQueue (a.release x.slot) xs).free = (a.held x.slot ++ blocks a xs).reverse ++ a.free
    rw [ih _ tail,rest,List.reverse_append,List.append_assoc]
    rfl

private theorem rotate_disjoint (hs ts base : List Nat) (apart : ∀ b ∈ hs, b ∉ ts) :
    (hs ++ ts).reverse ++ base = (ts ++ hs).reverse ++ base ↔ hs = [] ∨ ts = [] := by
  cases hs with
  | nil => simp
  | cons h hs =>
    cases ts with
    | nil => simp
    | cons t ts =>
      constructor
      · intro eq
        have ht : h = t := (List.cons.inj (List.reverse_inj.mp (List.append_cancel_right eq))).1
        exact (apart h List.mem_cons_self (ht ▸ List.mem_cons_self)).elim
      · simp

/-- A head held by the host moves past the unsent suffix in the order of
    physical reuse. A filtered free stack distinguishes the two schedules
    precisely when both groups contain at least one observed block. -/
theorem release_order_iff (q : Queue o.records s (x :: xs)) (ok : Accounted o s) (keep : Nat → Bool) :
    let a := s.backing.restrict keep
    (releaseQueue a (x :: xs)).free = ((releaseQueue a xs).release x.slot).free ↔
      (a.held x.slot = [] ∨ blocks a xs = []) := by
  let a := s.backing.restrict keep
  obtain ⟨absent,rest⟩ := List.nodup_cons.mp q.distinct_slots
  have away (y : Entry) (mem : y ∈ xs) : x.slot ≠ y.slot := fun eq => absent (List.mem_map.mpr ⟨y,mem,eq.symm⟩)
  have apart : ∀ b ∈ a.held x.slot, b ∉ blocks a xs := by
    intro b hb ht
    obtain ⟨y,mem,atY⟩ := List.mem_flatMap.mp ht
    have headBlock := (List.mem_filter.mp ((OutputBacking.restrict_held s.backing x.slot keep) ▸ hb)).1
    have tailBlock := (List.mem_filter.mp ((OutputBacking.restrict_held s.backing y.slot keep) ▸ atY)).1
    exact OutputBacking.distinct_records ok.arena.partition (away y mem).symm headBlock tailBlock rfl
  change (releaseQueue a (x :: xs)).free = ((releaseQueue a xs).release x.slot).free ↔ _
  rw [free_order a _ q.distinct_slots]
  change (a.held x.slot ++ blocks a xs).reverse ++ a.free =
    ( (releaseQueue a xs).held x.slot).reverse ++ (releaseQueue a xs).free ↔ _
  rw [releaseQueue_other a xs away,free_order a xs rest,← List.append_assoc,← List.reverse_append]
  exact rotate_disjoint _ _ _ apart

namespace Raw

/-- Advance at most one lap. Compare against the distance to the end before
adding, so the addition branch stays below capacity. -/
def index (capacity head offset : Nat) : Nat :=
  if offset < capacity - head then head + offset else offset - (capacity - head)

theorem inside {c h n : Nat} (head : h < c) (width : n ≤ c) : index c h n < c := by
  unfold index
  split <;> omega

/-- The old interval and its admitted extension occupy disjoint slots. -/
theorem disjoint {c h used width i j : Nat} (head : h < c) (fits : used + width ≤ c)
    (old : i < used) (fresh : j < width) : index c h i ≠ index c h (used + j) := by
  unfold index
  split <;> split <;> omega

/-- Removing any prefix preserves the end, including when the ring is full. -/
theorem retire {c h n k : Nat} (head : h < c) (width : n ≤ c) (part : k ≤ n) :
    index c (index c h k) (n - k) = index c h n := by
  unfold index
  repeat' first | split | omega

/-- The empty interval ends at its head. Retiring one unit preserves the end. -/
def Stable (c : Nat) (tail : Nat → Nat → Nat) : Prop :=
  (∀ h, h < c → tail h 0 = h) ∧
  (∀ h n, h < c → n < c → tail (index c h 1) n = tail h (n + 1))

/-- Those two local requirements uniquely determine the insertion position.
The same law applies to record slots and payload bytes. -/
theorem stable_iff (c : Nat) (tail : Nat → Nat → Nat) :
    Stable c tail ↔ ∀ h n, h < c → n ≤ c → tail h n = index c h n := by
  constructor
  · rintro ⟨empty, step⟩ h n head width
    induction n generalizing h with
    | zero => rw [empty h head, index, ite_eq_left (by omega), Nat.add_zero]
    | succ n ih =>
      rw [← step h n head width, ih _ (inside head (by omega)) (by omega)]
      exact retire (k := 1) head width (by omega)
  · intro same
    constructor
    · intro h head
      rw [same h 0 head (by omega), index, ite_eq_left (by omega), Nat.add_zero]
    · intro h n head width
      rw [same _ n (inside head (by omega)) (by omega), same h _ head width]
      exact retire (k := 1) head width (by omega)

/-- The longest portion of the front send that needs no wrap or copy. -/
def available (c h n k : Nat) : Nat :=
  min (n - k) (c - index c h k)

/-- A byte count fits the next operand exactly when it stays in the front
send and all its physical addresses continue linearly from the first. -/
theorem contiguous_iff {c h n k len : Nat} (head : h < c) (fits : n ≤ c) (sent : k ≤ n) :
    len ≤ available c h n k ↔
      k + len ≤ n ∧ ∀ i, i < len → index c h (k + i) = index c h k + i := by
  unfold available
  constructor
  · intro bound
    refine ⟨by omega, ?_⟩
    intro i lt
    rw [← retire head (show k + i ≤ c by omega) (show k ≤ k + i by omega),
        Nat.add_sub_cancel_left, index, ite_eq_left (by omega)]
  · rintro ⟨bound, linear⟩
    have start := inside head (show k ≤ c by omega)
    by_cases ends : c - index c h k < len
    · have atEnd := linear _ ends
      have inRing := inside head (show k + (c - index c h k) ≤ c by omega)
      omega
    · omega

/-- A short completion exposes exactly the suffix of the last operand. -/
theorem short_write {c h n k d : Nat} (head : h < c) (fits : n ≤ c) (sent : k ≤ n)
    (short : d < available c h n k) :
    index c h (k + d) = index c h k + d ∧
    available c h n (k + d) = available c h n k - d := by
  have same := ((contiguous_iff head fits sent).mp (Nat.le_refl _)).2 d short
  refine ⟨same, ?_⟩
  unfold available at *
  omega

/-- Agreement with splitting the record when it was enqueued and then
skipping the completed prefix, for every nonempty remainder. -/
theorem split_eq {c h n k : Nat} (head : h < c) (fits : n ≤ c) (pending : k < n) :
    let first := min n (c - h)
    (index c h k, available c h n k) =
      if k < first then (h + k, first - k) else (k - first, n - k) := by
  dsimp only [available, index]
  split <;> split <;> apply Prod.ext <;> dsimp <;> omega

end Raw

end Urex.SendQueue
