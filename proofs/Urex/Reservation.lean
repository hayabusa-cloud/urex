/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Receipt

namespace Urex.Receipt.Ledger

abbrev Vector := Fin 7 → Int

structure Cell where
  generation : UInt64
  control : Bool
  endpoint : Endpoint
  amount : Vector
  live : Bool
  next : Int

def vacantEndpoint : Endpoint := ⟨none, 0, 0⟩

structure State where
  owner : Nat
  bound : Nat
  cells : Nat → Cell
  head : Bool → Int
  used : Bool → Vector
  claims : Nat → Int

def change [DecidableEq α] (f : α → β) (i : α) (x : β) : α → β :=
  fun j => if j = i then x else f j

theorem change_other [DecidableEq α] (f : α → β) (i : α) (x : β) (j : α) (h : j ≠ i) :
    change f i x j = f j := by simp [change,h]

def sum (f : Nat → Int) : Nat → Int
  | 0 => 0
  | n+1 => sum f n + f n

theorem sum_change (f : Nat → Int) (i : Nat) (x : Int) (n : Nat) :
    sum (change f i x) n = sum f n + (if i < n then x - f i else 0) := by
  induction n with
  | zero => simp [sum]
  | succ n ih =>
    by_cases eq : n = i
    · subst i
      simp [sum, ih, change]
      omega
    · by_cases lt : i < n
      · have lt' : i < n+1 := by omega
        simp [sum, ih, change, eq, lt, lt']
        omega
      · have ge : ¬i < n+1 := by omega
        simp [sum, ih, change, eq, lt, ge]

def contribution (c : Cell) (k : Bool) (axis : Fin 7) : Int :=
  if c.live && c.control == k then c.amount axis else 0

def count (c : Cell) (resident : Nat) : Int :=
  if c.live && c.endpoint.slot == resident then 1 else 0

structure Balanced (s : State) : Prop where
  used : ∀ k a, s.used k a = sum (fun i => contribution (s.cells i) k a) s.bound
  claims : ∀ e, s.claims e = sum (fun i => count (s.cells i) e) s.bound

/-- The claim allocator prepends each empty slot to its permanent class. -/
def emptyCell : Cell := ⟨0, false, vacantEndpoint, fun _ => 0, false, -1⟩

def newState (owner capacity : Nat) : State :=
  ⟨owner, capacity, fun _ => emptyCell, fun _ => -1, fun _ _ => 0, fun _ => 0⟩

def prepend (controls : Nat) (s : State) (i : Nat) : State :=
  let k := decide (i < controls)
  {s with cells := change s.cells i {emptyCell with control := k, next := s.head k},
          head := change s.head k (Int.ofNat i)}

def provision (owner capacity controls : Nat) : State :=
  (List.range capacity).foldl (prepend controls) (newState owner capacity)

private theorem sum_zero (f : Nat → Int) (zero : ∀ i, f i = 0) (n : Nat) :
    sum f n = 0 := by induction n with
  | zero => rfl
  | succ n ih => simp [sum, ih, zero]

theorem provision_balanced (o n k : Nat) : Balanced (provision o n k) := by
  let empty : Cell := ⟨0, false, vacantEndpoint, fun _ => 0, false, -1⟩
  let init : State := ⟨o, n, fun _ => empty, fun _ => -1, fun _ _ => 0, fun _ => 0⟩
  let add := fun (s : State) (i : Nat) =>
    let cls := decide (i < k)
    {s with cells := change s.cells i {empty with control := cls, next := s.head cls},
            head := change s.head cls (Int.ofNat i)}
  let fresh := fun s : State => (∀ i, (s.cells i).live = false) ∧
    (∀ cls a, s.used cls a = 0) ∧ (∀ e, s.claims e = 0)
  have each (xs : List Nat) (s : State) (h : fresh s) : fresh (xs.foldl add s) := by
    induction xs generalizing s with
    | nil => exact h
    | cons i xs ih =>
      apply ih
      refine ⟨?_, h.2⟩
      intro j
      by_cases eq : j = i <;> simp [add, change, empty, eq, h.1]
  have h := each (List.range n) init ⟨fun _ => rfl, fun _ _ => rfl, fun _ => rfl⟩
  change fresh (provision o n k) at h
  constructor
  · intro cls a
    rw [h.2.1, sum_zero _ (fun i => by simp [contribution, h.1 i])]
  · intro e
    rw [h.2.2, sum_zero _ (fun i => by simp [count, h.1 i])]

/-- The two allocations in Framed.prepare and each successful Borrow use the
    same class-specific accounting. Bounds and generation guards precede issue. -/
def book (s : State) (i : Nat) (e : Endpoint) (amount : Vector) : State :=
  let old := s.cells i
  let k := old.control
  let fresh := {old with generation := old.generation+1, endpoint := e, amount, live := true}
  {s with
    cells := change s.cells i fresh
    head := change s.head k old.next,
    used := change s.used k (fun a => s.used k a + amount a),
    claims := change s.claims e.slot (s.claims e.slot + 1)}

def framedAmount (n header : Nat) : Vector :=
  fun a => ([Int.ofNat (8192*n+header), n, 1, n+1, 0, 1, 0] : List Int)[a.val]!

inductive Debit where | subtract | keep
  deriving DecidableEq, Repr

def debit (op : Debit) (s : State) (i : Nat) : State :=
  let old := s.cells i
  let k := old.control
  let cleared := {old with live := false, endpoint := vacantEndpoint, amount := fun _ => 0, next := s.head k}
  {s with
    cells := change s.cells i cleared
    head := change s.head k (Int.ofNat i),
    used := change s.used k (fun a => match op with
      | .subtract => s.used k a - old.amount a | .keep => s.used k a),
    claims := change s.claims old.endpoint.slot (s.claims old.endpoint.slot - 1)}

theorem sum_cell (s : State) (i : Nat) (newCell : Cell) (f : Cell → Int) (hi : i < s.bound) :
    sum (fun j => f (change s.cells i newCell j)) s.bound =
      sum (fun j => f (s.cells j)) s.bound + f newCell - f (s.cells i) := by
  have h : (fun j => f (change s.cells i newCell j)) = change (fun j => f (s.cells j)) i (f newCell) := by
    funext j; by_cases eq : j = i <;> simp [change, eq]
  rw [h, sum_change]; simp [hi]; omega

theorem book_balanced (s : State) (i : Nat) (e : Endpoint) (v : Vector)
    (b : Balanced s) (hi : i < s.bound) (free : (s.cells i).live = false) :
    Balanced (book s i e v) := by
  constructor
  · intro k a
    simp only [book, sum_cell s i _ (fun c => contribution c k a) hi]
    by_cases eq : k = (s.cells i).control
    · subst_vars; simp_all [change, contribution, b.used] <;> omega
    · simp_all [change, contribution, b.used, Ne.symm eq] <;> omega
  · intro r
    simp only [book, sum_cell s i _ (fun c => count c r) hi]
    by_cases eq : r = e.slot
    · subst_vars; simp_all [change, count, b.claims] <;> omega
    · simp_all [change, count, b.claims, Ne.symm eq] <;> omega

theorem debit_balanced (s : State) (i : Nat) (b : Balanced s) (hi : i < s.bound)
    (live : (s.cells i).live = true) : Balanced (debit .subtract s i) := by
  constructor
  · intro k a
    simp only [debit, sum_cell s i _ (fun c => contribution c k a) hi]
    by_cases eq : k = (s.cells i).control
    · subst_vars; simp_all [change, contribution, b.used] <;> omega
    · simp_all [change, contribution, b.used, Ne.symm eq] <;> omega
  · intro e
    simp only [debit, sum_cell s i _ (fun c => count c e) hi]
    by_cases eq : e = (s.cells i).endpoint.slot
    · subst_vars; simp_all [change, count, b.claims] <;> omega
    · simp_all [change, count, b.claims, Ne.symm eq] <;> omega

def validTicket (s : State) (t : Reservation) : Prop :=
  t.owner = some s.owner ∧ 0 ≤ t.slot ∧ t.slot.toNat < s.bound ∧
    (s.cells t.slot.toNat).live = true ∧ (s.cells t.slot.toNat).generation = t.generation

instance (s : State) (t : Reservation) : Decidable (validTicket s t) := by
  unfold validTicket; infer_instance

def returnTicket (op : Debit) (s : State) (t : Reservation) : Option State :=
  if validTicket s t then some (debit op s t.slot.toNat) else none

theorem return_once (s : State) (t : Reservation) (b : Balanced s)
    (issued : validTicket s t) :
    ∃ next, returnTicket .subtract s t = some next ∧ Balanced next ∧
      returnTicket .subtract next t = none ∧
      (∀ j, j ≠ t.slot.toNat → next.cells j = s.cells j) ∧
      (∀ a, next.used (s.cells t.slot.toNat).control a =
        s.used (s.cells t.slot.toNat).control a - (s.cells t.slot.toNat).amount a) := by
  refine ⟨debit .subtract s t.slot.toNat, by simp [returnTicket, issued],
    debit_balanced s _ b issued.2.2.1 issued.2.2.2.1, ?_, ?_, ?_⟩
  · simp [returnTicket, validTicket, debit, change]
  · intro j h; simp [debit, change, h]
  · intro a; simp [debit, change]

/-- The selected concrete record and the policy debit share one ticket. -/
def ReturnsDebit (p : Program) (op : Debit) : Prop :=
  ∀ (w : Heap) (h : Handle) (old : Record), matching w h = some old →
    (p.step old.phase old.result.done old.result.released).reclaim = true →
    ∀ (s : State), Balanced s → validTicket s old.charge →
      ∃ f c cut next, h.provider = some f ∧ (w.providers f).connections[h.endpoint.slot]? = some c ∧
        Published p h c old cut ∧ returnTicket op s cut.ticket = some next ∧ Balanced next ∧
        returnTicket op next cut.ticket = none ∧
        (∀ j, j ≠ cut.ticket.slot.toNat → next.cells j = s.cells j) ∧
        (∀ a, next.used (s.cells cut.ticket.slot.toNat).control a =
          s.used (s.cells cut.ticket.slot.toNat).control a - (s.cells cut.ticket.slot.toNat).amount a)

theorem selected_return_debits (p : Program) (cert : Certified p) : ReturnsDebit p .subtract := by
  intro w h old found can s b charged
  obtain ⟨f,c,_,cut,hf,hc,_,pub⟩ := selected_return_cut p cert w h old found can
  obtain ⟨next, result⟩ := return_once s cut.ticket b (pub.ticket ▸ charged)
  exact ⟨f,c,cut,next,hf,hc,pub,result⟩

theorem kept_debit_wrong (s : State) (i : Nat) (a : Fin 7) (nonzero : (s.cells i).amount a ≠ 0) :
    (debit .keep s i).used (s.cells i).control a ≠
      s.used (s.cells i).control a - (s.cells i).amount a := by
  simp [debit, change]; omega

def quarantine (s : State) (i : Nat) : State :=
  let old := s.cells i
  {s with cells := change s.cells i {old with generation := 0}, head := change s.head old.control old.next}

theorem quarantine_balanced (s : State) (i : Nat) (b : Balanced s) (hi : i < s.bound) :
    Balanced (quarantine s i) := by
  constructor
  · intro k a
    simp only [quarantine, sum_cell s i _ (fun c => contribution c k a) hi]
    simp [contribution, b.used]
  · intro e
    simp only [quarantine, sum_cell s i _ (fun c => count c e) hi]
    simp [count, b.claims]

/-- Successful owner transitions. Quarantining an exhausted generation changes
    a free head without changing a charge or the endpoint count. -/
inductive Reachable : State → Prop
  | init (o n k) : Reachable (provision o n k)
  | issued {s} (prior : Reachable s) (i e amount) (bound : i < s.bound)
      (free : (s.cells i).live = false) : Reachable (book s i e amount)
  | returned {s} (prior : Reachable s) (i) (bound : i < s.bound)
      (live : (s.cells i).live = true) : Reachable (debit .subtract s i)
  | wrapped {s} (prior : Reachable s) (i) (hi : i < s.bound) : Reachable (quarantine s i)

theorem reachable_balanced (s : State) (run : Reachable s) : Balanced s := by
  induction run with
  | init o n k => exact provision_balanced o n k
  | issued _ i e v hi free ih => exact book_balanced _ i e v ih hi free
  | returned _ i hi live ih => exact debit_balanced _ i ih hi live
  | wrapped _ i hi ih => exact quarantine_balanced _ i ih hi

def issuedTicket (s : State) (i : Nat) : Reservation :=
  ⟨some s.owner, Int.ofNat i, (s.cells i).generation + 1⟩

/-- Intervening activity can use either policy class and any other ticket. -/
inductive Held : Reservation → State → Prop
  | issue {s} (prior : Reachable s) (i e v) (bound : i < s.bound)
      (free : (s.cells i).live = false) (fresh : (s.cells i).generation+1 ≠ 0) :
      Held (issuedTicket s i) (book s i e v)
  | issueOther {s t} (held : Held t s) (i e v) (bound : i < s.bound)
      (free : (s.cells i).live = false) (other : t.slot.toNat ≠ i) : Held t (book s i e v)
  | returnOther {s t} (held : Held t s) (i) (bound : i < s.bound)
      (live : (s.cells i).live = true) (other : t.slot.toNat ≠ i) : Held t (debit .subtract s i)
  | wrappedOther {s t} (held : Held t s) (i) (hi : i < s.bound) (other : t.slot.toNat ≠ i) : Held t (quarantine s i)

theorem held_facts {t : Reservation} {s : State} (run : Held t s) :
    Reachable s ∧ validTicket s t := by
  induction run with
  | issue prior i e v hi free _ =>
    exact ⟨.issued prior i e v hi free, by simp [validTicket, issuedTicket, book, change, hi]⟩
  | issueOther _ i e v hi free ne ih =>
    exact ⟨.issued ih.1 i e v hi free, by simpa only [validTicket, book, change_other _ _ _ _ ne] using ih.2⟩
  | returnOther _ i hi live ne ih =>
    exact ⟨.returned ih.1 i hi live, by simpa only [validTicket, debit, change_other _ _ _ _ ne] using ih.2⟩
  | wrappedOther _ i hi ne ih =>
    exact ⟨.wrapped ih.1 i hi, by simpa only [validTicket, quarantine, change_other _ _ _ _ ne] using ih.2⟩

def IssuedReturn (p : Program) (op : Debit) : Prop :=
  ∀ (w : Heap) (h : Handle) (old : Record), matching w h = some old →
    (p.step old.phase old.result.done old.result.released).reclaim = true →
    ∀ (s : State), Held old.charge s →
      ∃ f c cut next, h.provider = some f ∧ (w.providers f).connections[h.endpoint.slot]? = some c ∧
        Published p h c old cut ∧ returnTicket op s cut.ticket = some next ∧ Balanced next ∧
        returnTicket op next cut.ticket = none ∧
        (∀ j, j ≠ cut.ticket.slot.toNat → next.cells j = s.cells j) ∧
        (∀ a, next.used (s.cells cut.ticket.slot.toNat).control a =
          s.used (s.cells cut.ticket.slot.toNat).control a - (s.cells cut.ticket.slot.toNat).amount a)

theorem issued_return_debits (p : Program) (cert : Certified p) : IssuedReturn p .subtract := by
  intro w h old found can s run
  obtain ⟨reachable, issued⟩ := held_facts run
  exact selected_return_debits p cert w h old found can s (reachable_balanced s reachable) issued

end Urex.Receipt.Ledger
