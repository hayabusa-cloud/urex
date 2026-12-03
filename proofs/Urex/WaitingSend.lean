/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.IssuedSend

namespace Urex.WaitingSend
open Receipt Receipt.Custody Retirement SendQueue
open Receipt.Ledger (change)

structure Cut where
  ends : Ends
  state : State

def identity (x : Entry) := (x.slot, x.generation)

inductive Event where
  | service
  | append (entry : Entry)
  | retire (slot : Nat) (generation : UInt64)

def Event.arrival : Event → Option Entry
  | .append x => some x
  | _ => none

def Event.departure : Event → Option (Nat × UInt64)
  | .retire i g => some (i,g)
  | _ => none

/-- Observe the owner up to the first SEND for the selected slot. A completion
    names the generation actually read from the physical head before release. -/
inductive Step (o : Owner) (slot : Nat) : Cut → Event → Cut → Prop where
  | accept (x : Entry) (inside : x.slot < o.records) (sealed : (s.record x.slot).phase = .sealed)
      (gen : (s.record x.slot).generation = x.generation) (field : s.custody.fields (.output x.slot) = some x.binding)
      (charge : (s.record x.slot).charge = x.binding.ticket) :
      Step o slot ⟨q,s⟩ (.append x) ⟨q.push x.slot,enqueue q.tail x.slot s⟩
  | mark (other : q.head.toNat ≠ slot) (value : Bool) :
      Step o slot ⟨q,s⟩ .service ⟨q,markHost s q.head.toNat value⟩
  | offset (other : q.head.toNat ≠ slot) (off : Nat) :
      Step o slot ⟨q,s⟩ .service ⟨q,setOffset s q.head.toNat off⟩
  | complete (other : q.head.toNat ≠ slot) (written : Int) :
      Step o slot ⟨q,s⟩ (.retire q.head.toNat (s.record q.head.toNat).generation)
        ⟨q.pop (s.record q.head.toNat).next,finishHead s q.head.toNat ⟨true,true,written,none⟩⟩
  | localWork (balance : Accounted o s → Accounted o t)
      (kept : ∀ i, Accounted o s → (s.record i).phase = .queued →
        Preserves s t i ∧ t.backing.held i = s.backing.held i)
      (noNew : ∀ i < o.records, (t.record i).phase = .queued → (s.record i).phase = .queued) :
      Step o slot ⟨q,s⟩ .service ⟨q,t⟩

theorem Step.borrow (a : IssuedSend.Borrow o s) : Step o slot ⟨q,s⟩ .service ⟨q,a.issue⟩ :=
  .localWork (fun ok => (a.storage ok).1) (fun _ => a.queued) (fun _ _ => a.was_queued)

theorem Step.returns (calls : Calls p o s t) (cert : Certified p) : Step o slot ⟨q,s⟩ .service ⟨q,t⟩ :=
  .localWork calls.accounted (fun _ _ live =>
    let keep := calls.queued cert live
    ⟨keep,calls.queued_blocks (keep.1 ▸ live)⟩) (fun _ _ => calls.was_queued)

theorem Step.seal (draft : (s.record i).phase = .draft) (length : Nat) :
    Step o slot ⟨q,s⟩ .service ⟨q,sealRecord s i length⟩ := by
  apply Step.localWork (fun ok => seal_accounted ok draft length)
  · intro j _ live
    have other : j ≠ i := fun eq => by simp [eq,draft] at live
    simp [Preserves,sealRecord,change,other]
  · intro j _ live
    by_cases same : j = i <;> simp_all [sealRecord,change]

structure Held (o : Owner) (x : Entry) (frame : IssuedSend.Frame) (c : Cut) (ahead behind : List Entry) : Prop where
  account : Accounted o c.state
  queue : History o.records c.ends c.state (ahead ++ x :: behind)
  idle : (c.state.record x.slot).host = false
  original : IssuedSend.frameAt c.state x.slot = frame

theorem Held.atHead (h : Held o x frame c ahead behind) : c.ends.head.toNat = x.slot ↔ ahead = [] := by
  cases ahead with
  | nil => simp [h.queue.represents.head,first]
  | cons y ys =>
    have head : c.ends.head = (y.slot : Int) := h.queue.represents.head
    cases h.queue.represents.chain with
    | cons _ _ _ _ _ _ different _ =>
      have other := different x (by simp)
      simp [head,Ne.symm other]

