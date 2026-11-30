# Guardedness and Contractivity Projection

Recursive session workflows used with `urex` must be guarded and contractive.

## Judgments

```text
scopeOK(mu a. S) =
  every_session_variable_occurrence_is_bound_by_nearest_enclosing_mu

immediateVarRef(S, a) iff
  S = a

contractive(S, a) =
  every_recurrence_of_outer_a_in_S_is_beneath(
    send \/ recv \/ select \/ offer)

wf_rec(mu a. S) iff
  scopeOK(mu a. S)
  /\ not immediateVarRef(S, a)
  /\ contractive(S, a)

recursion_failure =
  unbound
  | unguarded
  | noncontractive
```

The three failure classes remain distinct. A nested binder is not a communication guard, and occurrences bound by that nested binder do not count as recurrences of the outer variable.

## Preservation

```text
wf_rec(mu a. S)
  => wf_rec(dual(mu a. S))

alpha_equivalent(mu a. S, mu b. S')
  => (wf_rec(mu a. S) iff wf_rec(mu b. S'))

capture_avoiding_substitution_preserves(scopeOK)
```

## Local Use

Apply these checks to protocols used by `SessionMiddleware` and `SessionHandler`, their generated client duals and any downstream model of the session.

`urex` does not turn session recursion into socket payload semantics. These checks govern the workflow term before it is mapped to runtime steps. Concrete diagnostic identifiers belong to the session or protocol tooling that performs the check; `urex` does not define them. The checker must nevertheless report unbound, unguarded, and noncontractive failures separately.
