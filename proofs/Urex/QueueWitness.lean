/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.HostQueue
import Urex.RetirementWitness

namespace Urex.SendQueue.Witness
open Receipt Retirement Retirement.Witness

private def sealedState : State :=
  {state true with record := fun i =>
    if i < 2 then {(record true i) with phase := .sealed, next := -1} else record true i}

/-- The booked heap has two live input loans and two independent output
    tickets. Append those outputs to the empty queue, in order. -/
theorem admissions : History owner.records ⟨0,1⟩ (state true) (entries true) := by
  have empty : History owner.records ⟨-1,-1⟩ sealedState [] :=
    .prepared _ (by intro i hi; change i < 2 at hi; simp [sealedState,hi])
  let x : Entry := ⟨0,1,output 2⟩
  let y : Entry := ⟨1,1,output 1⟩
  have first := empty.accept x (by decide) rfl rfl rfl rfl
  have both := first.accept y (by decide) rfl rfl rfl rfl
  let final := enqueue 0 1 (enqueue (-1) 0 sealedState)
  have table : final.record = record true := by
    funext i
    match i with
    | 0 | 1 => rfl
    | i+2 => simp [final,enqueue,sealedState,record]
  have same : final = state true := congrArg (fun t => {state true with record := t}) table
  change History owner.records ⟨0,1⟩ (state true) ([x,y])
  rw [← same]
  exact both

/-- Both release schedules return all four physical blocks. Their ordered
    free stacks differ even though the two admitted receipt IDs agree. -/
theorem observed_orders :
    Accounted owner (state true) ∧
    (releaseQueue backing (entries true)).free = [2,3,1,0] ∧
    ((releaseQueue backing (entries true).tail).release 0).free = [3,2,1,0] := ⟨accounted true,rfl,rfl⟩

end Urex.SendQueue.Witness
