/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.ClaimLifetime
import Urex.Owner

namespace Urex.Receipt.Custody.CallerClaims
open Ledger Ledger.Lifetime

/-- A name identifies a caller's stored capability. Copies can present the same
    ticket. All names and all residents share the physical ledger in the heap. -/
inductive Call : Heap → Operation → Option Event → Heap → Prop where
  | grant (name : Nat) (empty : w.fields (.caller name) = none) (head : w.ledger.head cls = Int.ofNat i)
      (fresh : (w.ledger.cells i).generation+1 ≠ 0) :
      Call w (.reserve cls ep v) (some (.issued (issuedTicket w.ledger i))) (attach w (.caller name) i ep v cls)
  | wrap (head : w.ledger.head cls = Int.ofNat i) (last : (w.ledger.cells i).generation+1 = 0) :
      Call w (.reserve cls ep v) (some (.exhausted i)) (exhausted w i)
  | give (name : Nat) (kept : w.fields (.caller name) = some b) :
      Call w (.give b.ticket) (some (.returned b.ticket)) (detach w (.caller name) b)
  | miss (refused : execute checked w.ledger op = none) : Call w op none w

/-- At head selection the caller supplies a destination for a new ticket.
    A successful return requires possession of the issued value. Any stale
    copy may be presented. -/
def Permitted (w : Heap) (name : Nat) : Operation → Prop
  | .reserve .. => w.fields (.caller name) = none
  | .give t => validTicket w.ledger t → ∃ b, w.fields (.caller name) = some b ∧ b.ticket = t

theorem realizes (op : Operation) (owns : Permitted w name op) :
    ∃ result z, Call w op result z := by
  cases op with
  | reserve cls ep v =>
    cases head : w.ledger.head cls with
    | negSucc n => exact ⟨_,_,.miss (by simp [execute,head])⟩
    | ofNat i =>
      by_cases wrap : (w.ledger.cells i).generation+1 = 0
      · exact ⟨_,_,.wrap head wrap⟩
      · exact ⟨_,_,.grant name owns head wrap⟩
  | give t =>
    by_cases valid : validTicket w.ledger t
    · obtain ⟨b,kept,rfl⟩ := owns valid
      exact ⟨_,_,.give name kept⟩
    · exact ⟨_,_,.miss (by simp [execute_give,valid])⟩

theorem Call.physical (call : Call w op result z) (ok : Consistent w) :
    execute checked w.ledger op = result.map (fun event => (event,z.ledger)) := by
  cases call with
  | grant _ _ head fresh => simp [execute_head head,fresh,attach]
  | wrap head last => simp [execute_head head,last,exhausted]
  | give name kept => simp [execute_give,(held_facts (ok.owned _ _ kept).held).2,detach]
  | miss refused => exact refused

theorem Call.field (call : Call w op result z) (localField : ∀ k, f ≠ .caller k) :
    z.fields f = w.fields f := by
  cases call <;> simp [attach,detach,exhausted,change,localField]

theorem Call.stable (call : Call w op result z) (ok : Stable w) : Stable z := by
  constructor
  · cases call with
    | grant _ empty head fresh => exact attach_consistent ok.toConsistent empty head fresh
    | wrap head last => exact exhausted_consistent ok.toConsistent head last
    | give _ kept => exact detach_consistent ok.toConsistent kept
    | miss => exact ok.toConsistent
  · intro f tmp
    rw [call.field (fun k eq => by simp [eq,temporary] at tmp)]
    exact ok.stack f tmp

end Urex.Receipt.Custody.CallerClaims
