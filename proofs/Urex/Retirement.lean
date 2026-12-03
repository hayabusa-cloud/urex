/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Callback
import Urex.CallerClaims
import Urex.OutputBacking
import Urex.MessagePins

namespace Urex.Retirement
open Receipt Receipt.Ledger Receipt.Custody

/-- One stopped endpoint incarnation, during synchronous receipt notification. -/
structure Owner where
  provider : Nat
  endpoint : Endpoint
  records : Nat
  inputBlocks : Nat
  outputBlocks : Nat
  messageSlots : Nat
  messageSpans : Nat

structure State where
  custody : Custody.Heap
  record : Nat → Record
  freeHead : Int
  loans : List Callback.Loan
  pins : ChunkLoans.Counts
  blockGeneration : Nat → UInt64
  settled : Bool
  backing : OutputBacking.Arena
  messages : List MessagePins.Taken

def waiter (l : Callback.Loan) := l.charge.slot.toNat

def pinIDs (loans : List Callback.Loan) (messages : List MessagePins.Taken) :=
  loans.map Callback.Loan.block ++ messages.flatMap MessagePins.Taken.blocks

/-- Records and retained chunks refer to the same physical claim pool. The
    list names issued loans so that two aliases denote just one debit. -/
structure Accounted (o : Owner) (s : State) : Prop where
  heap : Stable s.custody
  outputs : ∀ i, (s.record i).phase ≠ .vacant →
    ∃ b, s.custody.fields (.output i) = some b ∧ b.ticket = (s.record i).charge ∧
      b.endpoint = o.endpoint ∧ b.control = false ∧
      ((s.record i).result.released = false → b.amount 1 = ((s.backing.held i).length : Int))
  inputs : ∀ l ∈ s.loans, s.custody.fields (.chunkLoan (waiter l)) = some l.binding ∧
    l.chunk.provider = o.provider ∧ l.chunk.endpoint = o.endpoint ∧
    s.blockGeneration l.block = l.chunk.generation ∧ l.block < o.inputBlocks
  unique : (s.loans.map waiter).Nodup
  counts : s.pins = MessagePins.counts (pinIDs s.loans s.messages)
  taken : ∀ m ∈ s.messages, s.custody.fields (.message m.slot) = some (m.binding o.endpoint o.messageSpans) ∧
    m.slot < o.messageSlots ∧ m.generation ≠ 0 ∧ m.blocks.length ≤ o.messageSpans ∧
    ∀ b ∈ m.blocks, b < o.inputBlocks
  messageFields : ∀ i b, s.custody.fields (.message i) = some b → b.endpoint = o.endpoint →
    ∃ m ∈ s.messages, m.slot = i
  slots : (s.messages.map MessagePins.Taken.slot).Nodup
  mode : 0 < o.messageSlots → s.loans = []
  arena : OutputBacking.History o.outputBlocks o.records 2 s.backing
  empty : ∀ i, (s.record i).phase = .vacant ∨ (s.record i).phase = .receipt ∨ (s.record i).result.released = true →
    s.backing.held i = []

theorem Accounted.allocator (ok : Accounted o s) : Consistent s.custody := ok.heap.toConsistent

/-- A successful SEND and its CQE write the host field of one physical record. -/
def markHost (s : State) (i : Nat) (value : Bool) : State :=
  {s with record := fun j => {s.record j with host := change (fun k => (s.record k).host) i value j}}

theorem markHost_accounted (ok : Accounted o s) (i : Nat) (value : Bool) :
    Accounted o (markHost s i value) := {ok with}

def setOffset (s : State) (i off : Nat) : State :=
  {s with record := fun j =>
    let r := s.record j
    {r with cursor := {r.cursor with offset := change (fun k => (s.record k).cursor.offset) i off j}}}

theorem setOffset_accounted (ok : Accounted o s) (i off : Nat) :
    Accounted o (setOffset s i off) := {ok with}

def handle (o : Owner) (i : Nat) (generation : UInt64) : Handle :=
  ⟨some o.provider, o.endpoint, i, generation⟩

def reclaimable (p : Program) (o : Owner) (h : Handle) (s : State) : Bool :=
  let r := s.record h.slot
  h.provider == some o.provider && h.endpoint == o.endpoint && h.generation == r.generation &&
    (p.step r.phase r.result.done r.result.released).reclaim

def returnOutput (s : State) (i : Nat) : State :=
  let vacant := vacateRecord s.freeHead (s.record i)
  {s with
    custody := refund s.custody (.output i)
    record := change s.record i vacant
    freeHead := i
    backing := if (s.record i).result.released then s.backing else s.backing.release i}

def returnReceipt (p : Program) (o : Owner) (s : State) (h : Handle) : State :=
  if reclaimable p o h s then returnOutput s h.slot else s

def returnLoan (s : State) (l : Callback.Loan) (remaining : List Callback.Loan) : State :=
  let pins := ChunkLoans.unpin s.pins l.block
  let mid := ChunkLoans.backingCut s.custody s.settled pins.total
  {s with custody := refund mid (.chunkLoan (waiter l)), loans := remaining, pins}

/-- Each span drops one pin. The saved message ticket survives the nested
    input-backing return even if this was the last nonempty message. -/
def returnTaken (s : State) (m : MessagePins.Taken) (remaining : List MessagePins.Taken) : State :=
  let pins := m.blocks.foldl ChunkLoans.unpin s.pins
  {s with
    custody := Custody.returnMessage proper m.slot s.settled pins.total.toNat s.custody
    messages := remaining
    pins}

theorem receipt_debit (ok : Accounted o s) (cert : Certified p) (accepted : reclaimable p o h s = true) :
    let next := returnReceipt p o s h
    returnTicket .subtract s.custody.ledger (s.record h.slot).charge = some next.custody.ledger ∧
      returnTicket .subtract next.custody.ledger (s.record h.slot).charge = none := by
  have live : (s.record h.slot).phase ≠ .vacant := by
    intro vacant
    have guard := cert .vacant (s.record h.slot).result.done (s.record h.slot).result.released
    simp [reclaimable,vacant,guard,contract] at accepted
  obtain ⟨b,stored,charge,_,_⟩ := ok.outputs h.slot live
  have effects := return_field ok.allocator stored
  simpa [returnReceipt,accepted,returnOutput,refund_field ok.allocator stored,← charge] using
    And.intro effects.2.1 effects.2.2.1

