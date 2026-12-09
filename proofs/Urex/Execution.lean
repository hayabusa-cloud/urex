/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Pump

namespace Urex.Receipt.Execution
open Framed Custody

/-- The host supplies one-shot tokens and results. A stale token or a result
    outside the posted extent cannot construct a matching target transition. -/
inductive Host where
  | post (tok : Nat) | cancel (ctl : Nat) | control (ctl : Nat)
  | complete (tok : Nat) (reply : Framed.Reply) | observe | pause

structure FlightRun (h n closed : Nat) where
  events : List Event
  flight : Flight
  route : Identity
  history : Routed 8192 h n closed events flight route

def newFlight (h n closed : Nat) : FlightRun h n closed := ⟨[],⟨0,.ready⟩,.free,.start⟩

def stopFlight (s : FlightRun h n closed) : FlightRun h n closed :=
  match s with
  | ⟨w,⟨off,.ready⟩,.free,p⟩ =>
    ⟨.stop::w,⟨off,.finished (some closed)⟩,.free,.stopReady p⟩
  | ⟨w,⟨off,.running a⟩,.target tok,p⟩ =>
    if eq : tok = a.token then
      ⟨.stop::w,⟨off,.stopped a closed⟩,.target a.token,.stopLive (eq ▸ p)⟩
    else s
  | _ => s

def service (s : FlightRun h n closed) (op : Host) : FlightRun h n closed :=
  match op, s with
  | .observe, ⟨w,f,r,p⟩ => ⟨.observe (result h f)::w,f,r,.observe p⟩
  | .post tok, ⟨w,⟨off,.ready⟩,.free,p⟩ =>
    if rem : off < h+n then
      let a := posted 8192 h n off tok
      ⟨.post a::w,⟨off,.running a⟩,.target tok,.post p tok rem⟩
    else s
  | .cancel ctl, ⟨w,⟨off,.stopped a why⟩,.target tok,p⟩ =>
    if t : tok = a.token then if e : why = closed then if d : ctl ≠ a.token then
      ⟨.cancel a.token ctl::w,⟨off,.stopped a closed⟩,.pair a.token ctl,.cancel (t ▸ e ▸ p) ctl d⟩
    else s else s else s
  | .control ctl, ⟨w,⟨off,.stopped a why⟩,.pair tok c,p⟩ =>
    if matched : ctl = c then if t : tok = a.token then if e : why = closed then
      ⟨.control ctl::w,⟨off,.stopped a closed⟩,.controlFirst a.token,.controlFirst (matched.symm ▸ t ▸ e ▸ p)⟩
    else s else s else s
  | .control ctl, ⟨w,f,.targetFirst _ c,p⟩ =>
    if matched : ctl = c then ⟨.control ctl::w,f,.free,.controlLast (matched.symm ▸ p)⟩ else s
  | .complete tok reply, ⟨w,f,r,p⟩ =>
    match hv : loan f.stage with
    | some a =>
      if eq : tok = a.token then if live : r.targetRoute = some a.token then
        if extent : countBytes reply ≤ a.stop-a.start then
          ⟨.target tok reply::w,written (h+n) closed f reply,consumeTarget r,
            eq.symm ▸ Routed.target p hv live reply extent⟩
        else s else s else s
    | none => s
  | _, _ => s

def liveRoutes (fd : Int) : Identity → List Close.Route
  | .free => []
  | .target _ | .controlFirst _ => [⟨fd,.send⟩]
  | .pair _ _ => [⟨fd,.send⟩,⟨fd,.cancel⟩]
  | .targetFirst _ _ => [⟨fd,.cancel⟩]

theorem gates_close (fd : Int) (r : Identity) (rows : List Close.Route) :
    Close.permits Close.checked true fd (liveRoutes fd r ++ rows) = true ↔
      r = .free ∧ ∀ x ∈ rows, Close.holds fd x = false := by
  rw [Close.close_iff]
  cases r <;> simp [liveRoutes,Close.holds,Close.target]

