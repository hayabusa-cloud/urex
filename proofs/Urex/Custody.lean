/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Storage

namespace Urex.Receipt.Custody
open Ledger

/-- Reservation storage in the owner or in an issued chunk loan. Distinct
    records and tickets stay distinct even when their charges agree. -/
inductive Field where
  | input | control | message (slot : Nat) | output (slot : Nat)
  | savedInput | savedControl | savedMessage (slot : Nat)
  | chunkLoan (id : Nat)
  | caller (name : Nat)
  | provider (resident : Nat) (control : Bool)
  deriving DecidableEq, Repr

structure Binding where
  ticket : Reservation
  endpoint : Endpoint
  amount : Vector
  control : Bool

structure Heap where
  ledger : State
  fields : Field → Option Binding

def initial (owner capacity controls : Nat) : Heap :=
  ⟨provision owner capacity controls, fun _ => none⟩

structure Owns (s : State) (b : Binding) : Prop where
  held : Held b.ticket s
  endpoint : (s.cells b.ticket.slot.toNat).endpoint = b.endpoint
  amount : (s.cells b.ticket.slot.toNat).amount = b.amount
  classOf : (s.cells b.ticket.slot.toNat).control = b.control

/-- The two directions are important: a live field has its original charge
    and every live allocator cell is accounted for by exactly one field. -/
structure Consistent (w : Heap) : Prop where
  allocated : Allocated w.ledger
  owned : ∀ f b, w.fields f = some b → Owns w.ledger b
  separate : ∀ f g a b, w.fields f = some a → w.fields g = some b →
    a.ticket.slot.toNat = b.ticket.slot.toNat → f = g
  covers : ∀ i, i < w.ledger.bound → (w.ledger.cells i).live = true →
    ∃ f b, w.fields f = some b ∧ b.ticket.slot.toNat = i

private theorem vacant_initial (owner capacity controls i : Nat) :
    ((provision owner capacity controls).cells i).live = false := by
  have h (xs : List Nat) (s : State) (empty : ∀ j, (s.cells j).live = false) :
      ∀ j, ((xs.foldl (prepend controls) s).cells j).live = false := by
    induction xs generalizing s with
    | nil => exact empty
    | cons j xs ih =>
      apply ih
      intro k
      by_cases eq : k = j <;> simp [prepend,change,eq,empty,emptyCell]
  exact h _ _ (fun _ => rfl) i

theorem initial_consistent (o n k : Nat) : Consistent (initial o n k) where
  allocated := .init o n k
  owned := by simp [initial]
  separate := by simp [initial]
  covers := by simp [initial,vacant_initial]

def attach (w : Heap) (key : Field) (i : Nat) (ep : Endpoint) (v : Vector) (cls : Bool) : Heap :=
  ⟨book w.ledger i ep v, change w.fields key (some ⟨issuedTicket w.ledger i,ep,v,cls⟩)⟩

def detach (w : Heap) (key : Field) (b : Binding) : Heap :=
  ⟨debit .subtract w.ledger b.ticket.slot.toNat, change w.fields key none⟩

def exhausted (w : Heap) (i : Nat) : Heap := {w with ledger := quarantine w.ledger i}

private theorem occupied_ne_free {s : State} {b : Binding} {i : Nat}
    (owned : Owns s b) (vacant : (s.cells i).live = false) : b.ticket.slot.toNat ≠ i := by
  have live := (held_facts owned.held).2.2.2.2.1
  rintro rfl; simp_all

theorem attach_consistent {w key i ep v cls} (ok : Consistent w) (vacant : w.fields key = none)
    (head : w.ledger.head cls = Int.ofNat i) (fresh : (w.ledger.cells i).generation+1 ≠ 0) :
    Consistent (attach w key i ep v cls) := by
  obtain ⟨allocated,held,classOf⟩ := book_head ok.allocated cls i ep v head fresh
  obtain ⟨_,⟨pool⟩⟩ := allocator_facts ok.allocated
  obtain ⟨_,_,bound,free,_⟩ := (pool.chains cls).uncons i head
  constructor
  · exact allocated
  · intro f b stored
    by_cases same : f = key
    · subst f
      simp [attach,change] at stored
      subst b
      exact ⟨held,by simp [attach,issuedTicket,book,change],by simp [attach,issuedTicket,book,change],
        by simpa [attach,issuedTicket,book,change] using classOf⟩
    · have before : w.fields f = some b := by simpa [attach,change,same] using stored
      have old := ok.owned f b before
      have ne := occupied_ne_free old free
      exact ⟨.issueOther old.held i ep v bound free ne,by simpa [attach,book,change,ne] using old.endpoint,
        by simpa [attach,book,change,ne] using old.amount,by simpa [attach,book,change,ne] using old.classOf⟩
  · intro f g a b fa gb eq
    by_cases hf : f = key <;> by_cases hg : g = key
    · exact hf.trans hg.symm
    · subst f; simp [attach,change] at fa; subst a
      have ob := ok.owned g b (by simpa [attach,change,hg] using gb)
      exact False.elim ((occupied_ne_free ob free) (by simpa [issuedTicket] using eq.symm))
    · subst g; simp [attach,change] at gb; subst b
      have oa := ok.owned f a (by simpa [attach,change,hf] using fa)
      exact False.elim ((occupied_ne_free oa free) (by simpa [issuedTicket] using eq))
    · exact ok.separate _ _ _ _ (by simpa [attach,change,hf] using fa) (by simpa [attach,change,hg] using gb) eq
  · intro j size live
    by_cases eq : j = i
    · subst j
      exact ⟨key,⟨issuedTicket w.ledger i,ep,v,cls⟩,by simp [attach,change],by simp [issuedTicket]⟩
    · obtain ⟨f,b,fb,idx⟩ := ok.covers j size (by simpa [attach,book,change,eq] using live)
      have distinct : f ≠ key := by rintro rfl; simp_all
      exact ⟨f,b,by simpa [attach,change,distinct] using fb,idx⟩

