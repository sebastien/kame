---
revision: 2
---

# Named arguments for build targets

## Rule declarations

A task or service may declare standalone argument blocks after its single
literal target name:

```kame
task deploy {environment} {region=us-east} : configure ./config/${environment}/${region}.json
	ship $environment $region

service dev {port=8080}
	npm run dev -- --port $port
```

In an argument declaration, the target name comes after `task`, `task cached`
or `service`, followed by one or more standalone brace blocks. A leading
target-template block such as `task {name}` is a template output.

`{name}` declares a required argument. `{name=literal}` declares an optional
argument with a literal string default. Argument declarations are part of the
header of a single named task or service target. File rules and multi-output
rules use captures. Argument names follow definition identifier rules,
are unique within the declaration, and cannot collide with target captures or
reserved selectors.

Defaults are text and are not evaluated as expressions; `${…}` is not
recognized inside an argument block. Empty defaults are allowed; names and
values cannot contain whitespace or NUL. A declaration without arguments follows
the ordinary rule grammar of `055` §10.1.

## Invocation

A caller supplies named assignments after the target:

```sh
kame deploy environment=production region=eu-west
kame deploy environment=production
```

An assignment-only primary invocation selects `default` and binds its declared
arguments. `env/NAME=value` is an explicit CLI process-environment override,
and a bare assignment naming a global definition overrides that definition.
Each kind of override takes precedence over target arguments.

Each assignment must name an argument declared by the selected rule and may
appear at most once. Missing required arguments, unknown names, duplicate
assignments and malformed assignments fail before any dependency or recipe
runs. Omitted optional arguments bind their declared defaults. Argument
values are text; each assignment occupies one CLI operand. Values may be empty
but cannot contain whitespace or NUL. They do not become CLI options, target
names, or program arguments.

In both defaults and assignments, `~` and `~/…` resolve against the invocation's
absolute `HOME` before binding, including when the calling shell leaves the
tilde untouched. Missing or non-absolute `HOME` is an argument error.
Other values, including `~user`, bind as written.

A target assignment token is consumed as an argument only when it follows a
single explicitly selected target that declares the matching name.
Multiple-target invocations and operands containing `=` that match no
declaration are interpreted by `009-cli.md`. Inspection and watch commands
use the same binding rules as execution. Plan JSON exposes resolved values in
an `arguments` object. `--dry-run` validates the same bindings without running
recipes.

## Scope and identity

Bound arguments are immutable string bindings in the selected rule's lexical
scope: `$environment` in a Kash body, `environment` in an expression body or
metadata record, `${environment}` in header substitution, and `@{environment}` in foreign-shell
recipes. They are available while resolving dependencies, rendering inputs and
outputs, selecting tools, computing cache identity and evaluating the body. A local
argument shadows a global definition only when the declaration explicitly uses
the same name; that collision is rejected to keep
configuration unambiguous. File-pattern captures and named target arguments
remain separate maps and are both visible in plans and diagnostics.

The complete ordered argument map, including defaults, is part of the rule
instance and cache identity. Reordering invocation assignments does not change
identity. Changing any value or default creates a distinct instance. Two
requests with equivalent bindings share prerequisites and a running task.

`do plan`, `do inputs`, `do outputs`, `do span` and `do tools check` accept the
same assignments and expose the resolved values as structured plan data without
running recipes. `--dry-run` validates and resolves arguments identically but
performs no effects. JSON diagnostics identify the target and argument name
without exposing unrelated environment values.

## Acceptance

- Required and optional arguments parse, format canonically and bind through
  dependencies, definitions, and recipe evaluation on native and WASM.
- Missing, unknown, duplicate, malformed and conflicting arguments fail before
  filesystem, process, cache-write or output-publication effects.
- Literal defaults do not evaluate Kame expressions or perform host requests.
- Assignment ordering is canonical; changed values change cache identity;
  equivalent values share prerequisites and a target execution.
- Rule captures and target arguments remain distinct in selectors, plans,
  diagnostics, inspection and cache records.
- Multiple targets, `do run` program arguments, CLI options, and literal
  operands containing `=` follow `009-cli.md` when no declaration matches.
- Native and WASM execution, watch invalidation and JSON output agree.
- Native and WASM watch preserve argument values across invalidation; dry-run
  and plan JSON report or validate the same bindings without effects.
