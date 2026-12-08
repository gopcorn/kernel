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
- Sign-in providers claim a request by the shape of its credential, and the first one to claim it gives the only answer. A rejected credential makes the caller anonymous; it is never tried by the next provider. Trying each provider in turn would let a forged token fall through to the weakest check configured.
- Each provider's settings sit under a key named for its type (`jwt:`, `api_key:`, `trusted_header:`, `bearer_token:`), not beside a `type:` field. Strict decoding then rejects a setting under the wrong type with no extra code.
- The HS256 minimum of 32 bytes applies to every way of supplying the secret, not only `KERNEL_JWT_SECRET`.
- JWKS keys are never fetched while a request waits. A token with an unknown key id is rejected and starts a background refresh, at most once per `jwks_min_refresh`. The first requests after a key rotation can fail for the length of one fetch; in exchange, no request is slowed by the identity provider and a flood of bad tokens cannot reach it.
- A gateway's identity headers are trusted only by the connection's own address, never `X-Forwarded-For`, and they are removed from requests from anywhere else. A gateway identity is always an end user.
- `kernelctl` depends on the `kernel` module so that `kernelctl auth check` runs exactly the checks the kernel runs at startup, instead of a copy that could drift.
- Guards can only refuse. A guard returns an error or nothing; it cannot change the caller, so a webhook check can never become a way to sign in. Every refusal is the same 401 `guard_failed`, and the reason goes only to the debug log, so a caller cannot probe which check failed.
- An operation has a list of guards (`Op.Guards`), all of which must pass, rather than a single guard. A callback can then be held to an IP list and a key at once.
- A feature sees only the headers its operation lists. `Authorization`, `Cookie` and `Proxy-Authorization` can never be listed: they carry sign-in credentials, and a feature reading them could reuse a caller's token.
- Guards run after the access, scope and body-size checks, and not for calls between features, matching `Requires`.
- Guard secrets name environment variables (`sdk.Secret`) and support rotation through a `_PREVIOUS` variable. Built-in guards run in the kernel, also for socket features, so secrets stay in one process; custom guards run where the feature is.
- M-Pesa does not sign its callbacks, so the documented pattern is an IP allow-list plus confirming the payment through Daraja before giving value, not an HMAC check.
- A policy file can only tighten: raise an operation's access level and add required scopes. It cannot lower access, remove a feature's own scopes, or touch an `Internal` operation, so a policy mistake can only lock people out, never let them in. Rules that would loosen are refused at load, not ignored, so the operator learns the rule had no effect.
- A policy reload replaces the whole policy at once, or nothing: a file with any mistake is refused and the previous policy stays. A half-applied policy would be harder to reason about than either version.
- Policy reloads go through the admin API (scope `policy:write`), not SIGHUP, so each one is audited with the admin token's name and the file's hash.
- The `feature` sign-in provider (plan phase 5) is not built. Without a concrete case that the `jwt`, `api_key`, `trusted_header` and `bearer_token` providers cannot cover, a provider that lets a feature mint identities, operators included, adds risk without a use. Build it when such a case appears.
