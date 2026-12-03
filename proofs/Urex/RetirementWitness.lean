/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Retirement

namespace Urex.Retirement.Witness
open Receipt Receipt.Ledger Receipt.Custody

def owner : Owner := ⟨1,⟨some 1,0,1⟩,2,1,4,0,0⟩
def ticket (i : Nat) : Reservation := ⟨some 1,i,1⟩
def loan (i : Nat) : Callback.Loan := ⟨⟨1,owner.endpoint,0,1,⟨⟨0,1,2⟩,2⟩⟩,ticket i⟩
def output (i : Nat) : Binding := ⟨ticket i,owner.endpoint,framedAmount 1 8,false⟩

/-- The control free list starts at 0 and the ordinary list at 5. Preparation
    takes 5 and 0, the two input waiters take 4 and 3, and the outputs take 2
    and 1. The second output is charged even if the client keeps it sealed. -/
def booked : Custody.Heap :=
  let ep := owner.endpoint
  let w := acquire (initial 1 6 1) .input ep (Framed.inputAmount 1) false
  let w := acquire w .control ep Framed.controlAmount true
  let w := acquire w (.chunkLoan 4) ep ChunkLoans.waiterAmount false
  let w := acquire w (.chunkLoan 3) ep ChunkLoans.waiterAmount false
  let w := acquire w (.output 0) ep (framedAmount 1 8) false
  acquire w (.output 1) ep (framedAmount 1 8) false

theorem booked_consistent : Consistent booked := by
  unfold booked
  repeat apply acquire_consistent
  exact initial_consistent _ _ _

def record (sendSecond : Bool) : Nat → Record
  | 0 => ⟨1,.queued,⟨false,false,0,none⟩,if sendSecond then 1 else -1,ticket 2,false,⟨1,0⟩⟩
  | 1 => ⟨1,if sendSecond then .queued else .sealed,⟨false,false,0,none⟩,-1,ticket 1,false,⟨1,0⟩⟩
  | _+2 => ⟨0,.vacant,⟨false,false,0,none⟩,-1,⟨none,0,0⟩,false,⟨0,0⟩⟩

def backing := ((OutputBacking.prepare 4 2).borrow 0 1).borrow 1 1

theorem issued_backing : OutputBacking.History 4 2 2 backing :=
  .borrow (.borrow .prepared (by decide) rfl (by decide) (by decide)) (by decide) rfl (by decide) (by decide)

def state (sendSecond : Bool) : State :=
  let held := [loan 4,loan 3]
  ⟨booked,record sendSecond,-1,held,ChunkLoans.inventory Callback.Loan.block held,fun _ => 1,false,backing,[]⟩

def entries (sendSecond : Bool) : List Entry :=
  ⟨0,1,output 2⟩ :: (if sendSecond then [⟨1,1,output 1⟩] else [])

theorem accounted (sendSecond : Bool) : Accounted owner (state sendSecond) where
  heap := ⟨booked_consistent,by intro k tmp; cases k <;> cases tmp <;> rfl⟩
  outputs := by
    intro i live
    match i with
    | 0 => exact ⟨output 2,rfl,rfl,rfl,rfl,fun _ => rfl⟩
    | 1 => exact ⟨output 1,rfl,rfl,rfl,rfl,fun _ => rfl⟩
    | _+2 => exact (live rfl).elim
  inputs := by
    intro l mem
    change l ∈ [loan 4,loan 3] at mem
    simp only [List.mem_cons,List.not_mem_nil,or_false] at mem
    rcases mem with rfl | rfl <;> exact ⟨rfl,rfl,rfl,rfl,by decide⟩
  unique := by change ([4,3] : List Nat).Nodup; decide
  counts := rfl
  taken := by simp [state]
  messageFields := by intro i b field; change none = some b at field; contradiction
  slots := by simp [state]
  mode := by simp [owner]
  arena := issued_backing
  empty := by
    intro i empty
    match i with
    | 0 => simp [state,record] at empty
    | 1 => cases sendSecond <;> simp [state,record] at empty
    | _+2 => rfl

theorem queued (sendSecond : Bool) : Queue owner.records (state sendSecond) (entries sendSecond) := by
  cases sendSecond with
  | false => exact .cons (by decide) rfl rfl rfl rfl rfl (by simp) .nil
  | true =>
    apply Queue.cons (by decide) rfl rfl rfl rfl rfl
    · simp
    · exact .cons (by decide) rfl rfl rfl rfl rfl (by simp) .nil

def afterFirst (sendSecond : Bool) := returnOutput (publish (state sendSecond) 0 1 0) 0

theorem self_return (cert : Certified p) (sendSecond : Bool) :
    returnReceipt p owner (publish (state sendSecond) 0 1 0) (handle owner 0 1) = afterFirst sendSecond := by
  have yes := cert .receipt true true
  cases sendSecond <;> simp [returnReceipt,reclaimable,handle,publish,state,record,change,yes,contract,afterFirst]

/-- The returned record, free head and entire allocator agree. Any reader
    restricted to those observations gives the same answer about the suffix.
    Enqueuing the second sealed record changes the required successor. -/
