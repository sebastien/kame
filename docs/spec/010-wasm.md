---
revision: 2
---

# Go WebAssembly Host

## Purpose

The WebAssembly target embeds the portable engine and languages in browser or
server JavaScript. JavaScript supplies host capabilities; the module does not
pretend that browsers provide POSIX files or processes.

## Build Boundary

The module is a standard Go WASI preview-1 reactor built with:

```sh
CGO_ENABLED=0 GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared ./cmd/kame-wasm
```

It includes the portable engine, parsers, evaluator, program runtime, operations,
CLI grammar and presentation state. `cmd/kame-wasm` exports the primitive buffer
ABI with `//go:wasmexport`; it contains no native host or C implementation.
`tests/wasm/check-imports.mjs` checks the linked import table against the Go
runtime's WASI functions. Filesystem path operations, sockets and process launch
must not appear as module imports.

Hosts initialize `_initialize` once before calling the Kame exports. The Node
wrapper supplies an empty WASI environment with no preopened directories, no
arguments and no environment entries. Runtime clock, random and standard-stream
support come from WASI. User files, processes and environment effects continue
through explicit Kame host requests and capability grants. The Node wrapper is
server-side JavaScript; a browser embedding must provide a compatible WASI shim
as well as its chosen Kame capabilities.

The Go runtime supplies garbage collection. The reactor build does not require
a C compiler.

## Execution Model

JavaScript drives the engine synchronously through explicit calls:

1. Create a logical instance within the Go reactor.
2. Compile source.
3. Request one or more targets or expressions, or retain watch roots.
4. Call `step` until the engine emits an event or needs host work.
5. Perform host work asynchronously in JavaScript.
6. Feed completion data back with request ID and generation.
7. Continue stepping until roots complete.

The module creates no hidden thread and does not block awaiting JavaScript.
Watch roots remain retained after settling. The JavaScript host polls external
resources, sends invalidations, and reloads the program when a build source
changes; the module performs no filesystem watching.

## ABI

Runner-session termination is separate from result values and diagnostics.
After a session work item completes, `kame_wasm_session_exit_status` returns -1
when no exit was requested, or a terminal status from 0 through 255. Drivers must
stop requesting later work after termination. The portable runtime exposes the
same typed intent in `RuntimeResult.Exit`; ordinary failure diagnostics remain
available when jobs or cleanup fail. JSON lifecycle events carry a conditional
`termination: {status: N}` field. A deliberate exit alone has no diagnostic or
backtrace, and never unconditionally terminates the embedding process.

`kame_wasm_capture_limit` reports the effective invocation capture bound after a
build or session program is compiled; zero means none has been compiled. It is
the single default consulted by the native and Node hosts; configured graphs may
carry a smaller `captureLimit` for a nested command-list budget.

The exported C ABI provides conceptual operations for:

- Instance create and free.
- Complete Kame program compilation with `kame_wasm_source_compile`.
- Target or expression request and cancellation.
- Engine step.
- Next event metadata and payload copy.
- Host completion success or failure.
- Diagnostic retrieval.
- Tool declaration, host-supplied tool path, and target-scoped tool checks.
- Inspection capability policy for read-only dependency resolution.
- Retained watch roots, resource snapshots, batch invalidation and cancellation.

The tool and inspection operations are the WASM counterpart of the native
`do tools`/`do tools check` surface described in `009-cli.md`. `kame_wasm_tools`
copies the declared tool names; `kame_wasm_set_tool_path` supplies a
host-resolved executable (an empty path marks an unavailable tool);
`kame_wasm_tools_check` walks a selected target's dependency plan and returns
schema-1 diagnostic JSON Lines without executing a recipe; and
`kame_wasm_inspection_grant` configures the capability policy used while
resolving read-only computed inputs (an empty capability clears the defaults).
`kame_wasm_tools_check` may return `KAME_WASM_HOST_NEEDED` when inspection must
forward a filesystem or environment request to the embedding host; the host
steps, services the request, and retries the query, which resumes the same
resolver rather than restarting it.

The additive `kame_wasm_tools_check_report` query has the same inspection and
resumption policy, and includes a `tools-check-result` record with required tools
and their availability after the diagnostics. The CLI uses this report query;
the original diagnostic-only `kame_wasm_tools_check` contract remains unchanged.

Exact symbol names are implementation details, but the ABI must use fixed-width
integers, pointer-plus-length byte strings, and caller-owned output buffers.
No C struct layout containing pointers is exposed directly to JavaScript.

Core exports and the declaration predicate query are listed explicitly in the
build link lines (`-Wl,--export=...`) in both `Makefile` and `Kamefile`.
Additional session, process-streaming, and heap-control extensions carry
`export_name` attributes in the C ABI source.

Source-composition hosts call `kame_wasm_composition_condition(handle,
data, length, dst, capacity, out_length)`. Its JSON descriptor accepts optional
`name` and `prefix` strings, a required `predicate` string, and optional
`defines`/`environment` arrays of strings. The prefix contains only already
selected definition declarations, extracted using each source's own portable
parser. Selection follows ordinary `if` truth: only `nil` and `false` select
the false branch. The result is UTF-8 `true` or `false`; ordinary query buffer statuses,
instance diagnostics, and allocation-exhaustion recovery apply. The query never
requests host work or acquires runtime grants. Hosts retain authored predicate
spans for diagnostic rendering, select branches and includes in source order,
and supply only selected fragments to compilation. Direct registration of
uncomposed composition forms returns `FEATURE_UNSUP`. The
`kame_wasm_declaration_predicate` query has a boolean-only contract for
embedding hosts and introduces no source syntax.
Condition failures preserve structured diagnostic fields, including tips, in
the instance diagnostic JSON envelope. Reports are owned by the instance until
its next query replacing the diagnostic or destruction and are bounded at the
65,536-byte source capacity. An oversized composition report returns `NO_MEMORY`
explicitly instead of silently discarding structured fields.
Configuration frame kinds and labels are preserved, but frame locations are
omitted: the definitions-only prefix and isolated predicate do not carry an
authored origin map. Hosts locate the primary failure at the authored condition.

Every returned handle belongs to one global module handle table and encodes a
table index plus a generation. Its table entry records the owning instance.
Zero is invalid. Freeing increments the slot generation; stale or foreign
handles return `HANDLE_INVALID`. Generation overflow retires the slot for the
remaining module lifetime.

