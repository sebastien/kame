---
revision: 3
---

# Unified Kame/Kash language

## 1. Authority and model

This is the normative contract for **language revision 3**. It supersedes
earlier language rules, examples and acceptance criteria throughout `docs/spec`,
including the revision designation in the directory index. A document's own
revision number alone does not establish language compatibility. In a partially
superseded document, the notice defines the boundary: retain independent runtime,
host, safety and lifecycle requirements. Resolve conflicts in favor of 055.
There is one source grammar, with no fallback parser for previous spellings.

Kame describes a graph of computations. A binding names a value or computation;
a container supplies a lexical context; application selects or specializes a
value. A target reference identifies work. Demand from the scheduler executes
that work. A function or recipe may run ordered statements within its execution
phase. Kash is the interactive shell for this language.

```kame
project = {
	name ?= "hello"
	platform ?= "linux"
	sources = files[./src/**/*.c]
	output = ./dist/${platform}/${name}
}

linux = project[]
mac = project[platform="darwin"]

for variant in [linux, mac]
	${variant.output} : variant.sources
		$ mkdir -p -- $dirname[outputs[0]]
		$ ./compile $variant.platform $inputs -o $outputs[0]

build[platform?="linux"] : project[platform=platform].output
all : map[build ["linux", "darwin"]]
default : all
```

## 2. Source and phases

`.km` and `.kash` use the same expressions, definitions and blocks. A program
loaded for builds registers declarations; a script entry runs statements.
Existing source suffixes and CLI selectors select entry behavior. Only an
interactive Kash entry may omit the process introducer (§7). `.kmt` has a
literal document envelope (§12).

| Phase | Required behavior |
| --- | --- |
| Parse | Classify syntax without looking up names, grants, files or executables. |
| Bind | Establish lexical names and configuration. Preserve source spans and module origins. |
| Specialize | Instantiate containers, active declaration branches, loop iterations and computed subjects with available bindings. |
| Plan | Resolve requested target arguments, output captures and demanded prerequisite groups. |
| Execute | Run authorized bodies, with explicit process operations and ordered updates. |
| Publish | Validate and commit results under the output ownership and freshness contracts. |

These are availability boundaries. Planning a later dependency group can
require completion of an earlier one. A read-only inspection reports incomplete
information when necessary; it cannot execute a prerequisite to obtain it.
Parsing, importing and registration never launch processes. Tracked discovery
requires the appropriate read authority. A closure, default, template or
imported definition cannot widen its caller's phase or grants.

## 3. Lexical structure

### 3.1 Source

[004](004-language.md) defines the grammar. Indentation delimits blocks.
`#` begins a comment outside literals and command words where permitted by
their lexers. `()` groups expressions and dependency sequences. A `[` adjacent
to a value opens application; a `[` starting an operand opens a list.

```kame
f[x [y]]       # two arguments
f[x[y]]        # one argument
f[[x]]         # one list
f[]            # nullary application
```

`f [x]` is invalid as a complete source expression. Bare juxtaposition never
calls a value.

### 3.2 Names

Names start with a letter or underscore, continue with letters, digits,
underscores or hyphens, and may end in `?` or `!`. Recognize the complete
`?=` operator before consuming a trailing `?`: `x?=1` supplies a default.
Use `ready? = ...` to define a predicate-valued binding.
`.` selects a member; `/` belongs to paths and division.
Names may contain hyphens. Keep whitespace around arithmetic operators.
`_`, `__`, `___` and `_N` retain placeholder semantics. `self` and `outer`
qualify lexical bindings (§5).

### 3.3 Literals

`true`, `false`, `nil`, signed numbers, strings, lists and records follow 004.
An adjacent minus belongs to a numeric literal in operand position. Double
quotes decode escapes and interpolate `${expr}`; `\${` escapes the introducer.
Quoted strings never become patterns or executable syntax implicitly.

### 3.4 Paths and interpolation