/-- A successful receipt read is restricted to the matching incarnation. The
    public lookup theorem checks that entry. Its two flags come from this very
    host history; callers can attempt a return at any point. -/
def releaseDecision (p : Program) (h : Nat) (f : Flight) : Bool :=
  let v := result h f
  let phase := match f.stage with | .finished _ => Phase.receipt | _ => Phase.queued
  (p.step phase v.done v.released).reclaim

theorem release_only_at_settlement (p : Program) (cert : Certified p) (h : Nat) (f : Flight) :
    releaseDecision p h f = true ↔ ∃ why, f.stage = .finished why := by
  have spec (ph d r) := cert ph d r
  cases f with
  | mk off stage => cases stage <;> simp [releaseDecision,spec,contract,result]

inductive Life where | live | stopped | settled
  deriving DecidableEq

def Life.stop : Life → Life
  | .live => .stopped
  | life => life

structure World (h n closed : Nat) where
  heap : Custody.Heap
  sending : FlightRun h n closed
  endpoint : Endpoint
  life : Life
  outputEnd : Bool
  /-- Runtime shutdown can be requested while this endpoint is still live. -/
  stopping : Bool
  captured : UInt64
  /-- Zero quarantines the selected record after its generation wraps. -/
  generation : UInt64

def World.admits (s : World h n closed) (e : Endpoint) : Bool :=
  s.life == .live && e == s.endpoint

def World.canBorrow (s : World h n closed) (e : Endpoint) : Bool :=
  s.admits e && !(s.outputEnd || s.stopping)

structure BorrowView where
  outputEnd : Bool
  stopping : Bool
  live : Bool

/-- After lookup, a missing connection has no readable fields. -/
def BorrowView.read (v : Option BorrowView) : Pump.Atom → Option Bool
  | .stale => some v.isNone
  | .outputEnd => v.map BorrowView.outputEnd
  | .stopping => v.map BorrowView.stopping
  | .live => v.map BorrowView.live
  | _ => none

def BorrowView.closed : Option BorrowView → Bool
  | none => true
  | some v => v.outputEnd || v.stopping || !v.live

/-- Two guards agree on every total truth assignment. A missing connection
    distinguishes safe refusal from reading a field before checking lookup. -/
theorem lookup_order_observable :
    ∃ a b : Pump.Guard, (∀ v : Pump.Atom → Bool, a.eval v = b.eval v) ∧
      a.evalM (BorrowView.read none) = some true ∧ b.evalM (BorrowView.read none) = none := by
  open Pump.Guard in
    let missing := read .stale
    let ended := read .outputEnd
    let revoked := neg (read .live)
    refine ⟨either (either missing ended) revoked, either (either ended missing) revoked, ?_, rfl, rfl⟩
    intro v
    cases hm : v .stale <;> cases he : v .outputEnd <;>
      simp [missing,ended,revoked,Pump.Guard.eval,Pump.Guard.evalM,Bind.bind,Pure.pure,hm,he]

def World.borrowView (s : World h n code) (e : Endpoint) (present : Bool) : Option BorrowView :=
  if present && e == s.endpoint then some ⟨s.outputEnd,s.stopping,s.life == .live⟩ else none

/-- Revocation has the same booking observation before and after physical
    retirement. Only a live incarnation must still have a resident slot. -/
theorem borrow_view (s : World h n code) (e : Endpoint) (present : Bool)
    (resident : s.life = .live → present = true) :
    BorrowView.closed (s.borrowView e present) = !s.canBorrow e := by
  cases present <;> by_cases same : e = s.endpoint <;>
    simp_all [World.borrowView,World.canBorrow,World.admits,BorrowView.closed,Bool.or_comm]