File-backed builds and inspection commands load include fragments through the
host. The optional `kame_wasm_set_build_sources(handle, data, length)` export
accepts a copied JSON descriptor with `sources` entries containing `name`, `text`,
and authored byte `offset`, after initializing an empty source instance and
before target execution or preparation. The portable compiler combines these
fragments and maps diagnostic spans back to authored sources. No filesystem work
occurs during compilation. Build and runner session descriptors carry `force`
as 0 or 1, and `timeoutMS`, `retryCount`, and `captureLimit` as nonnegative
integers, into portable runtime options; `--force` bypasses file freshness and
cached-task lookup on either host. Registration failures expose their complete diagnostic list through
the target-event query, including in non-JSON presentation modes.

Build fragments use Kame file grammar by default. A host can set `lang` to
`km` for an inline Kame fragment, `kash` for a Kash fragment, or `expr` for
an expression fragment.

Optional `trackTimings` is 0 or 1. Timing collection defaults off for embedding
clients; the CLI opts in. It uses the driver's existing monotonic tick clock and
cache-get/put transport, without expression grants or new request kinds. Advisory
`target-estimate` events carry `estimateMS`; they are not freshness evidence.

Build source entries and session fragments may carry an outer-to-inner `includes`
list. Each entry contains nonempty `source` and `label` strings (the including
source and included source), plus authored byte `start` and `end` offsets with
`0 <= start <= end <= 2147483647`. The host supplies this provenance; the compiler
never opens includes to reconstruct it. Invalid fields fail `PARSE_ERR` before
registration. Compilation errors map primary and related locations separately
and retain both inclusion paths, including distinct sites loading the same file.

Build source entries, session fragments, source-selection definitions and
their conditions may also carry `sourceDirectory`, an
absolute lexical directory supplied by the file loader. An omitted or empty value
provides no file-backed context. It is independent of the display `name`, cwd, and
the session's `inline` entry-selection flag. `module/dir` uses this metadata at
its authored expression, including in functions called from another source;
generated expressions do not acquire context through coincident byte spans.
Nonstring or nonabsolute nonempty values fail `PARSE_ERR` before registration.
Included Kash session fragments are definition-only libraries, validated before
execution; the host expands their literal includes using the portable parser.

## Host Requests

Host request kinds include:

- Read file.
- Write file.
- Stat path.
- Expand glob.
- Read environment variable.
- Run process-like operation.
- Read wall or monotonic time when needed.

Kind 42 loads an evaluator-validated authored Kame or Kash module source. Its
payload is one absolute lexical path string. A present file completes with its
raw bytes, a missing file completes with nil, and other failures complete with a
diagnostic. This is source-loading authority, not a read
grant: ordinary operations cannot submit kind 42, and a host must not treat a
kind-1 read request as a substitute. Embedders that do not support source loads
must complete kind 42 with an explicit unsupported diagnostic. The node,
generation, attempt, and request ID follow the ordinary completion contract.

Kind 43 checks the directory named by Kash's `cd`. The payload is one
absolute lexical path string. The host completes the request with the JSON
Boolean `true` for an existing directory and `false` otherwise. The probe
confers no file access and returns no other metadata.

Kind 44 delivers a signal requested by `kill -SIGNAL`. The payload joins the
decimal process request ID and the signal selector with `:`. The selector is
a name such as `SIGTERM` or a decimal signal number. The ID identifies a process
request in the same instance. The host delivers the signal to that request's
process groups and completes the control request independently of the process's
terminal result. A request that already ended needs no delivery.

Kind 46 exchanges bytes with an evaluator-owned `callable` stage in a process
graph. Its JSON fields are `process`, `stage`, `op`, `bytes`, `status`,
`signal`, and `cancelled`. The process ID identifies a live graph in the same
instance and the stage index is zero-based. Only one data exchange and one
independent output watch per stage may be outstanding at a time.

- `read` completes with at most 32 KiB of raw stdin bytes or nil at EOF.
  An optional `frame` of `:lines` or `:nul` stops the read after the first
  newline or NUL, respectively, and includes that delimiter in the result.
  Hosts leave all later bytes on the shared input for the next consumer.
- `watch` waits for stdout to close. It completes with nil when the consumer
  closes the port or the graph cancels the stage, or with JSON `true` when the
  stage finishes first. It transfers no bytes and can complete while a data
  exchange is pending.
- `stdout` and `stderr` carry one nonempty base64 chunk of at most 32 KiB
  decoded bytes. The host acknowledges after writing to the selected port.
- `finish` closes the stage's ports and reports its status and signal to the
  graph. A cancelled stage has zero status and signal.

Write and finish acknowledgements are JSON `true`. A closed endpoint returns
nil. Errors report a diagnostic. Reads, watches, and finish carry an empty
byte string.

A browser host may map these to an in-memory filesystem, server API, sandbox,
or reject them with a capability diagnostic. A process request is semantic, not
POSIX-specific: the host streams stdout/stderr chunks and terminal status back
using the same request ID.

Kind 47 presents an interaction under [057 Kash UI](057-kash-ui.md). The
payload and completion are UTF-8 JSON objects in the UI protocol. Hosts
without a suitable backend complete with `{"declined":"unavailable"}` and
never read invocation stdin.

Cached-task hosts also receive ABI kinds 24 and 25 to acquire and release an
opaque cache-key lock. The host completes kind 24 only after exclusive
ownership is established. Kind 25 is idempotent so cancellation can release a
pending or acquired lease. Cache get occurs after lock acquisition; cache put
completes before the runtime releases the lock.

Each host request includes the originating node, generation, and attempt.

Late completion for a cancelled or superseded generation is accepted by the
ABI and ignored by the engine.

## Events

Events use a stable versioned binary envelope containing:

- Schema version.
- Event kind.
- Root, node, and request handles as applicable.
- Generation and revision.
- Payload length.

Payloads use canonical JSON for structured values and raw bytes for
process/file chunks. The host queries required payload length, then copies into
its buffer. Querying pins that event until copy or explicit discard, so another
step cannot replace it. Completion input bytes are copied synchronously before
the completion call returns; JavaScript may then release its buffer. Payload
pointers into the WebAssembly heap are not retained across calls that may
allocate.

## Memory

Go owns evaluator objects and reclaims them with its garbage collector. Logical
instances share one runtime heap. Freeing an instance drops its retained runtime,
presentation and request state; memory can be reused after collection. Linear
memory can grow and cannot shrink. Embedders must bound whole-module resources
at the execution environment when hard isolation is required.

The former C arena's per-instance 16 MiB budget, recoverable allocator exhaustion
and `kame_wasm_instance_set_heap_limit` are retired. Go allocation failure may
terminate or trap the module; it is not a recoverable per-instance diagnostic.
Language limits, capture bounds and stream queue budgets still apply.

