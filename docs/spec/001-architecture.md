---
revision: 2
---

# Architecture

> **Language boundary:** [055](055-unified-kame-kash-language.md) replaces
> earlier language assumptions. The Blood implementation may keep specialized
> storage for values, lexical frames and scheduled nodes. All must preserve
> [005](005-evaluation.md) demand, stale-result rejection and effect isolation.
> Package, portability and ownership requirements remain in force.

## Purpose

Kame is a modern build system in the spirit of GNU Make, with a Lisp-like
language and a streaming incremental engine that should cover all your needs.
The implementation must not make the engine depend on build files, shells,
or a particular host platform.

The expression, template and rule languages are independently usable. The engine
is lazy, incremental and stream-aware, natively and on Node. Source/API compatibility with legacy
TypeScript packages, JavaScript promises/thenables, unbounded stream history,
C-style calls, arrow lambdas and JavaScript object syntax are not language goals.

## Package Boundaries

The package boundaries are:

```text
reactive/                        nodes, scheduling, invalidation, streams, subscriptions
kame/parse, kash, resolve, code  source to a flat node arena; names become slots
kame/vm, heap, lib, ops          evaluation, values, standard operations
kame/pattern, template           matching and rendering
kame/cmd, graph, args            commands, pipelines, channels
kame/decl, build, watch          declarations, freshness, execution, watching
kame/services, locks, ledger     services, locks between processes, output ownership
kame/syntax*, format             the full syntax tree, formatting, AST inspection
kame/caps, os, platform          permissions and system calls
kame/run, main                   CLI executable
wasm/                            Node host of the WebAssembly build
```

`workspace.blood` lists the packages. `reactive` knows nothing about Kame and has
no host of its own: a `Driver` opens, polls and closes sources for it.

Packages named `utils` or `tools` require at least two concrete consumers.

## Dependency Direction

Allowed dependencies flow downward:

```text
kame (command line) -> build, evaluation, language
build -> reactive engine + evaluation + system calls
evaluation -> language + system calls
wasm host -> system calls of the module only
```

The host never owns graph policy. The engine never invokes POSIX directly.

If package cycles appear, move the smallest shared data contract downward. Do
not introduce an interface package containing speculative abstractions.

## Portable Boundary

The same sources build natively and for `wasm32-unknown-unknown`. The module
calls the C functions it would call on Unix, and `wasm/host.mjs` answers them
with Node. What differs between systems is in `kame/platform.blood`.

## Ownership

Kame uses four logical lifetimes:

1. Instance lifetime for operation registrations and global configuration.
2. Program lifetime for source text, ASTs, top-level definitions, and lexical
   functions compiled from that source.
3. Engine lifetime for graph nodes, interned resource keys, retained latest
   values, and subscriptions.
4. Run/message lifetime for call scopes, plans, command expansion, host requests,
   completions, and streamed events.

Values live in typed pools that are collected between statements. Logical
ownership still determines who may
retain or mutate state and who must release resources. Program ASTs are immutable
and program-owned.
Top-level lexical functions reference program-owned AST and scope data. Call
scopes and expression-local closures are run-owned and may not be published as
engine values or retained after the run. Crossing ownership/lifetime boundaries
requires an explicit clone or transfer. A queued message owns its payload.

The instance and compiled program must outlive every engine node whose producer
references them. Destruction cancels roots and waits for native process-group
cleanup. Other outstanding host requests may be abandoned by transferring their
payload ownership to the host and invalidating their engine handles; a later
completion disposes of its own payload without accessing the engine. The runtime
then tears down subscriptions and engine nodes, the program, and finally the instance.
Destroying a program with live nodes outside this sequence is `PHASE_INVALID`.

Copy borrowed mutable buffers before retaining them past their valid lifetime.

## Glossary

- **Current:** valid for dependency readiness in the active generation.
- **Retained:** kept for an existing observer but not necessarily current.
- **Phony task:** a bare named rule that runs whenever reached.
- **Cached task:** a rule written with `task` and governed by `008-cache.md`.
- **Rule instance:** one selected rule plus capture bindings, shared by all of
  its declared output resources.
- **Host request:** owned description of work outside portable packages.
- **Attempt:** one invocation or process run within a node generation.

## Errors and Diagnostics

User-facing failures use a structured diagnostic value containing:

- Stable code such as `PARSE_ERR` or `RECIPE_FAIL`.
- Severity.
- Owned message.
- Optional source span.
- Optional notes and suggestions.
- Optional target and evaluation frames.

Internal errors do not replace the diagnostic contract. Translate them to
structured diagnostics when reporting user-facing failures.

`011-diagnostics.md` is the authoritative diagnostic model, renderer contract,
and registry for codes and severities. Other specifications must use a
registered code for every normative failure. They add diagnostic context rather
than formatting user-facing error strings at their own layer.

## Determinism

Given the same program, resource state, operation results, and requested
targets, Kame must produce the same:

- Rule selection.
- Dependency order.
- Revision sequence per node.
- Fingerprints.
- Canonical formatted source.

Parallel completion timing may interleave events differently across independent
nodes. Events from one node and one process stream retain their original order.

## Host Boundaries

Filesystem watching (020), cache backends (008), remote execution (032), plugin
operations (033), Windows process management (035), and resource URI protocols
(031) use portable interfaces and host capability checks. Each boundary follows
its own specification; no host adapter owns graph policy.

## Acceptance Tests

- Engine teardown releases nodes, subscriptions, and queued events and
  invalidates outstanding handles.
- A queued event remains valid after the function that created it returns.
- Diagnostics can be formatted after their originating parser/evaluator stack
  has unwound.
- Two executions of the same fake graph produce identical node and revision
  order.
