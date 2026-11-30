\* ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
\* Use of this source code is governed by a MIT-style
\* license that can be found in the LICENSE file.

------------------------------ MODULE Lifetime ------------------------------
EXTENDS Naturals
CONSTANTS SilentPeer, ControlReserve, EarlyRelease
VARIABLE s
vars == <<s>>

\* phase: vacant, reserved, live, stopped, settled, retired.
\* target/cancel: absent, host pending, CQE available, owner consumed.
Init == s = [generation |-> 1, phase |-> 0, target |-> 0, cancel |-> 0,
             cancelResult |-> 0, rejected |-> FALSE, cancelRejected |-> FALSE,
             callback |-> FALSE, acquired |-> FALSE, loan |-> FALSE,
             storage |-> FALSE, result |-> FALSE, stop1 |-> FALSE,
             stop2 |-> FALSE, retired |-> 0]

Reserve == s.phase = 0 /\ s' = [s EXCEPT !.phase = 1, !.storage = TRUE]
Publish == s.phase = 1 /\ s' = [s EXCEPT !.phase = 2]
Accept == s.phase = 2 /\ s.target = 0 /\ ~s.rejected
          /\ s' = [s EXCEPT !.target = 1]
Reject == s.phase = 2 /\ s.target = 0 /\ ~s.rejected
          /\ s' = [s EXCEPT !.rejected = TRUE]
Stop == s.phase \in {1, 2}
        /\ s' = [s EXCEPT !.phase = 3,
                 !.stop1 = @ \/ s.generation = 1,
                 !.stop2 = @ \/ s.generation = 2]

\* The ordinary storage credit stays charged until Release. Cancellation has
\* a separate route; the negative profile removes that route under pressure.
CancelAccept == s.phase = 3 /\ s.target = 1 /\ s.cancel = 0
                /\ (ControlReserve \/ ~s.storage)
                /\ s' = [s EXCEPT !.cancel = 1]
CancelReject == s.phase = 3 /\ s.target = 1 /\ s.cancel = 0
                /\ s' = [s EXCEPT !.cancelRejected = TRUE]

\* A silent receive cannot finish normally. Accepted cancellation enables
\* host settlement, but neither submission nor its acknowledgment is release.
HostTarget == s.target = 1 /\ (~SilentPeer \/ s.cancel > 0)
              /\ s' = [s EXCEPT !.target = 2]
HostCancel == s.cancel = 1
              /\ (\E code \in {1, 2, 3} :
                    (code # 2 \/ s.target >= 2)
                    /\ s' = [s EXCEPT !.cancel = 2, !.cancelResult = code])
ConsumeTarget == s.target = 2
                 /\ s' = [s EXCEPT !.target = 3,
                          !.callback = s.phase = 2 /\ ~SilentPeer]
ConsumeCancel == s.cancel = 2 /\ s' = [s EXCEPT !.cancel = 3]
AcquireLoan == s.callback /\ ~s.acquired
               /\ s' = [s EXCEPT !.acquired = TRUE, !.loan = TRUE]
ReturnLoan == s.loan /\ s' = [s EXCEPT !.loan = FALSE]
LeaveCallback == s.callback /\ s' = [s EXCEPT !.callback = FALSE]
Result == ~s.result /\ (s.phase = 3 \/ s.target = 3 \/ s.rejected)
          /\ s' = [s EXCEPT !.result = TRUE]
Settle == s.phase = 3 /\ s.target \in {0, 3} /\ s.cancel \in {0, 3}
          /\ s' = [s EXCEPT !.phase = 4]
Release == s.storage
           /\ ((s.phase = 4 /\ ~s.callback /\ ~s.loan)
               \/ (EarlyRelease /\ s.phase = 3))
           /\ s' = [s EXCEPT !.storage = FALSE]
Retire == s.phase = 4 /\ ~s.storage /\ ~s.callback /\ ~s.loan
          /\ s' = [s EXCEPT !.phase = 5, !.retired = s.generation]
Reuse == s.generation = 1 /\ s.phase = 5
         /\ s' = [s EXCEPT !.generation = 2, !.phase = 0, !.target = 0,
                  !.cancel = 0, !.cancelResult = 0, !.rejected = FALSE,
                  !.cancelRejected = FALSE, !.acquired = FALSE,
                  !.result = FALSE]

Owner == CancelAccept \/ ConsumeTarget \/ ConsumeCancel \/ Result
         \/ Settle \/ Release \/ Retire
Next == Reserve \/ Publish \/ Accept \/ Reject \/ Stop \/ Owner
        \/ CancelReject \/ HostTarget \/ HostCancel \/ AcquireLoan
        \/ ReturnLoan \/ LeaveCallback \/ Reuse
SafetySpec == Init /\ [][Next]_vars
ServiceSpec == SafetySpec /\ WF_vars(Owner) /\ WF_vars(LeaveCallback)
HostSpec == ServiceSpec /\ WF_vars(HostTarget) /\ WF_vars(HostCancel)
FairSpec == HostSpec /\ WF_vars(ReturnLoan)
NoHostSpec == ServiceSpec /\ WF_vars(HostCancel) /\ WF_vars(ReturnLoan)

TypeOK == s.generation \in {1, 2} /\ s.phase \in 0..5
          /\ s.target \in 0..3 /\ s.cancel \in 0..3
          /\ s.cancelResult \in 0..3 /\ s.retired \in 0..2
NoEarlyRelease == ~s.storage =>
                  (s.target \in {0, 3} /\ s.cancel \in {0, 3}
                   /\ ~s.callback /\ ~s.loan)
RejectedHasNoDebt == s.rejected => s.target = 0
CancelNeedsTarget == s.cancel > 0 => s.target > 0
RetiredSettled == s.phase = 5 =>
                  (~s.storage /\ ~s.loan /\ ~s.callback
                   /\ s.target \in {0, 3} /\ s.cancel \in {0, 3})
ExactIncarnation == s.generation = 2 => s.retired >= 1
RetireFirst == [](s.stop1 => <>(s.retired >= 1))
RetireSecond == [](s.stop2 => <>(s.retired >= 2))

\* Expected violations supply reachable witnesses, not extra environment rules.
NoAccepted == s.target = 0
NoLoan == ~s.loan
NoStop == ~s.stop1
NoRetired == s.retired = 0
=============================================================================