Caller buffers remain explicitly owned. `kame_wasm_alloc` pins their backing
storage, and `kame_wasm_free(pointer, requestedSize)` releases only an exact live
allocation. Invalid ranges, wrong sizes and double frees return `STATE_INVALID`;
`(0, 0)` is a no-op. Reacquire linear-memory views after any allocating call.
`kame_wasm_host_heap_used/peak` count requested caller-buffer bytes;
`kame_wasm_system_heap_used` reports process-wide Go live heap bytes, including
all instances. Per-instance heap metrics are retired. `kame_wasm_collect` requests
a Go collection, useful before comparing retained-memory measurements.

Tests measure retained heap after collection, with bounds allowing Go allocator
metadata and runtime caches. Exact arena coalescing or identical linear-memory
page counts after every operation are not Go guarantees.

`kame_wasm_process_retain_limit(instance, request)` reports
the portable process retention budget (zero request selects the pinned request;
`UINT32_MAX` means invalid). Recipe hosts retain that prefix plus at most one
sentinel byte, preserving terminal truncation metadata while forwarding every
live chunk. Binary event JSON scratch uses the instance allocator as well.

The POSIX JavaScript CLI host uses the system `mkfifo` utility for intermediate
Kash pipeline descriptors. Children inherit blocking FIFO endpoints directly,
preserving kernel backpressure, EOF, and SIGPIPE semantics; intermediate stdout
never passes through JavaScript capture buffers. The private FIFO paths are
unlinked before graph execution. An unavailable utility produces `HOST_FAIL`.
Node's socket-based subprocess `pipe` streams are not interchangeable here:
early-reader closure can produce ECONNRESET instead of native SIGPIPE.

File-rule shell requests use ABI kind 16: a JSON object with `script` and
`outputs`, with optional `environment` string assignments and optional `shell`
argv. A supplied shell argv must be nonempty, contain only strings without NUL,
and have a nonempty executable. Remaining arguments, including empty strings,
are preserved before appending the rendered recipe text. The embedding host
creates output parent directories before launch. Existing recipe descriptors
without a shell field retain the invocation shell policy. A present `environment`
is an exact snapshot, including an empty array; an omitted field retains the host
invocation environment. Collected shell calls bound to a target use the same kind
16 descriptor with empty `outputs` and `capture: true`. The marker keeps the
request as a captured shell-operation result, distinct from a recipe even though
both carry an exact target environment.
Kash file recipes request output-parent preparation separately through ABI kind
21: the same recipe descriptor with an empty `script`. The host validates
`outputs`, creates their parent directories, and completes with nil before any
structured process runs. An existing parent must be a directory.

File-rule freshness and successful-output verification use ABI kind 20
(`file-times`): a JSON array of canonical paths. The host completes it with a
JSON array in the same order, containing decimal nanosecond modification times
as strings, or null for absent paths. Strings preserve 64-bit timestamps across
JavaScript transport; portable hosts may supply integer values directly.
Freshness also requests the opaque file-context cache record through the existing
cache-get protocol. A missing record is nil. Scoped successful builds publish
updated records through cache-put.

After a recipe completes successfully, the engine verifies every declared
output through a separate kind-20 request.
It reports `OUTPUT_MISSING` and withholds dependent execution when an output is
absent; a host verification failure remains a failure. Kind 17 is reserved and
is not the output-verification request. Embedding hosts must service
kind 20 and cache requests when forwarding file rules. These metadata checks do
not evaluate a user library read or broaden expression grants.

External file observations use ABI kind 27 (`file-content`), with a canonical
path payload. Complete with bytes or JSON `{"sha256":"<64 hex digits>"}` for a
readable regular file, nil for a missing
path, false for a present non-regular path, or true for a present regular file
whose bytes could not be read. A stat failure other than absence is a diagnostic,
except kind 27 may return false when no-follow inspection proves a symbolic link
whose target cannot be followed. Its link views remain inspectable; this does not
supply a reusable content signature.
The engine hashes transported bytes or validates the explicit digest record;
neither boolean state supplies a reusable signature. A digest is the exact
SHA-256 of file content, never metadata, a cached freshness decision, or a
timestamp/size shortcut. The trusted filesystem host computes it in bounded
chunks; native `ProgramHost.FileSignature` uses the same content algorithm.
This keeps executables and large artifact observations out of the instance heap.
Raw library reads still return actual bytes. Existing hosts may continue sending
bytes, including through custom callbacks. Kind 29 (`output-content`) uses the same protocol for declared
build outputs, under internal build authority rather than expression read grants.
For a final-component symbolic link, kind 29 instead completes with JSON
`{"link":"<exact UTF-8 destination text>"}`, without following the link. This
includes directory links, dangling links and loops. The engine records the string's
value signature under the link-target aspect, distinct from regular-file content.
Kinds 27 and 28 retain their ordinary followed-content semantics.
Kind 28 (`tool-content`) uses the same protocol for resolved
executable dependencies, without requiring an additional user read grant.
Embedding hosts must service these requests as well as user file reads.
Native implementations of `ProgramHost` implement `FileSignature(name)` for
content observations; return `SignatureUnavailable` on read failure. Native
and memory hosts must produce the same `SignatureContent` SHA-256 as hashing
the complete byte stream. Absence/non-regular classification remains the
runtime's stat-based responsibility, not the digest method's.

No-follow user filesystem requests are ABI kinds 30 (`lstat`) and 31 (`readlink`),
using a canonical path payload and read capability checks. Kind 30 completes with
the metadata record defined in `007-library.md`, including `link` and `regular`,
or nil for a confirmed missing entry. The evaluator tracks absence, omits the
entry from kind filters and reports `FS_ERR` for a direct `lstat`. Kind 31
returns the exact validated UTF-8 target string. Other failures complete with
`FS_ERR`, including permission and encoding errors. Memory resources have no
symlinks. Parent components still follow filesystem resolution.

The portable `FileSystem` and flattened `ProgramHost` interfaces include
`Readlink(allocator, name) LinkResult`: successful target strings are owned by
the caller's allocator and `Failed` reports unavailable/invalid targets. Native
hosts retain a `Symlink` flag in no-follow `FileInfo`. Embedding hosts must add
handlers for the two new wire kinds; the operation names are not serialized as
generic file reads.

Accepted file observations distinguish followed metadata, no-follow metadata,
and target text. A watch resource's `metadata` flag covers all three views and
can become true after a suspended host request completes. Existing content-only
watches must then be promoted rather than retaining their initial flag. A
metadata watch must detect retargeting even when both referents are absent.