inductive Command where
  | host (op : Host)
  | reserveMessage (i : Nat) (ep : Endpoint) (spans : Nat) (fresh : Bool)
  | returnMessage (i loans : Nat)
  | borrow (i : Nat) (ep : Endpoint) (size : Nat) (fresh : Bool)
  | dropDraft (i : Nat)
  | endOutput
  | requestShutdown
  | stop (batch : List (Nat × Nat))
  | close (other : List Close.Route) (batch : List (Nat × Nat)) (loans : Nat)
  | receipt (matching : Bool)

def turn (p : Program) (i : Nat) (fd : Int) (s : World h n closed) : Command → Turn
  | .reserveMessage j e spans fresh => if s.admits e then .arm j e spans fresh else .idle
  | .returnMessage j loans => .returnMessage j (s.life == .settled) loans
  | .borrow j e sz fresh =>
    if !s.canBorrow e then .idle
    else if j != i then .borrow j e sz fresh
    else if s.generation == 0 then .idle else .borrow j e sz (s.generation+1 != 0)
  | .dropDraft j => .returnOutput j (j != i || s.generation != s.captured)
  | .stop batch => .stop batch
  | .close other batch loans => .settle (s.life == .stopped) fd (liveRoutes fd s.sending.route ++ other) batch loans
  | .receipt matching => .returnOutput i (matching && s.generation == s.captured && releaseDecision p h s.sending.flight)
  | .host _ | .endOutput | .requestShutdown => .idle

def tick (p : Program) (i : Nat) (fd : Int) (s : World h n closed) (c : Command) : World h n closed :=
  let op := turn p i fd s c
  let sending := match c with
    | .host (.post tok) => if s.stopping then s.sending else service s.sending (.post tok)
    | .host op => service s.sending op
    | .stop _ => stopFlight s.sending
    | _ => s.sending
  let life := match op, c with
    | .stop _, _ => s.life.stop
    | .settle closing owner rows _ _, _ =>
      if Close.permits Close.checked closing owner rows then .settled else s.life
    | _, .host (.complete ..) =>
      match sending.flight.stage with | .finished (some _) => s.life.stop | _ => s.life
    | _, _ => s.life
  let generation := match op with
    | .borrow j ep size _ =>
      let booked := acquire s.heap (.output i) ep (Ledger.framedAmount ((size+8191)/8192) 8) false
      if j == i && !(s.heap.fields (.output i)).isSome && (booked.fields (.output i)).isSome
      then s.generation + 1 else s.generation
    | _ => s.generation
  let outputEnd := match c with
    | .endOutput => s.outputEnd || s.life == .live
    | _ => s.outputEnd
  let stopping := match c with | .requestShutdown => true | _ => s.stopping
  {s with heap := advance proper Close.checked s.heap op, sending, life, generation, outputEnd, stopping}

theorem tick_heap (p : Program) (i : Nat) (fd : Int) (s : World h n closed) (c : Command) :
    (tick p i fd s c).heap = advance proper Close.checked s.heap (turn p i fd s c) := rfl

/-- A closed or mismatched endpoint can acquire neither output nor a new
    message envelope. The failed attempt also preserves the generation. -/
theorem refused_bookings (p : Program) (i : Nat) (fd : Int) (s : World h n closed)
    (e : Endpoint) (refused : s.admits e = false) (j size spans : Nat) (fresh : Bool) :
    tick p i fd s (.borrow j e size fresh) = s ∧ tick p i fd s (.reserveMessage j e spans fresh) = s := by
  simp [tick,turn,World.canBorrow,refused,advance]

theorem refused_borrow (p : Program) (i : Nat) (fd : Int) (s : World h n closed) (e : Endpoint)
    (refused : s.canBorrow e = false) (j size : Nat) (fresh : Bool) :
    tick p i fd s (.borrow j e size fresh) = s := by simp [tick,turn,refused,advance]

/-- Shutdown suppresses attempts to book a new draft or post a new SEND range. -/
def Command.keptAfterShutdown : Command → Bool
  | .borrow .. | .host (.post _) => false
  | _ => true

