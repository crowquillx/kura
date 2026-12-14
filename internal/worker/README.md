# internal/worker

Runs rows of the `jobs` table. The database is the queue; nothing in memory is authoritative.

```go
w := worker.New(worker.Config{Store: st, Owner: "serve:host:pid", Handlers: handlers, Before: recoverAll})
w.Start(ctx)        // Before, requeue expired leases, then lease in the background
w.Wake()            // look at the queue now
w.Shutdown(ctx)     // stop leasing, wait for running jobs until ctx is done
```

- **Start-up order.** `Config.Before` runs first and can stop `Start` (the server passes `App.RecoverAll`, so no job plans against a tree whose journal has an entry of unknown outcome). Then every running job whose lease has expired is queued again, or failed when it has no attempt left.
- **Leasing.** The worker asks which kinds have queued or running jobs and calls `store.LeaseJob` for the kinds it has a handler for, while a slot is free (`Concurrency`, default 2). A lease lasts `LeaseTTL` (default 2 min).
- **Heartbeat and fencing.** While a handler runs, the lease is extended every `LeaseTTL/3`. Every two seconds the worker also reads the row: a job that was cancelled, or whose lease another worker took, gets its context cancelled. Completion and failure are written with the lease epoch; a write with a stale epoch matches no row, is reported as outcome `stale` and changes nothing.
- **Progress.** `Job.Save` replaces the job's stored payload under the same fence (`store.SaveJobPayload`). A handler whose work is a list uses it to take finished items off the list, so the next attempt, in this process or after a restart, does only what is left. A stale lease cancels the handler's context. It is nil for a job run outside a worker (a test that calls a handler directly).
- **Retries.** A handler error queues the job again after `BackoffBase * 2^(attempt-1)`, capped at `BackoffCap` (defaults 5 s and 5 min), until `max_attempts` (default 3) is used up; then the job is `failed`. `worker.Permanent(err)` and a panic fail the job at once.
- **Shutdown.** `Shutdown` stops leasing and waits for running jobs. When its context ends first, the remaining handlers are cancelled and nothing is written for them: they keep their lease, it expires, and the next start queues them again. Handlers must therefore be safe to run twice.
- **Scheduler.** `Scheduler` enqueues recurring work and keeps no state: a schedule is due when the newest job with its dedupe key was created at least `Every` ago, or when there is none; a queued or running job with the key suppresses it. `Plan` is called on every tick (default 30 s), so a changed setting applies without a restart.

A job queued with a start delay (`run_after` in the future) is picked up by the poll (default every second) once it is due; nothing needs to wake the worker for it.

Finished jobs are pruned by the `prune` job of `internal/app`, on the retention settings. The scheduler reads the newest job of each schedule's dedupe key, so that job is never pruned.

Not done: priorities, per-kind concurrency limits, a dead-letter view beyond `state = 'failed'`.
