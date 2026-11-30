\* ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
---------------------------- MODULE Composition -----------------------------
EXTENDS Naturals
CONSTANT Protected, Reorder
VARIABLE s
vars == <<s>>
Get(pair, key) == IF key = 1 THEN pair.a ELSE pair.b
Put(pair, key, value) == [a |-> IF key = 1 THEN value ELSE pair.a,
                          b |-> IF key = 2 THEN value ELSE pair.b]
Init == s = [phase |-> [a |-> 0, b |-> 0], credit |-> 1,
             allow |-> [a |-> FALSE, b |-> FALSE]]
Observe(i) == Get(s.phase,i) = 0
              /\ s' = [s EXCEPT !.phase = Put(@,i,1), !.allow = Put(@,i,s.credit = 1)]
Claim(i) == Get(s.phase,i) = 1 /\ Get(s.allow,i)
            /\ (~Protected \/ s.credit = 1)
            /\ s' = [s EXCEPT !.phase = Put(@,i,2), !.credit = 0,
                     !.allow = Put(@,i,IF Reorder THEN FALSE ELSE Get(s.allow,i))]
Return(i) == Get(s.phase,i) = 2
             /\ s' = [s EXCEPT !.phase = Put(@,i,3), !.credit = 1]
Next == \E i \in {1,2} : Observe(i) \/ Claim(i) \/ Return(i)
Spec == Init /\ [][Next]_vars
Exclusive == ~(s.phase.a = 2 /\ s.phase.b = 2)
OrderedGuard == \A i \in {1,2} : Get(s.phase,i) = 2 => Get(s.allow,i)
=============================================================================