For a grouped glob, the watch snapshot supplies `scan` (an ordinary host
wildcard) and `pattern` (the display spelling) alongside its opaque `name`.
Use `scan` for candidate enumeration. Before comparing membership, call
`kame_wasm_watch_glob_fingerprint(instance, name, name_length, candidates,
candidates_length, destination, capacity, length)` with the snapshot's name
and a JSON array of candidate path strings. It returns a hexadecimal digest
of the exact matched list using the query/copy convention. A settled resource's
`signature` field uses the same digest. The query does not change watch state.
Pass the original snapshot name unchanged in invalidation batches.

Kash command-word globs use kind 48 instead of ordinary wildcard kind 6.
The payload is the same plain scan pattern and completion is a JSON array of
path strings. Do not match or descend into a dot-prefixed entry unless the
corresponding component starts with a literal dot. `**` never consumes a
hidden component, but subsequent explicit components can. Command-glob watch
records also include `commandGlob: true`; use the same traversal for their
membership scans. Ordinary wildcards keep kind 6 and include dot-prefixed paths.

Declaration-time `files`, `dirs`, and `wildcard` use read request kind 45.
The payload for regular-file membership is the candidate wildcard. For other
kind masks the wildcard follows NUL, one lowercase hexadecimal mask digit,
and NUL. The bits select regular files (1), directories (2), symbolic links
(4), and other entries (8). The host returns a JSON array of candidate paths
selected by the mask, checking kinds without following a final symlink. The
module applies the exact pattern and owns the registration snapshot. A registration entry point
may return `HOST_NEEDED`; service the request through the normal completion API
and repeat the entry point with the same operands. The module reuses completed
scans from that registration. It publishes a program only when registration
finishes.

`kame_wasm_declaration_state(instance, destination, capacity, length)` reports
declaration snapshots after either successful or failed registration. Each
entry includes `kind` (`discovery`), `name`, `scan`, `pattern`, `kindMask`,
`directory`, and the accepted `signature`. A watch host enumerates candidates
using `scan` relative to `directory`, applies `kindMask`, and passes
`{name, directory, candidates}` as JSON to
`kame_wasm_declaration_fingerprint(instance, data, data_length, destination,
capacity, length)`. This pure query works without a compiled program. A changed
signature requires a new registration and selection of the watch roots.

Imports and includes reached during registration use source request kind 42 and the same
`HOST_NEEDED` protocol. Their state entries use `kind: "declaration-source"`.
The signature is the SHA-256 of the accepted source bytes, `missing` for an
absent lookup candidate, or `unavailable` after a failed read. Hosts re-register
when those signatures change, including after an initially failed registration.

Structured process requests distinguish direct argv (ABI kind 13, a JSON argv
array) from pipelines (kind 14, a JSON array of stage argv arrays) and redirected
configured graphs (kind 15, a JSON object with `stages`, `input`, `output`,
`append`, `captureLimit` when positive, and a parallel `setup` array). Each setup
record carries `cwd`, `timeoutMS`, and `environment` (`KEY=value` overrides).
Stages inherit the invocation environment and limits; their own timeout terminates
the whole graph but ceases when that stage exits. PATH lookup uses the effective
stage environment and cwd. Setup does not broaden caller grants.
Runner-session descriptors may opt into borrowed data input with integer
`dataInput: 1` (omitted or zero means closed). The embedding host retains and
services that stream; no input bytes or operating-system descriptors cross the
WASM ABI. Configured process descriptors carry `inputMode: "closed"` or
`"invocation"`, with a zero-based `inputRoot` for invocation mode. File paths and
graph edges remain explicit independent input dispositions. Unknown modes or an
unavailable invocation stream must fail before process launch or output
truncation, never silently become EOF. Sequential requests share the remaining
bytes without host read-ahead loss, and must not close the caller's stream.
Input-supplied sessions conservatively disable cached execution and file
freshness reuse. Native `program.Options` supplies the same opt-in with
`HasInput` and borrowed `InputFD`; ordinary recipes and embeddings default closed.
Redirection paths are authorized before opening; input opens before output so a
missing source cannot truncate the destination. Redirected stdout is neither
captured nor UTF-8 decoded. A pipeline is
one owned host request: all stages are validated before launch, intermediate
streams are connected directly, every stage's stderr is live, and only final
stdout is captured. Aggregate failure selects the rightmost failing stage;
signal exits contribute `128 + signal`. Exit completions carry aggregate status,
signal, and per-stage status/signal/outcome records. A successful capture may
complete directly as UTF-8 text to avoid escaping large strings through JSON.
Launch failures, timeout, cancellation, and capture overflow terminate and reap
all remaining stages before completing the request.
Configured stage setup may include `acceptExit`, a list of distinct integers
from 1 through 255. Only ordinary executable/each-worker exits are accepted.
Hosts preserve raw status/signal and publish separate integer `effectiveStatus`
on stage and aggregate completions, plus aggregate `effectiveSignal`. Zero
effective status means effective success. Collection
retains the last unaccepted worker in record order and the last effectively
failing node in prepared order; a later accepted raw nonzero status cannot mask
it. Signals and operator/launch/transport failures remain fatal.

Single-command typed capture adds a normalized `capture` record with boolean
`stdout`/`stderr` selections and positive integer `stdoutLimit`/`stderrLimit`.
Validate it before execution; capture selected streams concurrently, suppress
their publication, preserve unselected live streams, and cancel/reap on overflow.
`kame_wasm_complete_capture(instance, request, metadata, metadata_len, output,
output_len, error_output, error_len)` copies canonical JSON completion metadata
(a record without stdout/stderr fields) and two exact byte buffers. Metadata
retains stage, raw aggregate and effective status; the evaluator applies the
request's stream selection, including empty bytes versus nil. Hosts without
this binary completion reject capture before launch rather than decode bytes
as text or expand them into JSON byte arrays.

Watch invalidation batches also accept `{ "kind": "tool", "name": NAME }` to
refresh a resolver observation, including a previously missing optional tool.
Individual `free` operations still release owned engine objects where supported
so native and WebAssembly behavior remain comparable.

Incremental records use ABI kind **40**, JSON
`{"reader":ID,"path"PATH:,"delimiter":10|0}` with optional `"stdin":true`.
Stdin requests have an empty path and borrow the invocation's remaining input
without a file grant. IDs are instance-scoped positive
integers. For file sources, the first read opens and validates a regular local file; later reads
retain the same descriptor, path, delimiter, and offset. Read authority still
applies. Complete with one raw string record including its delimiter, or nil
for EOF. Transport raw bytes with `complete_text` without lossy decoding: the
portable evaluator validates UTF-8, delimiter framing, and the 64 KiB record
bound. Read/framing failures are diagnostics, never EOF or truncation. File
read-ahead is bounded and must not discard the next record.

