/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Framed

namespace Urex.Dispatch

structure Gates where
  active : Bool
  shutdown : Bool
  deriving DecidableEq

def Gates.busy (g : Gates) := g.active || g.shutdown
def Gates.opened (g : Gates) (owns : Bool) : Gates := ⟨g.active || owns, g.shutdown⟩

structure State where
  gates : Gates
  depth : Int
  requested : Bool
  deriving DecidableEq

/-- Inside a live protected callback, Shutdown returns to its caller. During
    an existing shutdown it leaves the pending-request bit alone. -/
def State.mark (s : State) (ask : Bool) : State :=
  {s with requested := s.requested || (ask && !s.gates.shutdown)}

private theorem mark_pair (s : State) (a b : Bool) :
    (s.mark a).mark b = s.mark (a || b) := by
  rcases s with ⟨⟨d,h⟩,n,r⟩
  cases a <;> cases b <;> cases h <;> cases r <;> rfl

inductive Site where | endNotice | failure | receipt
  deriving DecidableEq

/-- The entry predicate, the post-callback test and signed depth updates are
    operands read separately at each notification site. -/
structure Bracket where
  acquire : Gates → Bool
  finish : Bool → Gates → Bool
  push : Int
  pop : Int

def proper : Bracket := ⟨fun g => !g.busy, fun saved _ => saved, 1, -1⟩

/-- Receipt notification is already inside a runtime operation. It borrows
    that dispatch and increments policy depth for the installed callback. -/
def standard : Site → Bracket
  | .receipt => ⟨fun _ => false, fun _ _ => false, 1, -1⟩
  | .endNotice | .failure => proper

def enter (p : Bracket) (s : State) : State :=
  {s with gates := s.gates.opened (p.acquire s.gates), depth := s.depth + p.push}

/-- Stop the observation at the first call to the runtime's finishDispatch.
    This makes finishing an inner callback observable even if the enclosing
    callback would eventually have reached the same runtime fields. -/
inductive Exit where | resume (s : State) | finish (s : State)
  deriving DecidableEq

def Exit.thenDo (r : Exit) (next : State → Exit) : Exit :=
  match r with | .resume s => next s | .finish s => .finish s

inductive FinishEvent where
  | setActive (value : Bool)
  | checkResidents
  | drain (wait : Bool)
  deriving DecidableEq

/-- The exit calls into policy and shutdown in source order. Their internal
    callbacks and the dispatch error returned by the runtime are outside
    this control observation. -/
def Exit.events (clear : Bool) (policy wait : Bool) : Exit → List FinishEvent
  | .resume _ => []
  | .finish s => [.setActive clear] ++ (if policy then [.checkResidents] else []) ++
      (if s.requested then [.drain wait] else [])

def leave (p : Bracket) (saved : Bool) (s : State) : Exit :=
  let out := {s with depth := s.depth + p.pop}
  if p.finish saved s.gates then .finish out else .resume out

def notify (p : Bracket) (body : State → Exit) (s : State) : Exit :=
  (body (enter p s)).thenDo (leave p (p.acquire s.gates))

inductive Body where
  | done
  | request (rest : Body)
  | call (site : Site) (inner rest : Body)

def Body.asks : Body → Bool
  | .done => false
  | .request _ => true
  | .call _ inner rest => inner.asks || rest.asks

def Body.run (atSite : Site → Bracket) : Body → State → Exit
  | .done, s => .resume s
  | .request rest, s => rest.run atSite (s.mark true)
  | .call site inner rest, s => (notify (atSite site) (inner.run atSite) s).thenDo (rest.run atSite)

private theorem protected_entry (s : State) : (enter proper s).gates.busy = true := by
  rcases s with ⟨⟨a,h⟩,n,r⟩
  cases a <;> cases h <;> rfl

private theorem stays_inside (site : Site) (s : State) (busy : s.gates.busy = true) :
    (enter (standard site) s).gates.busy = true := by
  cases site
  · exact protected_entry s
  · exact protected_entry s
  · simpa [enter,standard,Gates.opened] using busy

private theorem protected_return (site : Site) (s : State) (a : Bool) (busy : s.gates.busy = true) :
    let p := standard site
    leave p (p.acquire s.gates) ((enter p s).mark a) = .resume (s.mark a) := by
  rcases s with ⟨⟨d,h⟩,n,r⟩
  cases site <;> cases d <;> cases h <;>
    simp_all [standard, Gates.busy, Gates.opened, leave, enter, proper, State.mark] <;> omega

/-- Every nested notification returns to its own caller. Stop requests
    accumulate in the current dispatch. Order and depth of nesting are free. -/
theorem body_returns (p : Site → Bracket) (cert : ∀ site, p site = standard site)
    (b : Body) (s : State) (busy : s.gates.busy = true) :
    b.run p s = .resume (s.mark b.asks) := by
  induction b generalizing s with
  | done => simp [Body.run, Body.asks, State.mark]
  | request rest ih =>
    rw [Body.run, ih (s.mark true) busy, mark_pair]
    rfl
  | call site inner rest inside tail =>
    simp only [Body.run, notify, cert, inside _ (stays_inside site s busy), Exit.thenDo,
      protected_return site s inner.asks busy, tail (s.mark inner.asks) busy, mark_pair, Body.asks]