private theorem backing_other (w : Custody.Heap) (k : Field) (other : k ≠ .input)
    (settled : Bool) (left : Int) :
    (ChunkLoans.backingCut w settled left).fields k = w.fields k := by
  unfold ChunkLoans.backingCut
  split <;> simp [refund_fields,other]

private theorem returned_backing (ok : Accounted o s) (i : Nat) :
    (returnOutput s i).backing = s.backing.release i := by
  simp only [returnOutput]
  split
  · exact (OutputBacking.release_empty _ (ok.empty i (Or.inr (Or.inr ‹_›)))).symm
  · rfl

theorem returnOutput_accounted (ok : Accounted o s) (i : Nat) : Accounted o (returnOutput s i) where
  heap := give_stable ok.heap (.output i)
  outputs := by
    intro j live
    by_cases eq : j = i
    · simp [returnOutput,change,eq,vacateRecord] at live
    · obtain ⟨b,field,charge,ep,cls,amount⟩ := ok.outputs j (by simpa [returnOutput,change,eq] using live)
      exact ⟨b,by simpa [returnOutput,refund_fields,eq] using field,
        by simpa [returnOutput,change,eq] using charge,ep,cls,by
          rw [returned_backing ok,OutputBacking.Arena.release,OutputBacking.other_slot _ eq]
          simpa [returnOutput,change,eq] using amount⟩
  inputs := by
    intro l held
    simpa [returnOutput,refund_fields] using ok.inputs l held
  unique := ok.unique
  counts := ok.counts
  taken := by intro m mem; simpa [returnOutput,refund_fields] using ok.taken m mem
  messageFields := by intro j b field ep; exact ok.messageFields j b (by simpa [returnOutput,refund_fields] using field) ep
  slots := ok.slots
  mode := ok.mode
  arena := by rw [returned_backing ok]; exact .release ok.arena i
  empty := by
    intro j done
    rw [returned_backing ok]
    by_cases eq : j = i
    · simp [eq]
    · rw [OutputBacking.Arena.release,OutputBacking.other_slot _ eq]
      exact ok.empty j (by simpa [returnOutput,change,eq] using done)

private theorem erase_key (key : α → Nat) (before after : List α) (x : α)
    (unique : ((before ++ x :: after).map key).Nodup) :
    ((before ++ after).map key).Nodup ∧ ∀ y ∈ before ++ after, key y ≠ key x := by
  rw [List.map_append,List.map_cons,List.nodup_append] at unique
  constructor
  · rw [List.map_append,List.nodup_append]
    exact ⟨unique.1,(List.nodup_cons.mp unique.2.1).2,fun i hi j hj => unique.2.2 i hi j (by simp [hj])⟩
  · intro y hy
    rcases List.mem_append.mp hy with left | right
    · exact unique.2.2 _ (List.mem_map.mpr ⟨y,left,rfl⟩) _ List.mem_cons_self
    · exact fun eq => (List.nodup_cons.mp unique.2.1).1 (eq ▸ List.mem_map.mpr ⟨y,right,rfl⟩)

private theorem retained_mem {before after : List α} {x y : α} (mem : y ∈ before ++ after) :
    y ∈ before ++ x :: after := by
  rcases List.mem_append.mp mem with h | h <;> simp [h]

theorem returnLoan_accounted (ok : Accounted o s) (held : s.loans = before ++ l :: after) :
    Accounted o (returnLoan s l (before ++ after)) := by
  have present : l ∈ s.loans := by simp [held]
  have unique := ok.unique
  rw [held] at unique
  obtain ⟨remaining,other⟩ := erase_key waiter before after l unique
  have cut := ChunkLoans.return_cut ok.allocator (ok.inputs l present).1 s.settled
    (ChunkLoans.unpin s.pins l.block).total
  refine ⟨⟨refund_consistent cut.1,?_⟩,?_,?_,remaining,?_,?_,?_,ok.slots,?_,ok.arena,ok.empty⟩
  · intro k tmp
    have input : k ≠ .input := by rintro rfl; contradiction
    have loan : k ≠ .chunkLoan (waiter l) := by rintro rfl; contradiction
    simpa [returnLoan,refund_fields,loan,backing_other _ _ input] using ok.heap.stack k tmp
  · intro i live
    obtain ⟨b,bind,rest⟩ := ok.outputs i live
    exact ⟨b,by simpa [returnLoan,refund_fields,backing_other] using bind,rest⟩
  · intro a ha
    have old := ok.inputs a (held ▸ retained_mem ha)
    simpa [returnLoan,refund_fields,backing_other,other a ha] using old
  · simp only [returnLoan,ok.counts,held,pinIDs,List.map_append,List.map_cons,List.append_assoc,List.cons_append]
    exact ChunkLoans.return_counts id (before.map Callback.Loan.block)
      (after.map Callback.Loan.block ++ s.messages.flatMap MessagePins.Taken.blocks) l.block
  · intro m mem
    simpa [returnLoan,refund_fields,backing_other] using ok.taken m mem
  · intro i b field ep
    exact ok.messageFields i b (by simpa [returnLoan,refund_fields,backing_other] using field) ep
  · intro positive
    have absent := ok.mode positive
    rw [held] at absent
    simp at absent

private theorem message_other (w : Custody.Heap) (i : Nat) (k : Field)
    (src : k ≠ .message i) (dst : k ≠ .savedMessage i) (input : k ≠ .input) (localNe : k ≠ .savedInput) :
    (Custody.returnMessage proper i ended left w).fields k = w.fields k := by
  unfold Custody.returnMessage
  rw [refund_fields,ite_eq_right dst,input_fields _ _ input localNe]
  simp [save,proper,change,src,dst]

private theorem message_cleared (w : Custody.Heap) (i : Nat) :
    (Custody.returnMessage proper i ended left w).fields (.message i) = none := by
  simp only [Custody.returnMessage,refund_fields,reduceCtorEq,ite_false]
  rw [input_fields _ _ (by simp) (by simp)]
  simp [save,change]

theorem message_counts (ok : Accounted o s) (held : s.messages = before ++ m :: after) :
    m.blocks.foldl ChunkLoans.unpin s.pins = MessagePins.counts (pinIDs s.loans (before ++ after)) := by
  rw [ok.counts,held]
  simpa [pinIDs,List.append_assoc] using MessagePins.release_prefix
    (s.loans.map Callback.Loan.block ++ before.flatMap MessagePins.Taken.blocks) m.blocks
    (after.flatMap MessagePins.Taken.blocks)