Kind **41**, the same JSON shape with an empty path, releases that reader;
complete with nil. Release is idempotent and must work during cancellation.
Readers also close on instance disposal, and unsupported hosts reject these
kinds rather than substituting whole-file capture. Native `ProgramHost`
implements `ReadRecord` and `CloseRecord` with the same ownership contract.
For stdin, hosts enforce an exclusive active claim (`KASH_DOUBLE_CONSUME` for a
competing reader), stop exactly at the delimiter, and preserve the caller's
descriptor and status flags. Pending reads must remain cancellable; closing the
reader releases its claim and prevents future reads. Native `ReadRecord` accepts
the borrowed input FD and returns `Waiting` while retaining bounded partial
record progress; the runtime polls pending requests and cancels them on release.
Node supports regular files and Linux pipes/FIFOs, reopening pipes through
`/proc/self/fd/FD` with independent nonblocking flags. Unsupported handles,
including Node sockets, report `FEATURE_UNSUP` before consuming bytes. No blocking
thread-pool read, whole-input capture, or per-record subprocess is substituted.

Explicit process topology uses ABI request kind **32**, not the linear pipeline
kinds above. Its JSON descriptor adds parallel `kinds` (empty for executable
nodes, `merge`, `broadcast`, `frame`, `encode`, `filter`, or `copy` for native nodes) and `edges` (zero-based `[from,
to]` pairs). Native nodes have empty argv arrays. Each `setup` may also carry
`input`, `output`, and `append` file redirections. Hosts validate cardinalities,
acyclicity, grants, and all stage configurations before launch or truncation.
They join every node, retain the causal failure when cancelling peers, and keep
terminal presentation outputs distinct from channel edges. Unsupported hosts
must reject kind 32 rather than silently execute the nodes as a linear pipeline.

The `emit` node routes bytes from an evaluated `out!` or `err!` invocation.
Its argv is empty. Its setup carries standard base64 in `emit` and a Boolean
`emitError` selecting stderr. Apply the usual stdout and stderr dispositions,
including the order of stderr duplication. An `emit` node needs no run grant,
and all file redirections require the usual grants. It closes unused stdin.

A `callable` node has empty argv and uses kind 46 for its evaluator-owned I/O.
A nested process descriptor may carry `stageParent` with the enclosing graph
request ID in `graph`, the zero-based `index` of that callable, and Boolean
`input`, `stdout`, and `stderr` selectors. These selectors apply to the
nested request's default ports. Explicit redirections, pipeline connections,
and private captures keep their normal precedence. When `input` is true,
`inputRoot` selects the stage that borrows stdin. The nested request shares
the enclosing input's current position and releases the borrow on completion.

The optional parallel Boolean `framed` array declares each node's output kind
(omitting it means all-byte topology). Hosts validate input/output framing as
well as cardinality. Framed pipes carry a private uint32 little-endian length
followed by 1–65536 exact payload bytes; empty input emits no records. Framed
merges never interleave envelopes. Executables receive decoded payloads only.

`kame_wasm_stream_item(instance, request, node, data, length)` synchronously
evaluates the live request's authored predicate in the shared evaluator; payload
is data, never source. `node = -1` only validates UTF-8. Return values are 0/1 or
negative reserved operator statuses: 120 encoding, 121 record limit, 122 forbidden
effect, 123 non-Boolean result, 124 predicate failure. Hosts report positive
statuses in that native node's result, not as executable exit reinterpretation.
Calls accept active or parked request handles belonging to the same instance;
stale/foreign handles fail without changing the active request. The call cannot
submit host work or suspend. A missing export means framed execution is unsupported.

Live stream operands use request kind **33** with the same topology descriptor.
Edges may now be `[from, to, argument]`, where a positive `argument` is the actual
zero-based argv index (never index 0). Ordinary `[from, to]` edges still feed
stdin. Hosts enforce one incoming stdin edge, unique argument slots, one reader
per source output, valid slot bounds, and byte encoding at executable boundaries.
The evaluator resolves authored slots after list splicing; descriptor argv values
at injected slots are placeholders, not usable filesystem paths. The host maps
them to live pipe paths only at launch. Node uses private FIFO paths with owned
POSIX `dd` relays and a real FIFO open rendezvous; native POSIX can use inherited
descriptors directly. No capture, trimming, expression
parsing, or temporary-file materialization is permitted. Kind 33 prevents older
hosts from silently treating an argument connection as stdin. Unsupported hosts
must report `KASH_STREAM_OPERAND_UNSUPPORTED` before launching/truncating anything.

Native `ProcessHost` / `ProgramHost` implementations expose
`SupportsStreamOperands() bool`; return false unless live pipe-backed operands
are validated for that backend. `ProcessEdge.Argument` uses the same zero/stdin,
positive/argv convention. Static parse inspection instead reports the one-based
authored AST item as `argumentItem`, because inspection cannot expand argv values.

Configured working buffers use request kind **34**, including when a graph also
has injected arguments. It adds `buffers`, one integer per stage: zero selects
the bounded default, and 1..65536 is the per-input payload budget. Only native
`merge`, `broadcast`, and `balance` nodes accept nonzero budgets. A framed payload
larger than its configured budget fails with native operator status 126,
classified as `KASH_BUFFER_LIMIT`; the four-byte envelope does not count against
the budget. Kind 34 prevents an older host from silently ignoring a bound.

`balance` is a framed 1:N node (N >= 2). It routes each complete item to exactly
one output in edge order, round-robin, and blocks until that assignment is
delivered. It closes every output at EOF, including never-assigned outputs.
It neither starts per-record workers nor drops/skips records for a slow child.

Lossy framed broadcasts use request kind **35**, taking precedence over kinds
33/34 when argument inputs or explicit byte budgets are also present. They add
mandatory stage-aligned integer arrays `overflows` (0 block, 1 drop-new,
2 drop-old, 3 latest) and `bufferItems` (0 default, otherwise 1..1024). Nonzero
overflow is valid only on framed `broadcast`. Block requires zero pending-item
limit; latest accepts zero/default or one. The evaluator supplies effective
defaults (64 pending items, or one for latest). A byte budget bounds input
assembly and queued payload bytes per output; one additional immutable in-flight
record per output is protected until its write completes. Frame headers and
bounded queue metadata are extra. EOF flushes retained records. Destination
closure still fails the graph; dropping a record is never a failure by itself.
Hosts must reject missing/malformed policies before launching/truncating anything,
not silently downgrade them to a lossless or unbounded implementation.

