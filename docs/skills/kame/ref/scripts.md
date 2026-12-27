# Programs and source composition

A Kame program (`.km`) contains definitions, rules, tasks, services, and
declaration-time control flow. A Kash script (`.kash` or `.ksh`) is an action
block. Both use the same expressions. Inline Kame fragments supplied with
`-c` can also evaluate expressions against the loaded program.

## Definitions

```kame
VERSION = "1.2.3"
FLAGS = ["-Wall", "-Wextra"]
SOURCES = files[./src/*.c]

greet[name] = "Hello, ${name}"
default = greet["Ada"]
```

`NAME = EXPR` defines a lazy, memoized value. It can refer to definitions that
appear later. `NAME[PARAM…] = EXPR` defines a function, and an indented
action block can supply its body. Define a zero-argument function with
`NAME[] = EXPR` and call it with `NAME[]`. A final `rest...` parameter
collects remaining arguments. A lazy value can also use an indented block
following `NAME =`, with `return` supplying the value.

```kash
n := 1
double = n * 2
before := double
n <- 3
out![[before, double]]
```

This prints `[2,6]`: `before` keeps its snapshot and `double` recomputes
after the update. A reactive definition cannot run a command, write a file
or read the clock. An eager initializer still obeys its caller's phase and
grants. Put process work in an action, outside declaration registration.

`NAME ?= EXPR` supplies a configurable default. `--define NAME=VALUE` or
`NAME=VALUE` passes literal text, while `--set NAME=LITERAL` passes typed
data. Configuration defaults can use an authorized environment value.
Use an explicit `env.NAME` expression to read an environment variable.

```kame
CHECKS ?= []
CHECKS += [./tests/unit]
CHECKS += EXTRA_CHECKS
EXTRA_CHECKS = [./tests/smoke]
```

`+=` lazily concatenates lists in source order, preserving nested items and
duplicates. With no earlier base, the base is `[]`. A CLI or environment
override replaces the aggregate. A contribution that depends on its own
final value causes a dependency cycle.

## Include declarations or import names

```kame
include ./values.km
include ./rules/common.km
include? ./local.km

mode ?= "debug"
if mode == "debug"
	include ./debug.km
else
	include ./release.km

tools = import[./lib/toolchain]
configured-mode = import[./lib/config].mode-name
```

Use literal explicit paths relative to the source containing the statement.
Includes share the caller's scope and register declarations at the include
site. Optional includes tolerate missing files. Repeated includes register
again, and active include and import cycles report a dependency cycle.
Inside a Kame declaration block, a computed include can use local bindings:

```kame
for module in ["py", "js"]
	if sdk-module?[module]
		include ./sdk/${module}.km
```

The operand must evaluate to a `Path`, and the resolved file must be readable
under the invocation's grants. Where discovered files need to reference
each other's definitions, use a batch include in native Kame:

```kame
include ...files[${module.dir}/modules/*.km]
```

The files are composed in list order into a shared scope before registering
outputs. Imports stay literal, and per-iteration includes stay local.
Grouped batch expressions can span lines. File-backed `if` conditions can
use `module.dir` and tracked discovery under the invocation's read grants.
Helpers called during source selection or output registration may use
`:=`, local control flow and `return` in an indented body. Reached commands,
writes and environment assignments are invalid during planning.

`tools = import[./lib/toolchain]` exposes only names declared with `export`
in that module. Select `tools.compile` or `tools[key]`. The first demand for
an export initializes the module's eager bindings under the caller's phase
restrictions. Imports share a module instance and register no targets.
An exported function can return declarations for the caller to `generate`.

Top-level Kame conditionals and loops run during registration. In Kash,
include definition-only libraries; use a module import for a library with
eager initializers. [Source composition](../../../spec/055-unified-kame-kash-language.md#11-modules)

## Run one or more sources

```sh
kame do run --print-result ./greet.km
kame do run ./greet.km --entry VERSION
kame do run ./greet.km -c 'out![greet["Lin"]]'
kame do run --lang expr -c '1 + 2'
kame do run -c 'out![json[args]]' -- 'one two' --help
```

Here `greet.km` contains the definitions in the first example. A value
program can provide `default` or expose a named entry. Use
`--print-result` to display the final value of Kame work. An explicit
value entry or an `expr` fragment displays its result.

File suffixes select the parser. Use `--lang km`, `--lang kash`, or
`--lang expr` to select a mode explicitly for following sources. Each
fragment must contain complete statements. Fragments share the execution
session and its definitions. Put literal operands after `--` to bind the
`args` list. The selected `-C` directory supplies the operation's root,
and include and import paths still use the source directory.

Inspect programs with `kame do parse --lang km FILE` and check canonical
formatting with `kame do fmt --lang km -n FILE`.
[CLI](./cli.md) · [Rules](./rules.md) · [Kash](./kash.md)