theorem Held.step (h : Held o x frame c ahead behind) (step : Step o x.slot c ev d) :
    ∃ rest, Held o x frame d rest (behind ++ ev.arrival.toList) ∧
      ahead.map identity = ev.departure.toList ++ rest.map identity := by
  cases step with
  | accept y inside ph gen field charge =>
    refine ⟨ahead,⟨enqueue_accounted h.account ph _,?_,(enqueue_host ..).trans h.idle,
      (IssuedSend.frame_enqueue ..).trans h.original⟩,rfl⟩
    simpa [Event.arrival,List.append_assoc] using h.queue.accept y inside ph gen field charge
  | @mark q s other value =>
    have ne := Ne.symm other
    cases ahead with
    | nil => exact (other (h.atHead.mpr rfl)).elim
    | cons y ys =>
      refine ⟨y::ys,⟨markHost_accounted h.account ..,?_,?_,?_⟩,rfl⟩
      · simpa [Event.arrival] using h.queue.mark value
      · simpa [markHost,change,ne] using h.idle
      · exact h.original
  | @offset q s other off =>
    have ne := Ne.symm other
    cases ahead with
    | nil => exact (other (h.atHead.mpr rfl)).elim
    | cons y ys =>
      refine ⟨y::ys,⟨setOffset_accounted h.account ..,?_,h.idle,?_⟩,rfl⟩
      · simpa [Event.arrival] using h.queue.offset off
      · simpa [IssuedSend.frameAt,setOffset,change,ne] using h.original
  | @complete q s other written =>
    have ne := Ne.symm other
    cases ahead with
    | nil => exact (other (h.atHead.mpr rfl)).elim
    | cons y ys =>
      have atHead : q.head = (y.slot : Int) := h.queue.represents.head
      have head : q.head.toNat = y.slot := by simp [atHead]
      cases h.queue.represents.chain with
      | cons _ live gen _ _ _ _ _ =>
        refine ⟨ys,⟨finishHead_accounted h.account (head ▸ live) rfl,?_,?_,?_⟩,?_⟩
        · simpa [Event.arrival] using h.queue.complete ⟨true,true,written,none⟩
        · simpa [finishHead,change,ne] using h.idle
        · simpa [IssuedSend.frameAt,finishHead,change,ne,OutputBacking.Arena.release,OutputBacking.other_slot _ ne]
            using h.original
        · simpa [Event.departure,identity,head] using gen.symm
  | localWork balance kept noNew =>
    have live := h.queue.represents.chain.phase (x := x) (by simp)
    obtain ⟨row,blocks⟩ := kept x.slot h.account live
    refine ⟨ahead,⟨balance h.account,?_,row.1 ▸ h.idle,?_⟩,rfl⟩
    · simpa [Event.arrival] using h.queue.other
        (fun y mem => (kept y.slot h.account (h.queue.represents.chain.phase mem)).1) noNew
    · simpa only [IssuedSend.frameAt,row.1,blocks] using h.original

def observed (f : Event → Option α) (ev : Nat → Event) : Nat → List α
  | 0 => []
  | n+1 => observed f ev n ++ (f (ev n)).toList

variable {cut : Nat → Cut} {ev : Nat → Event}

/-- Departures consume exactly a prefix of the original predecessors, including
    their generations. Every subsequent acceptance remains behind the selected frame. -/
theorem interval (initial : Held o x frame (cut 0) ahead behind)
    (steps : ∀ j < n, Step o x.slot (cut j) (ev j) (cut (j+1))) :
    ∃ rest, Held o x frame (cut n) rest (behind ++ observed Event.arrival ev n) ∧
      ahead.map identity = observed Event.departure ev n ++ rest.map identity := by
  induction n with
  | zero => exact ⟨ahead,by simpa [observed] using initial,rfl⟩
  | succ j ih =>
    obtain ⟨prev,held,old⟩ := ih (fun i before => steps i (by omega))
    obtain ⟨rest,last,split⟩ := held.step (steps j (by omega))
    refine ⟨rest,by simpa [observed,List.append_assoc] using last,?_⟩
    rw [old,split]
    simp [observed,List.append_assoc]

theorem head_iff (initial : Held o x frame (cut 0) ahead behind)
    (steps : ∀ j < n, Step o x.slot (cut j) (ev j) (cut (j+1))) :
    (cut n).ends.head.toNat = x.slot ↔ observed Event.departure ev n = ahead.map identity := by
  obtain ⟨rest,held,split⟩ := interval initial steps
  rw [held.atHead]
  constructor
  · rintro rfl
    simpa using split.symm
  · intro all
    have lengths := congrArg List.length split
    simp [all] at lengths
    simpa using lengths

/-- Readiness needs only the number of completed predecessors. The interval
    theorem recovers their ordered identities from the same execution. -/