theorem detach_consistent {w key b} (ok : Consistent w) (stored : w.fields key = some b) :
    Consistent (detach w key b) := by
  have valid := (held_facts (ok.owned _ _ stored).held).2
  constructor
  · exact .giveBack ok.allocated b.ticket valid
  · intro f a fa
    have distinct : f ≠ key := by rintro rfl; simp [detach,change] at fa
    have before : w.fields f = some a := by simpa [detach,change,distinct] using fa
    have old := ok.owned f a before
    have other : a.ticket.slot.toNat ≠ b.ticket.slot.toNat := fun eq => distinct (ok.separate _ _ _ _ before stored eq)
    exact ⟨.returnOther old.held _ valid.2.2.1 valid.2.2.2.1 other,
      by simpa [detach,debit,change,other] using old.endpoint,by simpa [detach,debit,change,other] using old.amount,
      by simpa [detach,debit,change,other] using old.classOf⟩
  · intro f g a c fa gc eq
    by_cases hf : f = key <;> by_cases hg : g = key <;> simp_all [detach,change]
    exact ok.separate _ _ _ _ fa gc eq
  · intro j bound live
    have ne : j ≠ b.ticket.slot.toNat := by rintro rfl; simp [detach,debit,change] at live
    obtain ⟨f,a,fa,idx⟩ := ok.covers j bound (by simpa [detach,debit,change,ne] using live)
    have distinct : f ≠ key := by
      rintro rfl
      have same := Option.some.inj (fa.symm.trans stored)
      subst a
      exact ne idx.symm
    exact ⟨f,a,by simpa [detach,change,distinct] using fa,idx⟩

theorem exhausted_consistent {w i k} (ok : Consistent w) (head : w.ledger.head k = Int.ofNat i)
    (wrap : (w.ledger.cells i).generation+1 = 0) : Consistent (exhausted w i) := by
  obtain ⟨_,⟨pool⟩⟩ := allocator_facts ok.allocated
  obtain ⟨_,_,bound,free,_⟩ := (pool.chains k).uncons i head
  constructor
  · exact .wrap ok.allocated k i head wrap
  · intro f b fb
    have old := ok.owned f b fb
    have ne := occupied_ne_free old free
    exact ⟨.wrappedOther old.held i bound ne,by simpa [exhausted,quarantine,change,ne] using old.endpoint,
      by simpa [exhausted,quarantine,change,ne] using old.amount,by simpa [exhausted,quarantine,change,ne] using old.classOf⟩
  · exact ok.separate
  · intro j hj live
    by_cases eq : j = i
    · subst j; simp [exhausted,quarantine,change,free] at live
    · exact ok.covers j hj (by simpa [exhausted,quarantine,change,eq] using live)

/-- The returned ticket is the exact one from the selected Go field. An
    untouched message or sibling still owns its original seven components. -/
theorem return_field {w key b} (ok : Consistent w) (stored : w.fields key = some b) :
    let next := detach w key b
    Consistent next ∧ returnTicket .subtract w.ledger b.ticket = some next.ledger ∧
    returnTicket .subtract next.ledger b.ticket = none ∧
    (∀ g, g ≠ key → next.fields g = w.fields g) ∧
    (∀ a, next.ledger.used b.control a = w.ledger.used b.control a - b.amount a) ∧
    next.ledger.claims b.endpoint.slot = w.ledger.claims b.endpoint.slot - 1 := by
  have owner := ok.owned _ _ stored
  have valid := (held_facts owner.held).2
  refine ⟨detach_consistent ok stored,by simp [returnTicket,valid,detach],?_,?_,?_,?_⟩
  · simp [returnTicket,validTicket,detach,debit,change]
  · intro g different; exact change_other _ _ _ _ different
  · intro a; simp [detach,debit,change,owner.classOf,owner.amount]
  · simp [detach,debit,change,owner.endpoint]

/-- A successful reserve consumes the class head. A full pool or an occupied
    destination stutters. A wrapped generation removes that head permanently. -/
