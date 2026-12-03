/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.HostQueue
import Urex.OutputIssue

namespace Urex.IssuedSend
open Receipt Receipt.Custody Retirement SendQueue
open Receipt.Ledger (change change_other issuedTicket framedAmount)

/-- The fields that identify a posted receipt. The link may change when a
    sibling is appended. The result may change when the endpoint stops. -/
structure Head (x : Entry) (q : Ends) (s : State) : Prop where
  address : q.head = (x.slot : Int)
  queued : (s.record x.slot).phase = .queued
  generation : (s.record x.slot).generation = x.generation
  ticket : (s.record x.slot).charge = x.binding.ticket
  booking : s.custody.fields (.output x.slot) = some x.binding

theorem Head.ofQueue (queue : History n q s (x :: xs)) : Head x q s := by
  have repr := queue.represents
  cases repr.chain with
  | cons _ phase gen _ field paid _ _ => exact ⟨repr.head,phase,gen,paid,field⟩

theorem Head.preserved (h : Head x q s) (kept : Preserves s after x.slot) : Head x q after :=
  ⟨h.address,kept.1 ▸ h.queued,kept.1 ▸ h.generation,kept.1 ▸ h.ticket,kept.2.trans h.booking⟩

/-- A live send retains its entire FIFO. After stop, the head is detached
    and its receipt remains pending while callbacks can spend suffix receipts. -/
structure Held (o : Owner) (x : Entry) (suffix : Option (List Entry)) (q : Ends) (s : State) : Prop where
  account : Accounted o s
  marked : (s.record x.slot).host = true
  queue : match suffix with
    | some xs => History o.records q s (x :: xs)
    | none => Head x q s

theorem Held.head (held : Held o x phase q s) : Head x q s := by
  cases phase with
  | none => exact held.queue
  | some _ => exact Head.ofQueue held.queue

/-- A terminal reply clears the host field and publishes the receipt. The
    caller can now spend the ticket selected at submission exactly once. -/
theorem Held.terminal (held : Held o x phase q s) (cert : Certified p) (written : Int) (cause : Option Nat) :
    HostQueue.ReturnCuts p o x s
      (finishHead (markHost s q.head.toNat false) q.head.toNat ⟨true,true,written,cause⟩) := by
  have h := held.head
  have slot : q.head.toNat = x.slot := by simp [h.address]
  rw [slot]
  let ready := finishHead (markHost s x.slot false) x.slot ⟨true,true,written,cause⟩
  let key := handle o x.slot x.generation
  have admit := cert .receipt true true
  have wait := cert .queued (s.record x.slot).result.done (s.record x.slot).result.released
  have yes : reclaimable p o key ready = true := by
    simp [reclaimable,ready,key,handle,finishHead,markHost,change,h.generation,admit,contract]
  have returned : returnReceipt p o ready key = returnOutput ready x.slot := by
    unfold returnReceipt
    rw [yes]
    rfl
  have debit := Custody.return_field held.account.allocator h.booking
  refine ⟨by simp [reclaimable,handle,h.queued,h.generation,wait,contract],yes,?_⟩
  change Ledger.returnTicket .subtract ready.custody.ledger x.binding.ticket = some (returnReceipt p o ready key).custody.ledger ∧ _
  change _ ∧ Ledger.returnTicket .subtract (returnReceipt p o ready key).custody.ledger x.binding.ticket = none
  rw [returned]
  simpa only [returnOutput,ready,finishHead,markHost,Custody.refund_field held.account.allocator h.booking] using
    And.intro debit.2.1 debit.2.2.1

/-- Storage and generation checks for borrowing a framed output record. -/
structure Borrow (o : Owner) (s : State) where
  slot : Nat
  claim : Nat
  size : Nat
  pool : RecordPool.Valid (OutputIssue.slots o s) s.custody .output
  recordHead : s.freeHead = (slot : Int)
  claimHead : s.custody.ledger.head false = (claim : Int)
  freshClaim : (s.custody.ledger.cells claim).generation + 1 ≠ 0
  freshRecord : (s.record slot).generation + 1 ≠ 0
  legal : size ≤ 16384
  room : OutputIssue.blocks size ≤ s.backing.free.length

/-- The caller may later commit any prefix of its borrowed capacity. -/
structure Admission (o : Owner) (s : State) extends Borrow o s where
  length : Nat
  fits : length ≤ size