Paths, patterns and strings retain their distinct types, source origin,
capture matching and authority rules (014, 029, 031, 041). `${expr}` expands
an existing expression. `{name}` in an output pattern binds a match; in its
input path it substitutes that capture. For `${root}/{name}.o`, `root` must
be available at specialization and `name` becomes available at matching.
Standalone expansion preserves type; embedded expansion contributes to the
enclosing path, text or command word. Never reparse expanded text as code.

## 4. Values and application

### 4.1 Grammar

Use the precedence and continuation rules of 004. A nested argument list
can span lines; indentation inside delimiters does not start a recipe.

### 4.2 Application

| Form | Result |
| --- | --- |
| `f[a b]` | Function result using the shared parameter binder |
| `xs[i]` | Zero-based list element; negative indexes count from the end |
| `r[k]`, `r.name` | Field selected by string key; `r.name` means `r["name"]` |
| `r[]`, `r[name=value]` | Specialized binding container (§5) |
| `build[args]` | Bound target reference; no scheduling |
| `m.name`, `m[k]` | Export of a module, with the same visibility check |

Postfix operations compose left to right: `handlers[event][message]`,
`project[debug=true].output`. A collection supplied as a unary callback receives
one item, even when an operation can supply a second index argument. Thus
`map[files [2, 0]]` selects two elements. No implicit vectorization occurs.
Wrong key kinds, invalid arities and applying unsupported values are errors.
Missing selections use the existing missing-lookup diagnostics and `??`
recovery rules; `get` retains its explicit missing/default behavior.

Lists and records preserve order. Symbols are removed, including symbolic
outcome tags. Use strings for labels and named arguments for operation options
([007](007-library.md)). `nil` and `false` alone are false. No implicit
conversion between arbitrary text, paths, streams, process status and values.

### 4.3 Lambdas and sections

`([x y] => x + y)` closes over its lexical definition. Parenthesized
placeholder sections retain 014 numbering and arity. `_` in an immediate
pipeline stage has the separate placement rule below.

### 4.4 Value pipeline

`v |> f` applies `f[v]`; `v |> f[a]` applies `f[a v]`. Top-level `_` in the
stage places the once-evaluated input explicitly. Process `|` carries bytes.

### 4.5 Conditionals and matching

Demand only the selected `if` or `match` arm. `and` and `or` short-circuit.
`a ?? b` demands `b` only for `nil` or a recoverable missing lookup under
005. It does not catch denied authority, dependency cycles or process failures.

### 4.6 Library

Retain data-last collection operations and their effects under 007. Named
controls are separate from the positional data operand.

## 5. Binding containers

### 5.1 Definitions

[005](005-evaluation.md) defines initialization, memoization and invalidation.
Programs, records, modules, function frames and target instances share lexical
binding rules. Their exported interfaces and permitted effects differ.

| Form | Meaning |
| --- | --- |
| `x = expr` | Demand-driven, memoized definition |
| `x := expr` | Evaluate immediately when reached; retain the resulting value |
| `x ?= expr` | Supply a configurable default only when absent |
| `x += expr` | Append a list contribution in source order |
| `x <- expr` | Update an existing eligible eager binding |

### 5.2 Blocks

Unqualified names resolve to the nearest lexical binding. `self.name` selects
the current scope and `outer.name` its immediate lexical parent; the caller
does not participate in resolution. Qualifiers cannot expose entire scopes.
In a record `{root}`, shorthand takes `root` from the enclosing context.
`{root = root}` instead introduces a self-dependency.

```kame
root = ./workspace
project = {
	root = ${outer.root}/app
	debug ?= false
	flags = if debug then ["-g"] else ["-O2"]
	output = ${self.root}/bin
	command[source] = ["cc", ...flags, "-c", source, "-o", output]
}

debug = project[debug=true]
args-for-build = debug.command[./main.c]
```

`args-for-build` contains `"-g"` and the path `./workspace/app/bin`.
An action can run that argument list with `$ $args-for-build`.

Only `?=` fields are specialization parameters. Specializing creates a fresh
instance, retaining prior supplied values unless explicitly replaced. Derived
fields and locally declared closures see that instance. Ordinary spread copies
bindings with their original lexical provenance. It never rebinds a copied
closure. Record structure is immutable.

### 5.3 Environment