Topology process completions may add `edgeMetrics`, an edge-aligned array of
seven-integer rows: `[measurement, bytes, items, droppedItems, queueHighWaterBytes,
queueHighWaterItems, saturated]`. Measurement 0 means unavailable, 1 means
completed operator writes, 2 means operator reads, and 3 means queued completed
operator writes with measured high-water marks. Items/drops are -1 on byte edges;
public graph Results expose them as nil. All counters are exact, nonnegative,
and at most 2^53-1; saturation sets the final field to 1. Frame headers are not
payload bytes. Partial writes are not counted as completed writes. Rows are
validated before publication, including queue limits and stream kinds.

The field is optional: older hosts and uninstrumented direct OS pipes remain
explicitly unknown. It does not require a new request kind or WASM export.
Statement/Result completions retain it through JSON; successful stdout captures
still complete as text. Native `ProcessEvent.EdgeMetrics` supplies the same
data through `ProcessMetricsPayload`. Graph Results add terminal node topology,
tracked executable paths, and per-node outcomes without rerunning predicates.

Optional `kame_wasm_process_snapshot(handle, request, data, length)` accepts a
canonical JSON object with `states` (one integer per prepared node: 0 unknown,
1 running, 2 waiting-input, 3 waiting-output, 4 completed, 5 failed, 6 cancelled,
7 timed-out) and optional `edgeMetrics` rows in the completion format above.
The export validates the owned active/parked process request, memory range, 1 MiB
wire cap, node/edge counts, state range, and counter shape/ranges. It emits a
coalesced `process-snapshot` event, never completes a request. Events carry
`graph: {terminal:false,nodes:[{id,kind,program,state}],edges:[{id,from,to,kind,argvIndex,measurement,...}]}` with
prepared IDs scoped by request and node/generation/attempt identity. Standalone
expression evaluations have no target event stream and ignore progress.

The Node host uses the optional export only when available, samples every 100 ms
plus launch/final samples, reuses bounded WASM scratch space, and cancels its timer
before completion. Missing support does not downgrade execution semantics.
Live fields are independent observations, not a cross-field transaction. Final
Result counters retain the stronger post-completion contract.

Process request kind **36** requires explicit merge-order support. Its descriptor
adds a node-aligned `orders` integer array (0 ready, 1 strict framed round-robin)
and always includes `buffers`, `overflows`, and `bufferItems`, including defaults.
Only merge nodes may use order 1, and their inputs must be framed. Hosts reject
missing/malformed policy arrays before launch or redirection truncation; older
hosts must reject the unknown request kind rather than silently reorder output.
Kinds 32–35 retain their existing default ready-merge semantics.

Process request kind **37** requires graph-wide failure collection. It carries
`failurePolicy: 1` and all four node-aligned `orders`, `buffers`, `overflows`, and
`bufferItems` arrays, including defaults. Missing/non-integer/out-of-range policy
values and incomplete arrays are rejected before effects. Kind 37 cannot silently
downgrade to fail-fast by omitting the field or setting it to zero. Older kinds
retain fail-fast defaults when no policy is present. Unknown hosts must reject 37.

Collection preserves ordinary external nonzero exit statuses while allowing
other owned stages to finish; aggregate status is the last failing prepared node.
Signals, launch errors, operator errors, timeouts, and cancellation remain fatal.
Native `ProcessRequest.CollectFailures` has the same contract and requires topology
execution. Static annotations are reconciled in the evaluator before submission;
they are never evaluated configuration or implicit failure acceptance.

Process request kind **38** requires explicit per-record execution. At least one
node has kind `each`, nonempty prepared argv, exactly one framed stdin edge, no
argument edges, and byte stdout. The descriptor requires all four node-aligned
policy arrays and an integer `failurePolicy` of 0 (fail-fast) or 1 (collect).
Worker argv is authorized like a process, never skipped like a built-in mux.
Unknown hosts must reject 38, not launch one long-running command instead.

Each node starts at most one worker at a time, passing exactly one decoded framed
payload to stdin and then EOF. Stdout is bounded byte transport, concatenated in
record order. Empty input starts no worker. Redirections and setup are prepared
once; timeout is for the entire operator. Ordinary exits retain executable status
identity, even when their values coincide with mux diagnostic codes. A worker node
retains its last nonzero status under collection; no per-record history is sent.

Publication request kind **39** carries JSON `{staged,destination}` for one
completed staged regular file. Complete with JSON `{code,published,stagedRemoved}`;
empty `code` requires both flags true. Existing destination entries give
`FS_EXISTS`, unavailable safe primitives or cross-filesystem requests give
`FS_UNSUPPORTED`, and post-commit failures give `FS_PUBLISHED` with the known
commit/cleanup outcome. Never downgrade to replacing rename or copying. Hosts
must reconcile commit outcomes before acknowledging cancellation. Node implements
exclusive hard-link creation followed by staging unlink; memory hosts and Windows
reject this operation. It requires read/write on staging and write on destination,
including scoped grants before custom callbacks. Trusted parent directories and
stable caller-owned staging are required; this is not crash durability or input
compare-and-publish. See `046-kash-scripting-and-publication.md`.

Each instance owns its latest diagnostic. Query failures preserve that report
until a later query replaces it or the instance is freed. Rich composition
reports are limited to 65536 bytes; an oversized report returns `NO_MEMORY`
without invalidating the instance. Invalid caller pointers are rejected before
access, while actual runtime faults may trap.

The JavaScript host preserves the diagnostic when an ABI process publisher
fails. On POSIX it uses detached process groups and FIFO-backed pipeline
connections. On Windows it connects pipeline stages with Node streams and uses
`taskkill /T /F` to stop a child and its descendants; completion waits for the
tree-stop request and every direct child to close. Streaming callbacks
must not throw uncaught exceptions or retry an exhausted instance.

## JavaScript CLI Wrapper

### Role

`dist/kame.js` is the canonical JavaScript entry point to the Go WASI
module and the WebAssembly counterpart of the native CLI in `009-cli.md`. Its
source is `src/js/kame.js`; packaging copies it unchanged. It is one ESM file
that requires only Node 18 or later and an adjacent `kame.wasm`, with no
third-party dependencies.

```text
node dist/kame.js [OPTIONS] [TARGET...]
node dist/kame.js do COMMAND [OPTIONS] [ARG...]
```

Host-service conformance tests use this production wrapper, not a second test
host implementation. `tests/wasm/abi-probe.mjs` is limited to raw ABI information and
self-tests (`--abi-info` and `--self-test`). Independent raw ABI tests retain
coverage of synchronous queries, event headers, memory growth, handles and
completion validation even when the production wrapper uses asynchronous calls.

### CLI Contract

