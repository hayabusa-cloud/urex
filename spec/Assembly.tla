\* ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
------------------------------ MODULE Assembly ------------------------------
EXTENDS Naturals
CONSTANTS ReserveEnd, ReturnOnTake
VARIABLE s
vars == <<s>>
Ids == {1,2}
Get(pair, key) == IF key = 1 THEN pair.a ELSE pair.b
Put(pair, key, value) == [a |-> IF key = 1 THEN value ELSE pair.a,
                          b |-> IF key = 2 THEN value ELSE pair.b]
\* 0 free, 1 assembling, 2 queued, 3 consumer. One parser, Q=1, T=2, P=2.
Init == s = [phase |-> [a |-> 0, b |-> 0], spans |-> [a |-> 0, b |-> 0],
             charged |-> 0, stopped |-> FALSE]
Queued == (IF s.phase.a = 2 THEN 1 ELSE 0) + (IF s.phase.b = 2 THEN 1 ELSE 0)
Outstanding == (IF s.phase.a > 0 THEN 1 ELSE 0) + (IF s.phase.b > 0 THEN 1 ELSE 0)
Used == s.spans.a + s.spans.b
Promised == (IF s.phase.a = 1 THEN 2-s.spans.a ELSE 0)
            + (IF s.phase.b = 1 THEN 2-s.spans.b ELSE 0)
Reserve(i) == ~s.stopped /\ Get(s.phase,i) = 0 /\ s.charged < 2
              /\ (\A j \in Ids : Get(s.phase,j) # 1)
              /\ (~ReserveEnd \/ Queued < 1)
              /\ s' = [s EXCEPT !.phase = Put(@,i,1), !.charged = @+1]
Consume(i) == Get(s.phase,i) = 1 /\ Get(s.spans,i) < 2
              /\ s' = [s EXCEPT !.spans = Put(@,i,Get(s.spans,i)+1)]
Publish(i) == Get(s.phase,i) = 1 /\ Queued < 1
              /\ s' = [s EXCEPT !.phase = Put(@,i,2)]
Take(i) == Get(s.phase,i) = 2
           /\ s' = [s EXCEPT !.phase = Put(@,i,3),
                    !.charged = IF ReturnOnTake THEN @-1 ELSE @]
Return(i) == Get(s.phase,i) = 3
             /\ s' = [s EXCEPT !.phase = Put(@,i,0), !.spans = Put(@,i,0),
                      !.charged = IF @ > 0 THEN @-1 ELSE 0]
Stop == ~s.stopped /\ s' = [s EXCEPT !.stopped = TRUE]
Discard(i) == s.stopped /\ Get(s.phase,i) \in {1,2}
              /\ s' = [s EXCEPT !.phase = Put(@,i,0), !.spans = Put(@,i,0),
                       !.charged = IF @ > 0 THEN @-1 ELSE 0]
Next == Stop \/ (\E i \in Ids : Reserve(i) \/ Consume(i) \/ Publish(i)
                \/ Take(i) \/ Return(i) \/ Discard(i))
Spec == Init /\ [][Next]_vars
OutstandingCharged == s.charged = Outstanding
CompletionReserved == (\E i \in Ids : Get(s.phase,i) = 1) => Queued < 1
BackingEnvelope == Used + Promised <= 4
QueueBound == Queued <= 1
=============================================================================