/-- Move a shutdown request past any finite trace by omitting the output it
    would refuse. Physical stop, close, returns and host observations keep
    their order. Equality includes the custody ledger and routed history. -/
theorem shutdown_trace (p : Program) (i : Nat) (fd : Int) (s : World h n closed) (cs : List Command) :
    cs.foldl (tick p i fd) (tick p i fd s .requestShutdown) =
      tick p i fd ((cs.filter Command.keptAfterShutdown).foldl (tick p i fd) s) .requestShutdown := by
  induction cs generalizing s with
  | nil => rfl
  | cons c cs ih =>
    have kept := ih (tick p i fd s c)
    cases c with
    | host op =>
      cases op with
      | post _ => exact ih s
      | _ => exact kept
    | borrow j e size fresh =>
      have refused := refused_borrow p i fd (tick p i fd s .requestShutdown) e
        (by simp [World.canBorrow,tick]) j size fresh
      rw [List.foldl_cons,refused]
      exact ih s
    | _ => exact kept

/-- A shutdown request closes both draft issue and the next SEND submission,
    even if reaping a posted target has made its suffix ready. -/
theorem output_after_shutdown_request (p : Program) (i : Nat) (fd : Int) (s : World h n closed)
    (rest : List Command) (e : Endpoint) (j size tok : Nat) (fresh : Bool) :
    let after := rest.foldl (tick p i fd) (tick p i fd s .requestShutdown)
    tick p i fd after (.borrow j e size fresh) = after ∧ tick p i fd after (.host (.post tok)) = after := by
  dsimp only
  rw [shutdown_trace]
  constructor
  · apply refused_borrow
    simp [World.canBorrow,tick]
  · rfl

/-- Output end changes future admission. An existing receipt and the input
    owner still take the same turns against exactly the same resources. -/
theorem end_output_cut (p : Program) (i : Nat) (fd : Int) (s : World h n closed) (e : Endpoint)
    (j spans : Nat) (fresh matching : Bool) :
    let ended := tick p i fd s .endOutput
    ended.canBorrow e = false ∧ ended.heap = s.heap ∧ ended.sending = s.sending ∧
    turn p i fd ended (.receipt matching) = turn p i fd s (.receipt matching) ∧
    turn p i fd ended (.reserveMessage j e spans fresh) = turn p i fd s (.reserveMessage j e spans fresh) := by
  cases life : s.life <;> simp [tick,turn,advance,World.canBorrow,World.admits,life]

theorem stop_revokes (p : Program) (i : Nat) (fd : Int) (s : World h n closed)
    (batch : List (Nat × Nat)) (e : Endpoint) : (tick p i fd s (.stop batch)).admits e = false := by
  cases state : s.life <;> simp [World.admits,tick,turn,Life.stop,state]

/-- Later target, cancel and return events can retire debt on this incarnation.
    No finite continuation of the same owner can reopen it for a booking. -/
theorem remains_closed (p : Program) (i : Nat) (fd : Int) (s : World h n code)
    (closed : s.life ≠ .live) (script : List Command) :
    (script.foldl (tick p i fd) s).life ≠ .live := by
  induction script generalizing s with
  | nil => exact closed
  | cons c rest ih =>
    apply ih
    have stopped : s.life.stop ≠ .live := by cases s.life <;> decide
    dsimp only [tick]
    split
    · exact stopped
    · split <;> simp_all
    · split <;> assumption
    · exact closed

/-- The constructor and the intake, sibling and selected grants all use the
    same ledger. Only the actual successful field bindings admit the cut. -/