`env.NAME` and `env[key]` read the current process-like unit's tracked store.
`env.NAME <- value` and `env[key] <- value` update it; `nil` unsets. Preserve
the unit boundaries and checks of 051, including inheritance by child units,
session persistence, and isolation from the parent. Computed access, display
and serialization grant no additional enumeration or secret access.

## 6. Name resolution, functions and statements

Resolve bare values lexically, then through predefined values and standard
operations. Keep the tracked environment fallback for an unbound uppercase
environment name. An unresolved dependency is never a literal task string.
For a bare command head, use the established builtins, foreign-shell
registrations and executable resolver with the unit's `PATH`. Preserve `cd`,
`wait`, `kill`, `out!`, `err!`, script/session `source` and the interactive
builtins with their host and session restrictions (017, 052–058). `$.name`
bypasses lexical names and builtins; authorization still applies.

```kame
scale[x factor?=2] = x * factor
twice = ([x] => x * 2)

sum[items] =
	total := 0
	for item in items
		total <- total + item
	return total
```

`name[params] =` defines a function. `name =` defines a value. Both accept
one expression or an indented statement block. Expressions yield their value;
statement blocks require `return` to yield a non-`nil` result. Calling a
function as a statement discards its value. Preserve short-circuit evaluation,
`match`, `if`/`elif`/`else`, loops, `break`, `continue`, `defer`, `yield`,
`exit` and cleanup ordering. A call is not implicitly memoized by its arguments.

Functions, lambdas and parameterized targets use the same binder. Positional
arguments precede named arguments. `...list` contributes positional arguments;
`...record` contributes named ones. A plain list remains one argument.
Evaluate supplied arguments once, left to right, in the caller. Bind parameters
in declaration order; a missing `?=` parameter evaluates its default in the
definition's context with preceding parameters visible. Reject unknown,
duplicate, missing required and excess arguments before entering the body.
A trailing rest parameter collects surplus positional arguments. Target
identity and admissible values are refined by [022](022-target-arguments.md).

## 7. Process syntax and Kash

### 7.1 Commands and words

```kame
CMD = ["mise", "x", "--"]
packages = ["one", "two"]

$ $CMD bun add $packages
$ cwd=./build timeout=30 LANG=C make CC=clang
revision := line[$(git rev-parse HEAD)]
result := $?(test -e ./VERSION)
handle := $&(./server --port 8080)
```

`$ ` introduces a command list, which goes on after `;` to the end of its line:
`$ make; make install`. Statements between them keep their own syntax. `$(…)`
holds one graph or `&&`/`||` list, without `;`. `$(…)` captures stdout, `$?(…)` inspects an
outcome, `$&(…)` starts asynchronously. `$.name` resolves an external
executable as a tracked value with the external tool resolver. Bare command
heads use command builtins and executable resolution, independent of lexical
variables.

### 7.2 Callable stages

A bracket application at a stage head invokes a Kame callable:
`$ producer | normalize[config] | sort`. Its arguments are expressions. Quote a
literal executable name containing brackets. A failed application never falls
through to executable lookup.

### 7.3 Stage configuration and substitutions

Each stage consumes leading `key=word` settings. Reserved settings retain their
typed contracts in 017; other keys set the stage environment. `env=$options`
supplies a record. After the head, assignments are arguments. Settings expire
with the stage. Keep `|`, redirections, `;`, `&&`, `||`, `?`, async ownership,
channel lifetimes and failure propagation (017, 042, 047, 049).

`$name`, `$config.cc`, `$items[0]`, `$dirname[path]` and `${expr}` substitute
values. A short reference consumes adjacent postfix selectors and ends before
`/`; use `${base}.txt` for a suffix. A standalone unquoted flat list supplies
one argv entry per scalar, including at the head. **Validate the expanded head
separately**: its first element must be a valid executable. An empty command
list cannot promote an argument to executable. An empty argument list adds
nothing. Preserve spaces and empty argument strings. Reject nested lists,
unsupported values and NUL before launch. Quoted/mixed words remain one word
under text rendering rules (017): `${expr}` renders any value as text, while a
short `$name` there takes a scalar or `nil`. No shell splitting, syntax injection or `$...` form.

