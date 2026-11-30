/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex

namespace Urex.Workflow.MessagePath

/-- Observe the successor counter while the same Message is held. Build exposes
    its size to Borrow. Every other instruction closes this observation. Under
    the checked ownership rules the only other instruction here is abort. -/
inductive Observation where
  | jump (next : Nat)
  | borrow (size : Nat)
  | leave
  deriving DecidableEq, Repr

def target (limit yes no size : Nat) := if size ≤ limit then yes else no

def read (node : Node) (size : Nat) : Observation :=
  match node with
  | .length limit yes no => .jump (target limit yes no size)
  | .build _ => .borrow size
  | _ => .leave

theorem source_branch (s : State) (i : Input) (limit yes no : Nat) :
    read (.length limit yes no) i.length = .jump (branched s i limit yes no).1.pc ∧
      (branched s i limit yes no).2 = [.branch] := ⟨rfl, rfl⟩

theorem source_build (s : State) (i : Input) (next : Nat)
    (ready : i.ready = true) (ok : i.reason = 0) :
    read (.build next) i.length = .borrow i.length ∧
      (built s i next).2 = [.borrow, .copy i.length, .commit, .returnMessage] := by
  simp [read, built, ok, ready]

def trace (g : Nat → Node) (size pc : Nat) : Nat → List Observation
  | 0 => []
  | n+1 => match read (g pc) size with
    | .jump q => .jump q :: trace g size q n
    | result => [result]

inductive Reach (g : Nat → Node) (size start : Nat) : Nat → Prop where
  | startAt : Reach g size start start
  | step : Reach g size start pc → read (g pc) size = .jump q → Reach g size start q

theorem Reach.trans (h : Reach g x a b) (tail : Reach g x b c) : Reach g x a c := by
  induction tail with
  | startAt => exact h
  | step _ edge ih => exact ih.step edge

/-- Every agreeing finite observation word forces agreement on the next read
    at every counter reachable with the original, immutable length. -/
theorem traces_iff (g : Nat → Node) (x y start : Nat) :
    (∀ n, trace g x start n = trace g y start n) ↔
      ∀ q, Reach g x start q → read (g q) x = read (g q) y := by
  have first (p : Nat) (h : ∀ n, trace g x p n = trace g y p n) :
      read (g p) x = read (g p) y := by
    have e := h 1
    cases a : read (g p) x <;> cases b : read (g p) y <;> simp_all [trace]
  constructor
  · intro words q path
    have after (p : Nat) (hp : Reach g x start p) : ∀ n, trace g x p n = trace g y p n := by
      induction hp with
      | startAt => exact words
      | step prev edge ih =>
        have both := (first _ ih).symm.trans edge
        intro n
        simpa [trace, edge, both] using ih (n+1)
    exact first q (after q path)
  · intro equal n
    generalize atStart : start = p
    have visit : Reach g x start p := atStart ▸ Reach.startAt
    clear atStart
    induction n generalizing p with
    | zero => rfl
    | succ n ih =>
      have eq := equal p visit
      cases atP : read (g p) x with
      | jump q =>
        have other := eq.symm.trans atP
        simp only [trace, atP, other, List.cons.injEq, true_and]
        exact ih q (visit.step atP)
      | borrow v => simp [trace, atP, eq.symm.trans atP]
      | leave => simp [trace, atP, eq.symm.trans atP]

structure Interval where
  lo : Nat
  hi : Nat
  deriving DecidableEq, Repr

def Interval.contains (s : Interval) (n : Nat) := s.lo ≤ n ∧ n ≤ s.hi

def Interval.meet (a b : Interval) : Interval := ⟨max a.lo b.lo, min a.hi b.hi⟩

theorem Interval.in_meet (a b : Interval) (n : Nat) :
    (a.meet b).contains n ↔ a.contains n ∧ b.contains n := by
  simp only [Interval.meet, Interval.contains, Nat.max_le, Nat.le_min]
  omega

/-- The preimage of the observed instruction result. Equal successors reveal
    no threshold decision. A build fixes the byte count even on a shared edge. -/
def cell (cap x : Nat) : Node → Interval
  | .length limit yes no =>
    if yes = no then ⟨0,cap⟩ else
    if x ≤ limit then ⟨0,min cap limit⟩ else ⟨limit+1,cap⟩
  | .build _ => ⟨x,x⟩
  | _ => ⟨0,cap⟩

