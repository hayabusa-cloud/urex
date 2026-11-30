\* ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
\* Use of this source code is governed by a MIT-style
\* license that can be found in the LICENSE file.
------------------------------ MODULE InputEnd ------------------------------
EXTENDS Naturals
CONSTANTS DiscardAfterEOF, DropHeldOnEnd
VARIABLE s
vars == <<s>>

\* Two messages; queued ownership and consumer ownership remain distinct.
Init == s = [received |-> 0, queued |-> 0, held |-> 0, taken |-> 0,
             returned |-> 0, discarded |-> 0, inputEnd |-> FALSE,
             abandoned |-> FALSE, outputEnd |-> FALSE, hostLive |-> TRUE,
             closed |-> FALSE, retired |-> FALSE]
Receive == ~s.inputEnd /\ s.received < 2
           /\ s' = [s EXCEPT !.received = @+1, !.queued = @+1]
Take == s.queued > 0
        /\ s' = [s EXCEPT !.queued = @-1, !.held = @+1, !.taken = @+1]
Return == s.held > 0
          /\ s' = [s EXCEPT !.held = @-1, !.returned = @+1]
EOF == ~s.inputEnd /\ s' = [s EXCEPT !.inputEnd = TRUE, !.hostLive = FALSE]
EndInput == ~s.abandoned
            /\ s' = [s EXCEPT !.inputEnd = TRUE, !.abandoned = TRUE,
                !.queued = IF ~s.inputEnd \/ DiscardAfterEOF THEN 0 ELSE @,
                !.discarded = IF ~s.inputEnd \/ DiscardAfterEOF THEN @+s.queued ELSE @,
                !.held = IF DropHeldOnEnd THEN 0 ELSE @]
EndOutput == ~s.outputEnd /\ s' = [s EXCEPT !.outputEnd = TRUE]
\* SHUT_RD does not itself consume an outstanding receive completion.
HostSettles == s.inputEnd /\ s.hostLive
               /\ s' = [s EXCEPT !.hostLive = FALSE]
Close == s.inputEnd /\ s.outputEnd /\ ~s.hostLive /\ s.queued = 0 /\ ~s.closed
         /\ s' = [s EXCEPT !.closed = TRUE]
Retire == s.closed /\ s.held = 0 /\ ~s.retired
          /\ s' = [s EXCEPT !.retired = TRUE]
Next == Receive \/ Take \/ Return \/ EOF \/ EndInput \/ EndOutput
        \/ HostSettles \/ Close \/ Retire
Spec == Init /\ [][Next]_vars /\ WF_vars(HostSettles) /\ WF_vars(Close)
        /\ WF_vars(Retire)

ExplicitEndDiscards == s.abandoned => s.queued = 0
ConsumerOwned == s.taken = s.held+s.returned
Conservation == s.received = s.queued+s.held+s.returned+s.discarded
RetiredSettled == s.retired =>
                 (s.closed /\ s.queued = 0 /\ s.held = 0 /\ ~s.hostLive)
EndedCloses == [](s.abandoned /\ s.outputEnd => <>s.closed)
ReturnAllowsRetire == [](s.closed /\ s.held = 0 => <>s.retired)
=============================================================================
