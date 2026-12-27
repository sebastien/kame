---
name: kame
description: Author, inspect, format, and debug Kame expressions, Kame programs (.km), Kash actions (.kash/.ksh), and document templates (.kmt). Use for the kame CLI, Kamefile and Makefile.km, build graphs, cache-aware tasks, process pipelines, text rendering, and GNU Make migration.
---

# Kame and Kash (revision 3)

Kame programs declare values and build work. Kash actions run processes and
share Kame values and expressions. Templates render expressions into text.

| Surface | Use it for | Reference |
| --- | --- | --- |
| `expr` | One value expression | [Expressions](./ref/expressions.md) |
| `km` | Kame programs, including declarations and value scripts | [Scripts](./ref/scripts.md) |
| `kash` | Typed command arguments, streaming pipelines, and process control | [Kash](./ref/kash.md) |
| `template` | Inline expansions and structured documents | [Templates](./ref/templates.md) |

Inspect fragments with `kame do parse --lang LANG` and format them with
`kame do fmt --lang LANG`. Run expressions, Kame programs, and Kash actions
with `kame do run`. Render templates using `kame do render`. Check command-specific
help on the executable you intend to use. [CLI reference](./ref/cli.md)

## Values and actions

```kame
project = {name = "app", files = [./src/main.c, ./src/util.c]}
./summary.txt = "${project.name}: ${count[project.files]}\n"
```

Write `f[x y]`, `f[]` or `f[x mode="fast"]`. Keep `[` adjacent to its
receiver. Separate arguments with whitespace. Define `f[x mode?="fast"] = …`
or pass a lambda such as `map[([x] => x * 2) [1, 2]]`. Compose text with
`"…${EXPR}…"` interpolation instead of `str` chains. Lists and records use commas.
`nil` and `false` are false in conditionals. `value ?? fallback` takes the
fallback for `nil`. Named predicates include `eq?`, `in?`, `has-key?`,
`nil?`, and `empty?`. Use `|>` to pipe values between expressions and `|`
to connect process streams in Kash.

`=` memoizes a reactive computation; `:=` takes a snapshot. Use `?=` for a
configurable default, `+=` for list contributions and `<-` to mutate a
writable binding. Reactive definitions cannot run processes or read clocks.

```kash
cmd = ["printf", "<%s>"]
items = ["two words", ""]
$ $cmd $items
```

Start source commands with `$ `, including in recipes. Only an interactive
prompt can infer a command. A bare head runs a command; `normalize[config]`
as a stage calls a function. A standalone list expands into arguments, even
at the head, where it must start with an executable. Use `${EXPR}` for a
computed word. `$(COMMAND)` captures stdout subject to execution policy.
Use `line` to remove a single terminal LF from a capture when the producer
guarantees one. [Kash reference](./ref/kash.md)

## Builds

```kame
default : ./build/app

./build/{name}.o : ./src/{name}.c
	$ cc -c $inputs[0] -o $outputs[0]

./build/app : ./build/main.o ./build/util.o
	$ cc $inputs -o $outputs[0]
```

- Use explicit paths such as `./build/app` for filesystem targets. Named
  captures such as `{name}` connect matching outputs and inputs.
- Use `name :` for work that runs whenever reached, `cached name :` for
  reusable work, and `service name :` for a managed process. `build[mode] :`
  declares a target constructor. `build["debug"]` makes a reference.
  In `all : a b, c`, finish both `a` and `b` before evaluating `c`.
- The default recipe language is Kash. Body bindings include `inputs`,
  `outputs`, `changed-inputs`, `captures`, named captures, and target
  arguments. `./path = EXPR` publishes text or bytes to a single output.
- `; {shell = "sh"}` selects a foreign-shell recipe. It renders a document
  template before the shell runs. Use `@{inputs[0]}` for Kame interpolation
  and shell variable syntax for values belonging to the shell.
- `include ./rules/common.km` adds declarations in the current scope.
  `include? ./local.km` tolerates a missing file. `c = import[./lib/c]`
  exposes exports such as `c.compile`. Literal source paths resolve
  relative to the file containing the statement.
- Inspect dependencies with `kame do plan`, `kame do inputs`, and
  `kame do span --expand`. Use `kame -n TARGET` to preview the work before
  executing. Capabilities and phase constraints apply to lazy definitions
  when they are evaluated.

Discovery looks for `Kamefile`, `Makefile.km`, `make.km`, and
`src/km/main.km` in that order. For a staged GNU Make migration, keep the
existing `Makefile` alongside the Kame program. [Make migration guide](./ref/make-migration.md)

## Templates

Use `${project.name}` in strings, paths and command words. In documents
use `@{project.name}` or `@{count[project.files]}`. Templates support directives
including `@if`, `@for`, `@let`, and `@include`. Use
`kame do fmt --lang template --comment STYLE` to format directives embedded
in host-language comments. [Template reference](./ref/templates.md)

## References

- [Revision 3 specification](../../spec/055-unified-kame-kash-language.md)
- [Language overview](./ref/language.md)
- [Build rules and freshness](./ref/rules.md)
- [Standard library and effects](./ref/library.md)
