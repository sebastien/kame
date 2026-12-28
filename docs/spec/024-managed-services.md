---
revision: 2
---

# Managed service rules

> **Header and identity amendment:** `service name[params] : dependencies`
> uses [055](055-unified-kame-kash-language.md) and [022](022-target-arguments.md).
> These supersede old headers and parameter identities. Retain provisioning,
> readiness, restart and shutdown semantics per bound instance.

## Scope

A `service` rule starts and supervises one long-running process as a shared
program node. Its declared prerequisites are provisioning work: they must finish
before startup and remain interested for the full service lifetime. A service
root remains active until its caller releases it; a dependent keeps the service
alive until that dependent terminates. Ordinary `task` and file-rule completion
semantics do not change. Within a watch session, services reachable from selected
roots are retained for the session lifetime as specified in
[watch services](020-watch.md#services-in-watch-sessions); invalidating or
canceling unrelated build work does not release them.

The service recipe body is the start command. It runs under the rule's existing
shell, environment, grant, cwd, and authored-source policy. A service body may
emit bounded stdout and stderr, but cannot yield file content, publish outputs,
or use `task cached` identity. It is valid for the process to run indefinitely.

## Typed configuration

The existing rule metadata record accepts the following additional service-only
fields:

```kame
service api : ./bin/api ; {
	ready: {argv: ["./bin/api", "ready"], interval-ms: 100, timeout-ms: 15000},
	health: {argv: ["./bin/api", "health"], interval-ms: 1000, failures: 3},
	restart: {attempts: 3, backoff-ms: 250},
	stop: {grace-ms: 5000},
	log-bytes: 65536,
}
	./bin/api serve
```

The top-level fields are `ready`, `health`, `restart`, `stop`, and `log-bytes`.
Unknown fields, duplicate keys, wrong types, out-of-range numbers, empty argv,
NULs, and service-only fields on other rule kinds fail before prerequisites or
processes run.

`ready` is optional. Without it, a service becomes ready when its start process
has spawned. When configured, `argv` is executed directly (without a shell) at
the configured interval until it exits successfully or `timeout-ms` elapses.
Its default interval is 100 ms. Probe output is discarded. `health` is optional;
when configured, its direct `argv` probe runs at the configured interval, which
defaults to 1000 ms. `failures` consecutive unsuccessful probes mark the service
unhealthy. Probe intervals and counts must be positive and bounded.

`restart` defaults to zero retries and zero delay. `attempts` is the maximum
number of restarts after a failed start, readiness timeout, unhealthy result, or
unexpected process exit. `backoff-ms` defaults to 250 ms and is bounded. A
restart repeats prerequisite freshness checks before launching the body again.
A service that ends with status zero has also exited unexpectedly, unless it was
requested itself, sets no `restart` attempts and nothing running relies on it.
Consumers wait while the service is restarting and resume only after readiness.
Exhausting retries fails the service with a stable service diagnostic; process
output is never copied into that diagnostic.

`stop.grace-ms` defaults to 5000 ms. Shutdown sends SIGTERM to the service
process group, waits for the grace period, then sends SIGKILL and reaps every
child. `log-bytes` defaults to 65536 bytes. It bounds the
data of each stdout or stderr event of the service; an event that lost data
carries `"truncated":true`. Output shown to a person is not cut.

All metadata is evaluated under planning policy before any prerequisite recipe
runs. Service `env` and `shell` metadata retain their existing meanings; the
health and readiness probes inherit the resolved service environment, while
their argv comes only from the typed configuration.

## Lifecycle and ownership

The portable service state is `provisioning`, `starting`, `checking-ready`,
`ready`, `checking-health`, `restarting`, `stopping`, or terminal. The runtime
owns the service node, process identity, timers, restart count, probe request,
and bounded log buffers. Native and WASM hosts own child processes and process
groups; the portable runtime owns lifecycle decisions.

The service node publishes its ready value only after the configured readiness
condition succeeds. Dependents cannot start before that publication. Health
checks continue while the node has interest. An unhealthy or exited service is
removed from the current graph before dependents are resumed, so consumers
cannot observe stale readiness. A successful restart publishes a new service
revision and resumes the retained dependency graph.

When the last root or dependent releases a service, cancellation begins graceful
shutdown. Prerequisite interest is retained until the service process and its
children have been reaped, then released. Within a watch session, session
retention is an additional owner: releasing, invalidating, or canceling a
non-service consumer does not release a session-retained service. Releasing the
watch session, removing the service from a valid replacement graph, or replacing
a changed service generation releases that ownership.

Watch source reload may transfer ownership of an unchanged service process group
to the replacement program generation. Adoption preserves process identity,
readiness, provisioning interest, health and restart supervision, and bounded
log retention without restarting the process or emitting stop/start transitions.
A service is adoptable only when the candidate graph resolves the same service
instance, effective start recipe, shell, environment, working directory,
execution policy, and typed lifecycle metadata, and its provisioning
prerequisites have not been invalidated. Changed or removed services receive
ordinary graceful teardown; a changed service's replacement starts only after
the old process group has been reaped, and its consumers wait for readiness. A
malformed or missing source candidate leaves session-retained services active and
supervised until repair or session disposal.

Failed startup, failed probes, readiness timeout, caller cancellation, host
failure, and disposal of the owning program or watch session all use the same
teardown path; replacement of a watch program generation without adoption
releases the previous service through it. Late process or probe events are
rejected by service generation and request identity, and a retired watch
generation cannot alter a service retained by the session.

Service lifecycle events identify target, generation, attempt, and state. They
never include environment values or unbounded process output. Logs are emitted
as bounded stdout/stderr events and retain independent per-stream truncation
markers. JSON and human output report the same lifecycle transitions.
JSON uses `service-state` records carrying target, generation, attempt and state.

Releasing the last interest in a root service tears it down,
outside a watch session.
Within a watch session, retention belongs to the watch session as well: releasing
or cancelling non-service root handles does not stop an adopted service, while
disposing the watch session or removing or replacing the service does.

## Host contract

Native and WASM hosts expose start, direct-argv probe, signal, timed wait, and
reap operations for a service process group. Start returns a stable process
handle and a spawn event before readiness checks begin. Stop is idempotent. A
host must retain service stdout and stderr only up to the configured bound and
must terminate descendants on cancellation or teardown. Watch-session hosts own
adopted service process handles at the session level rather than the discarded
program generation: a replacement generation can attach to an already-started
service without issuing another start, removal, changed replacement, or session
disposal stops and reaps the original process group, and responses addressed to
a retired generation cannot alter it.

The WASM module does not spawn, probe, signal, or read clocks. It emits typed
service requests through the existing embedding boundary and accepts correlated
start, probe, timer, and terminal completions. The JavaScript CLI implements
those requests with Node child processes. Service ownership and event
correlation must remain addressable across watch source reload without
spawning a duplicate process group. Public embedding callers must receive the
same lifecycle events and must be able to cancel and dispose a service without
leaving a process group alive.

## Acceptance

- Configuration validates completely before provisioning prerequisites or
  executing any process; native and WASM diagnostics preserve authored spans.
- Prerequisites run before startup, are shared by concurrent consumers, and
  remain live until the service stops.
- Readiness gates dependents; timeout and failed probes follow the restart policy.
- Health failure and unexpected exit restart within bounds, then fail consumers
  cleanly after retries are exhausted.
- Releasing one consumer does not stop a shared service; releasing the last
  consumer performs graceful stop, forced escalation when needed, and reap.
- Logs remain within the configured per-stream bound, report truncation, and do
  not leak into diagnostics.
- Native and WASM CLI emit the same correlated lifecycle states in JSON and
  human output; public embedding tests exercise those states through teardown.
- Cancellation, timeout, host failure, invalidation, and instance disposal stop
  probes and process trees and reject late completions, except that session
  retention preserves adopted services until removal, replacement, or watch
  disposal.
- Native, WASM CLI, and public embedding tests cover lifecycle parity, repeated
  start/stop, shared prerequisites, restart recovery, health failure and cleanup.
- Watch sessions retain services across asset invalidation, cancel-on-change,
  unrelated source reload, and malformed-source repair; unchanged services keep
  process identity and emit no stop/start transitions.
- Changed or removed services are stopped and reaped before replacement or new
  effects; dependents wait for replacement readiness; session disposal reaps
  adopted services and descendants without duplicate process groups or stale
  generation requests affecting them.
