/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Admission

namespace Urex.Receipt.Framed
open Ledger

/-- Retirement of the target extension can lag release of its backing. A
    framed Runtime requests at most one cancellation per closing target. -/
inductive Identity where
  | free | target (tok : Nat) | pair (tok ctl : Nat) | controlFirst (tok : Nat) | targetFirst (tok ctl : Nat)
  deriving DecidableEq

def Identity.targetRoute : Identity → Option Nat
  | .target t | .pair t _ | .controlFirst t => some t | _ => none

def Identity.extension : Identity → Option Nat
  | .free => none | .target t | .pair t _ | .controlFirst t | .targetFirst t _ => some t

def consumeTarget : Identity → Identity
  | .pair t c => .targetFirst t c | _ => .free

inductive Event where
  | pause | post (s : Span) | stop | target (tok : Nat) (reply : Reply)
  | cancel (tok ctl : Nat) | control (ctl : Nat) | observe (r : SendResult)

def posted (b h n off tok : Nat) : Span := ⟨tok,off,sliceEnd b h n off⟩

/-- The trace is stored in reverse issue order. A request is fully identified
    before either completion arrives. Only the head owns a kernel write. -/
inductive Routed (b h n closed : Nat) : List Event → Flight → Identity → Prop
  | start : Routed b h n closed [] ⟨0,.ready⟩ .free
  | pause {w f route} (old : Routed b h n closed w f route) : Routed b h n closed (.pause::w) f route
  | observe {w f route} (old : Routed b h n closed w f route) :
      Routed b h n closed (.observe (result h f)::w) f route
  | post {w off} (old : Routed b h n closed w ⟨off,.ready⟩ .free) (tok : Nat) (rem : off < h+n) :
      Routed b h n closed (.post (posted b h n off tok)::w) ⟨off,.running (posted b h n off tok)⟩ (.target tok)
  | stopReady {w off} (old : Routed b h n closed w ⟨off,.ready⟩ .free) :
      Routed b h n closed (.stop::w) ⟨off,.finished (some closed)⟩ .free
  | stopLive {w off a} (old : Routed b h n closed w ⟨off,.running a⟩ (.target a.token)) :
      Routed b h n closed (.stop::w) ⟨off,.stopped a closed⟩ (.target a.token)
  | cancel {w off a} (old : Routed b h n closed w ⟨off,.stopped a closed⟩ (.target a.token))
      (ctl : Nat) (distinct : ctl ≠ a.token) :
      Routed b h n closed (.cancel a.token ctl::w) ⟨off,.stopped a closed⟩ (.pair a.token ctl)
  | controlFirst {w off a ctl} (old : Routed b h n closed w ⟨off,.stopped a closed⟩ (.pair a.token ctl)) :
      Routed b h n closed (.control ctl::w) ⟨off,.stopped a closed⟩ (.controlFirst a.token)
  | target {w f route a} (old : Routed b h n closed w f route) (held : loan f.stage = some a)
      (matched : route.targetRoute = some a.token) (reply : Reply) (extent : countBytes reply ≤ a.stop-a.start) :
      Routed b h n closed (.target a.token reply::w) (written (h+n) closed f reply) (consumeTarget route)
  | controlLast {w f t c} (old : Routed b h n closed w f (.targetFirst t c)) :
      Routed b h n closed (.control c::w) f .free

/-- Independent deterministic replay of the owner-visible events. The new
    state and the synchronous OnReceipt observation use the same cut. -/
def reduce (h n closed : Nat) (f : Flight) (event : Event) : Flight × Option SendResult :=
  match event with
  | .post a => (⟨f.offset,.running a⟩,none)
  | .stop => match f.stage with
    | .ready => let g : Flight := ⟨f.offset,.finished (some closed)⟩; (g,some (result h g))
    | .running a => let g : Flight := ⟨f.offset,.stopped a closed⟩; (g,some (result h g))
    | _ => (f,none)
  | .target _ reply =>
    let g := written (h+n) closed f reply
    match g.stage with | .finished _ => (g,some (result h g)) | _ => (g,none)
  | _ => (f,none)

def replay (h n closed : Nat) : List Event → Flight × List SendResult
  | [] => (⟨0,.ready⟩,[])
  | event::tail =>
    let (f,seen) := replay h n closed tail
    let (g,notice) := reduce h n closed f event
    (g,notice.toList ++ seen)

theorem replay_state {b h n closed w f route} (run : Routed b h n closed w f route) :
    (replay h n closed w).1 = f := by
  induction run with
  | start => rfl
  | target _ _ _ reply _ ih =>
    simp only [replay,reduce,ih]
    split <;> rfl
  | _ => simp_all [replay,reduce]

theorem stop_settlement_notices (h n closed off tok : Nat) (a : Span) (reply : Reply) :
    let f : Flight := ⟨off,.running a⟩
    let (stopped,first) := reduce h n closed f .stop
    let (done,last) := reduce h n closed stopped (.target tok reply)
    first = some ⟨true,false,Int.ofNat (off-h),some closed⟩ ∧
    last = some ⟨true,true,Int.ofNat (off+countBytes reply-h),some closed⟩ ∧
    done.stage = .finished (some closed) := ⟨rfl,rfl,rfl⟩

theorem routed_prefix {b h n closed t s w f route} (issued : Held t s) (run : Routed b h n closed w f route) :
    Prefix b h n closed t f s := by
  induction run with
  | start => exact .queued issued
  | pause _ ih | observe _ ih | cancel _ _ _ ih | controlFirst _ ih | controlLast _ ih => exact ih
  | post _ tok rem ih => exact .owner ih (.submit _ tok rem)
  | stopReady _ ih => exact .owner ih (.stopReady _)
  | stopLive _ ih => exact .owner ih (.stopLive _ _)
  | target _ held _ reply extent ih => exact .owner ih (.settle _ _ _ reply held rfl extent)

