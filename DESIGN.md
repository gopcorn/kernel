# Design decisions

- Events for a switched-off feature: for a switched-off feature a durable bus waits, it does not skip. A missed `deposit.confirmed` event could leave a customer's balance wrong for ever, while a delayed one only arrives late. The cost is that rows pile up in the outbox while a feature is off; the monitoring in phase 13 should watch the count of unsent rows.
- Event delivery is at least once. An event handler can run more than once for the same event (a crash after delivery but before the row is marked sent, or a second subscriber failing), so every handler must be idempotent: handling the same event twice must do no harm. The usual way is to store the event id and skip repeats.

## Authentication and authorization

- Scope names follow `feature:action`, for example `payments:refund` or `orders:read`. A name is 1 to 128 letters, digits and `_ . : - /`, so names from identity providers such as `api://x/Orders.Read` still fit. Matching is exact and case-sensitive.
- Calls between features skip `Op.Requires`, just as they pass every `Access` level. The calling feature has already checked its own caller, and checking again would need every `Call` to carry the original caller. The cost is that a feature can act for a user who lacks a scope, so a feature that calls a scoped operation on a user's behalf must check that scope itself.
- Operators are not exempt from `Requires`. Being staff does not grant every permission; a support agent who may refund holds `payments:refund`.
- `Requires` is allowed only with `Access` User or Admin. On a Public operation anonymous callers could never pass it, and an Internal operation is only called by features, which hold no scopes. Either is a mistake, so it stops startup.
- Secrets for built-in request checks (such as the HMAC check for webhooks) live in the kernel, also for features that run over the socket. Secrets stay in one place and one process. A custom check written in a feature still runs in that feature.
- API keys start in a file of SHA-256 hashes, reloaded on SIGHUP. A table in the kernel's storage, managed through the admin API, can come later if there are many partners.
- The auth config file is YAML. It is easier to read and comment than JSON for a file people edit by hand. Decoding is strict: an unknown provider type or field stops startup. This adds a YAML dependency to the module that loads the file.