The wrapper reproduces the invocation model of `009-cli.md`: the same options
and commands, the same stream separation (normal output and JSON on stdout,
progress and human diagnostics on stderr), and the same exit statuses (0 for
success, 1 for parse, evaluation, build, or cache failure, 2 for usage errors,
and 128 plus the signal number for forced termination). `--json` emits execution
JSON Lines with `schema: 1`; static inspection uses its command-specific framing.
Human progress, outcome rows, and the live dashboard use the portable presenter
specified in `036-cli_ansi.md`. JavaScript supplies terminal facts, schedules
nonblocking display updates, and publishes the resulting bytes; it does not
reimplement the ANSI or text layout. Process streams remain host-owned and
byte-exact. Presentation ABI calls are scoped to the CLI invocation and do not
change the public event JSON or the host-request protocol.

`kame_wasm_present(instance, snapshot, snapshot_len, dst, capacity, out_len)`
is the read-only presentation query. A zero-capacity query reports the required
byte count; copying the same snapshot must not consume events or advance
presentation state. The copied JSON snapshot selects `frame`, `paint`, `outcome`,
or `summary`. Frames supply command/subject, dry-run/watch-cycle metadata,
terminal dimensions, styling, established counts and worker facts, and elapsed
milliseconds. Paint supplies old/new frames and their owned row counts. Outcomes
supply target, outcome and optional measured timing; summaries supply command,
exit status, diagnostic presence and counts. Results are display bytes, not JSON
events. Inputs are bounded to 1 MiB and dimensions/worker lists to 4096; invalid
snapshots fail explicitly. This rendering query is not an alternative source of
execution facts.

`kame_wasm_present_observe(instance, scope, now_ns, data, length)` mutates the
invocation-owned portable presentation state exactly once. It consumes a copied
target/process/service observation, or a private `work-started`/`work-finished`
dispatch observation. `scope` namespaces execution-instance identities within one
CLI invocation; equal node IDs and generations from different instances cannot
collide. `now_ns` is an explicit nonnegative monotonic timestamp, never wall time.
The presenter owns deduplication, worker slots, retries, service occupancy, target
timing and terminal counts. The wrapper queries counts but does not recompute
them. Malformed observations fail without mutating established state.

The first valid observation creates a dedicated presentation state on an otherwise
unused instance. A rejected first observation retains no presentation state and does not
prevent later source compilation or heap-limit configuration. `reset` releases
all prior state; `cycle` releases target outcome identities and counts but
preserves active workers and ready services. Instance free releases the presentation state.
Source compilation and presentation state are mutually
exclusive on one handle. Rendering with `tracked: true` uses this state instead
of host-supplied counts/workers. `op: "counts"` returns the four aggregate counts;
tracked outcomes include the original event and decimal-string `scope` to select
their measured timing. `nowNS` supplies the current render timestamp. Repeated
query/copy calls neither consume events nor reset timing or counts.

`kame_wasm_work_prepare(instance, dst, capacity, out_len)` establishes an optional
CLI pre-dispatch boundary. It prepares the same deterministic ready batch as a
normal tick and reports only the next actual target dispatch. Repeated queries
before `step` return the same observation without dispatching it. The following
step executes that item; later prepare/step calls finish the retained batch in
the original order before selecting another batch. Cancelled or invalidated
claims cannot dispatch or acquire an evaluating worker. The CLI publishes an
`evaluating` worker before the synchronous call and retires that observation as
soon as the call returns, including failures. Queued parents do not acquire
workers. Hosts that do not request this boundary keep ordinary batched stepping;
embedding APIs and public event JSON gain no animation events or terminal I/O.

