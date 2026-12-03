/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.SendQueue

namespace Urex.HostQueue
open Receipt Receipt.Custody Retirement
open Receipt.Ledger (change)

/-- Detach the host-owned head from the unsent suffix. The stop decision
    fixes its error and observed progress. Its ticket and blocks stay held. -/
def hold (s : State) (slot closed : Nat) (written : Int) : State :=
  let r := s.record slot
  let result := {r.result with done := true, error := some closed, written := written}
  {s with record := change s.record slot {r with next := -1, result := result}}

theorem hold_accounted (ok : Accounted o s) (i closed : Nat) (n : Int) : Accounted o (hold s i closed n) := by
  refine {ok with outputs := ?_, empty := ?_}
  · intro j active
    by_cases eq : j = i <;> simpa [hold,change,eq] using ok.outputs j (by simpa [hold,change,eq] using active)
  · intro j empty
    by_cases eq : j = i <;> exact ok.empty j (by simpa [hold,change,eq] using empty)

theorem hold_hidden (hidden : HiddenDiscards keep s) : HiddenDiscards keep (hold s i closed n) := by
  intro j owned
  by_cases eq : j = i <;> exact hidden j (by simpa [hold,change,eq,CallerOwned] using owned)

abbrev Observer (α : Type) := Handle → α → State → α × State

/-- The successor is saved before the head's link is cleared. Re-entering
    stop after the first decision suppresses a second logical notification. -/
