# Analyze requirements

For each required or optional behavior, name the operation, who drives it, and the observation that would demonstrate success. List environmental assumptions and missing evidence separately. [Execution surfaces](../surfaces/INDEX.md)

1. Map each requirement to the [model components](../formal/INDEX.md#projection-map) it uses. Derive `Obs[P,E]` from payload or admission evidence and the control outcome.
2. Identify who owns the wire format, endpoint, callback data, and kernel request where applicable. A codec needs a protocol owner. A callback that retains bytes needs storage. A runtime-aware child needs a binding path.
3. Trace one accepted operation and one refusal or failure. Record who may retry, the bound on retained work, and the event that permits release. For example, replaying a copied `Runtime.Send` after submission pressure can duplicate the payload. [Admission and outcomes](../core.md#admission-and-outcomes)

The result is a table with one row per requirement, its API and model components, its owner, and the check or missing premise.