theorem returnTaken_accounted (ok : Accounted o s) (held : s.messages = before ++ m :: after) :
    Accounted o (returnTaken s m (before ++ after)) := by
  have unique := ok.slots
  rw [held] at unique
  obtain ⟨remaining,other⟩ := erase_key MessagePins.Taken.slot before after m unique
  refine ⟨message_stable ok.heap,?_,?_,ok.unique,message_counts ok held,?_,?_,remaining,ok.mode,ok.arena,ok.empty⟩
  · intro i live
    obtain ⟨b,bind,rest⟩ := ok.outputs i live
    exact ⟨b,by simpa [returnTaken,message_preserves_output] using bind,rest⟩
  · intro l mem
    simpa [returnTaken,message_other] using ok.inputs l mem
  · intro a mem
    have old := ok.taken a (held ▸ retained_mem mem)
    simpa [returnTaken,message_other,other a mem] using old
  · intro i binding field ep
    by_cases eq : i = m.slot
    · simp [returnTaken,eq,message_cleared] at field
    · obtain ⟨a,mem,slot⟩ := ok.messageFields i binding (by simpa [returnTaken,message_other,eq] using field) ep
      refine ⟨a,?_,slot⟩
      rw [held,List.mem_append,List.mem_cons] at mem
      rcases mem with left | rfl | right
      · exact List.mem_append_left _ left
      · exact (eq slot.symm).elim
      · exact List.mem_append_right _ right

theorem message_ticket_iff (ok : Accounted o s) (i : Nat) :
    MessagePins.Ticket s.messages i ↔ ∃ b, s.custody.fields (.message i) = some b ∧ b.endpoint = o.endpoint := by
  constructor
  · rintro ⟨m,mem,rfl⟩
    exact ⟨_,(ok.taken m mem).1,rfl⟩
  · rintro ⟨b,field,ep⟩
    exact ok.messageFields i b field ep

def matchesMessage (o : Owner) (h : Handle) (m : MessagePins.Taken) :=
  decide (h = handle o m.slot m.generation)

/-- The list is the proof inventory of taken slots. The Go lookup indexes
    one record and tests its phase and generation. A missing handle is stale. -/
def tryMessage (o : Owner) (s : State) (h : Handle) : Bool × State :=
  let matchHandle := matchesMessage o h
  match s.messages.find? matchHandle with
  | none => (false,s)
  | some m => (true,returnTaken s m (s.messages.eraseP matchHandle))

theorem tryMessage_cases (o : Owner) (s : State) (h : Handle) :
    tryMessage o s h = (false,s) ∨ ∃ before m after, s.messages = before ++ m :: after ∧
      h = handle o m.slot m.generation ∧ tryMessage o s h = (true,returnTaken s m (before ++ after)) := by
  cases found : s.messages.find? (matchesMessage o h) with
  | none => exact Or.inl (by simp [tryMessage,found])
  | some m =>
    obtain ⟨yes,before,after,split,no⟩ := List.find?_eq_some_iff_append.mp found
    refine Or.inr ⟨before,m,after,split,of_decide_eq_true yes,?_⟩
    have skipped : ∀ x ∈ before, ¬ matchesMessage o h x := by simpa using no
    simp only [tryMessage,found]
    rw [split,List.eraseP_append_right _ skipped,List.eraseP_cons_of_pos yes]

theorem tryMessage_issued (ok : Accounted o s) (held : s.messages = before ++ m :: after) :
    tryMessage o s (handle o m.slot m.generation) = (true,returnTaken s m (before ++ after)) := by
  let h := handle o m.slot m.generation
  have unique := ok.slots
  rw [held] at unique
  have skipped : ∀ x ∈ before, ¬ matchesMessage o h x := by
    intro x mem matchHandle
    have eq := of_decide_eq_true (show decide (_ = _) = true from matchHandle)
    exact (erase_key MessagePins.Taken.slot before after m unique).2 x (List.mem_append_left _ mem)
      (congrArg Handle.slot eq).symm
  have yes : matchesMessage o h m = true := decide_eq_true rfl
  have found : s.messages.find? (matchesMessage o h) = some m :=
    List.find?_eq_some_iff_append.mpr ⟨yes,before,after,held,by simpa using skipped⟩
  change tryMessage o s h = _
  simp only [tryMessage,found]
  rw [held,List.eraseP_append_right _ skipped,List.eraseP_cons_of_pos yes]

theorem message_alias (ok : Accounted o s) (held : s.messages = before ++ m :: after) :
    let returned := returnTaken s m (before ++ after)
    tryMessage o returned (handle o m.slot m.generation) = (false,returned) := by
  have unique := ok.slots
  rw [held] at unique
  have skipped := (erase_key MessagePins.Taken.slot before after m unique).2
  have stale : (before ++ after).find? (matchesMessage o (handle o m.slot m.generation)) = none := by
    apply List.find?_eq_none.mpr
    intro x mem yes
    have eq := of_decide_eq_true (show decide (_ = _) = true from yes)
    exact skipped x mem (congrArg Handle.slot eq).symm
  simp [tryMessage,returnTaken,stale]

/-- The original reservation still names a live cell between backing release
    and the final debit. A repeated debit fails, including for an empty message. -/
theorem message_debit (ok : Accounted o s) (held : s.messages = before ++ m :: after) :
    let saved := save s.custody (.message m.slot) (.message m.slot) (.savedMessage m.slot)
    let pins := m.blocks.foldl ChunkLoans.unpin s.pins
    let mid := releaseInput proper s.settled pins.total.toNat saved
    let next := returnTaken s m (before ++ after)
    mid.fields (.savedMessage m.slot) = some (m.binding o.endpoint o.messageSpans) ∧
      returnTicket .subtract mid.ledger m.charge = some next.custody.ledger ∧
      returnTicket .subtract next.custody.ledger m.charge = none := by
  have live := (ok.taken m (by simp [held])).1
  let saved := save s.custody (.message m.slot) (.message m.slot) (.savedMessage m.slot)
  have temporaryFree : saved.fields .savedInput = none := by
    simpa [saved,save,change] using ok.heap.stack .savedInput rfl
  have stable := save_consistent ok.allocator (ok.heap.stack (.savedMessage m.slot) rfl)
    (by simp : Field.message m.slot ≠ .savedMessage m.slot)
  let left := (m.blocks.foldl ChunkLoans.unpin s.pins).total.toNat
  let mid := releaseInput proper s.settled left saved
  have field : mid.fields (.savedMessage m.slot) = some (m.binding o.endpoint o.messageSpans) := by
    simpa [mid,input_fields,saved,save,change] using live
  have consistent : Consistent mid := input_consistent stable temporaryFree
  have cut := return_field consistent field
  change _ ∧ returnTicket .subtract mid.ledger m.charge = some (refund mid (.savedMessage m.slot)).ledger ∧
    returnTicket .subtract (refund mid (.savedMessage m.slot)).ledger m.charge = none
  rw [refund_field consistent field]
  exact ⟨field,cut.2.1,cut.2.2.1⟩

