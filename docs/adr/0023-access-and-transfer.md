# 0023. Separate browser sessions, permissions and durable administration

Status: Accepted

Use the existing per-endpoint policies as permission boundaries. Match
named roles against provider-qualified identities or verified OIDC groups.
Browser sessions are process-local and never identify service senders.
Authorization-code login uses discovery, PKCE, state and nonce. Use an
opaque session cookie rather than storing identity tokens in the browser.
Session renewal and shared session storage are outside the single-instance
contract.

Audit successful administrative mutations in the same State transaction.
Preserve existing silence revisions during upgrade. Read permission for
audit is independent of permission to write silences. This is an application
audit log, not an external tamper-proof archive.

Use offline snapshot transfer and compare every application row before
committing to a fresh destination. This preserves opaque snapshots, IDs,
sequence order and leases without an intermediate export file. The cost
is downtime and a potentially long transaction. New application tables
must be added to the transfer inventory.