Only at an interactive prompt, an ordinary command line has an implicit `$ `.
Recognize bindings, declarations, control statements, applications and explicit
process forms first. A lone command word is a command even when a lexical
binding shares its name. A malformed recognized language construct remains a
diagnostic. The prompt shortcut never propagates to sourced scripts, pasted
function bodies, recipes, `eval`, or embedded expressions.

## 8. Outcomes and streams

### 8.1 Outcomes

Retain `state`, `ok`, `status`, `signal`, `value`, `error`, `stages`,
`stdoutCaptured`, `stderrCaptured`, `effectiveStatus`, `effectiveSignal` and
`graph` (049). States are strings `"completed"`, `"failed"` and `"cancelled"`.
An accepted nonzero process exit has `state == "completed"`, `ok == false`
and effective status zero. `??` does not absorb process failures.

### 8.2 Function status

A successful function stage has status zero regardless of its return value;
failure preserves a causal process status or uses one. Keep stdout, yielded
values and function results separate. Preserve stream cancellation and SIGPIPE
rules of 042.

### 8.3 Generators

`yield` makes the enclosing function a pull-driven generator. Suspension is
internal. Early consumer stop cancels and runs pending cleanup. Bare `return`
ends the stream; returning a value is invalid.

### 8.4 Exit

`exit` unwinds the innermost script, recipe, capture or interactive session
after cleanup. Captures contain the exit. Preserve deliberate exit status and
cleanup precedence under 043, 046 and 049.

## 9. Paths, patterns and target values

### 9.1 Kinds

Distinguish a single `Path`, a matching `PathPattern` (glob or matcher) and
a `PathTemplate` with capture substitutions. Headers assign the match or
substitution role to `{name}` by position. Keep authored relative spelling
when supplying argv; compare resolved resource identities for ownership.

### 9.2 Resolution

Resolve `include` and `import` relative to the authoring source. Other relative
paths use the entry program root or script invocation directory, overridden
by `-C`. `cd` and stage `cwd=` affect process execution. For module-local
resources use `${module.dir}/templates/page.kmt`.

### 9.3 Capture and bind

`capture[pattern path]` returns captures or `nil`; repeated names must agree.
`bind[template captures]` builds a path, rejecting missing or incompatible
captures. Preserve anonymous, positional, regex and predicate rules in 014,
029 and 041.

### 9.4 Discovery

`files[pattern]` tracks sorted membership. In declaration discovery reject
overlap with declared outputs as `DISCOVERY_OVERLAP`, identifying both sites.
Membership changes invalidate affected specializations. A wildcard in an
input group retains 023 dynamic membership semantics.

### 9.5 Target references

A named target without parameters is a concrete reference. A parameterized
target requires application, including `build[]` when all parameters have
defaults. `map[build platforms]` constructs references without demanding their
recipes. The scheduler coalesces equal bound identities. Declaration names
share the lexical namespace with ordinary definitions; duplicate introductions
in the same scope are errors. Forward references resolve within the active
declaration transaction.

## 10. Declarations

### 10.1 Subjects

| Declaration | Contract |
| --- | --- |
| `clean :` | Named task, empty prerequisite sequence |
| `test[platform] : build[platform]` | Parameterized task |
| `./build/{name}.o : ./src/{name}.c` | File pattern with capture |
| `${outputs-expr} : inputs-expr` | Computed subject, specialized in its lexical context |
| `./VERSION = version[]` | Single computed artifact with no prerequisites |
| `./config.json : config-file = json[config]` | Computed artifact with prerequisites |

`${expr}` is the sole computed-subject escape. `(expr)` cannot introduce a
subject. Resolve a standalone expansion before registration: a valid textual
target name declares a task; a typed path/pattern or nonempty flat list of
paths/patterns declares file outputs. Reject empty, mixed or ambiguous results.
An interpolated path remains a path. A literal name introduces a target even
if a same-spelled variable would otherwise be visible. Multiple outputs form
one ownership group. `cached`, `always` and `service` retain cached-task,
always-stale file and managed-service semantics, respectively. `; record`
attaches metadata. Retain rule precedence, ownership and cleanup (024, 039,
040, 045).