`plan`, `inputs`, and `outputs` follow the recursive, read-only schema-2 contract
in `037-build-inspection.md`, including stages and explicit deferred discovery.
Host-backed resolution resumes through the inspection host protocol, never an
empty memory-filesystem substitute or execution of an artifact producer. Repeated
size/copy queries preserve identities and release inspection interest on failure
or cancellation. `-V` and `--version` print `kame VERSION (runtime=WASM)`; the launcher
may answer that request without loading the module (`015-distribution.md`).
Runtime spelling and its distinction from `buildMode` are defined by the
[canonical runtime table](009-cli.md#runtime-names). This short human format is
an intentional exception to the native four-field format; `--json --version`
includes `runtime: "WASM"` and `buildMode: "wasm"` without loading the module.
Its version and build ID identify the selected wrapper/module pair only when
local provenance matches both assets, following
[WASM identity reporting](015-distribution.md#wasm-identity-reporting). Hashing
module bytes for that check is not module instantiation. `KAME_WASM` changes the
selected module and therefore the bytes that must match; metadata for the
default adjacent module cannot identify a different override. Missing or
unusable metadata leaves build identity unknown without fetching, provisioning
or executing anything. This reporting does not change the WASM ABI.

For ABI conformance testing, the wrapper also accepts `--wasm-abi-info` and
`--wasm-self-test`, which print ABI exports and self-test results as JSON.
These are diagnostic flags, not part of the `009-cli.md` surface.

### Host Mapping

The wrapper services host requests with JavaScript host capabilities:

- read, stat, glob, and write map to the Node filesystem, rooted by grants.
- env maps to `process.env` through the authorized `env` operation.
- run maps to a child process with streamed stdout and stderr, exit status,
  signal forwarding, and cancellation.
- time maps to the JavaScript wall and monotonic clocks.
- cache get, put, and delete map to opaque records under a per-project cache
  root; cache lock/unlock serialize misses through publication; the runtime
  owns key construction and record validation.

Capability grants follow `009-cli.md`: sessions beginning with value/expression
fragments deny host capabilities by default; sessions beginning with rule/Kash
fragments use the documented cwd-scoped
read/write and run defaults. Explicit grants use `--allow-read`, `--allow-write`,
`--allow-run`, and `--allow-env`. Direct file execution and `do run` must normalize
to the same invocation and authority policy as on native hosts. Later fragments
inherit that policy without broadening it through language selection. A browser or
embedded wrapper instead supplies its own host, as described in Host Requests.

Invocation-owned asynchronous process graphs use independent engine roots, not
detached daemons. A host copies each request and calls `kame_wasm_request_detach`
to release its query pin while servicing other nodes in the same instance.
Completions retain their request handles; request-aware process stream/start
exports correlate events without relying on whichever request is currently
pinned. `kame_wasm_request_attach` selects a detached request for the
single-request terminal-event export. Foreign-instance handles remain invalid. Recompilation
while detached requests are outstanding is rejected.

The JavaScript runner services outstanding requests concurrently, executes a
final portable invocation join, and cancels/reaps every owned process group on
failure or interruption before releasing the instance. A later fragment can
await a shared process handle, but handles cannot escape into another invocation.

### Host Capability Requirements

The wrapper follows the full CLI contract in `009-cli.md`, including JSON event
streams, inspection, materialization, process control and caching. When a selected
host lacks a capability required by the invocation, it fails with `FEATURE_UNSUP`
rather than skipping, approximating or pretending to perform the effect.

### Wrapper Rules

The wrapper must:

- Serialize calls into one instance.
- Copy bytes before a subsequent allocating ABI call.
- Dispatch host requests by capability.
- Feed every completion or cancellation back exactly once.
- Finish bounded scoped finalization before freeing the instance and detaching
  pending callbacks on graceful disposal.

### Scoped finalization driver

[`finally!`](043-kame-finalization.md) requires an explicit graceful driver.
The additive `kame_wasm_finalization_tick(instance, now_ns, stopping)` entry
supplies monotonic nanoseconds and opts the driver into this contract. Tick
before stepping and while requests or public sinks are blocked. Stale clock
samples cannot move the clock backward or extend an established deadline.
Without that opt-in, reject `finally!` with `FEATURE_UNSUP` before either callback.

Set `stopping` to 1 for graceful disposal, then continue stepping, servicing
requests and draining effects/events while tick returns 1 (armed scopes remain).
Every withdrawn request must still be acknowledged after its owned host work is
quiescent/reaped, even though its evaluation result is stale. The finalization
clock and event driver must outlive those acknowledgements. `instance_free`
returns `STATE_INVALID` while scopes remain armed; fatal allocator exhaustion is
an execution-state-loss boundary, not a promise to run user cleanup.
Use `stopping` 2 when the established shutdown cause is an invocation timeout;
its primary diagnostic remains `RECIPE_TIMEOUT`, not `EXEC_CANCELLED`.

For a pinned request, `kame_wasm_finalization_budget(instance, 0)` returns 0 outside
cleanup, positive remaining milliseconds for runtime-designated cleanup, or -1
after its deadline. Copy this metadata before detaching. Only designated cleanup
requests may use a separate bounded cancellation signal after body cancellation;
keep their original grants, cwd, environment and host policy. A process started
by cleanup is protected from ordinary invocation signal forwarding, but not its
cleanup deadline. Body work and later fragments remain cancelled. No callback,
timer, blocked sink or repeated signal may restart the absolute cleanup deadline.
Passing 1 instead of 0 queries the earliest active cleanup deadline across all
scopes, allowing a backpressured public sink to yield back to the deadline driver.

After teardown, `kame_wasm_result_diagnostic(instance, dst, capacity, out_len)`
copies the terminal schema-1 diagnostic document, including `notes`, `related`,
frames and sanitized cause metadata. It is a non-consuming query: no result,
effect or event is retired, and no root is released. Empty bytes mean there is
no terminal diagnostic. Copy it before freeing the instance. JavaScript API
errors expose this diagnostic through their existing `diagnostics` array, also
when cancellation/disposal caused the initial rejection. Secondary cleanup
failures must not replace that rejection's cancellation control code.

The wrapper's stream exposes current-plus-future updates, not full replay.

## Acceptance Tests

- Portable packages build for `GOOS=wasip1 GOARCH=wasm` with the standard Go toolchain.
- An expression using only pure operations evaluates without host requests.
- Template, Kame and Kash parse/format results match native fixtures byte-for-byte.
- An in-memory host services read, stat, glob, and write requests.
- A simulated process host streams stdout and stderr before completion.
- Cancelling a request causes a late completion to be ignored safely.
- Fingerprint encoding matches native output.
- A queried event remains stable until copied or discarded.
- Completion buffers may be overwritten immediately after the ABI call returns.
- Repeated create, compile, evaluate, and free cycles exhaust no logical heap
  capacity.
- An undersized heap produces a diagnostic rather than memory corruption.
- `tests/wasm/test-memory-reuse.mjs` checks coalescing/alignment, exact frees,
  repeated instance destruction, a 20 MiB content observation, and 600 watch reads.
  Warm host allocations and linear-memory pages remain constant; 64–256 KiB reads
  stay below a 2 MiB instance peak. These are allocation budgets, not RSS or
  garbage-collector timing assertions.
- The JavaScript wrapper copies payloads before further allocation and rejects
  use after disposal.
- `node dist/kame.js --version` prints `kame VERSION (runtime=WASM)` and exits 0.
- JSON version queries match provenance against the actual wrapper and selected
  module without instantiating it. Missing or invalid metadata and differing
  `KAME_WASM` bytes cannot inherit an unrelated release's identity.
- `do run --lang expr` output matches native output byte-for-byte for pure expressions.
- Direct `.km`/`.kame`/`.kash`/`.ksh` execution and `do run` share native dispatch,
  ordered multi-source compilation, shared scope/engine, first-fragment policy,
  selected-work, argument, grant, and stream semantics. A later parse failure
  prevents earlier effects; fragment boundaries retain authored source spans.
  Missing backend support
  reports `FEATURE_UNSUP`; removed command names are not wrapper-only aliases.
- Execution `--json` output is valid JSON Lines on stdout and leaves stderr unused;
  static inspection follows its specified document framing, including schema-2
  build inspection parity in `037-build-inspection.md`.
- Exit statuses and stream separation match `009-cli.md`.
- An invocation that needs a capability absent from the current stage reports
  `FEATURE_UNSUP`.
- `do tools check TARGETS...` resolves host paths, forwards read-only filesystem
  and environment requests, and reports missing tools without executing a recipe.
- `--wasm-abi-info` and `--wasm-self-test` report the current stage's ABI.

Build source descriptors are bounded to 512 KiB of encoded JSON and 64 KiB
of combined source text, matching the single-source text capacity. Oversize
input returns `NO_MEMORY`; offsets must fit a nonnegative 32-bit span.

Build-inspection and expanded span queries service read-only host requests through
the same pending query protocol as tool inspection: `HOST_NEEDED` means step,
complete the yielded request, and retry the query. Read-only inspection never
starts artifact producers or commits effects. Parsing and unexpanded authored
span queries perform no host effects.

Forwarded build effects publish explicit writes and returned rule content
through write requests. The target waits for host completion, preserves authored effect
order, and propagates publication failures. A dependent recipe runs after the
file is published. The JavaScript host writes through a unique private sibling
staging directory and atomic rename, cleaning staging on success and failure.

Tool resolution uses ABI request kind 18 with an executable name or selected
path. The host completes it with the resolved path as a JSON string or a
`TOOL_MISSING` diagnostic. Kind 19 checks existence of an internally declared
executable dependency and completes with a JSON boolean. These requests do not
execute a process; user filesystem reads retain their ordinary capability checks.
Build/source descriptors carry `toolOverrides` as `NAME=PATH` strings. The JS
host shares a resolution cache across the invocation and also supplies paths for
literal declarations through `kame_wasm_set_tool_path`.
