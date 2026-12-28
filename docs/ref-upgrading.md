# Upgrading from 0.7

Kame 0.8 is a new implementation with a revised language. A Kamefile, module or
Kash script written for 0.7 has to be adapted. Older forms are refused before
anything runs, mostly with a hint; none of the forms below changes its meaning silently.

## Source

| 0.7 | 0.8 |
| --- | --- |
| `task check : ./in` | `check : ./in`; keep the `:` without dependencies |
| `rule ./out : ./in` | `./out : ./in` |
| `cached task name : …`, `service task name : …` | `cached name : …`, `service name : …` |
| `def f x = …` | `f[x] = …` |
| `f x`, `(f x)`, `f ()` | `f[x]`, `f[]` |
| `let x = v` | `x := v` |
| `set x = v`, `set env/NAME = v` | `x <- v`, `env.NAME <- v` |
| `{name: value}` | `{name = value}` |
| `:symbol` | `"symbol"` |
| `std/name`, `env/NAME` | `std.name`, `env.NAME` |
| `import ./lib as lib` | `lib = import[./lib]` |
| `from ./lib import f` | `lib = import[./lib]`, used as `lib.f` |
| `export f` | unchanged |
| `cp $inputs.0 $outputs.0` as a recipe line | `$ cp $inputs[0] $outputs[0]` |
| `$...inputs` | `$inputs`; a list becomes several arguments |
| `(count inputs)` in a command | `${count[inputs]}` |

Lines of a recipe with a foreign `shell` stay as they are, without `$ `.

```sh
kame do parse --lang km --check Kamefile   # check without running anything
kame -n                                    # then look at what would run
```

## Behavior

- Records of 0.7 are not read: the first build runs everything again, and
  `kame do clean` leaves outputs that 0.7 made.
- Recipes run in process groups of their own. One that asks for the terminal,
  such as `sudo` for a password, needs `{tty = true, foreground = true}`;
  otherwise the system stops it and Kame says `RECIPE_STOPPED`.
- The native macOS binary needs Apple silicon and macOS 15. Use the npm package on
  other Macs. Durable builds do not run on macOS.
- `{shell = "kash"}` is the built-in Kash, as `{shell = kash}` is.
- The Go packages are gone. Embed Kame through its command line or the
  [Python client](ref-embedding.md).

[Durable builds](spec/059-durable-execution.md) are new: `kame --durable` keeps a
journal, so an interrupted build can be resumed. They need Linux.