### 10.2 Dependencies, bodies and foreign-shell recipes

```kame
release : (
	setup,
	build["linux"]
	build["darwin"],
	check
	| staging
)
	$ ./publish
```

The parentheses enclose the same sequence as a single-line header. Whitespace
separates parallel operands. A comma is a barrier: finish the previous group
before **evaluating** the next. `|` starts order-only groups. Lists flatten
in authored order; `nil` and empty lists contribute no items and preserve
barriers. `[a, b]` supplies one parallel list; `(a, b)` sequences two groups.
Operands are typed expressions. Accept target references, resource/path values,
patterns and explicit text selectors under 006. Bare names resolve lexically;
an unknown name is an error. Parameter and capture bindings are available
before the first group. Keep normal and order-only edge purposes distinct.

An indented recipe sees `inputs`, `outputs`, `changed-inputs`, `captures`,
named captures and parameters. Only an explicit expression body or `return`
of a non-`nil` value publishes a computed single output (044). A trailing
function call or process statement never implicitly replaces an artifact.
With external `shell` metadata or a foreign `SHELL`, render the body as a
single document template under §12 before launching the selected shell.

### 10.3 Specialization

Declaration `if` and `for` instantiate only selected bodies. Each iteration
retains its lexical bindings. A computed subject is a template until its
enclosing instance exists. Resolve under tracked discovery before indexing;
report a missing binding at the authored expansion. Never guess a target from
an unbound name. Recompute affected membership on watch changes. Validate
collisions and commit active registrations atomically in source/iteration
order. Preserve discovery provenance, generated declaration limits and
transaction semantics (025). `generate expr` registers declaration values;
it does not schedule target references or reparse text.

### 10.4 Declaration values

In the right side of a definition, a complete declaration header with `:`
and its optional recipe constructs a declaration value. Only the declaration
transaction may register it. The distinction is syntactic: at declaration
level the same header registers directly. Each constructed value closes over
the lexical instance of its creator. For example:

```kame
producer[source] =
	${object-path[source]} : source
		$ cc -c $inputs[0] -o $outputs[0]

generate map[producer sources]
```

`generate` accepts a declaration or a flat list of declarations. Reject
ordinary target references, nested lists and `nil` before registration.

### 10.5 Generation contract

Validate all batches before publication; failed generation leaves no partial
registrations. Retain the iteration, call and generation sites. Enforce 025
limits per generation site. Declaration discovery permits pure computation,
tracked membership and authorized environment reads. It cannot read arbitrary
file contents, query a partially registered graph, perform untracked discovery
or add declarations during recipe execution.

## 11. Modules

`sdk = import[./sdk]` obtains a module value. Resolve relative to the author's
module, sharing one instance per normalized source identity in a program.
Retain suffix resolution, grants, cycles, provenance and freshness from 050.
`export` lists the public bindings; omitted exports expose nothing. Select via
`sdk.name` or `sdk[key]`. `std.name`, `module.dir`, `module.file` and `env.NAME`
use the same member syntax. Slash qualification and `from … import` are removed.

Import establishes a lazy module interface. It runs no recipes, registers no
targets and forces no initializers. The first demand for an exported value
instantiates the module's eager bindings under the caller's phase restrictions.
`include path` composes declarations in the current scope. Inactive includes
are neither loaded nor tracked. Module values cannot leak private bindings.

### Runtime Kash source

`$ source path [-- args]` executes a trusted script in a direct foreground
script or interactive session. Read the exact local path on each invocation
relative to the unit directory, with unit `HOME` expansion. Preserve 051's
explicit read grants and Kash-first source-loading exception. Sourcing grants
no general reads. Reject recursion and enforce script syntax regardless of
suffix. A missing `--` inherits `args`; explicit `--` supplies the remaining
typed words, possibly none. Foreign `source` follows 056.