def enter (o cap ctl inputBlocks spans sibling selected borrowed size h closed : Nat) (ep : Endpoint) :
    Option (World h size closed) :=
  let w := initial o cap ctl
  let w := prepare w ep inputBlocks true
  let w := claim w (.message 0) ep (messageAmount spans) false true
  let w := claim w (.output sibling) ep (Ledger.framedAmount 0 8) false true
  let w := claim w (.output selected) ep (Ledger.framedAmount ((borrowed+8191)/8192) 8) false true
  if size ≤ borrowed && sibling != selected && (w.fields .input).isSome && (w.fields .control).isSome &&
      (w.fields (.message 0)).isSome && (w.fields (.output sibling)).isSome && (w.fields (.output selected)).isSome then
    some ⟨returnMessage proper 0 false 0 w,newFlight h size closed,ep,.live,false,false,1,1⟩
  else none

theorem entry_stable {o cap ctl inputs spans sibling i borrowed n h closed e w}
    (entered : enter o cap ctl inputs spans sibling i borrowed n h closed e = some w) : Stable w.heap := by
  unfold enter at entered
  dsimp only at entered
  split at entered
  · cases entered
    apply message_stable
    apply claim_stable
    apply claim_stable
    apply claim_stable
    exact prepare_stable (initially_stable ..) ..
  · cases entered

theorem every_prefix (p : Program) (i : Nat) (fd : Int) (s : World h n closed) (ok : Stable s.heap)
    (script : List Command) :
    let reached := script.foldl (tick p i fd) s
    Stable reached.heap ∧ ∃ history, Routed 8192 h n closed history reached.sending.flight reached.sending.route ∧
      (replay h n closed history).1 = reached.sending.flight := by
  have ledger : Stable (script.foldl (tick p i fd) s).heap := by
    induction script generalizing s with
    | nil => exact ok
    | cons c rest ih => exact ih (tick p i fd s c) (by rw [tick_heap]; exact advance_stable ok _)
  let reached := script.foldl (tick p i fd) s
  exact ⟨ledger,reached.sending.events,reached.sending.history,replay_state reached.sending.history⟩

theorem pending_receipt (p : Program) (cert : Certified p) (i : Nat) (fd : Int) (s : World h n closed)
    (pending : ∀ why, s.sending.flight.stage ≠ .finished why) (matched : Bool) :
    (tick p i fd s (.receipt matched)).heap = s.heap := by
  have refuse : releaseDecision p h s.sending.flight = false := by
    cases q : releaseDecision p h s.sending.flight with
    | false => rfl
    | true => obtain ⟨why,eq⟩ := (release_only_at_settlement p cert h s.sending.flight).mp q; exact False.elim (pending why eq)
  simp [tick_heap,turn,advance,refuse]

theorem eligible_receipt (p : Program) (cert : Certified p) (i : Nat) (fd : Int)
    (s : World h n closed) (ok : Stable s.heap) (held : s.heap.fields (.output i) = some b)
    (same : s.generation = s.captured) (settled : s.sending.flight.stage = .finished why) :
    let afterCall := (tick p i fd s (.receipt true)).heap
    Ledger.returnTicket .subtract s.heap.ledger b.ticket = some afterCall.ledger ∧
    Ledger.returnTicket .subtract afterCall.ledger b.ticket = none ∧
    (∀ g, g ≠ .output i → afterCall.fields g = s.heap.fields g) ∧
    (∀ a, afterCall.ledger.used b.control a = s.heap.ledger.used b.control a - b.amount a) ∧
    afterCall.ledger.claims b.endpoint.slot = s.heap.ledger.claims b.endpoint.slot - 1 := by
  have allow := (release_only_at_settlement p cert h s.sending.flight).mpr ⟨why,settled⟩
  simpa [tick_heap,turn,advance,allow,same,refund_field ok.toConsistent held] using (return_field ok.toConsistent held).2

theorem stale_receipt (p : Program) (i : Nat) (fd : Int) (s : World h n closed)
    (changed : s.generation ≠ s.captured) :
    (tick p i fd s (.receipt true)).heap = s.heap := by
  simp [tick_heap,turn,advance,changed]

/-- A five-byte commit keeps both blocks of its 9,000-byte draft. Both
    completion orders settle the same stopped write. Only the sibling's
    existing claim survives the receipt return and refused borrow. -/
