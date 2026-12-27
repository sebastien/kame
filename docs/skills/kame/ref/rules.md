# Rules and target templates

Declare file rules, tasks, and managed services in a Kame program. Use
[the Make migration example](./make-migration.md#convert-a-small-c-build)
for a complete build.

| Header | Target | Freshness |
| --- | --- | --- |
| `./output : ./input` | File rule | Reuses success when recorded input and output contents and discovered dependencies match. |
| `always ./output : ./input` | File rule | Runs whenever reached. |
| `name : dependency` | Task | Runs whenever reached. |
| `cached name : dependency` | Cached task | Reuses success while its fingerprint matches. |
| `service name : dependency` | Managed service | Runs while required. Readiness, health, restart, and cleanup follow [spec 024](../../../spec/024-managed-services.md). Watch sessions retain reachable services across asset invalidation, cancel-on-change, and source reload. |

File rules declare one or more explicit paths, such as `./out.o` or
`../public/index.html`. Tasks and services declare one logical target name.
Targetless invocations request a target named `default`.

File freshness depends on byte content. A metadata-only touch preserves
freshness. Changed bytes can invalidate reuse even with preserved timestamps.
A rule with neither declared nor discovered dependencies is always stale.
`--force` bypasses reuse.

A file output can be a symlink, including a dangling link or a link to a
directory. Its identity is its destination text. A content read through the
link tracks the resolved file bytes. Automatic cleanup may unlink unchanged
managed outputs and leaves the symlink referents intact.

## Outputs and inputs

```kame
build-dir = "./build"

${build-dir}/{name}.o : ./src/{name}.c
	$ cc -c $inputs[0] -o $outputs[0]
```

Use `${EXPR}` for a computed subject. Text names a task. An explicit path
or pattern names a file producer. Multiple computed outputs must form a
nonempty flat list of file outputs. Nested lists, `nil` and mixed task/file
subjects fail registration. Use `${joinpath[./build "out file"]}` for spaces.
Registration cannot run processes or read arbitrary file contents.

```kame
sources = files[./src/*.c]

./build/sources.txt : ${sources}
	$ printf '%s\n' $inputs > $outputs[0]
```

Inputs can name files or logical targets, use capture references, or expand
lists from expressions. For example, `scan : ${dirs[REPOS]}` adds the
directories matched by `REPOS` as prerequisites. Use whitespace within a parallel group and a comma
between sequenced groups. Later groups are requested after earlier groups
complete. Put order-only prerequisites after `|` to schedule them separately
from the inputs used for freshness.

Declare actual file inputs to establish content freshness. For computed
membership, test additions and removals as well as changes to existing files.

Declare sibling file artifacts together, such as
`./out/{name}.js ./out/{name}.map : ./src/{name}.ts`. The rule owns
the declared paths, and reuse validates all sibling outputs. Downstream
freshness observes each consumed artifact independently.
[Output ownership](../../../spec/039-output-ownership.md)

## Captures and target arguments

```kame
./build/{path:**}/{name:*}.o : ./src/{path}/{name}.c
	$ cc -c $inputs[0] -o $outputs[0]
```

`{name}` and `{name:*}` capture a nonempty segment excluding `/`. A
`{path:**}` capture may cross directories. Matching is anchored. Repeated
names must match the same text, and adjacent variable-width captures use
leftmost-shortest matching. Input templates reuse captured text. Anonymous
captures also bind positional names such as `{_0}` and `{_1}`. Regex captures
use `{name:~REGEX}` or `{~REGEX}`.
[Pattern extensions](../../../spec/029-pattern-extensions.md)

Literal outputs win over templates. With a single wildcard capture per
pattern, a narrower matching pattern can win. Equal or incomparable matches
can report `TGT_AMBIG`. Grouped outputs must select the same producer
instance. [Rule precedence](../../../spec/045-rule-precedence.md)

A task or service signature binds typed arguments. Constructing a reference
does not schedule work. Use it in a dependency group or request it at the CLI.

```kame
deploy[environment region?="us-east"] :
	$ printf "%s %s\n" $environment $region
preview : deploy["staging"] deploy[region="us-east" environment="staging"]
```

Both requests share one instance after binding defaults. A number and its
text spelling remain distinct. A definition can name a bound reference or a
list of them: with `production = deploy["production"]`, `kame production`
builds it. CLI assignments such as
`kame deploy environment=production` supply strings. [Target identity](../../../spec/022-target-arguments.md)

To generate declarations, put a header on a definition's right side and
register the resulting value or flat list with `generate`:

```kame
make[name] = ${name} :
generate map[make ["lint", "test"]]
default : lint test
```

Inspection stops at an unresolved comma and reports `dependency-barrier`.
See [generation limits](../../../spec/025-generated-declarations.md).

## Metadata and recipes

```kame
service cloudflare-dev : ; {summary = "Run wrangler dev"}
	$ wrangler dev

cloudflare-login : ; {summary = "Log in to wrangler"}
	$ wrangler login
```

Metadata is a record. Built-in fields include `shell`, `env`, `authority`,
`tty`, `foreground`, `executor`, and service lifecycle settings. Use a
literal `summary` string for the target description shown by `kame do list`.

An indented body runs as Kash by default. Use `$inputs[0]` or
`$outputs[0]` for one path and `$inputs` to spread normal inputs into
arguments. `changed-inputs` contains unique normal file inputs that changed
since the last success. Missing outputs or a missing success record select
all normal file inputs. `captures` contains output capture text in source
order. Named captures and declared target arguments are also in scope.

`; {shell = "sh"}` or a build-wide `SHELL = "sh"` selects a foreign shell.
Kame renders the body as a document template and passes one script to the
interpreter. Use `@{inputs[0]}` to render Kame values and use the shell's
quoting rules at the interpolation site. `$` expressions pass through to
the shell. [Templates](./templates.md)

```kame
./greeting.txt : ./name.txt =
	"Hello, ${strip[text[read[inputs[0]]]]}!\n"
```

An expression body publishes the returned text or bytes to one file output.
A Kash recipe can also publish text or bytes to one output with
`return VALUE`. File publication adds no automatic newline. Computation
in an expression body and interpolation in a foreign-shell recipe allow
tracked reads and apply read-only phase restrictions. Put process and write
effects in an action block or in the resulting foreign-shell script.
Declaring a file input does not grant `read` access to it. A tracked
`exists?` or `read` makes the path an input; replacing it in the same task
can trigger `INPUT_UNSTABLE`.

## Inspect a build

```sh
kame do fmt --lang km -n Makefile.km
kame do plan ./build/app
kame do inputs --depth -1 ./build/app
kame do span --expand --depth -1 ./build/app
kame -n ./build/app
kame ./build/app
```

Run the target again to check freshness, then change an input to check
invalidation. [GNU Make migration](./make-migration.md)