theorem message_backing (ok : Accounted o s) (held : s.messages = before ++ m :: after) :
    (returnTaken s m (before ++ after)).custody.fields .input =
      if s.settled && ((before ++ after).flatMap MessagePins.Taken.blocks).isEmpty
      then none else s.custody.fields .input := by
  have room := (ok.taken m (by simp [held])).2.1
  have chunkFree := ok.mode (by omega)
  let saved := save s.custody (.message m.slot) (.message m.slot) (.savedMessage m.slot)
  have temp : saved.fields .savedInput = none := by simpa [saved,save,change] using ok.heap.stack .savedInput rfl
  have input : saved.fields .input = s.custody.fields .input := by simp [saved,save,change]
  change (refund (releaseInput proper _ _ saved) (.savedMessage m.slot)).fields .input = _
  rw [refund_fields,release_input_effect _ _ _ temp,message_counts ok held]
  simp only [chunkFree,pinIDs,List.map_nil,List.nil_append,MessagePins.counts,ChunkLoans.inventory,Int.toNat_natCast,input]
  cases s.settled <;> cases old : s.custody.fields .input <;>
    cases (before ++ after).flatMap MessagePins.Taken.blocks <;> simp [refund_fields,input,old]

def CallerOwned (r : Record) : Prop := r.phase = .draft ∨ r.phase = .sealed

def sealRecord (s : State) (i length : Nat) : State :=
  let r := s.record i
  {s with record := change s.record i {r with phase := .sealed, cursor := {r.cursor with length := length}}}

theorem seal_accounted (ok : Accounted o s) (draft : (s.record i).phase = .draft) (length : Nat) :
    Accounted o (sealRecord s i length) := by
  refine {ok with outputs := ?_, empty := ?_}
  · intro j active
    by_cases eq : j = i
    · subst j
      simpa [sealRecord,change] using ok.outputs i (by simp [draft])
    · simpa [sealRecord,change,eq] using ok.outputs j (by simpa [sealRecord,change,eq] using active)
  · intro j released
    apply ok.empty
    by_cases eq : j = i
    · subst j
      exact .inr (.inr (by simpa [sealRecord,change] using released))
    · simpa [sealRecord,change,eq] using released

/-- Changing other ticket fields on the shared ledger leaves the resident's
    records, input loans and taken messages accounted for. -/
theorem Accounted.withCustody (ok : Accounted o s) (stable : Stable w)
    (outputs : ∀ i, w.fields (.output i) = s.custody.fields (.output i))
    (loans : ∀ i, w.fields (.chunkLoan i) = s.custody.fields (.chunkLoan i))
    (messages : ∀ i, w.fields (.message i) = s.custody.fields (.message i)) :
    Accounted o {s with custody := w} where
  heap := stable
  outputs := by simpa only [outputs] using ok.outputs
  inputs := by simpa only [loans] using ok.inputs
  taken := by simpa only [messages] using ok.taken
  messageFields := by simpa only [messages] using ok.messageFields
  unique := ok.unique
  counts := ok.counts
  slots := ok.slots
  mode := ok.mode
  arena := ok.arena
  empty := ok.empty

theorem caller_accounted (call : CallerClaims.Call s.custody op result w) (ok : Accounted o s) :
    Accounted o {s with custody := w} :=
  ok.withCustody (call.stable ok.heap) (fun i => call.field (f := .output i) (by simp))
    (fun i => call.field (f := .chunkLoan i) (by simp)) (fun i => call.field (f := .message i) (by simp))

/-- A callback can commit a borrowed draft, return resident capabilities or
    use a caller-owned reservation. A refused call can leave the heap unchanged. -/
inductive Calls (p : Program) (o : Owner) : State → State → Prop where
  | done (s) : Calls p o s s
  | policy (call : CallerClaims.Call s.custody op result w) :
      Calls p o {s with custody := w} t → Calls p o s t
  | receipt (h : Handle) (issued : h.provider = some o.provider → h.endpoint = o.endpoint → h.slot < o.records) :
      Calls p o (returnReceipt p o s h) t → Calls p o s t
  | loan (held : s.loans = before ++ l :: after) :
      Calls p o (returnLoan s l (before ++ after)) t → Calls p o s t
  | message (h : Handle) : Calls p o (tryMessage o s h).2 t → Calls p o s t
  | commit (draft : (s.record i).phase = .draft) (length : Nat) :
      Calls p o (sealRecord s i length) t → Calls p o s t
  | discard (h : Handle) (inside : h.slot < o.records)
      (issued : h = handle o h.slot (s.record h.slot).generation) (owned : CallerOwned (s.record h.slot)) :
      Calls p o (returnOutput s h.slot) t → Calls p o s t

theorem Calls.accounted (calls : Calls p o s t) (ok : Accounted o s) : Accounted o t := by
  induction calls with
  | done => exact ok
  | policy call _ ih => exact ih (caller_accounted call ok)
  | receipt h _ _ ih =>
    apply ih
    unfold returnReceipt
    split <;> first | exact returnOutput_accounted ok _ | exact ok
  | loan held _ ih => exact ih (returnLoan_accounted ok held)
  | @message a _ h _ ih =>
    rcases tryMessage_cases o a h with refused | ⟨_,_,_,held,_,result⟩
    · rw [refused] at ih; exact ih ok
    · rw [result] at ih; exact ih (returnTaken_accounted ok held)
  | discard _ _ _ _ _ ih => exact ih (returnOutput_accounted ok _)
  | commit draft length _ ih => exact ih (seal_accounted ok draft length)

/-- Lift each grant and its matching return into the same heap as the resident.
    The caller can use the same storage name on the next round. -/