def Borrow.issue (a : Borrow o s) := OutputIssue.issue o s a.slot a.claim a.size

theorem Borrow.storage (a : Borrow o s) (ok : Accounted o s) :
    Accounted o a.issue ∧ a.issue.backing.held a.slot = s.backing.free.take (OutputIssue.blocks a.size) := by
  obtain ⟨balance,_,blocks,_⟩ := OutputIssue.issue_accounted ok a.pool a.recordHead a.claimHead
    a.freshClaim a.freshRecord a.size a.legal a.room
  exact ⟨balance,blocks⟩

theorem Borrow.queued (a : Borrow o s) (ok : Accounted o s) (live : (s.record i).phase = .queued) :
    Preserves s a.issue i ∧ a.issue.backing.held i = s.backing.held i := by
  have vacant := (OutputIssue.head_vacant ok a.pool a.recordHead).2.2
  have other : i ≠ a.slot := fun eq => by simp [eq,vacant] at live
  simp [Preserves,issue,OutputIssue.issue,change,attach,other,OutputBacking.Arena.borrow,OutputBacking.other_slot _ other]

theorem Borrow.was_queued (a : Borrow o s) (live : (a.issue.record i).phase = .queued) :
    (s.record i).phase = .queued := by
  by_cases same : i = a.slot <;> simp_all [issue,OutputIssue.issue,change]

def Admission.entry (a : Admission o s) : Entry :=
  ⟨a.slot,(s.record a.slot).generation+1,
    ⟨issuedTicket s.custody.ledger a.claim,o.endpoint,framedAmount (OutputIssue.blocks a.size) 8,false⟩⟩

theorem Admission.slot_bound (a : Admission o s) : a.slot < o.records := by
  obtain ⟨_,chain⟩ := a.pool
  change RecordPool.Chain _ _ _ s.freeHead _ at chain
  rw [a.recordHead] at chain
  cases chain with
  | cons bound _ _ _ => exact bound

def Admission.admit (a : Admission o s) (q : Ends) : State :=
  enqueue q.tail a.slot (OutputIssue.sealRecord (OutputIssue.issue o s a.slot a.claim a.size) a.slot a.length)

theorem Admission.funded (a : Admission o s) (ok : Accounted o s) (fifo : History o.records q s xs) :
    History o.records (q.push a.slot) (a.admit q) (xs ++ [a.entry]) ∧ Accounted o (a.admit q) := by
  obtain ⟨_,_,_,_,queue,balance,_⟩ := OutputIssue.borrow_commit_enqueue ok fifo a.pool a.recordHead
    a.claimHead a.freshClaim a.freshRecord a.size a.length a.legal a.fits a.room
  exact ⟨queue,balance⟩

/-- The position and ordered backing read by a later framed SEND. -/
structure Frame where
  cursor : FrameCursor
  blocks : List Nat
  done : Bool

def frameAt (s : State) (slot : Nat) : Frame := ⟨(s.record slot).cursor,s.backing.held slot,(s.record slot).result.done⟩

def Frame.credit (f : Frame) (n : Nat) : Frame :=
  {f with cursor := {f.cursor with offset := f.cursor.offset + n}}

def Frame.atStop (f : Frame) (stopped : Bool) : Frame := {f with done := f.done || stopped}

theorem frame_enqueue (s : State) (tail : Int) (i j : Nat) :
    frameAt (enqueue tail i s) j = frameAt s j := by
  by_cases same : j = i <;> by_cases last : (j : Int) = tail <;> simp_all [frameAt,enqueue]

theorem Admission.frame (a : Admission o s) (ok : Accounted o s) (fifo : History o.records q s xs) :
    frameAt (a.admit q) a.slot = ⟨⟨a.length,0⟩,s.backing.free.take (OutputIssue.blocks a.size),false⟩ := by
  obtain ⟨_,_,_,blocks,_⟩ := OutputIssue.borrow_commit_enqueue ok fifo a.pool a.recordHead
    a.claimHead a.freshClaim a.freshRecord a.size a.length a.legal a.fits a.room
  rw [Admission.admit,frame_enqueue,frameAt,blocks]
  simp [OutputIssue.sealRecord,OutputIssue.issue,change]

theorem Admission.capacity (a : Admission o s) :
    a.length ≤ (s.backing.free.take (OutputIssue.blocks a.size)).length * 8192 := by
  rw [List.length_take,Nat.min_eq_left a.room]
  have fits := a.fits
  unfold OutputIssue.blocks
  omega

