# 0020. Keep upstream observations passive

Status: Accepted

## Decision

Reserve a single logical source for a cluster, not a source per replica.
Match alerts by source, full labels and millisecond start, never group key.
Store the observation index and upstream silence snapshot with State.
Do not renew a local five-minute expiry lease for upstream observations:
the maximum nanosecond deadline represents open-ended visibility. Keep
these subjects and dependent incidents out of local delivery.

## Consequences

Delayed and truncated webhooks describe only the supplied members. A
successful unfiltered poll must read both alerts and silences before
committing. Failures interrupt missing streaks; a poll overtaken by a
webhook is discarded. Inference is opt-in. An inferred end uses expired
state with a distinct journal kind so later observations can restore it.
An upstream server that silently returns a valid but filtered array
cannot be distinguished from a complete snapshot.