def stop (cursor : Cursor) (o : Owner) (observe : Observer α) (closed : Nat) (written : Nat → Int)
    (fuel i : Nat) (client : α) (s : State) (firstNotice : Bool → Bool := Bool.not)
    (savedLink : Int → Int := id) : Result α :=
  let r := s.record i
  let marked := hold s i closed (written i)
  let receipt := handle o i (marked.record i).generation
  let notify := firstNotice r.result.done
  let (client',after) := if notify then observe receipt client marked else (client,marked)
  let suffix := drain cursor o observe closed written fuel (savedLink r.next) client' after
  {suffix with notices := (if notify then [receipt] else []) ++ suffix.notices}

theorem stop_cut {observe : Observer α} {cursor : Cursor}
    (history : SendQueue.History o.records ends s (x :: xs)) (ok : Accounted o s)
    (cert : Certified p) (hidden : HiddenDiscards keep s) (firstStop : (s.record x.slot).result.done = false)
    (advance : ∀ saved current, cursor.advance saved current = saved) (notify : ∀ i, cursor.notifySlot i = i)
    (legal : ∀ h client w, Accounted o w → Calls p o w (observe h client w).2)
    (closed : Nat) (written : Nat → Int) (client : α) :
    let result := stop cursor o observe closed written xs.length ends.head.toNat client s
    result.cursor = -1 ∧ result.notices = (x :: xs).map (fun y => handle o y.slot y.generation) ∧
      Accounted o result.state ∧ result.state.backing.restrict keep = releaseQueue (s.backing.restrict keep) xs ∧
      HiddenDiscards keep result.state ∧ Preserves (hold s x.slot closed (written x.slot)) result.state x.slot ∧
      result.state.backing.held x.slot = s.backing.held x.slot := by
  have repr := history.represents
  have head : ends.head = (x.slot : Int) := repr.head
  cases repr.chain with
  | cons _ phase gen link field charge different tail =>
    let held := hold s x.slot closed (written x.slot)
    let h := handle o x.slot x.generation
    have live : (held.record x.slot).phase = .queued := by simpa [held,hold,change] using phase
    have generation : (held.record x.slot).generation = x.generation := by simpa [held,hold,change] using gen
    have valid := hold_accounted ok x.slot closed (written x.slot)
    have calls := legal h client held valid
    have fixed := calls.queued cert live
    have suffix : Queue o.records held xs := tail.transport (by
      intro y hy
      exact ⟨by simp [held,hold,change,different y hy], rfl⟩)
    have queued := suffix.transport (fun y hy => calls.queued cert (suffix.phase hy))
    obtain ⟨stillHidden,sameArena⟩ := calls.backing cert valid (hold_hidden hidden)
    obtain ⟨endOf,notices,account,arena,hiddenEnd,frame⟩ :=
      drain_with_frame queued (calls.accounted valid) cert stillHidden advance notify legal closed written (observe h client held).1
    have headKept := frame x.slot (fixed.1 ▸ live) (fun y hy => (different y hy).symm)
    simp only [stop,head,Int.toNat_natCast,firstStop,Bool.not_false,ite_true,link,
      show ((hold s x.slot closed (written x.slot)).record x.slot).generation = x.generation from generation,
      List.singleton_append,List.map_cons,List.cons.injEq,true_and]
    exact ⟨endOf,notices,account,arena.trans (congrArg (fun a => releaseQueue a xs) sameArena),hiddenEnd,
      ⟨headKept.1.1.trans fixed.1,headKept.1.2.trans fixed.2⟩,
      headKept.2.trans (calls.queued_blocks (fixed.1 ▸ live))⟩

theorem repeat_has_no_notices (done : (s.record i).result.done = true) (endLink : (s.record i).next = -1)
    (cursor : Cursor) (o : Owner) (observe : Observer α) (closed : Nat) (written : Nat → Int) (client : α) (fuel : Nat) :
    (stop cursor o observe closed written fuel i client s).notices = [] := by
  simp only [stop,done,endLink,Bool.not_true,Bool.false_eq_true,ite_false,List.nil_append]
  cases fuel <;> rfl

/-- At the matching target, written payload can advance past its value at
    stop. Publication and release precede the second callback on this head. -/
def settle (o : Owner) (observe : Observer α) (closed i header offset : Nat) (reply : Framed.Reply)
    (stopped : Result α) : Result α :=
  let n := (Int.ofNat (offset + Framed.countBytes reply - header))
  let ready := publish (markHost stopped.state i false) i closed n
  let h := handle o i (ready.record i).generation
  let (client,after) := observe h stopped.client ready
  {stopped with client, state := after, notices := stopped.notices ++ [h]}

/-- The same receipt is blocked while the target owns the head. Returning it
    at publication spends the original reservation and a second debit fails. -/
def ReturnCuts (p : Program) (o : Owner) (x : Entry) (pending ready : State) : Prop :=
  let h := handle o x.slot x.generation
  let after := returnReceipt p o ready h
  reclaimable p o h pending = false ∧ reclaimable p o h ready = true ∧
    Ledger.returnTicket .subtract ready.custody.ledger x.binding.ticket = some after.custody.ledger ∧
    Ledger.returnTicket .subtract after.custody.ledger x.binding.ticket = none

theorem return_cuts (ok : Accounted o s) (cert : Certified p) (x : Entry)
    (live : (s.record x.slot).phase = .queued) (gen : (s.record x.slot).generation = x.generation)
    (paid : (s.record x.slot).charge = x.binding.ticket) (closed : Nat) (written : Int) :
    ReturnCuts p o x s (publish s x.slot closed written) := by
  let ready := publish s x.slot closed written
  let h := handle o x.slot x.generation
  have granted := cert .receipt true true
  have waiting := cert .queued (s.record x.slot).result.done (s.record x.slot).result.released
  have eligible : reclaimable p o h ready = true := by simp [reclaimable,ready,h,handle,publish,change,gen,granted,contract]
  have debit := receipt_debit (publish_accounted (closed := closed) (written := written) ok live) cert eligible
  have original : ((publish s x.slot closed written).record h.slot).charge = x.binding.ticket := by
    simpa [h,handle,publish,change] using paid
  refine ⟨by simp [reclaimable,handle,live,waiting,contract],eligible,?_⟩
  simpa only [original] using debit

theorem settle_cut {observe : Observer α} {stopped : Result α} {x : Entry}
    (ok : Accounted o stopped.state) (cert : Certified p)
    (live : (stopped.state.record x.slot).phase = .queued) (gen : (stopped.state.record x.slot).generation = x.generation)
    (hidden : HiddenDiscards keep stopped.state)
    (legal : ∀ h client w, Accounted o w → Calls p o w (observe h client w).2)
    (closed header offset : Nat) (reply : Framed.Reply) :
    let result := settle o observe closed x.slot header offset reply stopped
    result.notices = stopped.notices ++ [handle o x.slot x.generation] ∧ Accounted o result.state ∧
      result.state.backing.restrict keep = (stopped.state.backing.restrict keep).release x.slot := by
  let n : Int := Int.ofNat (offset + Framed.countBytes reply - header)
  let ready := publish (markHost stopped.state x.slot false) x.slot closed n
  let h := handle o x.slot x.generation
  have id : (ready.record x.slot).generation = x.generation := by simpa [ready,publish,markHost,change] using gen
  have valid := publish_accounted (closed := closed) (written := n) (markHost_accounted ok x.slot false) live
  have calls := legal h stopped.client ready valid
  have stillHidden : HiddenDiscards keep (markHost stopped.state x.slot false) := hidden
  have same := (calls.backing cert valid (publish_hidden stillHidden x.slot)).2
  change stopped.notices ++ [handle o x.slot (ready.record x.slot).generation] = _ ∧
    Accounted o (observe (handle o x.slot (ready.record x.slot).generation) stopped.client ready).2 ∧
    (observe (handle o x.slot (ready.record x.slot).generation) stopped.client ready).2.backing.restrict keep = _
  rw [id]
  exact ⟨rfl,calls.accounted valid,same.trans (OutputBacking.restrict_release _ _ _)⟩

/-- The same queued incarnation and original reservation survive the entire
    suffix traversal while the target is outstanding. Its later callback
    sees the fixed error, final payload count and released backing. -/
theorem history_cuts {observe : Observer α} {cursor : Cursor}
    (history : SendQueue.History o.records ends s (x :: xs)) (ok : Accounted o s)
    (cert : Certified p) (hidden : HiddenDiscards keep s)
    (fresh : (s.record x.slot).result.done = false) (held : (s.record x.slot).result.released = false)
    (advance : ∀ saved current, cursor.advance saved current = saved) (notify : ∀ i, cursor.notifySlot i = i)
    (legal : ∀ h client w, Accounted o w → Calls p o w (observe h client w).2)
    (closed header offset : Nat) (target : Framed.Span) (reply : Framed.Reply)
    (written : Nat → Int) (progress : written x.slot = Int.ofNat (offset-header)) (client : α) :
    let pending := stop cursor o observe closed written xs.length ends.head.toNat client s
    let finished := settle o observe closed x.slot header offset reply pending
    let hs := (x :: xs).map (fun y => handle o y.slot y.generation)
    let visible := publish (markHost pending.state x.slot false) x.slot closed (Int.ofNat (offset + Framed.countBytes reply - header))
    pending.notices = hs ∧ (pending.state.record x.slot).result = Framed.result header ⟨offset,.stopped target closed⟩ ∧
      pending.state.custody.fields (.output x.slot) = some x.binding ∧
      pending.state.backing.restrict keep = releaseQueue (s.backing.restrict keep) xs ∧
      (visible.record x.slot).result = Framed.result header (Framed.written total closed ⟨offset,.stopped target closed⟩ reply) ∧
      finished.notices = hs ++ [handle o x.slot x.generation] ∧ Accounted o finished.state ∧
      finished.state.backing.restrict keep = (releaseQueue (s.backing.restrict keep) xs).release x.slot ∧
      ReturnCuts p o x pending.state visible := by
  let pending := stop cursor o observe closed written xs.length ends.head.toNat client s
  let initial := hold s x.slot closed (written x.slot)
  obtain ⟨_,trace,valid,blocks,stillHidden,preserved,_⟩ :=
    stop_cut history ok cert hidden fresh advance notify legal closed written client
  have cell : pending.state.record x.slot = initial.record x.slot := preserved.1
  cases history.represents.chain with
  | cons _ phase gen _ field charge _ _ =>
    have live : (pending.state.record x.slot).phase = .queued := by
      rw [cell]; simpa [initial,hold,change] using phase
    have id : (pending.state.record x.slot).generation = x.generation := by
      rw [cell]; simpa [initial,hold,change] using gen
    have paid : (pending.state.record x.slot).charge = x.binding.ticket := by
      rw [cell]; simpa [initial,hold,change] using charge
    have result : (pending.state.record x.slot).result = Framed.result header ⟨offset,.stopped target closed⟩ := by
      rw [cell]; simp [initial,hold,change,progress,held,Framed.result]
    obtain ⟨notices,account,after⟩ := settle_cut (stopped := pending) valid cert live id stillHidden legal closed header offset reply
    exact ⟨trace,result,preserved.2.trans field,blocks,by simp [publish,change,Framed.written,Framed.result],
      notices.trans (congrArg (· ++ [handle o x.slot x.generation]) trace),account,
      after.trans (congrArg (fun a => a.release x.slot) blocks),
      return_cuts (markHost_accounted valid x.slot false) cert x live id paid _ _⟩

end Urex.HostQueue