/-- A distinct resident prepares its input and control on the SEND owner's
    physical ledger. Its fields remain addressable across subsequent calls. -/
abbrev prepareSibling (s : State) (e : Endpoint) (blocks : Nat) (fits : Bool) : State :=
  {s with custody := prepare s.custody e blocks fits (.provider e.slot false) (.provider e.slot true)}

theorem prepareSibling_field (s : State) (e : Endpoint) (blocks : Nat) (fits : Bool)
    (outside : ∀ cls, key ≠ .provider e.slot cls) :
    (prepareSibling s e blocks fits).custody.fields key = s.custody.fields key :=
  prepare_other _ _ _ _ _ _ (outside false) (outside true)

theorem prepareSibling_accounted (ok : Accounted o s) (e : Endpoint) (blocks : Nat) (fits : Bool) :
    Accounted o (prepareSibling s e blocks fits) :=
  ok.withCustody (prepare_stable ok.heap e blocks fits _ _ rfl rfl)
    (fun i => prepareSibling_field (key := .output i) s e blocks fits (by simp))
    (fun i => prepareSibling_field (key := .chunkLoan i) s e blocks fits (by simp))
    (fun i => prepareSibling_field (key := .message i) s e blocks fits (by simp))

inductive OwnerStep (p : Program) (o : Owner) :
    Option (List Entry) → Ends → State → Option (List Entry) → Ends → State → Prop where
  | borrow (a : Borrow o s) : OwnerStep p o (some xs) q s (some xs) q a.issue
  | accept (y : Entry) (inside : y.slot < o.records) (sealed : (s.record y.slot).phase = .sealed)
      (gen : (s.record y.slot).generation = y.generation) (field : s.custody.fields (.output y.slot) = some y.binding)
      (paid : (s.record y.slot).charge = y.binding.ticket) :
      OwnerStep p o (some xs) q s (some (xs ++ [y])) (q.push y.slot) (enqueue q.tail y.slot s)
  | fund (a : Admission o s) :
      OwnerStep p o (some xs) q s (some (xs ++ [a.entry])) (q.push a.slot) (a.admit q)
  | returns (calls : Calls p o s after) : OwnerStep p o phase q s phase q after
  | prepare (e : Endpoint) (blocks : Nat) (fits : Bool) (owner : e.owner = some s.custody.ledger.owner)
      (apart : e.slot ≠ o.endpoint.slot) (vacant : ∀ cls, s.custody.fields (.provider e.slot cls) = none) :
      OwnerStep p o phase q s phase q (prepareSibling s e blocks fits)
  | stop {observe : HostQueue.Observer α} {cursor : Cursor} (xs : List Entry)
      (first : (s.record q.head.toNat).result.done = false)
      (advance : ∀ saved current, cursor.advance saved current = saved) (notify : ∀ i, cursor.notifySlot i = i)
      (legal : ∀ h client w, Accounted o w → Calls p o w (observe h client w).2)
      (closed : Nat) (written : Nat → Int) (client : α) :
      OwnerStep p o (some xs) q s none ⟨q.head,q.head⟩
        (HostQueue.stop cursor o observe closed written xs.length q.head.toNat client s).state

