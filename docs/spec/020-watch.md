---
revision: 2
---

# Retained native and WASM watch sessions

## Contract

`--watch` on a build keeps its selected roots in one portable program. Roots
share dependencies and processes as they do in a batch build. A settled root
keeps interest in the latest graph; watching must not run every task repeatedly
or create a new program on every timer tick. Services reachable from watched
roots are retained for the watch-session lifetime, including across unrelated
invalidation, cancel-on-change, and source reload, as specified under
[services in watch sessions](#services-in-watch-sessions).

The host uses OS notifications to trigger fingerprint scans and debounces changes
for 100 ms by default. `--watch=MS` sets the quiet period in milliseconds; bare
`--watch` retains the default. Native Linux uses inotify. Node/WASM uses
Node's built-in `fs.watch`. Healthy notification mode
reconciles every 10 seconds. If any resource cannot be subscribed, the host falls
back to 200 ms scans while retaining successful subscriptions. Other native
platforms currently use polling fallback. Produced outputs are excluded. Configuration
sources are compared by bytes, including when timestamps and lengths are
unchanged. Discovered source candidates and attempted includes are observed so
missing sources and optional includes can appear later.

On hosts with reliable change timestamps, unchanged external files reuse their
content fingerprints between scans. The polling hint includes device/inode,
mode, size, and nanosecond modification/change timestamps for both following and
no-follow path views. It is not a content identity: the first scan still checks
accepted bytes, metadata-view promotion forces a check, and changes during a
read force another check. On Node/WASM, differing probes before and after a
read queue a new scan immediately, even if no second notification arrives.
Missing/error transitions remain observable. Sources,
memory resources and hosts without reliable change timestamps retain full checks.

Directory notifications are hints, not content identities: duplicate events and
unchanged bytes do not rebuild roots. Subscriptions are installed before scans
and replaced as resources change. Parent directories cover atomic replacement
and recreation; missing directories use their nearest existing ancestor. Existing
symlink targets and direct dangling-link destinations are also observed. Glob
roots subscribe to existing descendant directories and refresh after topology
changes. Directory events conservatively scan all tracked resources; overflow,
lost subscriptions and watcher errors also request a scan and refresh. Slow
reconciliation recovers silently missed events. Memory resources require fallback.

Idle hosts wait for notifications, cancellation or timer deadlines, rather than
waking every 10 ms. Active builds retain short process-service ticks. Shutdown
closes notification handles, including after source reload failures.

The scanner runs while recipes execute. By default, input changes queue until the
current build settles, then invalidate the affected resource keys in the retained
engine. With `--cancel`, the first fingerprinted change cancels and reaps active
non-service watch work immediately without stopping session-retained services;
further changes are coalesced until the configured quiet period before that work
restarts. Source changes compile and reconcile the current graph after
cancellation. The Python CLI wrapper exposes the same settings as `debounce_ms`
and `cancel_on_change` on `KameProgram.watch`.
A cancelled recipe is not transactional: writes it made before interruption are
not rolled back, but its result is not accepted and the replacement cycle runs.
A recipe publishing output newer than its changed input still reruns: timestamp
freshness cannot erase the observed invalidation. Order-only dependencies retain
their freshness exclusion. Obsolete resource subscriptions are dropped after
the next successful graph evaluation.

Without `--cancel`, source changes replace the build graph after active
non-service work settles. With `--cancel`, cancellation and reaping of that work
precede replacement. Both paths compile the candidate source graph before
launching new effects or reconciling session-retained services. Malformed or
missing sources produce authored diagnostics, keep retained services active and
supervised, and keep watching for repair without running candidate effects.
Failed attempts keep their attempted source paths; a successful compilation
replaces that source set and reconciles services as specified below. Roots,
environments, grants, tools, timeouts and retries use the invocation's original
configuration. Watching never broadens language grants.

Native watch retains diagnostic excerpts for the current source load (successful
or failed), content digests rather than source bodies for change detection, and
one pending invalidation per distinct resource. Detached external file and glob
producers can be discarded and rediscovered if the path becomes relevant again.
Glob watch stamps use fixed-size membership digests. Metadata subscriptions are
collected once per scan from the current interested consumers, so an unchanged
file is still rechecked when a new consumer starts observing its metadata.

Live stdout/stderr and JSON events retain ordinary publication and backpressure
contracts. An idle watcher publishes no repeated task events. SIGINT/SIGTERM
cancel active processes, stop session-retained services through their graceful
shutdown path, reap descendants, dispose the runtime and exit with the usual
signal-derived status. Module instance disposal releases non-session roots and
ignores stale host completions; during a watch source reload, the host preserves
session-retained service ownership until the watch itself closes or the service
is removed or replaced.

## Services in watch sessions

A service reachable from a watched root is owned by the watch session, not by a
single build cycle. It starts once and remains retained while the session lives,
sharing one instance and readiness value with every consumer. Invalidating,
rebuilding, or canceling non-service roots does not stop it, even when the root
that first requested the service is canceled or replaced. Service provisioning
prerequisites retain their lifetime interest until the service is released.

`--cancel` cancels and reaps active non-service recipes and their process trees;
it never cancels retained service process groups merely because unrelated
watched inputs changed. When a service's own declared prerequisite is invalidated
or its resolved definition changes, ordinary service invalidation, restart, and
readiness rules apply. A service consumer rerunning does not restart the service.

A source reload reconciles the session's retained services with the candidate
graph before starting new effects:

- A service instance whose target identity, bound arguments, rendered start
  recipe, rule shell, environment, working directory, execution policy, typed
  lifecycle metadata, and provisioning prerequisites are unchanged, and whose
  provisioning prerequisites have not been invalidated since the running
  generation was accepted, is adopted without restarting. Its process group,
  ready state, bounded log retention, health and restart supervision, and
  provisioning interest survive; adoption emits no stop/start pair. New
  dependents observe readiness through the replacement generation.
- A removed service is released through graceful shutdown.
- A changed service is stopped and reaped before its replacement starts; the
  replacement follows ordinary readiness, health, and restart policy. Consumers
  wait for the replacement to become ready.
- A new service starts normally after its prerequisites finish.

Compilation failure does not tear down the retained session: malformed or missing
sources produce authored diagnostics, keep existing services active and
supervised, continue watching attempted sources, and start no candidate effects
until repair succeeds. Successful reconciliation removes obsolete services and
drops their resource interest.

Session shutdown stops every retained service, including adopted services, using
the configured grace period, forced escalation, and reaping, and releases their
prerequisites. Failed startup, failed probes, host failure, or removal still
use the managed-service teardown path; program-generation replacement alone does
not release a retained service. Native and WASM hosts keep adopted process
identity addressable across source reload without starting a second process
group or accepting completions from a retired generation.

## Input-change reporting

Watch cycles follow the runtime's
[input-change validation contract](006-runtime.md#inputs-changing-during-production).
With ordinary `--watch`, confirmed changes during active production produce one
consolidated warning listing the affected input paths and stating that a rebuild
is queued, rather than asking the user to restart manually. A change detected by
completion validation must enter the pending invalidation set even if no filesystem
notification arrived. Changes detected only after a cycle completes retain ordinary
watch change reporting; they do not retrospectively assert an inconsistent build.

With `--cancel`, the change-triggered cancellation report identifies the changed
paths and the pending restart (`INPUT_CHANGE_CANCELLED`, transported as an
`input-warning` event). It replaces, rather than duplicates, the warning
for that cancelled cycle. Further confirmed changes join the coalesced change set.
Neither mode accepts affected results as reusable before recovery. An inability
to validate an input is not evidence of changed bytes and must not be presented
as a confirmed change. Existing debounce, reaping, source-reload and recovery
obligations remain unchanged.

## WASM host boundary

The module owns roots and dependency invalidation; it performs no filesystem
watching or clock reads. In a watch session, retained service process ownership
and event correlation are keyed to the session and stable service identity
rather than a discarded program generation, so a replacement generation can
adopt a running service without issuing another start request. Closing the watch
session releases adopted services. Additive ABI calls accept a JSON array of
target names, copy a nonmutating snapshot of busy state, root results and
observed resources, and invalidate a validated JSON array of file/glob keys.
Invalid batches have no partial effects. Queries preserve buffer-size/copy
semantics and the static
allocation-failure boundary. A settled file resource reports whether its cached
observation was missing, allowing hosts to catch a file created before its first
scan. The JS host owns notifications, fallback polling, source loading and signals.
Automatic OS subscriptions are CLI-only; the JavaScript embedding API retains
explicit `invalidate(resources)` for custom hosts. The Python wrapper inherits
the selected CLI host's notification behavior.

Ordinary WASM invalidation reclaims detached external file and glob producers
from previous evaluations even if the host never requests a snapshot. Idle
JavaScript iterator polls do not serialize a snapshot; the initial batch and
subsequent event batches include the current snapshot.

A file invalidation record with `observedOnly: true` instead records a host's
fingerprinted change during active production without invalidating or cancelling
the running graph. This preserves evidence of transient edits until completion
validation; the host still queues an ordinary invalidation for the next cycle.
The optional field must be boolean and obeys whole-batch validation. Watch
snapshots include `changedInputs`, a list of confirmed changed file keys from the
completed cycle, so completion validation can request recovery even without a
filesystem notification.

## Acceptance

- Changes during production yield one consolidated changed-path warning with
  queued-rebuild guidance, not one warning per consumer or a manual restart hint.
- Completion-detected changes queue recovery without an OS notification; observed-only
  change evidence survives restoration of the baseline bytes without cancelling work.
- Cancel-on-change reports the changed paths and restart once in human and JSON
  output, without an additional inconsistent-build warning for the cancelled cycle.
- Native and WASM reload an included source with preserved metadata, diagnose
  malformed input, recover after repair and replace changed dependency graphs.
- A watched service survives asset rebuilds, cancel-on-change, unrelated source
  reloads, and repair after malformed source with the same process identity;
  dependents keep observing readiness and adoption emits no stop/start pair.
- Source reconciliation stops and reaps removed or changed services before
  replacement, starts changed services through ordinary readiness policy, and
  starts no candidate effects when compilation fails.
- Editing only a service's recipe, arguments, environment, or lifecycle metadata
  restarts that service; unrelated source edits do not.
- Closing or interrupting a watch stops adopted services and descendants; late
  completions from a discarded program generation cannot revive or cancel them.
- A successful reload drops obsolete includes and their diagnostic excerpts.
  Repeated reloads do not accumulate cancellation listeners. Watch hashing of
  regular files uses bounded buffers even on the first scan.
- An input changed after a recipe's read handshake produces a second build with
  the latest bytes even when the first output has a newer timestamp.
- A burst of input changes produces one rebuild after the configured quiet period;
  `--cancel` stops an active recipe and reaps its process tree before rebuilding
  without stopping session-retained services.
- Multiple roots share a prerequisite; idle watch does not rerun settled tasks.
- Glob additions/removals, absent optional includes and missing source creation
  trigger the appropriate work. Produced outputs do not trigger rebuild loops.
- Unchanged large tool executables are not reread each polling interval on
  change-timestamp-capable hosts. Same-size edits with restored mtime, inode
  replacement, symlink-target edits and metadata-only changes remain observable.
- Root failure can recover after dependency repair; subscriptions from obsolete
  branches stop triggering work.
- Grants and scoped environments survive invalidation and source reload; denied
  operations perform no effects.
- Live output arrives before completion; blocked public sinks remain bounded.
- Interrupting idle and active watchers releases instances, retained services and
  process trees, including adopted services.
- Native and WASM watch hosts preserve retained service processes across source
  reload without duplicate process groups or leaked descendants.
- Portable allocator tests cover retained handles, repeated snapshots,
  invalidation, invalid batch rejection, failed starts and disposal.
- Public ABI tests cover query/copy, malformed resource kinds, repeated use,
  instance isolation and allocation failures.
- Recursive glob directories can appear and be replaced; subsequent edits in the
  new subtree remain observable. Missing ancestors can appear and recover roots.
- Linux `/proc` read counters verify that healthy idle watches stop frequent
  source reads and that unwatchable memory resources enable polling fallback.
