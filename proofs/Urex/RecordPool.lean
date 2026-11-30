/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Execution

namespace Urex.Receipt.RecordPool
open Custody Ledger

inductive Kind where | message | output deriving DecidableEq

def Kind.place : Kind → Nat → Place
  | .message, i => .message i | .output, i => .output i

structure Slots where
  bound : Nat
  head : Int
  next : Nat → Int
  generation : Nat → UInt64

/-- Each reachable link is the actual signed next pointer in the backing
    array. A wrapped record is absent from the chain. -/
inductive Chain (p : Slots) (w : Custody.Heap) (k : Kind) : Int → List Nat → Prop
  | nil : Chain p w k (-1) []
  | cons {i xs} (inside : i < p.bound) (free : w.fields (k.place i).field = none)
      (unique : i ∉ xs) (rest : Chain p w k (p.next i) xs) : Chain p w k (Int.ofNat i) (i::xs)

def Valid (p : Slots) (w : Custody.Heap) (k : Kind) := ∃ xs, Chain p w k p.head xs

theorem Chain.member (c : Chain p w k head xs) (j : Nat) (hj : j ∈ xs) :
    w.fields (k.place j).field = none := by
  induction c with
  | nil => cases hj
  | cons _ empty _ _ ih => rcases List.mem_cons.mp hj with eq | rest; exact eq ▸ empty; exact ih rest

theorem Chain.transport (c : Chain p w k head xs) (newPool : Slots) (newHeap : Custody.Heap)
    (bound : newPool.bound = p.bound) (links : ∀ j ∈ xs, newPool.next j = p.next j)
    (free : ∀ j ∈ xs, newHeap.fields (k.place j).field = none) : Chain newPool newHeap k head xs := by
  induction c with
  | nil => exact .nil
  | @cons i tail h _ distinct _ ih =>
    apply Chain.cons (bound ▸ h) (free i (by simp)) distinct
    rw [links i (by simp)]
    exact ih (fun j hj => links j (List.mem_cons_of_mem _ hj)) (fun j hj => free j (List.mem_cons_of_mem _ hj))

def empty (capacity : Nat) : Slots :=
  ⟨capacity,if capacity = 0 then -1 else 0,Framed.nextRecord capacity,fun _ => 0⟩

/-- A zero-length message slice returns before reading its head. For a
    nonempty slice, preparation links successive indices and writes -1 last. -/
