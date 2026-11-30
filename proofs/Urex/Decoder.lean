/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Receive

namespace Urex.Decoder

/-- Width after reading the marker, or saved width if resuming a split header.
    A fresh marker itself consumes one byte before the bounded copy. -/
def headerCut (available read width : Nat) (fresh : Bool) : Nat × Nat :=
  let first := if fresh then 1 else 0
  let prior := if fresh then 1 else read
  let n := min (width-prior) (available-first)
  (prior+n, first+n)

theorem header_fits {available read width : Nat} {fresh : Bool} (nonempty : 0 < available) :
    (headerCut available read width fresh).2 ≤ available := by
  cases fresh <;> simp [headerCut] <;> omega

inductive Status where | ok | more | failed
  deriving DecidableEq, Repr

/-- All offsets are relative to the beginning of this particular Decode input. -/
structure Body where
  first : Nat
  stop : Nat
  limit : Nat
  used : Nat
  remaining : Nat
  ended : Bool
  status : Status
  deriving DecidableEq, Repr

def body (available head remaining : Nat) : Body :=
  let n := min remaining (available-head)
  let stop := head+n
  let left := remaining-n
  ⟨head,stop,stop,stop,left,left == 0,if left = 0 then .ok else .more⟩

theorem body_bounds (headFits : head ≤ available) :
    let r := body available head remaining
    r.first ≤ r.stop ∧ r.used ≤ available ∧ r.stop = r.used ∧ r.limit = r.stop ∧
      r.stop-r.first+r.remaining = remaining ∧ (r.ended = true ↔ r.remaining = 0) := by
  simp [body]
  omega

inductive Step where
  | early (used : Nat) (status : Status)
  | piece (begins : Bool) (result : Body)
  deriving DecidableEq, Repr

/-- Bytes consumed, payload length and outcome of a single call. -/
def Step.summary : Step → Nat × Nat × Status
  | .early used status => (used,0,status)
  | .piece _ r => (r.used,r.stop-r.first,r.status)

/-- One live call, given the effective header width and decoded length. -/
def step (available read width declared configured remaining : Nat) : Step :=
  if remaining == 0 then
    let (filled,h) := headerCut available read width (read == 0)
    if filled != width then .early h .more
    else if configured != 0 && decide (declared > configured) then .early h .failed
    else .piece true (body available h declared)
  else .piece false (body available 0 remaining)

theorem piece_origin {a read width declared configured remaining : Nat} {begins : Bool} {r : Body}
    (emitted : step a read width declared configured remaining = .piece begins r) :
    r = body a (if begins then (headerCut a read width (read == 0)).2 else 0)
      (if begins then declared else remaining) := by
  unfold step at emitted
  dsimp only at emitted
  split at emitted
  · split at emitted
    · contradiction
    · split at emitted
      · contradiction
      · cases emitted; rfl
  · cases emitted; rfl

inductive Action where | abort | assemble | notify | silent
  deriving DecidableEq, Repr

def dispatch (status : Status) (assembly observer begins ends data : Bool) : Action :=
  match status with
  | .failed => .abort
  | .ok | .more =>
    if assembly then .assemble
    else if observer && (begins || ends || data) then .notify else .silent

end Urex.Decoder