def acquire (w : Heap) (key : Field) (ep : Endpoint) (v : Vector) (cls : Bool) : Heap :=
  match w.fields key, w.ledger.head cls with
  | none, .ofNat i =>
    if (w.ledger.cells i).generation + 1 = 0 then exhausted w i else attach w key i ep v cls
  | _, _ => w

theorem acquire_consistent (ok : Consistent w) :
    Consistent (acquire w key ep v cls) := by
  unfold acquire
  split
  next i empty head =>
    split
    · exact exhausted_consistent ok head ‹_›
    · exact attach_consistent ok empty head ‹_›
  next => exact ok

/-- Reservation.Return validates the saved value even though the original Go
    field has already been cleared. A zero handle has no ledger effect. -/
def refund (w : Heap) (key : Field) : Heap :=
  match w.fields key with
  | none => w
  | some b => ⟨(returnTicket .subtract w.ledger b.ticket).getD w.ledger, change w.fields key none⟩

theorem refund_field (ok : Consistent w) (stored : w.fields key = some b) :
    refund w key = detach w key b := by
  simp [refund,stored,(return_field ok stored).2.1,detach]

theorem refund_consistent (ok : Consistent w) : Consistent (refund w key) := by
  cases h : w.fields key with
  | none => simpa [refund,h] using ok
  | some b => rw [refund_field ok h]; exact detach_consistent ok h

/-- Save the actual source operand before the Go record is cleared. The
    temporary remains an owner while a nested return runs. -/
def save (w : Heap) (read clear localKey : Field) : Heap :=
  {w with fields := change (change w.fields clear none) localKey (w.fields read)}

private def swap (a b k : Field) := if k = a then b else if k = b then a else k

private theorem swap_twice (a b k : Field) : swap a b (swap a b k) = k := by
  by_cases ka : k = a <;> by_cases kb : k = b <;> by_cases ab : a = b <;> simp_all [swap]

private theorem saved_fields (free : w.fields dst = none) (diff : src ≠ dst) (k : Field) :
    (save w src src dst).fields k = w.fields (swap src dst k) := by
  by_cases ks : k = src <;> by_cases kd : k = dst <;> simp_all [save,change,swap]

theorem save_consistent (ok : Consistent w) (free : w.fields dst = none) (diff : src ≠ dst) :
    Consistent (save w src src dst) := by
  constructor
  · exact ok.allocated
  · intro f b stored
    exact ok.owned _ _ ((saved_fields free diff f).symm.trans stored)
  · intro f g a b fa gb index
    rw [saved_fields free diff] at fa gb
    have eq := ok.separate _ _ _ _ fa gb index
    simpa only [swap_twice] using congrArg (swap src dst) eq
  · intro i bound live
    obtain ⟨f,b,fb,slot⟩ := ok.covers i bound live
    exact ⟨swap src dst f,b,by rw [saved_fields free diff,swap_twice]; exact fb,slot⟩

/-- For a fixed resident, the exact claim sum vanishes iff no live owner
    (including a return temporary) belongs to its slot. -/
theorem claims_zero_iff (ok : Consistent w) (resident : Nat) :
    w.ledger.claims resident = 0 ↔
      ∀ f b, w.fields f = some b → b.endpoint.slot ≠ resident := by
  let s := w.ledger
  let term := fun i => count (s.cells i) resident
  have nonneg (i : Nat) : 0 ≤ term i := by unfold term count; split <;> decide
  have sum_nonneg (n : Nat) : 0 ≤ sum term n := by
    induction n with
    | zero => exact Int.le_refl 0
    | succ n ih => exact Int.add_nonneg ih (nonneg n)
  have zero (n : Nat) : sum term n = 0 ↔ ∀ i, i < n → term i = 0 := by
    induction n with
    | zero => simp [sum]
    | succ n ih =>
      simp only [sum]
      constructor
      · intro eq i hi
        have left : sum term n = 0 := by have := nonneg n; have := sum_nonneg n; omega
        by_cases same : i = n
        · subst i; omega
        · exact ih.mp left i (by omega)
      · intro h
        rw [ih.mpr (fun i hi => h i (by omega)),h n (by omega)]; decide
  rw [(reachable_balanced _ (allocator_facts ok.allocated).1).claims]
  change sum term s.bound = 0 ↔ _
  rw [zero]
  constructor
  · intro empty f b stored eq
    have owns := ok.owned _ _ stored
    have valid := (held_facts owns.held).2
    have h := empty b.ticket.slot.toNat valid.2.2.1
    simp [term,s,count,valid.2.2.2.1,owns.endpoint,eq] at h
  · intro absent i bound
    cases hl : (s.cells i).live with
    | false => simp [term,count,hl]
    | true =>
      obtain ⟨f,b,fb,idx⟩ := ok.covers i bound hl
      have he := (ok.owned _ _ fb).endpoint
      rw [idx] at he
      simp [term,s,count,he,absent _ _ fb]

end Urex.Receipt.Custody
