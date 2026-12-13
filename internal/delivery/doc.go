// Package delivery holds what every channel's queue worker needs to keep a
// claimed batch safe across crashes, restarts and database blips:
//
//   - Lease keeps a batch's claim alive while it runs, and says when the
//     claim can no longer be relied on, so a slow batch behind a rate
//     limiter is not re-claimed and sent a second time by another instance.
//   - Persist retries a bookkeeping write through a short database outage,
//     under a context that shutdown does not cancel. A provider that has
//     taken a message must be recorded as having taken it: a lost write
//     lets the claim lapse and the message goes out again.
//   - Guard turns a panic in one item into an error, so one poisoned
//     message fails on its own instead of killing the process and, after a
//     restart, killing it again every time its claim lapses.
package delivery
