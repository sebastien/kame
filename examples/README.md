# Kame examples

**Describe values. Describe dependencies. Describe processes. Then discover
the computation they describe together.**

Use a CLI built from matching sources; see the
[language overview](../docs/skills/kame/ref/language.md) for current syntax.

## Three entry points, one shared engine

| Lesson | Question | Source | Status |
| --- | --- | --- | --- |
| [Expressions](expressions/README.md) | What value do I want? | `.km` | Runnable directly or via `do run` / `-f FILE NAME` |
| [Rules](rules/README.md) | What must exist, and what does it depend on? | `.km` | Runnable |
| [Kash](kash/README.md) | How should processes cooperate? | `.kash` | Ten standalone workflows |
| [Composition](composition/publication/README.md) | How do the descriptions fit together? | All three | Values, rules, and subprocess orchestration runnable |
| [Reactivity](reactive/README.md) | How does a requested computation stay current? | Persistent engine | Engine tests and CLI `--watch` runnable |

Follow the rows in order for the guided path, or enter through whichever layer
you need. Each standalone lesson has its own inputs. The common project is a
tiny text publication: two notes become pages and an index, with no external
publishing dependencies.

Each lesson asks a question, supplies a small complete source, shows how to run
it and what to observe, then gives one change to experiment with. Do the change:
the lesson is in the behavior, not just the syntax.

## Getting started

Build the CLI from the repository root:

```sh
make dist/kame
(cd examples/expressions && ../../dist/kame -f ./01-values.km publication)
(cd examples/rules/publication && ../../../dist/kame)
```

The lessons use `kame` for readability. Substitute the absolute path to
`dist/kame`, or use an installed `kame` on PATH. Run lesson commands from
the stated example directory so generated files remain local.

For toolchain setup, see [Contributing](../docs/ref-contributing.md). To call
Kame from Python rather than the terminal, use the runnable
examples in [Embedding APIs](../docs/ref-embedding.md).

The examples regression test uses temporary copies rather than modifying lesson
inputs:

```sh
bash tests/T013-04-meta-layer-examples.sh
bash tests/T013-05-kash-examples.sh
```

`T013-04` also checks the original language projects and, when `pandoc` is
installed, the blog tutorial's build, incremental updates, and cleanup.

## Component map

| Component | Start here |
| --- | --- |
| Lists, records, paths, references, lazy definitions | `expressions/01-values.km` |
| Functions, lambdas, patterns, value pipes | `expressions/02-functions.km` |
| Resource discovery and tracked inputs | `expressions/03-resources.km` |
| File artifacts, bare actions, captures, computed dependencies, recipes | `rules/publication/Makefile.km` |
| Typed argv, explicit expression boundaries, command capture | `kash/01-values.kash` and its runnable README commands |
| Process streams and redirection versus value transformations | `kash/02-pipelines.kash` |
| Command/value recovery and branch selection | `kash/03-recovery.kash` |
| Temporary workspaces, defer, explicit status policy and finite retry | `kash/04-operations.kash` and the [operational cookbook](../docs/kash-cookbook.md) |
| Arguments, loops, stage environments, async ownership | `kash/05-batch.kash` through `kash/07-concurrency.kash` |
| Framing, channels, fan-out, worker scheduling, live operands and publication | `kash/08-streaming.kash` through `kash/10-publication.kash` |
| Native source composition and explicit subprocess boundaries | `composition/publication/` |
| Demand, invalidation, subscriptions, generations and streams | `reactive/README.md`, [`engine_tests.blood`](../reactive/engine_tests.blood) |

This is a teaching map, not an exhaustive syntax reference. Continue with the
[language](../docs/skills/kame/ref/language.md),
[library](../docs/skills/kame/ref/library.md), and
[Kash](../docs/skills/kame/ref/kash.md) references for practical usage, or the
[specifications](../docs/spec/README.md) for the full contracts.

## More examples

- [`language/`](language/) contains the original small runnable `.km` projects.
- [`tutorial-blog/`](tutorial-blog/) builds a minimalist personal blog from
  Markdown into HTML/CSS with pandoc; its README is the longer tutorial.
- [`reactive/`](reactive/) shows persistent demand, with the engine's own
  [tests](../reactive/engine_tests.blood) as its examples.
