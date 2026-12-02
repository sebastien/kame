---
revision: 2
---

# Architecture

## Purpose

Kame is a modern build system in the spirit of GNU Make, with a Lisp-like
language and a streaming incremental engine that should cover all your needs.
The implementation must not make the engine depend on build files, shells,
or a particular host platform.

The expression, template and rule languages are independently usable. The engine
is lazy, incremental and stream-aware, with host requests for native and
Go WASI execution. Source/API compatibility with legacy
TypeScript packages, JavaScript promises/thenables, unbounded stream history,
C-style calls, arrow lambdas and JavaScript object syntax are not language goals.

## Package Boundaries

The package boundaries are:

```text
src/go/kame/core/             values, graph, scheduler, updates
src/go/kame/cli/              portable invocation parsing and command policy
src/go/kame/diagnostic/       stable codes, severity, diagnostic model
src/go/kame/lang/expr/        expression AST, parser, formatter
src/go/kame/lang/template/    template AST, parser, matcher, renderer, formatter
src/go/kame/lang/rule/        rule-block AST, parser, formatter
src/go/kame/lang/definition/  definition AST, parser, formatter
src/go/kame/lang/script/      script composition
src/go/kame/lang/eval/        scopes, operations, evaluator
src/go/kame/lang/source/      source text and display positions
src/go/kame/lang/fixture/     shared fixture validation helpers
src/go/kame/lang/ast/         portable AST inspection and JSON encoding
src/go/kame/lang/format/      shared source canonicalization
src/go/kame/operations/       standard operations
src/go/kame/plugins/          external operation registration and dispatch
src/go/kame/ownership/        historical output records and native cleanup
src/go/kame/program/          planning, resources, execution
src/go/kame/host/             portable request contracts
src/go/kame/host/posix/       native filesystem and process execution
src/go/kame/host/wasm/        WASI host request/completion ABI
src/go/kame/cmd/kame/         CLI executable
```

The module root is `src/go/kame` (module `kame`). `docs/` and `tests/` remain
at the repository root. `examples/engine/` is a separate module
(`github.com/sebastien/kame/examples/engine`) that consumes `kame` through a
local `replace` directive. Its module path is outside the `kame` import prefix,
so it can only use packages available to an external caller.

Kash process grammar lives in `lang/expr` because it and expressions are mutually
recursive. `lang/script` composes Kash statements and control flow; `lang/eval`
evaluates them and submits process requests. There is no separate `lang/kash`
package.

`expr.Parse` parses standalone expressions without rule declarations. The
full value grammar is selected explicitly by `rule.ParseExpression` and by
script parsing; importing `lang/rule` does not change another parser call.

Packages named `utils` or `tools` require at least two concrete consumers.

## Dependency Direction

Allowed dependencies flow downward:

```text
cmd -> cli + program
host/wasm -> cli + program + plugins
program -> language + operations + core
program -> host contract
cmd -> ownership -> native filesystem support
host/posix -> Go standard library and platform system calls
language -> core values where evaluation requires them
core -> diagnostic + internal runtime helpers + portable Go standard library
```

The host never owns graph policy. The engine never invokes POSIX directly.

If package cycles appear, move the smallest shared data contract downward. Do
not introduce an interface package containing speculative abstractions.

## Portable Boundary

Portable packages must build for `GOOS=wasip1 GOARCH=wasm` without cgo. They
must not perform native filesystem, network, or process work directly.

Host interaction is represented as requests and completions. Examples include
reading a file, expanding a glob, running a process, reading a clock, and
persisting a cache record. Native code may service a request immediately;
WebAssembly may return it to JavaScript and receive a completion later.

## Extension Boundary

Operations and host jobs can use Go callbacks with private state. Callback
state never crosses serialization or plugin boundaries. Public language values
remain tagged values; plugins and external hosts exchange explicit requests
and completions.

## Ownership

Kame uses four logical lifetimes:

1. Instance lifetime for operation registrations and global configuration.
2. Program lifetime for source text, ASTs, top-level definitions, and lexical
   functions compiled from that source.
3. Engine lifetime for graph nodes, interned resource keys, retained latest
   values, and subscriptions.
4. Run/message lifetime for call scopes, plans, command expansion, host requests,
   completions, and streamed events.

Go manages ordinary object memory. Logical ownership still determines who may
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
Raw buffers exposed through the WASM ABI follow the explicit ownership and
release rules in `010-wasm.md`.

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

Internal Go errors do not replace the diagnostic contract. Translate them to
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

- The Go WASI reactor builds without cgo, and its linked import table passes
  the checks in `010-wasm.md`.
- Engine teardown releases nodes, subscriptions, and queued events and
  invalidates outstanding handles.
- A queued event remains valid after the function that created it returns.
- Diagnostics can be formatted after their originating parser/evaluator stack
  has unwound.
- Two executions of the same fake graph produce identical node and revision
  order.
