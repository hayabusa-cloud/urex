\* ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
---------------------------- MODULE Observation -----------------------------
EXTENDS Naturals
CONSTANT BlockOnFull
VARIABLE s
vars == <<s>>
Init == s = [queued |-> 0, dropped |-> 0, overflow |-> FALSE,
             stopped |-> FALSE, retired |-> FALSE]
Emit == ~s.retired /\ s' = [s EXCEPT
         !.queued = IF @ < 2 THEN @+1 ELSE @,
         !.dropped = IF s.queued = 2 /\ @ < 2 THEN @+1 ELSE @,
         !.overflow = @ \/ (s.queued = 2 /\ s.dropped = 2)]
Drain == s.queued > 0 /\ s' = [s EXCEPT !.queued = @-1]
Stop == ~s.stopped /\ s' = [s EXCEPT !.stopped = TRUE]
Retire == s.stopped /\ ~s.retired /\ (~BlockOnFull \/ s.queued < 2)
          /\ s' = [s EXCEPT !.retired = TRUE,
                   !.queued = IF @ < 2 THEN @+1 ELSE @,
                   !.dropped = IF s.queued = 2 /\ @ < 2 THEN @+1 ELSE @,
                   !.overflow = @ \/ (s.queued = 2 /\ s.dropped = 2)]
Next == Emit \/ Drain \/ Stop \/ Retire
Spec == Init /\ [][Next]_vars /\ WF_vars(Retire)
Bounded == s.queued \in 0..2 /\ s.dropped \in 0..2
CleanupIndependent == [](s.stopped => <>s.retired)
=============================================================================