theorem prepare (cap : Nat) (w : Custody.Heap) (k : Kind) (vacant : ∀ i, w.fields (k.place i).field = none) :
    Valid (empty cap) w k := by
  have suffix (start len : Nat) (endAt : start + len = cap) :
      Chain (empty cap) w k (if len = 0 then -1 else Int.ofNat start) (List.range' start len) := by
    induction len generalizing start with
    | zero => exact .nil
    | succ len ih =>
      rw [List.range'_succ]; simp only [Nat.succ_ne_zero,ite_false]
      apply Chain.cons (by change start < cap; omega) (vacant start)
      · intro inTail
        obtain ⟨j,_,eq⟩ := List.mem_range'.mp inTail
        simp at eq
        omega
      · have rest := ih (start+1) (by omega)
        cases len with
        | zero => simpa [empty,Framed.nextRecord,endAt.symm] using rest
        | succ n =>
          have lt : start+1 < cap := by omega
          simpa [empty,Framed.nextRecord,lt] using rest
  exact ⟨List.range' 0 cap,by simpa [empty] using suffix 0 cap (by omega)⟩

def pop (p : Slots) (i : Nat) (fresh : Bool) : Slots :=
  {p with head := p.next i, generation := if fresh then change p.generation i (p.generation i+1) else p.generation}

/-- The caller has passed its policy, inbox and budget guards. First attempt
    the claim. Only a successful booking pops the record, including wrap. -/
def takeFrom (head : Int) (p : Slots) (w : Custody.Heap) (k : Kind) (e : Endpoint) (v : Vector) : Slots × Custody.Heap :=
  match head with
  | .negSucc _ => (p,w)
  | .ofNat i =>
    let place := k.place i
    let booked := acquire w place.field e v false
    if (booked.fields place.field).isSome then
      let fresh := p.generation i+1 != 0
      let popped := pop p i (fresh || k == .output)
      (popped,if fresh then booked else refund booked place.field)
    else (p,booked)

def take (p : Slots) := takeFrom p.head p

private theorem different {k : Kind} {i j : Nat} (ne : j ≠ i) : (k.place j).field ≠ (k.place i).field := by
  cases k <;> simpa [Kind.place,Place.field] using ne

theorem take_valid (p : Slots) (w : Custody.Heap) (k : Kind) (e : Endpoint) (v : Vector) (ok : Stable w)
    (pool : Valid p w k) :
    let (q,u) := take p w k e v
    Valid q u k ∧ Stable u := by
  obtain ⟨xs,chain⟩ := pool
  cases head : p.head with
  | negSucc neg => exact (by simp only [take,takeFrom,head]; exact ⟨⟨xs,chain⟩,ok⟩)
  | ofNat i =>
    rw [head] at chain
    cases chain with
    | @cons _ tail inside free distinct rest =>
      let key := (k.place i).field
      let booked := acquire w key e v false
      have bookedOk : Stable booked := reserve_stable ok (k.place i)
      have other (j : Nat) (hj : j ∈ tail) : booked.fields (k.place j).field = none := by
        have ne : j ≠ i := fun eq => distinct (eq ▸ hj)
        exact (acquire_other w (different ne)).trans (rest.member j hj)
      let fresh := p.generation i + 1 != 0
      let q := pop p i (fresh || k == .output)
      have evaluate : take p w k e v = if (booked.fields key).isSome then
          (q,if fresh then booked else refund booked key) else (p,booked) := by
        simp only [take,takeFrom,head]
        rfl
      rw [evaluate]
      by_cases got : (booked.fields key).isSome = true
      · simp only [got,ite_true]
        have unchanged : Chain q booked k (p.next i) tail := rest.transport q booked rfl (fun _ _ => rfl) other
        by_cases usable : fresh = true
        · simp only [usable,ite_true]; exact ⟨⟨tail,unchanged⟩,bookedOk⟩
        · let post := refund booked key
          have links : Chain q post k (p.next i) tail := unchanged.transport q post rfl (fun _ _ => rfl)
            (fun j hj => by
              have ne : j ≠ i := fun eq => distinct (eq ▸ hj)
              simpa [post,refund_fields,key,different (k := k) ne] using other j hj)
          simp only [usable]; exact ⟨⟨tail,links⟩,give_stable bookedOk (k.place i)⟩
      · have absent : booked.fields key = none := by cases h : booked.fields key <;> simp_all
        have allSlots : Chain p booked k (Int.ofNat i) (i::tail) :=
          .cons inside absent distinct (rest.transport p booked rfl (fun _ _ => rfl) other)
        have valid : Valid p booked k := ⟨i::tail,head ▸ allSlots⟩
        simp only [got]; exact ⟨valid,bookedOk⟩

def put (p : Slots) (w : Custody.Heap) (k : Kind) (i : Nat) (ended : Bool) (loans : Nat) : Slots × Custody.Heap :=
  let q := {p with head := Int.ofNat i, next := change p.next i p.head}
  let u := match k with | .message => returnMessage proper i ended loans w | .output => refund w (.output i)
  (q,u)

theorem put_fields (p : Slots) (w : Custody.Heap) (k : Kind) (i j : Nat) (ended : Bool) (loans : Nat) :
    (put p w k i ended loans).2.fields (k.place j).field = if j = i then none else w.fields (k.place j).field := by
  cases k with
  | output => simp [put,Kind.place,Place.field,refund_fields]
  | message =>
    simp only [put,Kind.place,Place.field,returnMessage,refund_fields,reduceCtorEq,ite_false]
    rw [input_fields _ _ (by simp) (by simp)]
    simp [save,change]

theorem put_valid (p : Slots) (w : Custody.Heap) (k : Kind) (ended : Bool) (loans : Nat) (ok : Stable w)
    (pool : Valid p w k) (bound : i < p.bound) (occupied : w.fields (k.place i).field = some b) :
    let (q,u) := put p w k i ended loans
    Valid q u k ∧ Stable u := by
  obtain ⟨xs,chain⟩ := pool
  have notFree : i ∉ xs := by
    intro hi
    have empty := chain.member i hi
    rw [occupied] at empty
    cases empty
  let q := (put p w k i ended loans).1
  let u := (put p w k i ended loans).2
  have same (j : Nat) (hj : j ∈ xs) : j ≠ i := fun eq => notFree (eq ▸ hj)
  have tail : Chain q u k p.head xs := chain.transport q u rfl
    (fun j hj => change_other _ _ _ _ (same j hj))
    (fun j hj => by simpa [u,put_fields,same j hj] using chain.member j hj)
  have next : q.next i = p.head := by simp [q,put,change]
  have free : u.fields (k.place i).field = none := by simp [u,put_fields]
  have rest : Chain q u k (q.next i) xs := by rw [next]; exact tail
  refine ⟨⟨i::xs,.cons bound free notFree rest⟩,?_⟩
  cases k
  · exact message_stable ok
  · exact give_stable ok (.output i)

/-- Message reservation reads messageFree, whereas output borrowing reads
    record. Different active heads give an executable discriminator. -/
structure Heads where
  message : Int
  output : Int

def Kind.head (k : Kind) (h : Heads) : Int := match k with | .message => h.message | .output => h.output

theorem heads_distinct (m r : Int) (ne : m ≠ r) : Kind.message.head ⟨m,r⟩ ≠ Kind.output.head ⟨m,r⟩ := ne

def selectsMessageHead (sourceKind : Kind) : Bool :=
  let e : Endpoint := ⟨some 1,0,1⟩
  let w := Custody.prepare (initial 1 8 1) e 4 true
  let (out,w) := take (empty 2) w .output e (framedAmount 0 8)
  let m := empty 2
  let (afterHead,afterHeap) := takeFrom (sourceKind.head ⟨m.head,out.head⟩) m w .message e (Framed.messageAmount 2)
  afterHead.head == 1 && (afterHeap.fields (.message 0)).isSome && !(afterHeap.fields (.message 1)).isSome &&
    (afterHeap.fields (.output 0)).isSome && afterHeap.ledger.claims 0 == 4

theorem selects_free_message : selectsMessageHead .message = true := by decide
theorem output_head_skips_message : selectsMessageHead .output = false := by decide

end Urex.Receipt.RecordPool