theorem caller_rounds (p : Program) (o : Owner)
    (run : Lifetime.Rounds Lifetime.checked gate cap cls ledger requests finalLedger) :
    ∀ (s : State), s.custody.ledger = ledger → Stable s.custody → s.custody.fields (.caller name) = none →
      ∃ w, w.ledger = finalLedger ∧ w.fields = s.custody.fields ∧ Calls p o s {s with custody := w} := by
  induction run with
  | nil =>
    intro s base _ _
    exact ⟨s.custody,base,rfl,.done _⟩
  | @cons amount ledger ep t live back xs z _ grant give _ ih =>
    intro s base ok empty
    subst ledger
    cases head : s.custody.ledger.head cls with
    | negSucc n => simp [Lifetime.execute,head] at grant
    | ofNat i =>
      rw [Lifetime.execute_head head] at grant
      split at grant
      · simp at grant
      next fresh =>
        cases grant
        let b : Binding := ⟨issuedTicket s.custody.ledger i,ep,amount,cls⟩
        let booked := attach s.custody (.caller name) i ep amount cls
        let repaid := detach booked (.caller name) b
        have first : CallerClaims.Call s.custody (.reserve cls ep amount) (some (.issued b.ticket)) booked :=
          .grant name empty head fresh
        have stored : booked.fields (.caller name) = some b := by simp [booked,attach,b,change]
        have last : CallerClaims.Call booked (.give b.ticket) (some (.returned b.ticket)) repaid := .give name stored
        have paid := first.stable ok
        have physical := last.physical paid.toConsistent
        change Lifetime.execute Lifetime.checked (book s.custody.ledger i ep amount) (.give b.ticket) =
          some (.returned b.ticket,repaid.ledger) at physical
        rw [physical] at give
        cases give
        have fields : repaid.fields = s.custody.fields := by
          funext f
          by_cases eq : f = .caller name <;> simp [repaid,booked,detach,attach,change,eq,empty]
        obtain ⟨w,final,rest,tail⟩ := ih {s with custody := repaid} rfl (last.stable paid) (fields ▸ empty)
        exact ⟨w,final,rest.trans fields,.policy first (.policy last tail)⟩

/-- Realize any chosen subset of issued message slots by calls with their
    original handles. Slots in the scanned prefix have already been kept. -/
private theorem select_suffix (p : Program) (r : Nat → Bool) (xs : List MessagePins.Taken)
    (before : List MessagePins.Taken) (ok : Accounted o s) (split : s.messages = before ++ xs) :
    ∃ t, Calls p o s t ∧ t.messages = before ++ MessagePins.remaining r xs ∧ t.loans = s.loans := by
  induction xs generalizing before s with
  | nil => exact ⟨s,.done _,by simpa [MessagePins.remaining] using split,rfl⟩
  | cons m ms ih =>
    cases choice : r m.slot with
    | true =>
      let next := returnTaken s m (before ++ ms)
      obtain ⟨t,tail,rest,loans⟩ := ih before (returnTaken_accounted ok split) rfl
      have selected := tryMessage_issued ok split
      exact ⟨t,.message (handle o m.slot m.generation) (by rw [selected]; exact tail),
        by simpa [MessagePins.remaining,choice] using rest,loans⟩
    | false =>
      obtain ⟨t,tail,rest,loans⟩ := ih (before ++ [m]) ok (by simpa using split)
      exact ⟨t,tail,by simpa [MessagePins.remaining,choice] using rest,loans⟩

theorem selectable_returns (p : Program) (ok : Accounted o s) (r : Nat → Bool) :
    ∃ t, Calls p o s t ∧ Accounted o t ∧ t.messages = MessagePins.remaining r s.messages ∧
      t.pins = MessagePins.counts (pinIDs s.loans (MessagePins.remaining r s.messages)) := by
  obtain ⟨t,calls,rest,loans⟩ := select_suffix p r s.messages [] ok rfl
  have after := calls.accounted ok
  exact ⟨t,calls,after,rest,by simpa [rest,loans] using after.counts⟩

theorem receipt_backing (cert : Certified p) (o : Owner) (s : State) (h : Handle) :
    (returnReceipt p o s h).backing = s.backing := by
  unfold returnReceipt
  split
  · rename_i yes
    have gate := (Bool.and_eq_true_iff.mp yes).2
    rw [cert] at gate
    have released : (s.record h.slot).result.released = true := by
      cases value : (s.record h.slot).result.released <;>
        cases phase : (s.record h.slot).phase <;> simp_all [contract]
    simp [returnOutput,released]
  · rfl

def HiddenDiscards (keep : Nat → Bool) (s : State) : Prop :=
  ∀ i, CallerOwned (s.record i) → (s.backing.held i).filter keep = []

private theorem return_hidden (hidden : HiddenDiscards keep s) (ok : Accounted o s) (i : Nat) :
    HiddenDiscards keep (returnOutput s i) := by
  intro j owned
  by_cases eq : j = i
  · simp [CallerOwned,returnOutput,change,eq,vacateRecord] at owned
  · rw [returned_backing ok,OutputBacking.Arena.release,OutputBacking.other_slot _ eq]
    exact hidden j (by simpa [returnOutput,change,eq] using owned)

theorem Calls.backing (calls : Calls p o s t) (cert : Certified p) (ok : Accounted o s)
    (hidden : HiddenDiscards keep s) :
    HiddenDiscards keep t ∧ t.backing.restrict keep = s.backing.restrict keep := by
  induction calls with
  | done => exact ⟨hidden,rfl⟩
  | policy call _ ih => exact ih (caller_accounted call ok) hidden
  | @receipt a b h _ _ ih =>
    obtain ⟨after,blocks⟩ := ih (by unfold returnReceipt; split <;> first | exact returnOutput_accounted ok _ | exact ok)
      (by unfold returnReceipt; split <;> first | exact return_hidden hidden ok _ | exact hidden)
    exact ⟨after,blocks.trans (congrArg (fun arena => arena.restrict keep) (receipt_backing cert o a h))⟩
  | loan held _ ih => exact ih (returnLoan_accounted ok held) hidden
  | @message a _ h _ ih =>
    rcases tryMessage_cases o a h with refused | ⟨_,_,_,held,_,result⟩
    · rw [refused] at ih; exact ih ok hidden
    · rw [result] at ih; exact ih (returnTaken_accounted ok held) hidden
  | @discard a b h _ _ owned _ ih =>
    obtain ⟨after,blocks⟩ := ih (returnOutput_accounted ok _) (return_hidden hidden ok _)
    rw [returned_backing ok,OutputBacking.restrict_release] at blocks
    have empty := (OutputBacking.restrict_held a.backing h.slot keep).trans (hidden h.slot owned)
    exact ⟨after,blocks.trans (OutputBacking.release_empty _ empty)⟩
  | @commit a i _ draft length _ ih =>
    apply ih (seal_accounted ok draft length)
    intro j owned
    by_cases same : j = i
    · subst j
      exact hidden i (Or.inl draft)
    · exact hidden j (by simpa [sealRecord,change,same] using owned)

