/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Execution

namespace Urex.Receipt.Execution
open Framed

/-- Wire bytes already credited plus the extent of the outstanding target. -/
def postedWireLimit (f : Flight) : Nat :=
  f.offset + ((loan f.stage).elim 0 fun a => a.stop - a.start)

/-- The possible wire offsets form a nested interval during retirement. -/
private def Narrows (before after : Flight) : Prop :=
  before.offset ≤ after.offset ∧ postedWireLimit after ≤ postedWireLimit before

private theorem narrows_refl (f : Flight) : Narrows f f := ⟨Nat.le_refl _, Nat.le_refl _⟩

private theorem settled_narrows (total closed : Nat) (f : Flight) (a : Span) (reply : Framed.Reply)
    (held : loan f.stage = some a) (bound : countBytes reply ≤ a.stop - a.start) :
    Narrows f (written total closed f reply) := by
  rcases f with ⟨off, stage⟩
  cases stage with
  | ready | finished => cases held
  | stopped span why =>
    cases held
    simp [Narrows, postedWireLimit, written, loan, bound]
  | running span =>
    cases held
    cases reply with
    | failed | retry => simp [Narrows, postedWireLimit, written, loan]
    | bytes k =>
      cases k with
      | zero => simp [Narrows, postedWireLimit, written, loan]
      | succ k =>
        change k + 1 ≤ _ at bound
        by_cases full : off + (k + 1) = total <;>
          simp [Narrows, postedWireLimit, written, loan, full, bound] <;> omega

private theorem stop_narrows (s : FlightRun h n code) :
    Narrows s.flight (stopFlight s).flight := by
  fun_cases stopFlight s <;> simp_all [Narrows, postedWireLimit, loan]

private theorem service_narrows (s : FlightRun h n code) (op : Host)
    (kept : ∀ t, op ≠ .post t) : Narrows s.flight (service s op).flight := by
  fun_cases service s op <;> first
    | exact narrows_refl _
    | exact False.elim (kept _ rfl)
    | apply settled_narrows <;> assumption

private theorem tick_narrows (p : Program) (i : Nat) (fd : Int) (s : World h n code)
    (stopping : s.stopping = true) (cmd : Command) :
    Narrows s.sending.flight (tick p i fd s cmd).sending.flight := by
  cases cmd with
  | host op =>
    cases op with
    | post t => simp [tick, stopping, narrows_refl]
    | _ => apply service_narrows; intro t eq; cases eq
  | stop => exact stop_narrows _
  | _ => exact narrows_refl _

private theorem trace_narrows (p : Program) (i : Nat) (fd : Int) (s : World h n code)
    (stopping : s.stopping = true) (cs : List Command) :
    Narrows s.sending.flight (cs.foldl (tick p i fd) s).sending.flight := by
  induction cs generalizing s with
  | nil => exact narrows_refl _
  | cons c cs ih =>
    have firstStep := tick_narrows p i fd s stopping c
    have rest := ih (tick p i fd s c) (by cases c <;> simp only [tick, stopping])
    exact ⟨Nat.le_trans firstStep.1 rest.1, Nat.le_trans rest.2 firstStep.2⟩

private theorem ready_route {off r events} (history : Routed 8192 h n code events ⟨off, .ready⟩ r) :
    r = .free := by
  have laws := route_lifetime history
  cases r with
  | free => rfl
  | targetFirst t c => have impossible := (laws.2.1 t c rfl).1; cases impossible
  | _ => cases laws.1

private theorem settle_offset (s : FlightRun h n code) (k : Nat)
    (fits : s.flight.offset + k ≤ postedWireLimit s.flight) :
    let stopped := stopFlight s
    let finished := match loan s.flight.stage with
      | none => stopped
      | some a => service stopped (.complete a.token (.bytes k))
    ∃ why, finished.flight = ⟨s.flight.offset + k, .finished why⟩ := by
  rcases s with ⟨events, ⟨off, stage⟩, r, history⟩
  cases stage with
  | ready =>
    have route := ready_route history
    subst r
    have zero : k = 0 := by simp [postedWireLimit, loan] at fits; omega
    subst k
    exact ⟨_, rfl⟩
  | finished why =>
    have zero : k = 0 := by simp [postedWireLimit, loan] at fits; omega
    subst k
    exact ⟨_, rfl⟩
  | running a =>
    have route := (route_lifetime history).2.2 a rfl
    subst r
    have bound : k ≤ a.stop - a.start := by simpa [postedWireLimit, loan] using fits
    simp only [loan, stopFlight]
    simp [service, loan, Identity.targetRoute, countBytes, written, bound]
  | stopped a why =>
    have route : r.targetRoute = some a.token := (route_lifetime history).1.symm
    have bound : k ≤ a.stop - a.start := by simpa [postedWireLimit, loan] using fits
    simp [stopFlight, service, loan, route, countBytes, written, bound]

