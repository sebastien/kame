# Kame documentation

Use these references and examples with a CLI built from matching sources.
For current syntax, start with the [language overview](skills/kame/ref/language.md).

## Start here

- [Quickstart and build example](../README.md#quick-start)
- [Installation and backends](ref-installation.md): release verification, host requirements, launcher setup
- [Runnable lessons](../examples/README.md): independent values, rules and Kash processes, then composition
- [Upgrading from 0.7](ref-upgrading.md)
- [Migrating from GNU Make](skills/kame/ref/make-migration.md)
- [Idioms and gotchas](idioms-and-gotchas.md)
- [Glossary](glossary.md)

## Language and CLI references

- [Language overview](skills/kame/ref/language.md)
- [Kame expression reference](ref-kame-expr.md): the value language, compactly
- [Expressions](skills/kame/ref/expressions.md) and [standard library](skills/kame/ref/library.md)
- [Scripts and includes](skills/kame/ref/scripts.md)
- [Build rules](skills/kame/ref/rules.md)
- [Templates](skills/kame/ref/templates.md)
- [Kash reference](ref-kash.md): the language and the interactive shell, compactly
- [Kash processes](skills/kame/ref/kash.md)
- [Kash operational cookbook](kash-cookbook.md): argv, status policy, finite retry, scoped environments and deferred cleanup
- [CLI](skills/kame/ref/cli.md)

## Integrate and contribute

- [Embedding APIs](ref-embedding.md): asynchronous Python/CLI usage, formatting and parsing from JavaScript
- [Implementation](implementation.md): layout of the Blood sources, measurements, platforms, differences from the Go version
- [Contributing](ref-contributing.md): toolchain, repository map, local checks, documentation maintenance

## Normative specifications

The [specification index](spec/README.md) covers language, engine, host boundaries,
interfaces and acceptance requirements. Specs define intended behavior, not
implementation status; references explain usage. The applicable spec governs
when they disagree.

## Workflow scope assessments

These documents constrain SDK migration work; they are not general language
tutorials or promises of new native operations.

- [SDK migration boundaries](sdk-migration-boundaries.md): truth/emptiness, lossless capture, cleanup ownership, and vendor/workflow scope
- [XML extraction requirements scope](xml-extraction-scope.md)

## Remaining work

[TODO.md](../TODO.md) is the single backlog; [tests/CATALOG.tsv](../tests/CATALOG.tsv)
is the CLI suite inventory, not a conformance or pass report.