theorem route_lifetime {b h n closed w f route} (run : Routed b h n closed w f route) :
    (loan f.stage).map Span.token = route.targetRoute ∧
    (∀ t c, route = .targetFirst t c → (result h f).released = true ∧ route.extension = some t) ∧
    (∀ a, f.stage = .running a → route = .target a.token) := by
  induction run with
  | start | post | stopReady | stopLive | cancel | controlFirst => simp [loan,Identity.targetRoute,posted]
  | pause _ ih | observe _ ih => exact ih
  | @controlLast w f t c _ ih =>
    refine ⟨ih.1,by simp,?_⟩
    intro a atRun
    have impossible := ih.2.2 a atRun
    cases impossible
  | @target w f route a old held matched reply extent ih =>
    rcases f with ⟨off,stage⟩
    cases stage with
    | ready | finished => cases held
    | running span =>
      have onlyTarget := ih.2.2 span rfl
      subst route
      cases reply with
      | retry | failed => simp [written,loan,consumeTarget,Identity.targetRoute]
      | bytes k => cases k with
        | zero => simp [written,loan,consumeTarget,Identity.targetRoute]
        | succ k => by_cases full : off+(k+1) = h+n <;> simp [written,full,loan,consumeTarget,Identity.targetRoute]
    | stopped span why => cases route <;> simp_all [written,loan,result,consumeTarget,Identity.targetRoute,Identity.extension]

/-- These two cuts have identical target progress and distinct obligations. -/
theorem cancellation_cuts (t c : Nat) :
    Identity.targetRoute (.controlFirst t) = some t ∧ Identity.extension (.controlFirst t) = some t ∧
    (consumeTarget (.pair t c)).targetRoute = none ∧ (consumeTarget (.pair t c)).extension = some t ∧
    Identity.extension .free = none := ⟨rfl,rfl,rfl,rfl,rfl⟩

theorem progress_on_write {off header payload bytes : Nat} (pos : 0 < bytes) (remaining : off < header+payload) :
    header+payload-(off+bytes) < header+payload-off := by omega

/-- Observe and attempt Return before the outstanding target is settled. -/
theorem early_reuse_wrong (p : Program) (cert : Certified p) (x : Slots) (t : Reservation)
    (h n off reason : Nat) (a : Span) :
    let f : Flight := ⟨off,.stopped a reason⟩
    let r := recordAt x h n t f
    (observeWith p.step x.handle (matching (x.heap r) x.handle)).returned = .pending ∧
    (observeWith p.step x.handle (matching (x.heap r) x.handle)).reclaim = none := by
  simp only [selected_cell,observeWith]
  rw [cert]
  exact ⟨rfl,rfl⟩

/-- A mutation returning a distinct live sibling leaves the selected cell live,
    even when both charges happen to have equal resource vectors. -/
theorem wrong_sibling {s : State} (i j : Nat) (ne : i ≠ j) (live : (s.cells i).live = true) :
    ((debit .subtract s j).cells i).live ≠ ((debit .subtract s i).cells i).live := by
  simp [debit,change,ne,live]

theorem finalizer_after_debit {s : State} (i : Nat) :
    let afterReturn := debit .subtract s i
    let e := (s.cells i).endpoint
    afterReturn.claims e.slot = s.claims e.slot - 1 ∧ (afterReturn.cells i).live = false ∧
    (∀ k, k ≠ (s.cells i).control → afterReturn.used k = s.used k) ∧
    (∀ busy, tryRetire true false (afterReturn.claims e.slot) busy = .release ↔
      s.claims e.slot = 1 ∧ busy = false) := by
  refine ⟨by simp [debit,change], by simp [debit,change], ?_, ?_⟩
  · intro k ne; simp [debit,change,ne]
  · intro busy
    rw [(finalizer_cut true false busy _).1]
    have dec : (debit .subtract s i).claims (s.cells i).endpoint.slot = s.claims (s.cells i).endpoint.slot - 1 := by simp [debit,change]
    rw [dec]
    simp only [true_and]
    constructor <;> rintro ⟨number,idle⟩ <;> exact ⟨by omega,idle⟩

def Retires (p : Program) (x : Slots) (header length : Nat) (t : Reservation) (f : Flight) (s : State) : Prop :=
  let r := recordAt x header length t f
  let w := x.heap r
  ∃ c cut next, (w.providers x.provider).connections[x.index.val]? = some c ∧ Published p x.handle c r cut ∧
      cut.ticket = t ∧ returnTicket .subtract s t = some next ∧ Balanced next ∧ returnTicket .subtract next t = none ∧
      (∀ j, j ≠ t.slot.toNat → next.cells j = s.cells j) ∧
      (∀ axis, next.used (s.cells t.slot.toNat).control axis = s.used (s.cells t.slot.toNat).control axis - (s.cells t.slot.toNat).amount axis)

/-- The same word witnesses every read-only receipt observation and the final
    debit. A prefix may end without either target settlement or consumer Return. -/
def RoutedReturns (p : Program) : Prop :=
  ∀ (x : Slots) (h n closed : Nat) (t : Reservation) (s : State) (word : List Event) (f : Flight) (route : Identity),
    Held t s → Routed 8192 h n closed word f route → Safe 8192 h n f ∧
      (∀ why, f.stage = .finished why → Retires p x h n t f s)

theorem routed_returns (p : Program) (cert : Certified p) : RoutedReturns p := by
  intro x h n closed t s word f route held path
  have run := routed_prefix held path
  exact ⟨(prefix_safe (by decide) run).1,fun _ done => completed_prefix p cert x run done⟩

end Urex.Receipt.Framed