/-- With every issued caller-owned handle available, these are exactly the
    block observations that every terminating return history preserves. -/
theorem callbacks_agree_iff (ok : Accounted o s) (cert : Certified p) (keep : Nat → Bool) :
    (∀ t, Calls p o s t → t.backing.restrict keep = s.backing.restrict keep) ↔ HiddenDiscards keep s := by
  constructor
  · intro stable i owned
    by_cases inside : i < o.records
    · let h := handle o i (s.record i).generation
      have call : Calls p o s (returnOutput s i) := .discard h inside rfl owned (.done _)
      have same := congrArg OutputBacking.Arena.free (stable _ call)
      rw [returned_backing ok] at same
      exact (OutputBacking.visible_release_iff _ _ _).mp same
    · have outside : s.backing.records.length ≤ i := by rw [ok.arena.record_count]; omega
      simp [OutputBacking.Arena.held,List.getElem?_eq_none outside]
  · intro hidden t calls
    exact (calls.backing cert ok hidden).2

/-- The exact record and its binding remain readable for every queued sibling. -/
def Preserves (s t : State) (i : Nat) : Prop :=
  t.record i = s.record i ∧ t.custody.fields (.output i) = s.custody.fields (.output i)

/-- Returning ownership can vacate an output record. Only send admission
    can introduce a queued record. -/
theorem Calls.was_queued (calls : Calls p o s t) (queued : (t.record i).phase = .queued) :
    (s.record i).phase = .queued := by
  have returned (w : State) (j : Nat) (h : ((returnOutput w j).record i).phase = .queued) :
      (w.record i).phase = .queued := by
    by_cases same : i = j <;> simp_all [returnOutput,change,vacateRecord]
  induction calls with
  | done => exact queued
  | policy _ _ ih => exact ih queued
  | receipt h _ _ ih =>
    have pending := ih queued
    unfold returnReceipt at pending
    split at pending
    · exact returned _ _ pending
    · exact pending
  | loan _ _ ih => exact ih queued
  | @message a _ h _ ih =>
    rcases tryMessage_cases o a h with refused | ⟨_,_,_,_,_,result⟩
    · rw [refused] at ih; exact ih queued
    · rw [result] at ih; exact ih queued
  | discard _ _ _ _ _ ih => exact returned _ _ (ih queued)
  | @commit _ j _ _ length _ ih =>
    have was := ih queued
    by_cases eq : i = j <;> simp_all [sealRecord,change]

/-- Any record still queued after caller returns kept its ordered list of blocks. -/
theorem Calls.queued_blocks (calls : Calls p o s t) (live : (t.record i).phase = .queued) :
    t.backing.held i = s.backing.held i := by
  have returned (w : State) (j : Nat) (stays : ((returnOutput w j).record i).phase = .queued) :
      (returnOutput w j).backing.held i = w.backing.held i := by
    have away : i ≠ j := fun eq => by simp [returnOutput,change,eq,vacateRecord] at stays
    unfold returnOutput
    split <;> first | rfl | exact OutputBacking.other_slot _ away
  induction calls with
  | done => rfl
  | policy _ _ ih => exact ih live
  | receipt h _ tail ih =>
    apply (ih live).trans
    have stays := tail.was_queued live
    unfold returnReceipt at stays ⊢
    split
    next yes => exact returned _ _ (by simpa only [ite_eq_left yes] using stays)
    next => rfl
  | loan _ _ ih => exact ih live
  | @message a _ h tail ih =>
    apply (ih live).trans
    rcases tryMessage_cases o a h with refused | ⟨_,_,_,_,_,accepted⟩
    · rw [refused]
    · rw [accepted]; rfl
  | discard _ _ _ _ tail ih => exact (ih live).trans (returned _ _ (tail.was_queued live))
  | commit _ _ _ ih => exact ih live

theorem Calls.queued (calls : Calls p o s t) (cert : Certified p)
    (pending : (s.record i).phase = .queued) : Preserves s t i := by
  induction calls with
  | done => exact ⟨rfl,rfl⟩
  | policy call _ ih =>
    obtain ⟨node,field⟩ := ih pending
    exact ⟨node,field.trans (call.field (by simp))⟩
  | @receipt a b h issued tail ih =>
    have same : Preserves a (returnReceipt p o a h) i := by
      by_cases eq : h.slot = i
      · have blocked := cert .queued (a.record i).result.done (a.record i).result.released
        simp [Preserves,returnReceipt,reclaimable,eq,pending,blocked,contract]
      · unfold returnReceipt
        split <;> simp [Preserves,returnOutput,change,refund_fields,Ne.symm eq]
    obtain ⟨node,field⟩ := ih (by rw [same.1]; exact pending)
    exact ⟨node.trans same.1,field.trans same.2⟩
  | loan held _ ih =>
    obtain ⟨node,field⟩ := ih pending
    exact ⟨node,by simpa [returnLoan,refund_fields,backing_other] using field⟩
  | @message a _ h _ ih =>
    rcases tryMessage_cases o a h with refused | ⟨_,_,_,_,_,result⟩
    · rw [refused] at ih; exact ih pending
    · rw [result] at ih
      obtain ⟨node,field⟩ := ih pending
      exact ⟨node,by simpa [returnTaken,message_preserves_output] using field⟩
  | @discard a b h _ _ owned _ ih =>
    have other : i ≠ h.slot := by
      rintro rfl
      simp [CallerOwned,pending] at owned
    obtain ⟨node,field⟩ := ih (by simpa [returnOutput,change,other] using pending)
    exact ⟨by simpa [returnOutput,change,other] using node,
      by simpa [returnOutput,refund_fields,other] using field⟩
  | @commit a j _ draft length _ ih =>
    have other : i ≠ j := fun eq => by simp [eq,draft] at pending
    obtain ⟨node,field⟩ := ih (by simpa [sealRecord,change,other] using pending)
    exact ⟨by simpa [sealRecord,change,other] using node,field⟩

structure Entry where
  slot : Nat
  generation : UInt64
  binding : Binding

def first : List Entry → Int
  | [] => -1
  | x :: _ => x.slot