/-- At the outer return both depth and the pending request are observable.
    The entry context alone decides who must finish the dispatch. -/
theorem notification_return (p : Site → Bracket) (cert : ∀ site, p site = standard site)
    (site : Site) (externalEntry : site ≠ .receipt) (b : Body) (s : State) :
    notify (p site) (b.run p) s =
      let out := {(s.mark b.asks) with gates := s.gates.opened (!s.gates.busy)}
      if s.gates.busy then .resume out else .finish out := by
  have opener : p site = proper := by
    rw [cert]; cases site <;> simp_all [standard]
  rw [opener]
  simp only [notify, body_returns p cert _ _ (protected_entry s), Exit.thenDo]
  rcases s with ⟨⟨d,h⟩,n,r⟩
  cases d <;> cases h <;> simp [leave, enter, proper, Gates.busy, Gates.opened, State.mark] <;> omega

/-- A stack below an already active dispatch contains no finishing frame.
    Saved bits are listed in return order, with the innermost at the front. -/
def returnStack : List Site → Gates → List Bool
  | [], _ => []
  | site :: rest, g =>
    let bit := (standard site).acquire g
    returnStack rest (g.opened bit) ++ [bit]

theorem inherited_stack (sites : List Site) (g : Gates) (busy : g.busy = true) :
    returnStack sites g = List.replicate sites.length false := by
  induction sites with
  | nil => rfl
  | cons site rest ih =>
    have held : (standard site).acquire g = false := by cases site <;> simp [standard,proper,busy]
    have same : g.opened false = g := by cases g; simp [Gates.opened]
    simp [returnStack,held,same,ih,List.replicate_succ']

/-- At every positive known depth, all saved ownership decisions except
    the oldest one are fixed. This includes nested receipt notifications. -/
theorem stack_word (root : Site) (externalEntry : root ≠ .receipt) (sites : List Site) (g : Gates) :
    returnStack (root :: sites) g = List.replicate sites.length false ++ [!g.busy] := by
  have origin : (standard root).acquire g = !g.busy := by cases root <;> simp_all [standard,proper]
  have inside : (g.opened (!g.busy)).busy = true := by
    rcases g with ⟨a,h⟩; cases a <;> cases h <;> rfl
  simp only [returnStack,origin,inherited_stack sites _ inside]

/-- A return decoder also sees the current dispatch and shutdown flags.
    Its saved entry code has exactly one compulsory distinction. -/
theorem return_code_iff {α : Type} [DecidableEq α] (code : Gates → α) :
    (∃ decode : α → Gates → Bool, ∀ g,
      decode (code g) (g.opened (!g.busy)) = !g.busy) ↔
    code ⟨false,false⟩ ≠ code ⟨true,false⟩ := by
  constructor
  · rintro ⟨read,works⟩ eq
    have a : read (code ⟨false,false⟩) ⟨true,false⟩ = true := works ⟨false,false⟩
    have b : read (code ⟨true,false⟩) ⟨true,false⟩ = false := works ⟨true,false⟩
    rw [eq,b] at a
    contradiction
  · intro distinct
    refine ⟨fun x now => !now.shutdown && decide (x = code ⟨false,false⟩), ?_⟩
    rintro ⟨active,shutdown⟩
    cases active <;> cases shutdown <;> simp [Gates.busy, Gates.opened, distinct.symm]

/-- The same distinction suffices to recover the entire stack at any
    fixed positive depth. Distinct shutdown contexts may share a saved code. -/
theorem stack_code_iff {α : Type} [DecidableEq α] (code : Gates → α)
    (root : Site) (opener : root ≠ .receipt) (sites : List Site) :
    (∃ decode : α → Gates → List Bool, ∀ g,
      decode (code g) (g.opened (!g.busy)) = returnStack (root :: sites) g) ↔
    code ⟨false,false⟩ ≠ code ⟨true,false⟩ := by
  constructor
  · rintro ⟨read,works⟩ eq
    have a := works ⟨false,false⟩
    have b := works ⟨true,false⟩
    rw [stack_word root opener] at a b
    change read (code ⟨false,false⟩) ⟨true,false⟩ = _ ++ [true] at a
    change read (code ⟨true,false⟩) ⟨true,false⟩ = _ ++ [false] at b
    rw [eq,b] at a
    simp at a
  · intro distinct
    obtain ⟨read,works⟩ := (return_code_iff code).mpr distinct
    exact ⟨fun c g => List.replicate sites.length false ++ [read c g], fun g => by
      simp only [works,stack_word root opener]⟩

def retirementBusy (s : State) (bound : Bool) : Bool :=
  s.depth != 0 || (bound && s.gates.busy)

/-- Returning the last claim inside a notification defers an eligible
    resident. A control claim acquired before draining still prevents release. -/
theorem last_claim_cut (site : Site) (s : State) (depth : 0 ≤ s.depth) (bound : Bool) (claims : Int) :
    Receipt.Framed.tryRetire true false 0 (retirementBusy (enter (standard site) s) bound) = .enqueue ∧
    (Receipt.Framed.finishQueued true 0 claims = true ↔ claims = 0) := by
  have nz : s.depth + 1 ≠ 0 := by omega
  cases site <;> simp [Receipt.Framed.tryRetire, Receipt.Framed.finishQueued, retirementBusy,
    enter, standard, proper, nz]

end Urex.Dispatch