theorem head_after (initial : Held o x frame (cut 0) ahead behind)
    (steps : ∀ j < n, Step o x.slot (cut j) (ev j) (cut (j+1))) :
    (cut n).ends.head.toNat = x.slot ↔ (observed Event.departure ev n).length = ahead.length := by
  obtain ⟨rest,held,split⟩ := interval initial steps
  have length : ahead.length = (observed Event.departure ev n).length + rest.length := by
    simpa using congrArg List.length split
  rw [held.atHead,← List.length_eq_zero_iff]
  omega

def headName (c : Cut) := (c.ends.head.toNat, (c.state.record c.ends.head.toNat).generation)

private theorem Held.front (h : Held o x frame c (y :: ys) behind) : headName c = identity y := by
  have head : c.ends.head = (y.slot : Int) := h.queue.represents.head
  cases h.queue.represents.chain with
  | cons _ _ gen _ _ _ _ _ => simp [headName,identity,head,gen]

private theorem count_mono (f : Event → Option α) (ev : Nat → Event) (le : i ≤ j) :
    (observed f ev i).length ≤ (observed f ev j).length := by
  induction le with
  | refl => exact Nat.le_refl _
  | step _ ih => exact Nat.le_trans ih (by simp [observed])

private theorem attained_max {f : Nat → Nat} (bound : ∀ n, f n ≤ b) : ∃ t, ∀ n, f n ≤ f t := by
  induction b with
  | zero => exact ⟨0,fun n => Nat.le_trans (bound n) (Nat.zero_le _)⟩
  | succ b ih =>
    by_cases hit : ∃ t, f t = b+1
    · obtain ⟨t,e⟩ := hit
      exact ⟨t,fun n => e ▸ bound n⟩
    · apply ih
      intro n
      have := bound n
      have ne : f n ≠ b+1 := fun e => hit ⟨n,e⟩
      omega

/-- In infinite live service before the first SEND, a frame waits off the head forever
    exactly when one original predecessor permanently occupies the physical head. Its
    original index is the final retirement count, even across later accepts and reuse. -/
theorem permanent_predecessor (initial : Held o x frame (cut 0) ahead behind)
    (steps : ∀ n, Step o x.slot (cut n) (ev n) (cut (n+1))) :
    (∀ n, (cut n).ends.head.toNat ≠ x.slot) ↔
      ∃ i : Fin ahead.length, ∃ since, ∀ n ≥ since,
        (observed Event.departure ev n).length = i.val ∧ headName (cut n) = identity ahead[i] := by
  have history n := interval initial (n := n) (fun j _ => steps j)
  have ready n := head_after initial (n := n) (fun j _ => steps j)
  constructor
  · intro absent
    have below n : (observed Event.departure ev n).length < ahead.length := by
      obtain ⟨rest,_,split⟩ := history n
      have len := congrArg List.length split
      simp only [List.length_map,List.length_append] at len
      apply Nat.lt_of_le_of_ne _ (fun eq => absent n ((ready n).mpr eq))
      rw [len]
      exact Nat.le_add_right _ _
    obtain ⟨since,peak⟩ := attained_max (fun n => Nat.le_of_lt (below n))
    let i : Fin ahead.length := ⟨_,below since⟩
    refine ⟨i,since,?_⟩
    intro n later
    have same : (observed Event.departure ev n).length = i.val :=
      Nat.le_antisymm (peak n) (count_mono _ ev later)
    obtain ⟨rest,held,split⟩ := history n
    cases rest with
    | nil => exact (absent n (held.atHead.mpr rfl)).elim
    | cons y ys =>
      have next : (ahead.map identity)[i.val]? = some (identity y) := by
        rw [split,← same,List.getElem?_append_right (Nat.le_refl _)]
        simp
      rw [List.getElem?_map,List.getElem?_eq_getElem i.isLt] at next
      exact ⟨same,held.front.trans (Option.some.inj next).symm⟩
  · rintro ⟨i,since,fixed⟩ n head
    have served := (ready n).mp head
    have later := count_mono Event.departure ev (Nat.le_max_left n since)
    have fixedCount := (fixed _ (Nat.le_max_right n since)).1
    have := i.isLt
    omega

/-- Only the original predecessors need service for the frame to reach the head. -/
theorem reaches_head (initial : Held o x frame (cut 0) ahead behind)
    (steps : ∀ n, Step o x.slot (cut n) (ev n) (cut (n+1)))
    (release : ∀ y ∈ ahead, ∀ since, ∃ n ≥ since, headName (cut n) ≠ identity y) :
    ∃ n, (cut n).ends.head.toNat = x.slot := by
  apply Classical.byContradiction
  intro never
  obtain ⟨i,since,fixed⟩ := (permanent_predecessor initial steps).mp (fun n h => never ⟨n,h⟩)
  obtain ⟨n,later,moved⟩ := release ahead[i] (List.getElem_mem ..) since
  exact moved (fixed n later).2

end Urex.WaitingSend