theorem cell_iff (node : Node) (x y cap : Nat) (valid : x ≤ cap) :
    (cell cap x node).contains y ↔ y ≤ cap ∧ read node x = read node y := by
  cases node with
  | length limit yes no =>
    by_cases same : yes = no
    · simp [cell, same, read, target, Interval.contains]
    · by_cases hx : x ≤ limit <;> by_cases hy : y ≤ limit <;>
        simp [cell, same, Ne.symm same, read, target, hx, hy, Interval.contains] <;> omega
  | build _ => simp [cell, read, Interval.contains]; omega
  | _ => simp [cell, read, Interval.contains]

def bounds (g : Nat → Node) (cap x : Nat) : List Nat → Interval
  | [] => ⟨0,cap⟩
  | q :: qs => (cell cap x (g q)).meet (bounds g cap x qs)

theorem bounds_iff (g : Nat → Node) (cap x y : Nat) (valid : x ≤ cap) (qs : List Nat) :
    (bounds g cap x qs).contains y ↔ y ≤ cap ∧ ∀ q ∈ qs, read (g q) x = read (g q) y := by
  induction qs with
  | nil => simp [bounds, Interval.contains]
  | cons q tail ih =>
    simp only [bounds, Interval.in_meet, cell_iff _ _ _ _ valid, ih, List.mem_cons]
    constructor
    · rintro ⟨⟨capOK,eq⟩, _, rest⟩
      exact ⟨capOK, fun i h => h.elim (fun same => same ▸ eq) (rest i)⟩
    · rintro ⟨capOK,all⟩
      exact ⟨⟨capOK,all q (Or.inl rfl)⟩,capOK,fun i hi => all i (Or.inr hi)⟩

/-- This exact interval characterizes all finite observation prefixes, including
    loops. It depends only on counters reached by this held value. -/
theorem exact_interval (g : Nat → Node) (cap x y start : Nat) (valid : x ≤ cap)
    (visited : List Nat) (covers : ∀ q, q ∈ visited ↔ Reach g x start q) :
    (bounds g cap x visited).contains y ↔ y ≤ cap ∧ ∀ n, trace g x start n = trace g y start n := by
  rw [bounds_iff _ _ _ _ valid, traces_iff]
  simp only [covers]

/-- A certificate needs a forward-closed visit list and a path to each member.
    In a bounded graph a list of at most one entry per instruction suffices. -/
theorem cover_of_closed (visited : List Nat) (first : start ∈ visited)
    (closed : ∀ p ∈ visited, ∀ q, read (g p) x = .jump q → q ∈ visited)
    (reachable : ∀ q ∈ visited, Reach g x start q) :
    ∀ q, q ∈ visited ↔ Reach g x start q := by
  intro q
  refine ⟨reachable q, fun path => ?_⟩
  induction path with
  | startAt => exact first
  | step _ edge ih => exact closed _ ih _ edge

/-- Follow one immutable length, visiting each available counter at most once.
    The fuel is the number of program counters in the source graph. -/
def walk (g : Nat → Node) (x : Nat) (pc : Nat) (pool : List Nat) : Nat → List Nat
  | 0 => []
  | fuel+1 =>
    if pc ∈ pool then pc :: (match read (g pc) x with
      | .jump q => walk g x q (pool.erase pc) fuel
      | _ => [])
    else []

private theorem walk_reachable (g : Nat → Node) (x pc : Nat) (pool : List Nat) (fuel : Nat) :
    ∀ q ∈ walk g x pc pool fuel, Reach g x pc q := by
  induction fuel generalizing pc pool with
  | zero => simp [walk]
  | succ fuel ih =>
    by_cases here : pc ∈ pool
    · intro q hq
      simp only [walk, here, ↓reduceIte, List.mem_cons] at hq
      rcases hq with eq | tail
      · exact eq ▸ Reach.startAt
      · cases atP : read (g pc) x with
        | jump r =>
          simp only [atP] at tail
          exact (Reach.step Reach.startAt atP).trans (ih r _ q tail)
        | borrow v => simp [atP] at tail
        | leave => simp [atP] at tail
    · simp [walk, here]

