# Design decisions

- Events for a switched-off feature: for a switched-off feature a durable bus waits, it does not skip. A missed `deposit.confirmed` event could leave a customer's balance wrong for ever, while a delayed one only arrives late. The cost is that rows pile up in the outbox while a feature is off; the monitoring in phase 13 should watch the count of unsent rows.
- Event delivery is at least once. An event handler can run more than once for the same event (a crash after delivery but before the row is marked sent, or a second subscriber failing), so every handler must be idempotent: handling the same event twice must do no harm. The usual way is to store the event id and skip repeats.
