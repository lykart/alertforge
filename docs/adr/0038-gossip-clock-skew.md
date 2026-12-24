# 0038. Isolate future-dated Gossip updates

Accepted

One peer ahead by more than a minute could stall a whole replication
stream. Accepting its timestamps unconditionally can instead suppress
newer local observations or extend leases. Keep the one-minute boundary
for remote observation and modification times, not scheduled starts.

Validate the page and commit eligible records together. Malformed records
still roll back the transaction. Remember one replay position per session
and keep pulling later pages. After 30 seconds revisit the earliest
deferred page and read current heads, not a buffered copy. Finish the
previous scan before starting another. This bounds memory but may repeat
network and database work until the clocks agree.

Filter future receipts and silence revisions independently on each
snapshot. A missing receipt may allow duplicate delivery. Use the skew
counter and external clock monitoring; membership does not prove freshness.