private theorem walk_closed (g : Nat → Node) (x pc : Nat) (pool : List Nat) (fuel : Nat)
    (enough : pool.length ≤ fuel) :
    let qs := walk g x pc pool fuel
    (pc ∈ pool → pc ∈ qs) ∧ ∀ a ∈ qs, ∀ b ∈ pool, read (g a) x = .jump b → b ∈ qs := by
  induction fuel generalizing pc pool with
  | zero =>
    have empty : pool = [] := List.length_eq_zero_iff.mp (by omega)
    simp [walk, empty]
  | succ fuel ih =>
    by_cases here : pc ∈ pool
    · have rest : (pool.erase pc).length ≤ fuel := by rw [List.length_erase_of_mem here]; omega
      simp only [walk, here, ↓reduceIte, List.mem_cons, true_or, implies_true, true_and]
      intro a ha b hb edge
      cases atP : read (g pc) x with
      | jump r =>
        simp only [atP] at ha ⊢
        by_cases back : b = pc
        · exact Or.inl back
        · have member := (List.mem_erase_of_ne back).mpr hb
          have sub := ih r (pool.erase pc) rest
          rcases ha with same | later
          · subst a
            rw [atP] at edge
            cases edge
            exact Or.inr (sub.1 member)
          · exact Or.inr (sub.2 a later b member edge)
      | borrow v => simp_all
      | leave => simp_all
    · simp [walk, here]

theorem walk_covers (g : Nat → Node) (x start count : Nat) (first : start < count)
    (closed : ∀ p < count, ∀ q, read (g p) x = .jump q → q < count) :
    let qs := walk g x start (List.range count) count
    ∀ q, q ∈ qs ↔ Reach g x start q := by
  have inside {q} (h : Reach g x start q) : q < count := by
    induction h with
    | startAt => exact first
    | step _ edge ih => exact closed _ ih _ edge
  have cert := walk_closed g x start (List.range count) count (by simp)
  have fromStart := walk_reachable g x start (List.range count) count
  exact cover_of_closed _ (cert.1 (List.mem_range.mpr first))
    (fun p hp q edge => cert.2 p hp q (List.mem_range.mpr (closed p (inside (fromStart p hp)) q edge)) edge)
    fromStart

def classify (g : Nat → Node) (count cap start size : Nat) : Interval :=
  bounds g cap size (walk g size start (List.range count) count)

theorem classify_iff (g : Nat → Node) (count cap start x y : Nat) (first : start < count)
    (closed : ∀ p < count, ∀ q, read (g p) x = .jump q → q < count) (valid : x ≤ cap) :
    (classify g count cap start x).contains y ↔ y ≤ cap ∧ ∀ n, trace g x start n = trace g y start n :=
  exact_interval _ _ _ _ _ valid _ (walk_covers _ _ _ _ first closed)

private theorem interval_ext (a b : Interval) (inhabited : a.contains x)
    (same : ∀ t, a.contains t ↔ b.contains t) : a = b := by
  have both := (same x).mp inhabited
  obtain ⟨lo,hi⟩ := a
  obtain ⟨lo',hi'⟩ := b
  simp only [Interval.contains] at *
  have l := same lo
  have r := same hi
  have l' := same lo'
  have r' := same hi'
  congr <;> omega

/-- Equality of the computed codes is exactly agreement of all future reads
    of this message. Consequently every sufficient handoff encoding refines
    this partition on its admitted lengths. -/
theorem same_class_iff (g : Nat → Node) (count cap start x y : Nat) (first : start < count)
    (closed : ∀ size p, p < count → ∀ q, read (g p) size = .jump q → q < count)
    (vx : x ≤ cap) (vy : y ≤ cap) :
    classify g count cap start x = classify g count cap start y ↔
      ∀ n, trace g x start n = trace g y start n := by
  have cx := classify_iff g count cap start x
  have cy := classify_iff g count cap start y
  constructor
  · intro equal
    have ready := (cy y first (closed y) vy).mpr ⟨vy,fun _ => rfl⟩
    rw [← equal] at ready
    exact ((cx y first (closed x) vx).mp ready).2
  · intro equal
    apply interval_ext _ _ ((cx x first (closed x) vx).mpr ⟨vx,fun _ => rfl⟩)
    intro t
    rw [cx t first (closed x) vx, cy t first (closed y) vy]
    simp only [equal]

end Urex.Workflow.MessagePath