theorem OwnerStep.preserves (step : OwnerStep p o phase q s phase' q' s') (cert : Certified p)
    (held : Held o x phase q s) : Held o x phase' q' s' := by
  cases step with
  | borrow a =>
    have keep := (a.queued held.account held.head.queued).1
    exact ⟨(a.storage held.account).1,keep.1 ▸ held.marked,
      held.queue.other (fun _ hy => (a.queued held.account (held.queue.represents.chain.phase hy)).1)
        (fun _ _ queued => a.was_queued queued)⟩
  | accept y inside sealed gen field paid =>
    exact ⟨enqueue_accounted held.account sealed _,(enqueue_host ..).trans held.marked,
      held.queue.accept y inside sealed gen field paid⟩
  | fund a =>
    obtain ⟨queue,balance⟩ := a.funded held.account held.queue
    have vacant := (OutputIssue.head_vacant held.account a.pool a.recordHead).2.2
    have away : x.slot ≠ a.slot := fun eq => by
      have live := held.head.queued
      simp [eq,vacant] at live
    exact ⟨balance,by simpa [Admission.admit,enqueue_host,OutputIssue.sealRecord,OutputIssue.issue,change,away]
      using held.marked,queue⟩
  | returns calls =>
    have kept := calls.queued cert held.head.queued
    refine ⟨calls.accounted held.account,kept.1 ▸ held.marked,?_⟩
    cases phase with
    | none => exact held.head.preserved kept
    | some xs =>
      have fifo : History o.records q s (x :: xs) := held.queue
      exact fifo.other (fun y mem => calls.queued cert (fifo.represents.chain.phase mem))
        (fun _ _ queued => calls.was_queued queued)
  | prepare e blocks fits _ _ _ =>
    have keeps (i : Nat) : Preserves s (prepareSibling s e blocks fits) i :=
      ⟨rfl,prepareSibling_field (key := .output i) s e blocks fits (by simp)⟩
    refine ⟨prepareSibling_accounted held.account e blocks fits,held.marked,?_⟩
    cases phase with
    | none => exact held.head.preserved (keeps _)
    | some _ => exact held.queue.other (fun y _ => keeps y.slot) (fun _ _ same => same)
  | stop xs first advance notify legal closed written client =>
    have head := held.head
    obtain ⟨_,_,ok,_,_,kept,_⟩ := HostQueue.stop_cut held.queue held.account cert
      (keep := fun _ => false) (by simp [HiddenDiscards]) (by simpa [head.address] using first)
      advance notify legal closed written client
    have atCut : Head x ⟨q.head,q.head⟩ (HostQueue.hold s x.slot closed (written x.slot)) := by
      exact ⟨head.address,by simpa [HostQueue.hold,change] using head.queued,
        by simpa [HostQueue.hold,change] using head.generation,by simpa [HostQueue.hold,change] using head.ticket,head.booking⟩
    exact ⟨ok,by rw [kept.1]; simpa [HostQueue.hold,change] using held.marked,atCut.preserved kept⟩

/-- A stop marks the result done. The cursor and ordered blocks of the
    outstanding target survive every owner step and every suffix callback. -/
theorem OwnerStep.frame (step : OwnerStep p o phase q s phase' q' s') (cert : Certified p)
    (held : Held o x phase q s) (f : Frame) (prior : frameAt s x.slot = f.atStop phase.isNone) :
    frameAt s' x.slot = f.atStop phase'.isNone := by
  cases step with
  | borrow a =>
    obtain ⟨kept,blocks⟩ := a.queued held.account held.head.queued
    simpa only [frameAt,kept.1,blocks] using prior
  | accept y _ _ _ _ _ =>
    exact (frame_enqueue ..).trans prior
  | fund a =>
    have vacant := (OutputIssue.head_vacant held.account a.pool a.recordHead).2.2
    have away : x.slot ≠ a.slot := fun eq => by
      have queued := held.head.queued
      simp [eq,vacant] at queued
    apply Eq.trans _ prior
    rw [Admission.admit,frame_enqueue]
    simp [frameAt,OutputIssue.sealRecord,OutputIssue.issue,change,away,
      OutputBacking.Arena.borrow,OutputBacking.other_slot _ away]
  | returns calls =>
    have kept := calls.queued cert held.head.queued
    have pending := kept.1 ▸ held.head.queued
    apply Eq.trans _ prior
    rw [frameAt,frameAt,kept.1,calls.queued_blocks pending]
  | prepare => exact prior
  | stop xs first advance notify legal closed written client =>
    have head := held.head
    obtain ⟨_,_,_,_,_,kept,blocks⟩ := HostQueue.stop_cut held.queue held.account cert
      (keep := fun _ => false) (by simp [HiddenDiscards]) (by simpa [head.address] using first)
      advance notify legal closed written client
    have was : frameAt s x.slot = f := by simpa [Frame.atStop] using prior
    rw [← was]
    simp [frameAt,kept.1,blocks,Frame.atStop,HostQueue.hold,change]

/-- Intermediate states of the stopped head and its saved suffix. Callbacks
    may spend existing handles or seal an outstanding sibling draft between visits. -/
inductive StopPrefix (p : Program) (o : Owner) (x : Entry) (xs : List Entry)
    (initial : State) (closed : Nat) (written : Nat → Int) : List Entry → State → Prop where
  | mark : StopPrefix p o x xs initial closed written xs (HostQueue.hold initial x.slot closed (written x.slot))
  | notify (prior : StopPrefix p o x xs initial closed written (y :: ys) s) :
      StopPrefix p o x xs initial closed written ys (publish s y.slot closed (written y.slot))
  | returns (prior : StopPrefix p o x xs initial closed written ys s) (calls : Calls p o s after) :
      StopPrefix p o x xs initial closed written ys after

theorem StopPrefix.storage {initial : State} (cut : StopPrefix p o x xs initial closed written rest s)
    (held : Held o x (some xs) q initial) (cert : Certified p) :
    Accounted o s ∧ Queue o.records s rest ∧ (∀ y ∈ rest, y.slot ≠ x.slot) ∧
    (s.record x.slot).phase = .queued ∧ s.backing.held x.slot = initial.backing.held x.slot := by
  induction cut with
  | mark =>
    cases held.queue.represents.chain with
    | cons _ live _ _ _ _ apart tail =>
      refine ⟨HostQueue.hold_accounted held.account ..,tail.transport ?_,apart,?_,rfl⟩
      · intro y hy
        exact ⟨by simp [HostQueue.hold,change,apart y hy],rfl⟩
      · simpa [HostQueue.hold,change] using live
  | @notify y ys before _ ih =>
    obtain ⟨ok,queue,apart,live,blocks⟩ := ih
    have other := (apart y List.mem_cons_self).symm
    cases queue with
    | cons _ pending _ _ _ _ different tail =>
      refine ⟨publish_accounted ok pending,tail.transport ?_,fun z hz => apart z (List.mem_cons_of_mem y hz),
        by simpa [publish,change,other] using live,(OutputBacking.other_slot _ other).trans blocks⟩
      intro z hz
      exact ⟨change_other _ _ _ _ (different z hz),rfl⟩
  | returns _ calls ih =>
    obtain ⟨ok,queue,apart,live,blocks⟩ := ih
    have queued := (calls.queued cert live).1 ▸ live
    exact ⟨calls.accounted ok,queue.transport (fun _ hy => calls.queued cert (queue.phase hy)),
      apart,queued,(calls.queued_blocks queued).trans blocks⟩

private theorem StopPrefix.walk {initial : State} {observe : HostQueue.Observer α} {cursor : Cursor}
    (prior : StopPrefix p o x xs initial closed written rest s) (held : Held o x (some xs) q initial)
    (cert : Certified p) (advance : ∀ saved current, cursor.advance saved current = saved)
    (legal : ∀ h client w, Accounted o w → Calls p o w (observe h client w).2) (client : α) :
    StopPrefix p o x xs initial closed written []
      (drain cursor o observe closed written rest.length (first rest) client s).state := by
  induction rest generalizing s client with
  | nil => exact prior
  | cons y ys ih =>
    have queue := (prior.storage held cert).2.1
    cases queue with
    | cons _ _ _ next _ _ _ _ =>
      let visible := publish s y.slot closed (written y.slot)
      let h := handle o (cursor.notifySlot y.slot) (visible.record y.slot).generation
      have visit := prior.notify
      have called := visit.returns (legal h client visible (visit.storage held cert).1)
      simp only [List.length_cons,first,drain,advance,next]
      exact ih called (observe h client visible).1

/-- The executable stop loop reaches its empty suffix by these same callback
    cuts, including when returns overwrite an already visited record's link. -/
theorem stop_visits {observe : HostQueue.Observer α} {cursor : Cursor} (held : Held o x (some xs) q s)
    (cert : Certified p) (fresh : (s.record x.slot).result.done = false)
    (advance : ∀ saved current, cursor.advance saved current = saved)
    (legal : ∀ h client w, Accounted o w → Calls p o w (observe h client w).2)
    (closed : Nat) (written : Nat → Int) (client : α) :
    StopPrefix p o x xs s closed written [] (HostQueue.stop cursor o observe closed written xs.length q.head.toNat client s).state := by
  let marked := HostQueue.hold s x.slot closed (written x.slot)
  let h := handle o x.slot (marked.record x.slot).generation
  have start : StopPrefix p o x xs s closed written xs marked := .mark
  have called := start.returns (legal h client marked (HostQueue.hold_accounted held.account ..))
  have walk := called.walk held cert advance legal (observe h client marked).1
  have head := held.head.address
  cases held.queue.represents.chain with
  | cons _ _ _ link _ _ _ _ =>
    simpa only [HostQueue.stop,head,Int.toNat_natCast,fresh,Bool.not_false,ite_true,id_eq,link] using walk

end Urex.IssuedSend
