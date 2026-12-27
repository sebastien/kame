---
revision: 3
---

# Target references, parameters and identity

## Declaration and application

```kame
deploy[environment region?="us-east"] : configure ./config/${environment}/${region}.json
	$ ship $environment $region

service dev[port?="8080"] :
	$ npm run dev -- --port $port

production = deploy["production"]
release : production
```

Named tasks, cached tasks and services share the binder in
[055 §6](055-unified-kame-kash-language.md). A parameterless `clean :` binds
a concrete target reference. A declaration with brackets binds a constructor;
use `dev[]` to apply all defaults. A file pattern uses captures, separately
from argument bindings. Reject duplicate parameters and reserved recipe
bindings. Parameters shadow enclosing lexical names inside the instance.

Application validates and binds arguments without selecting prerequisites,
running a body or registering outputs. `map[deploy environments]` produces
references. Only demand by a scheduler root or dependency edge requests work.
Inspection can resolve references under read-only authority. Invalid arguments
must fail before launching recipes or committing graph, cache or output writes.
Defaults obey tracked planning permissions and may refer to earlier parameters.

## Scope and identity

Bound parameters are immutable and available in dependencies, metadata, tool
selection, recipe bodies and template interpolation. Preserve their types.
Identity consists of the stable declaration identity (including module and
specialization), followed by the fully bound argument vector in signature
order. Defaulted and explicit values occupy the same slots. Use type-tagged
canonical values, including path kind and resolved resource identity. Use the
existing deterministic scalar encoding, ordered list elements and ordered
record entries; record order is observable. Validate finite data recursively.
Reject live handles, cycles, functions, nonfinite numbers and other values
without stable data identity. A lazy record passed as target data must be
materializable under planning authority. Never use display text, addresses
or allocation order as identity.

The same identity governs equality, scheduling, cycle detection, service
ownership, inspection, cache lookup and watch roots. Equal requests share a
running instance. Distinct instances cannot claim overlapping outputs in
violation of 039. Changes to a default's dependencies invalidate affected
requests; rebind before selecting the next identity. Recipe content,
configuration and resource fingerprints still participate in freshness.
An order-only request cannot weaken an existing normal edge.

## CLI and inspection

```sh
kame deploy environment=production region=eu-west
kame deploy environment=production
```

A requested definition whose value is a target reference, or a list of target
references, builds those targets: `kame production` runs
`deploy["production"]`. `default`, watch and plan do the same. A list that
mixes references with other values is `EXPR_INVALID`, and `name=value` operands
after such a definition are `TGT_ARGUMENT`, since its arguments are bound.

Keep the CLI's single-target `name=value` operands and assignment-only
selection of `default`. CLI operands supply text, including empty text and
digits; never evaluate an operand as source. Preserve the existing explicit
environment and global override precedence in 009, option boundaries, and
literal operands containing `=` outside target selection. Validate names,
duplicates, whitespace and NUL as in the CLI contract. Expand a leading `~`
or `~/` in CLI path operands against absolute invocation `HOME`, rejecting
missing or relative homes. Source defaults are expressions, not CLI operands.

Plan, inputs, outputs, span, tools, dry-run and watch use the same binder.
Expose resolved `arguments` separately from `captures` in structured plans.
Diagnostics identify the target, argument and source without dumping unrelated
environment entries. Preserve argument values across watch invalidations and
recompute tracked defaults. Native and WASM must agree.

## Acceptance

* `deploy["production"]`, `deploy["production" "us-east"]` and
  `deploy[region="us-east" environment="production"]` select one identity.
  CLI `deploy environment=production` selects that identity too.
* Changing `region` creates a different instance. Text `"1"` and integer `1`
  remain distinct. Explicit `false` or `nil` never selects an absent default.
* Two parallel references to one target run its recipe once. An invalid
  argument in a later group is not evaluated before the earlier barrier.
* A default that tries to launch a process fails before dispatch. A supplied
  argument prevents evaluation of that default. A reference constructed but
  never scheduled runs no recipe.
