/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.RouteAdmission
import Urex.RouteTable
import Urex.HostQueue

namespace Urex.DescriptorBinding
open Receipt

/-- One framed runtime. The fd map points into its fixed resident array.
    The policy slot stores the fd that the resident uses for its next SEND. -/
structure Heap where
  address : Int → Option Nat
  endpoint : Nat → Endpoint
  descriptor : Nat → Int

def resolve (h : Heap) (fd : Int) := (h.address fd).map h.endpoint

def install (writes : Bool) (h : Heap) (fd : Int) (e : Endpoint) : Heap :=
  ⟨Ledger.change h.address fd (some e.slot), Ledger.change h.endpoint e.slot e,
   if e.owner.isSome && writes then Ledger.change h.descriptor e.slot fd else h.descriptor⟩

structure Attached (h : Heap) (fd : Int) (e : Endpoint) : Prop where
  address : h.address fd = some e.slot
  endpoint : h.endpoint e.slot = e
  descriptor : h.descriptor e.slot = fd

theorem Attached.resolve {h fd e} (a : Attached h fd e) : resolve h fd = some e := by
  simp [DescriptorBinding.resolve,a.address,a.endpoint]

/-- The missing store is observable exactly when the previously admitted fd differs. -/
theorem install_iff (writes : Bool) (h : Heap) (fd : Int) (e : Endpoint)
    (owned : e.owner.isSome = true) :
    Attached (install writes h fd e) fd e ↔ writes = true ∨ h.descriptor e.slot = fd := by
  cases writes <;> constructor
  · intro a
    exact Or.inr (by simpa [install] using a.descriptor)
  · intro previous
    exact ⟨by simp [install,Ledger.change], by simp [install,Ledger.change], by simpa [install] using previous⟩
  · exact fun _ => Or.inl rfl
  · intro _
    exact ⟨by simp [install,Ledger.change], by simp [install,Ledger.change], by simp [install,owned,Ledger.change]⟩

/-- Other admissions can run between a target CQE and its successor SQE. -/
inductive Siblings (fd : Int) (slot : Nat) : Heap → Heap → Prop
  | refl (h) : Siblings fd slot h h
  | admit (earlier : Siblings fd slot h m) (d : Int) (e : Endpoint) (w : Bool)
      (otherFD : fd ≠ d) (otherSlot : slot ≠ e.slot) : Siblings fd slot h (install w m d e)
  | close (earlier : Siblings fd slot h m) (d : Int) (otherFD : fd ≠ d) :
      Siblings fd slot h {m with address := Ledger.change m.address d none}

theorem Attached.siblings {h z fd e} (a : Attached h fd e) (run : Siblings fd e.slot h z) :
    Attached z fd e := by
  induction run with
  | refl => exact a
  | admit _ d ep w fdNe slotNe ih =>
    exact ⟨by simpa [install,Ledger.change,fdNe] using ih.address,
      by simpa [install,Ledger.change,slotNe] using ih.endpoint,
      by
        dsimp only [install]
        split
        · simpa [Ledger.change,slotNe] using ih.descriptor
        · exact ih.descriptor⟩
  | close _ _ fdNe ih =>
    exact ⟨by simpa [Ledger.change,fdNe] using ih.address,ih.endpoint,ih.descriptor⟩

abbrev Payload := Close.Entry × Option Nat

/-- Every outstanding connection route still resolves to the admission that issued its token. -/
def Agrees (h : Heap) (lookup : Nat → Option Payload) (origin : Nat → Option Endpoint) : Prop :=
  ∀ t v, lookup t = some v → Close.holds v.1.route.fd v.1.route = true →
    ∃ e, resolve h v.1.route.fd = some e ∧ origin t = some e

def send (fd : Int) : Payload := (⟨⟨fd,.send⟩,0,none⟩,none)