inductive Queue (bound : Nat) (s : State) : List Entry → Prop where
  | nil : Queue bound s []
  | cons (inside : x.slot < bound) (phase : (s.record x.slot).phase = .queued)
      (generation : (s.record x.slot).generation = x.generation)
      (successor : (s.record x.slot).next = first xs)
      (field : s.custody.fields (.output x.slot) = some x.binding)
      (charge : (s.record x.slot).charge = x.binding.ticket)
      (distinct : ∀ y ∈ xs, y.slot ≠ x.slot)
      (tail : Queue bound s xs) : Queue bound s (x :: xs)

theorem Queue.phase (q : Queue bound s xs) (mem : x ∈ xs) : (s.record x.slot).phase = .queued := by
  induction q with
  | nil => simp at mem
  | cons _ phase _ _ _ _ _ _ ih =>
    rcases List.mem_cons.mp mem with rfl | rest
    · exact phase
    · exact ih rest

theorem Queue.distinct_slots (q : Queue bound s xs) : (xs.map Entry.slot).Nodup := by
  induction q with
  | nil => simp
  | cons _ _ _ _ _ _ distinct _ ih =>
    refine List.nodup_cons.mpr ⟨?_,ih⟩
    intro present
    obtain ⟨y,hy,eq⟩ := List.mem_map.mp present
    exact distinct y hy eq

theorem Queue.transport (q : Queue bound s xs) (keep : ∀ x ∈ xs, Preserves s t x.slot) : Queue bound t xs := by
  induction q with
  | nil => exact .nil
  | cons inside phase gen next bind charge disjoint tail ih =>
    obtain ⟨rec,field⟩ := keep _ List.mem_cons_self
    exact .cons inside (rec.symm ▸ phase) (rec.symm ▸ gen) (rec.symm ▸ next) (field.trans bind) (rec.symm ▸ charge)
      disjoint (ih (fun y hy => keep y (List.mem_cons_of_mem _ hy)))

def publish (s : State) (i : Nat) (closed : Nat) (written : Int) : State :=
  let r := s.record i
  let visible := {r with phase := .receipt, next := -1, result := ⟨true,true,written,some closed⟩}
  {s with record := change s.record i visible, backing := s.backing.release i}

/-- Releasing a queue head returns its blocks while its receipt still owns the ticket. -/
theorem released_accounted (ok : Accounted o s) (live : (s.record i).phase = .queued) (host : Bool)
    {result : SendResult} (released : result.released = true) :
    Accounted o {s with
      record := change s.record i {s.record i with phase := .receipt, next := -1, host, result}
      backing := s.backing.release i} := by
  refine {ok with outputs := ?_, arena := .release ok.arena i, empty := ?_}
  · intro j active
    by_cases eq : j = i
    · subst j
      obtain ⟨b,field,ticket,ep,cls,_⟩ := ok.outputs i (by simp [live])
      exact ⟨b,field,by simpa [change] using ticket,ep,cls,by simp [change,released]⟩
    · simpa [change,eq,OutputBacking.Arena.release,OutputBacking.other_slot _ eq] using
        ok.outputs j (by simpa [change,eq] using active)
  · intro j done
    by_cases eq : j = i
    · simp [eq]
    · simpa [OutputBacking.Arena.release,OutputBacking.other_slot _ eq] using
        ok.empty j (by simpa [change,eq] using done)

theorem publish_accounted (ok : Accounted o s) (live : (s.record i).phase = .queued) :
    Accounted o (publish s i closed written) :=
  released_accounted ok live _ rfl

theorem publish_hidden (hidden : HiddenDiscards keep s) (slot : Nat) :
    HiddenDiscards keep (publish s slot closed written) := by
  intro j owned
  by_cases eq : j = slot
  · simp [CallerOwned,publish,change,eq] at owned
  · simpa [publish,OutputBacking.Arena.release,OutputBacking.other_slot _ eq] using
      hidden j (by simpa [publish,change,eq] using owned)

/-- Mark the original free and queued blocks, including a host-owned head. -/
def marked (o : Owner) (s : State) (b : Nat) :=
  s.backing.free.contains b || (List.range o.records).any fun i =>
    (s.record i).phase == .queued && (s.backing.held i).contains b

theorem marked_hidden (ok : Accounted o s) : HiddenDiscards (marked o s) s := by
  intro i owned
  apply List.filter_eq_nil_iff.mpr
  intro b held present
  simp [marked] at present
  rcases present with free | ⟨j,_,queued,block⟩
  · exact OutputBacking.free_separate ok.arena.partition free held rfl
  · have other : i ≠ j := by rintro rfl; simp [CallerOwned,queued] at owned
    exact OutputBacking.distinct_records ok.arena.partition other block held rfl

theorem marked_maximal (ok : Accounted o s) (within : b < o.outputBlocks) :
    marked o s b = true ↔ ∀ i, CallerOwned (s.record i) → b ∉ s.backing.held i := by
  constructor
  · intro mark i owned held
    exact (List.filter_eq_nil_iff.mp (marked_hidden ok i owned)) b held mark
  · intro apart
    have here := ok.arena.partition.mem_iff.mpr (List.mem_range.mpr within)
    obtain free | held := List.mem_append.mp here
    · simp [marked,free]
    obtain ⟨ids,member,block⟩ := List.mem_flatten.mp held
    obtain ⟨i,inside,eq⟩ := List.mem_iff_getElem.mp member
    have stored : b ∈ s.backing.held i := by simpa [OutputBacking.Arena.held,List.getElem?_eq_getElem inside,eq] using block
    have queued : (s.record i).phase = .queued := by
      cases phase : (s.record i).phase with
      | draft => exact False.elim (apart i (Or.inl phase) stored)
      | sealed => exact False.elim (apart i (Or.inr phase) stored)
      | queued => rfl
      | vacant => simp [ok.empty i (Or.inl phase)] at stored
      | receipt => simp [ok.empty i (Or.inr (Or.inl phase))] at stored
    simp only [marked,Bool.or_eq_true,List.contains_iff_mem,List.any_eq_true,List.mem_range,Bool.and_eq_true,beq_iff_eq]
    exact Or.inr ⟨i,ok.arena.record_count ▸ inside,queued,stored⟩

/-- Over the provisioned IDs the free and queued blocks form the greatest
    subset on which the ordered arena is invariant under every allowed callback. -/