theorem successor_not_recoverable :
    ¬ ∃ recover : Record → Int → Custody.Heap → Int, ∀ sendSecond,
      let after := afterFirst sendSecond
      recover (after.record 0) after.freeHead after.custody = ((state sendSecond).record 0).next := by
  rintro ⟨recover,works⟩
  have impossible : (-1 : Int) = 1 := (works false).symm.trans (works true)
  contradiction

theorem waiter_refund :
    let s := state true
    let after := returnLoan s (loan 4) [loan 3]
    s.custody.ledger.used false 6 = 2 ∧ after.custody.ledger.used false 6 = 1 ∧
      after.custody.fields (.chunkLoan 3) = some (loan 3).binding ∧
      after.custody.fields (.output 0) = some (output 2) ∧
      after.custody.fields (.output 1) = some (output 1) := by
  exact ⟨rfl,rfl,rfl,rfl,rfl⟩

/-- During the same notification the observer can keep its sealed sibling
    or give it back. Both stacks have the same original free and queued IDs
    in the same order. Their full reusable capacities differ. -/
theorem callback_stacks (p : Program) :
    let start := state false
    let visible := publish start 0 1 0
    let after := returnOutput visible 1
    Calls p owner visible visible ∧ Calls p owner visible after ∧
      visible.backing.free = [3,1,0] ∧ after.backing.free = [2,3,1,0] ∧
      after.backing.restrict (marked owner start) = visible.backing.restrict (marked owner start) := by
  refine ⟨.done _,.discard (handle owner 1 1) (by decide) rfl (Or.inr rfl) (.done _),rfl,rfl,?_⟩
  rfl

def messageOwner : Owner := {owner with inputBlocks := 9, messageSlots := 3, messageSpans := 3}
def large : MessagePins.Taken := ⟨0,1,ticket 5,[0,1]⟩
def small : MessagePins.Taken := ⟨1,1,ticket 4,[1]⟩
def emptyMessage : MessagePins.Taken := ⟨2,1,ticket 3,[]⟩

def messageHeap : Custody.Heap :=
  let ep := messageOwner.endpoint
  let w := acquire (initial 1 7 1) .input ep (Framed.inputAmount 9) false
  let w := acquire w .control ep Framed.controlAmount true
  let w := acquire w (.message 0) ep (Framed.messageAmount 3) false
  let w := acquire w (.message 1) ep (Framed.messageAmount 3) false
  let w := acquire w (.message 2) ep (Framed.messageAmount 3) false
  let w := acquire w (.output 0) ep (framedAmount 1 8) false
  acquire w (.output 1) ep (framedAmount 1 8) false

def messageState (settled : Bool) : State :=
  let ms := [large,small,emptyMessage]
  ⟨messageHeap,record true,-1,[],MessagePins.counts (pinIDs [] ms),fun _ => 1,settled,backing,ms⟩

theorem messages_accounted (settled : Bool) : Accounted messageOwner (messageState settled) where
  heap := by
    refine ⟨?_,?_⟩
    · change Consistent messageHeap
      unfold messageHeap
      repeat apply acquire_consistent
      exact initial_consistent ..
    · intro k tmp; cases k <;> cases tmp <;> rfl
  outputs := by
    intro i live
    match i with
    | 0 => exact ⟨output 2,rfl,rfl,rfl,rfl,fun _ => rfl⟩
    | 1 => exact ⟨output 1,rfl,rfl,rfl,rfl,fun _ => rfl⟩
    | _+2 => exact (live rfl).elim
  inputs := by simp [messageState]
  unique := by simp [messageState]
  counts := rfl
  taken := by
    intro m mem
    change m ∈ [large,small,emptyMessage] at mem
    simp only [List.mem_cons,List.not_mem_nil,or_false] at mem
    rcases mem with rfl | rfl | rfl <;> refine ⟨rfl,by decide,by decide,by decide,?_⟩
    all_goals simp [large,small,emptyMessage,messageOwner]
  messageFields := by
    intro i b field _
    match i with
    | 0 => exact ⟨large,by simp [messageState],rfl⟩
    | 1 => exact ⟨small,by simp [messageState],rfl⟩
    | 2 => exact ⟨emptyMessage,by simp [messageState],rfl⟩
    | _+3 => change none = some b at field; contradiction
  slots := by change ([0,1,2] : List Nat).Nodup; decide
  mode := fun _ => rfl
  arena := issued_backing
  empty := (accounted true).empty

/-- The two payloads share block 1 and the empty message owns a separate
    ticket. Removing both payloads permits a settled backing debit while the
    empty message and queued output still designate live reservations. -/
theorem empty_ticket_after_backing :
    let start := messageState true
    let a := returnTaken start large [small,emptyMessage]
    let b := returnTaken a small [emptyMessage]
    start.pins.onBlock 1 = 2 ∧ a.pins.onBlock 1 = 1 ∧
      a.custody.fields .input = some ⟨ticket 6,owner.endpoint,Framed.inputAmount 9,false⟩ ∧
      b.pins.total = 0 ∧ b.custody.fields .input = none ∧
      b.custody.fields (.message 2) = some (emptyMessage.binding owner.endpoint 3) ∧
      b.custody.fields (.output 1) = some (output 1) := by
  exact ⟨rfl,rfl,rfl,rfl,rfl,rfl,rfl⟩

end Urex.Retirement.Witness