The script runs in a child scope with private directory and environment.
It cannot assign caller bindings. Only success, including cleanup, commits
the new directory, environment and the script's own top-level function
definitions together. Those closures retain their lexical environment.
Nested sources, local variables and imported names are not re-exported.
Replacing a previously sourced function is allowed; any other collision
fails the transaction. `include` and `export` are invalid in runtime sources.
Resolve imports relative to the sourced file.

Do not permit stage settings, redirections, pipelines, captures, recovery
branches, background execution, deferral or recipes for this operation.
Dry-run neither evaluates nor loads the path. Failure, interruption or `exit`
publishes nothing; exit still unwinds the owning unit. Accepting an ordinary
process failure with `?` cannot commit changes or suppress loading, parsing
or authority errors. Already emitted output and filesystem effects remain.

## 12. Templates

### 12.1 Interpolation

Document and foreign-shell templates retain `@{expr}`, `@@` and their
directive envelope (016, 030, 056). `${…}` in those documents belongs to the
host language. Use revision 3 expressions, including `@{uppercase[user.name]}`.
Kame strings, paths and process words use `${…}`. Rendering tracks demanded
bindings and obeys phase restrictions. A template value applied to a record
renders in that binding context; rendering cannot implicitly run the result.

## 13. Formatting and evaluation

`fmt`, `eval`, parsers, formatters, editor integrations and host APIs share
this grammar. Explicit `eval` uses the caller's phase and grants. Preserve
representable value kinds through format/parse. Reject unsupported values
instead of manufacturing source. Parse and format never demand bindings.
Preserve adjacency, barriers, statement boundaries, quoting, comments,
capture origins and expansion boundaries. Use tabs for block indentation,
spaces around binary operators, and no space before application brackets.
Formatting is idempotent. Diagnostic spans survive nested expressions, imported
sources, generated declarations and specialization.

## 14. Phases and safety

Apply §2 at every demand, including callbacks, substitutions and cached
reads. Reject unauthorized effects before dispatch. No automatic shell
fallback, string reparse or untracked evaluation is permitted. Preserve
diagnostic origins, cancellation, owned resources and cleanup across phase
boundaries.

## 15. Tooling

Use §13 and 018 for source output. Completion and inspection use the same
statement boundaries as execution without launching arbitrary command heads.
Expose typed target arguments separately from captures. A plan that reaches
an unresolved barrier reports incompleteness rather than guessing inputs.

## 16. Conformance

The following are required on native and WASM hosts, alongside the cases in
004, 005 and 022. The case labels identify the behavior under test.

| Case | Input or setup | Required observation |
| --- | --- | --- |
| Application | `map[["a", "b"] [1, 0]]` | `["b", "a"]`; no callback index passed to the list |
| Adjacency | Format `f[x [y]]` and `f[x[y]]` twice | Stable, distinct trees and arities |
| Arguments | `f[1 x=2]` for `f[x] = x` | Duplicate binding before body entry |
| Scope | `root = 2` and `r = {root = outer.root, n = self.root + 1}` | `r.n` is `3` |
| Target demand | Construct `map[build platforms]` in a value | No recipe runs until requested |
| Grouping | `a, b` versus `(a, b)` versus `[a, b]` | First two delay evaluating `b`; third allows parallel demand |
| Specialization | Loop over two platforms with `${platform}` and `{name}` | Two registrations; `name` binds only on match |
| Head expansion | Empty `CMD` in `$ $CMD dangerous` | Failure before launch, never execute `dangerous` |
| Word boundaries | `["a b", "", "c"]` as one unquoted substitution | Three arguments including the empty string |
| Settings | `$ cwd=./build make CC=clang` | Stage-local directory; literal `CC=clang` operand |
| Shell | `git status` interactively and in a recipe | Interactive command; source diagnostic without `$` |
| Safety | Demand `$(cmd)` while planning through an imported default | Denied before launch |
| Imports | Import twice, inspect keys, then select an export | One module identity; no premature initialization or registration |
| Publication | Recipe ends in `log![]` | No implicit value publication |
| Removal | `def f x = x`, `task clean`, `let x = 1`, `:debug`, `$ echo $...xs` | Reject retired syntax in source |