theorem maximal_observation (ok : Accounted o s) (cert : Certified p) (keep : Nat → Bool) :
    (∀ t, Calls p o s t → t.backing.restrict keep = s.backing.restrict keep) ↔
      ∀ b < o.outputBlocks, keep b = true → marked o s b = true := by
  rw [callbacks_agree_iff ok cert]
  constructor
  · intro hidden b within see
    apply (marked_maximal ok within).mpr
    intro i owned held
    exact (List.filter_eq_nil_iff.mp (hidden i owned)) b held see
  · intro subset i owned
    apply List.filter_eq_nil_iff.mpr
    intro b held see
    have within := OutputBacking.held_bound ok.arena.partition held
    exact (marked_maximal ok within).mp (subset b within see) i owned held

def releaseQueue (a : OutputBacking.Arena) (xs : List Entry) :=
  xs.foldl (fun pool x => pool.release x.slot) a

theorem releaseQueue_other (a : OutputBacking.Arena) (xs : List Entry) (away : ∀ x ∈ xs, i ≠ x.slot) :
    (releaseQueue a xs).held i = a.held i := by
  induction xs generalizing a with
  | nil => rfl
  | cons x xs ih =>
    exact (ih (a.release x.slot) (fun y hy => away y (List.mem_cons_of_mem _ hy))).trans
      (OutputBacking.other_slot _ (away x List.mem_cons_self))

structure Cursor where
  advance : Int → Int → Int
  notifySlot : Nat → Nat

structure Result (α : Type) where
  client : α
  state : State
  cursor : Int
  notices : List Handle

/-- Fuel bounds inspection of arbitrary heaps. The traversal theorem shows
    the negative end marker is already reached at the length of a real suffix. -/
def drain (cursor : Cursor) (o : Owner) (observe : Handle → α → State → α × State)
    (closed : Nat) (written : Nat → Int) : Nat → Int → α → State → Result α
  | 0, k, client, s => ⟨client,s,k,[]⟩
  | _+1, .negSucc k, client, s => ⟨client,s,.negSucc k,[]⟩
  | fuel+1, .ofNat i, client, s =>
    let saved := (s.record i).next
    let visible := publish s i closed (written i)
    let h := handle o (cursor.notifySlot i) (visible.record i).generation
    let (client',after) := observe h client visible
    let rest := drain cursor o observe closed written fuel (cursor.advance saved (after.record i).next) client' after
    {rest with notices := h :: rest.notices}

theorem drain_with_frame {observe : Handle → α → State → α × State}
    (q : Queue o.records s xs) (ok : Accounted o s) (cert : Certified p)
    (hidden : HiddenDiscards keep s)
    (advance : ∀ saved current, cursor.advance saved current = saved)
    (notify : ∀ i, cursor.notifySlot i = i)
    (legal : ∀ h client w, Accounted o w → Calls p o w (observe h client w).2)
    (closed : Nat) (written : Nat → Int) (client : α) :
    let result := drain cursor o observe closed written xs.length (first xs) client s
    result.cursor = -1 ∧ result.notices = xs.map (fun x => handle o x.slot x.generation) ∧
      Accounted o result.state ∧ result.state.backing.restrict keep = releaseQueue (s.backing.restrict keep) xs ∧
      HiddenDiscards keep result.state ∧ (∀ i, (s.record i).phase = .queued →
        (∀ y ∈ xs, i ≠ y.slot) → Preserves s result.state i ∧ result.state.backing.held i = s.backing.held i) := by
  induction xs generalizing s client with
  | nil => exact ⟨rfl,rfl,ok,rfl,hidden,fun _ _ _ => ⟨⟨rfl,rfl⟩,rfl⟩⟩
  | cons x xs ih =>
    cases q with
    | cons inside phase gen next field charge different tail =>
      let visible := publish s x.slot closed (written x.slot)
      let h := handle o x.slot x.generation
      have published : ((publish s x.slot closed (written x.slot)).record x.slot).generation = x.generation := by
        simpa [publish,change] using gen
      have rest : Queue o.records visible xs := tail.transport (by
        intro y hy
        exact ⟨change_other _ _ _ _ (different y hy),rfl⟩)
      have valid := publish_accounted (closed := closed) (written := written x.slot) ok phase
      have calls := legal h client visible valid
      have remaining := rest.transport (fun y hy => calls.queued cert (rest.phase hy))
      obtain ⟨stillHidden,stable⟩ := calls.backing cert valid (publish_hidden hidden _)
      obtain ⟨endOf,trace,account,blocks,hiddenEnd,frame⟩ := ih remaining (calls.accounted valid) stillHidden
        (observe h client visible).1
      simp only [List.length_cons,first,drain,published,advance,next,notify,List.map_cons,List.cons.injEq,true_and]
      refine ⟨endOf,trace,account,blocks.trans (congrArg (fun a => releaseQueue a xs)
        (stable.trans (OutputBacking.restrict_release s.backing x.slot keep))),hiddenEnd,?_⟩
      intro i pending away
      have prior : Preserves s visible i := ⟨change_other _ _ _ _ (away x List.mem_cons_self),rfl⟩
      have held := calls.queued cert (i := i) (prior.1 ▸ pending)
      have kept := frame i (held.1 ▸ prior.1 ▸ pending) (fun y hy => away y (List.mem_cons_of_mem _ hy))
      exact ⟨⟨kept.1.1.trans (held.1.trans prior.1),kept.1.2.trans (held.2.trans prior.2)⟩,
        kept.2.trans ((calls.queued_blocks (held.1 ▸ prior.1 ▸ pending)).trans
          (OutputBacking.other_slot _ (away x List.mem_cons_self)))⟩

theorem drain_all {observe : Handle → α → State → α × State}
    (q : Queue o.records s xs) (ok : Accounted o s) (cert : Certified p)
    (hidden : HiddenDiscards keep s)
    (advance : ∀ saved current, cursor.advance saved current = saved)
    (notify : ∀ i, cursor.notifySlot i = i)
    (legal : ∀ h client w, Accounted o w → Calls p o w (observe h client w).2)
    (closed : Nat) (written : Nat → Int) (client : α) :
    let result := drain cursor o observe closed written xs.length (first xs) client s
    result.cursor = -1 ∧ result.notices = xs.map (fun x => handle o x.slot x.generation) ∧
      Accounted o result.state ∧ result.state.backing.restrict keep = releaseQueue (s.backing.restrict keep) xs := by
  obtain ⟨endOf,trace,account,blocks,_⟩ := drain_with_frame q ok cert hidden advance notify legal closed written client
  exact ⟨endOf,trace,account,blocks⟩

end Urex.Retirement