def stoppedReplay (p : Program) (controlFirst : Bool) : Bool := Id.run do
  let e : Endpoint := ⟨some 1,0,1⟩
  let some start := enter 1 32 1 4 3 0 1 9000 5 1 99 e | return false
  let step := tick p 1 7
  let s := ([.host (.post 7),.host (.complete 7 (.bytes 1)),.host (.post 8),
    .reserveMessage 0 e 3 true,.stop [(0,0)],.host (.cancel 9),.receipt true,
    .close [] [] 0] : List Command).foldl step start
  let some b := s.heap.fields (.output 1) | return false
  let some sibling := s.heap.fields (.output 0) | return false
  let before := result 1 s.sending.flight
  let replies : Command × Command := if controlFirst then (.host (.control 9),.host (.complete 8 (.bytes 2)))
    else (.host (.complete 8 (.bytes 2)),.host (.control 9))
  let middle := step s replies.1
  let blocked := step middle (.close [] [] 0)
  let doneState := step blocked replies.2
  let settled := step doneState (.close [] [] 0)
  let retired := step settled (.receipt true)
  let refused := step retired (.borrow 1 e 0 true)
  let stale := step refused (.receipt true)
  let released := step stale (.dropDraft 0)
  return before == ⟨true,false,0,some 99⟩ && (s.heap.fields .input).isSome &&
    blocked.life == .stopped && (blocked.heap.fields .control).isSome &&
    settled.life == .settled && (result 1 settled.sending.flight) == ⟨true,true,2,some 99⟩ &&
    b.amount 0 == 16392 && b.amount 1 == 2 && sibling.amount 0 == 8 &&
    !(settled.heap.fields .input).isSome && !(settled.heap.fields .control).isSome &&
    !(retired.heap.fields (.output 1)).isSome && retired.heap.ledger.claims 0 == 1 &&
    stale.generation == 1 && !(stale.heap.fields (.output 1)).isSome && stale.heap.ledger.claims 0 == 1 &&
    decide (Ledger.validTicket stale.heap.ledger sibling.ticket) && !(decide (Ledger.validTicket stale.heap.ledger b.ticket)) &&
    released.heap.ledger.claims 0 == 0 && !(decide (Ledger.validTicket released.heap.ledger sibling.ticket))

/-- On a live endpoint the old receipt can name the same physical record as a
    new draft. Its stale return leaves the new reservation and sibling intact. -/
def liveReuseReplay (p : Program) : Bool := Id.run do
  let e : Endpoint := ⟨some 1,0,1⟩
  let some start := enter 1 32 1 4 3 0 1 9000 5 1 99 e | return false
  let some old := start.heap.fields (.output 1) | return false
  let some sibling := start.heap.fields (.output 0) | return false
  let step := tick p 1 7
  let doneState := ([.host (.post 7),.host (.complete 7 (.bytes 1)),.host (.post 8),
    .host (.complete 8 (.bytes 5))] : List Command).foldl step start
  let retired := step doneState (.receipt true)
  let reused := step retired (.borrow 1 e 9000 true)
  let stale := step reused (.receipt true)
  let some current := stale.heap.fields (.output 1) | return false
  let returned := step (step stale (.dropDraft 1)) (.dropDraft 0)
  return doneState.life == .live && (result 1 doneState.sending.flight) == ⟨true,true,5,none⟩ &&
    !(retired.heap.fields (.output 1)).isSome && stale.generation == 2 &&
    current.ticket.slot == old.ticket.slot && current.ticket.generation != old.ticket.generation &&
    current.amount 0 == 16392 && decide (Ledger.validTicket stale.heap.ledger current.ticket) &&
    decide (Ledger.validTicket stale.heap.ledger sibling.ticket) && !(decide (Ledger.validTicket stale.heap.ledger old.ticket)) &&
    stale.heap.ledger.claims 0 == 4 && returned.heap.ledger.claims 0 == 2

end Urex.Receipt.Execution