theorem publish {h fd e old next origin} (a : Attached h fd e) (before : Agrees h old origin)
    (t : Nat) (fresh : old t = none) (stored : ∀ u, next u = if u = t then some (send fd) else old u) :
    next t = some (send fd) ∧ (∀ u, (old u = none ∧ (next u).isSome = true) ↔ u = t) ∧
      Agrees h next (Ledger.change origin t (some e)) := by
  refine ⟨by simp [stored],?_,?_⟩
  · intro u
    by_cases same : u = t
    · simp [stored,same,fresh]
    · simp [stored,same]
  intro u v hit tracked
  rw [stored] at hit
  by_cases same : u = t
  · simp [same] at hit
    subst v
    exact ⟨e,a.resolve,by simp [Ledger.change,same]⟩
  · obtain ⟨ep,found,named⟩ := before u v (by simpa [same] using hit) tracked
    exact ⟨ep,found,by simpa [Ledger.change,same] using named⟩

open Retirement

/-- The queue head and the receipt identify the same reservation. On final success
    the selected handle can spend that ticket once. Input loans and message pins
    survive both completion and return of the output receipt. -/
structure HeadLifetime (p : Program) (o : Owner) (s : State) (ends : SendQueue.Ends)
    (x : Entry) (n : Nat) : Prop where
  selected : handle o ends.head.toNat (s.record ends.head.toNat).generation = handle o x.slot x.generation
  owner : x.binding.endpoint = o.endpoint
  ownership : Custody.Owns s.custody.ledger x.binding
  cuts : HostQueue.ReturnCuts p o x s (SendQueue.finishHead s ends.head.toNat ⟨true,true,n,none⟩)
  pins : let final := SendQueue.finishHead s ends.head.toNat ⟨true,true,n,none⟩
         (returnReceipt p o final (handle o x.slot x.generation)).pins =
           MessagePins.counts (pinIDs s.loans s.messages)

theorem head_lifetime (history : SendQueue.History o.records ends s (x :: xs))
    (ok : Accounted o s) (cert : Certified p) (n : Nat) : HeadLifetime p o s ends x n := by
  have queue := history.represents
  have index : ends.head.toNat = x.slot := by
    have head : ends.head = (x.slot : Int) := queue.head
    simp [head]
  cases queue.chain with
  | cons _ phase gen _ field _ _ _ =>
    let ready := SendQueue.finishHead s x.slot ⟨true,true,n,none⟩
    let h := handle o x.slot x.generation
    obtain ⟨b,stored,_,owner,_⟩ := ok.outputs x.slot (by simp [phase])
    have ident := Option.some.inj (stored.symm.trans field)
    subst b
    have grant := cert .receipt true true
    have wait := cert .queued (s.record x.slot).result.done (s.record x.slot).result.released
    have accepted : reclaimable p o h ready = true := by
      simp [reclaimable,ready,h,handle,SendQueue.finishHead,Ledger.change,gen,grant,contract]
    have returned : returnReceipt p o ready h = returnOutput ready x.slot := by
      unfold returnReceipt
      rw [accepted]
      rfl
    have debit := Custody.return_field ok.allocator field
    refine ⟨by rw [index,gen],owner,ok.allocator.owned _ _ field,?_,?_⟩
    · rw [index]
      change reclaimable p o h s = false ∧ reclaimable p o h ready = true ∧ _
      refine ⟨by simp [h,reclaimable,handle,phase,wait,contract],accepted,?_⟩
      change Ledger.returnTicket .subtract ready.custody.ledger x.binding.ticket = some (returnReceipt p o ready h).custody.ledger ∧
        Ledger.returnTicket .subtract (returnReceipt p o ready h).custody.ledger x.binding.ticket = none
      rw [returned]
      simpa only [returnOutput,ready,SendQueue.finishHead,Custody.refund_field ok.allocator field] using
        And.intro debit.2.1 debit.2.2.1
    · rw [index]
      change (returnReceipt p o ready h).pins = _
      rw [returned]
      exact ok.counts

end Urex.DescriptorBinding