private theorem attain_wire (p : Program) (i : Nat) (fd : Int) (s : World h n code) (k : Nat)
    (fits : s.sending.flight.offset + k ≤ postedWireLimit s.sending.flight)
    (held : s.heap.fields (.output i) = some binding) (current : s.generation = s.captured) :
    ∃ (cs : List Command) (why : Option Nat),
      let reached := cs.foldl (tick p i fd) s
      reached.sending.flight = ⟨s.sending.flight.offset + k, .finished why⟩ ∧
      reached.heap.fields (.output i) = some binding ∧ reached.generation = reached.captured := by
  obtain ⟨why, witness⟩ := settle_offset s.sending k fits
  cases pending : loan s.sending.flight.stage with
  | none =>
    exact ⟨[.stop []], why, by simpa only [pending, List.foldl_cons, List.foldl_nil, tick] using witness,
      held, current⟩
  | some a =>
    exact ⟨[.stop [], .host (.complete a.token (.bytes k))], why,
      by simpa only [pending, List.foldl_cons, List.foldl_nil, tick] using witness, held, current⟩

private theorem released_result (f : Flight) (done : (result h f).released = true) :
    (result h f).written = Int.ofNat (f.offset - h) ∧ postedWireLimit f = f.offset := by
  rcases f with ⟨off, stage⟩
  cases stage <;> simp_all [result, postedWireLimit, loan]

/-- After a shutdown request, a matching, settled head receipt can report exactly the payload
    counts between the credited prefix and the end of the outstanding SEND.
    Each count has a witness that retains the binding and uses a bounded host reply. -/
theorem shutdown_written_iff (p : Program) (i : Nat) (fd : Int) (s : World h n code) (k : Nat)
    (held : s.heap.fields (.output i) = some binding) (current : s.generation = s.captured) :
    (∃ cs : List Command,
      let reached := cs.foldl (tick p i fd) (tick p i fd s .requestShutdown)
      let receipt := result h reached.sending.flight
      reached.heap.fields (.output i) = some binding ∧ reached.generation = reached.captured ∧
      receipt.released = true ∧ receipt.written = Int.ofNat k) ↔
    s.sending.flight.offset - h ≤ k ∧ k ≤ postedWireLimit s.sending.flight - h := by
  constructor
  · rintro ⟨cs, _, _, released, credited⟩
    have nested := trace_narrows p i fd (tick p i fd s .requestShutdown) rfl cs
    have lo := nested.1
    have hi := nested.2
    have final := released_result _ released
    rw [final.1] at credited
    rw [final.2] at hi
    change s.sending.flight.offset ≤ _ at lo
    change _ ≤ postedWireLimit s.sending.flight at hi
    rw [← Int.ofNat.inj credited]
    exact ⟨Nat.sub_le_sub_right lo h, Nat.sub_le_sub_right hi h⟩
  · rintro ⟨lo, hi⟩
    let extra := if k = 0 then 0 else h + k - s.sending.flight.offset
    have upper : s.sending.flight.offset ≤ postedWireLimit s.sending.flight := Nat.le_add_right _ _
    have fits : s.sending.flight.offset + extra ≤ postedWireLimit s.sending.flight := by
      dsimp only [extra]; split <;> omega
    have payload : s.sending.flight.offset + extra - h = k := by
      dsimp only [extra]; split <;> omega
    obtain ⟨cs, why, finished, retained, matched⟩ :=
      attain_wire p i fd (tick p i fd s .requestShutdown) extra fits held current
    refine ⟨cs, retained, matched, ?_⟩
    change (result h _).released = true ∧ (result h _).written = Int.ofNat k
    rw [finished]
    exact ⟨rfl, congrArg Int.ofNat payload⟩

end Urex.Receipt.Execution
