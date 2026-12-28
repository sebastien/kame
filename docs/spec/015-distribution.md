---
revision: 3
---

# Distribution

## Purpose

Kame ships native binaries for Linux and macOS and a Node/WebAssembly backend for other
systems. The
source-tree `bin/kame` launcher selects, verifies and caches a pinned release.
`Kamefile` describes the build. The repository `Makefile` is only a portable
make bootstrap that provisions Kame and forwards goals to it. Building needs the Blood
compiler, and `wasm-ld` and `wasm-opt` for WebAssembly.

## Release Artifacts

A release is a tag `vVERSION` matching the version in its committed tree. Flat
assets are published under
`https://github.com/sebastien/kame/releases/download/vVERSION/`.

| Asset | Role |
| --- | --- |
| `kame-linux-x86_64` | Linux amd64 native CLI |
| `kame-linux-arm64` | Linux ARM64 native CLI |
| `kame-darwin-arm64` | macOS native CLI for Apple silicon, macOS 15 or later |
| `kame-windows-x64.zip` | `kame.cmd`, JS/WASM pair, ESM package metadata and `VERSION` |
| `kame.js`, `kame.wasm` | Node CLI and its module |
| `VERSION` | Pinned release version |
| `PROVENANCE.json` | Version, source revision, creation time and asset digests |
| `SHA256SUMS` | Sorted SHA-256 manifest including provenance |
| `SHA256SUMS.sig` | Ed25519 signature over the exact checksum manifest |

There is no binary for Intel Macs, which Blood cannot target: use Node/WASM.
Durable builds need Linux. Download the matching platform binary,
rename it to `kame`, make it executable and run `./kame --help`.
There is no APE or `kame.com` artifact. Other systems can use Node/WASM where
Node and the required host capabilities are available.

The Windows archive must be extracted together. Its `kame.cmd` starts
Node with the adjacent `kame.js`; Node 18+ is required. `package.json` identifies
that wrapper as an ES module, and `VERSION` supplies its release version. The
standalone JS/WASM downloads must also stay adjacent; rename the wrapper to
`kame.mjs`, or use a directory with ESM package
metadata. npm ships the same JS/WASM runtime pair.

`make release-assets` builds the Linux binary of its own architecture, the WASM pair
and the Windows archive through incremental Kamefile rules. x86-64 binaries are
compiled for x86-64-v2. The macOS binary and the Linux binary of the other
architecture come from CI: `src/sh/fetch-ci-binary.sh` downloads them with `gh` from
the successful `ci.yml` run for a push of the checked-out commit, so push that
commit first. The macOS binary is fetched before anything is built. CI runs
`src/sh/smoke-native.sh` on each binary before it offers it. `KAME_CROSS_CC` names a
C compiler for the other Linux architecture to build that binary locally instead;
on a Mac the macOS binary is built locally. `make dist-native` stages the current host
binary under `dist/native/OS-ARCH/kame`. Those development directories are not
release attachments. `make dist-release` stages exactly the required flat assets
and signs them; missing files, symlinks or unexpected release assets are errors.

## Integrity and identity

Every launcher download is checked against `SHA256SUMS`. Before trusting it,
the launcher verifies `SHA256SUMS.sig` with an operator-configured trusted
Ed25519 public key, then verifies `VERSION`, provenance, and selected asset
digests. On install and reuse, the authenticated `VERSION` must match the
selected version. An older cache without this file must fetch and verify it
before offline reuse is possible.
Source launchers accept `KAME_RELEASE_PUBKEY_B64_OVERRIDE`; release signing uses
`KAME_RELEASE_PUBLIC_KEY` and `KAME_RELEASE_SIGNING_KEY`. Keys are not committed.
A checksum without a verified signature does not authorize execution.

The manifest contains `<64 lowercase hex digits>  <asset>` lines sorted by name.
Provenance is covered by that manifest. Runtime identity comes from build
metadata or verified adjacent provenance, never merely a requested environment
version selector. Both the native CLI and the JS wrapper report runtime
`Blood`.

## Version and cache

The launcher resolves `KAME_VERSION`, an embedded version stamp, then the adjacent
`VERSION`. `latest` explicitly reads the latest release's version asset. Version
syntax is validated before using it in a path. A lone `--version` or `-V` request
answers without provisioning. `KAME_BIN` bypasses detection and downloads after
validating that the selected executable exists.

Cache roots are `KAME_HOME`, `$XDG_DATA_HOME/kame`, then
`$HOME/.local/share/kame`. Each version has its own directory. Native executables
live at `VERSION/native/OS-ARCH/kame`; WASM files live at `VERSION/wasm/`.
The launcher installs ESM package metadata beside the cached JS file.

A per-version directory lock serializes provisioning. The lock records its PID,
reports contention and removes stale owners. Downloads go to a private staging
directory, are verified before publication, then move into the cache. Cached
assets are verified again before execution. Failed verification never executes
or publishes a partial install. `KAME_NO_DOWNLOAD=1` permits only already cached,
verified artifacts. `KAME_RELEASE_URL` overrides the release base for testing or
private distribution.

## Backend selection and dispatch

`KAME_BACKEND` accepts `native`, `wasm` or `auto` (default). Native selection
supports Linux on x86-64 and ARM64 and macOS on ARM64, using `uname` to select the signed
asset. A forced native selection on another platform fails clearly.

Auto selection honors a usable cached choice, otherwise probes the matching
native executable with `--version`. A failed executable probe selects WASM;
integrity or download failures remain fatal. Unsupported native platforms use
WASM. `KAME_JS` selects the Node executable, whose version must be at least 18.

After provisioning the launcher releases its lock and `exec`s the selected
native binary or Node wrapper, preserving arguments, streams and exit status.
It never downloads or executes a replacement shell launcher. `init` and launcher
self-update are retired.

## Make bootstrap

The repository `Makefile` is self-contained POSIX make and sh, so it can be
copied into any project with a `Kamefile` and run by GNU or BSD make. Its sh
script is embedded in `#| ` comment lines, extracted with `sed` and run via
`sh -c`, which keeps make's stdin for Kame and makes `make -n` echo one line.

It selects the first of: `KAME=PATH`; a source build at
`.kame/bootstrap/source/kame` when `./workspace.blood` and `blood` are present;
an installed `.kame/bootstrap/VERSION/kame`; a `kame` on `PATH` whose
`--version` reports `KAME_VERSION`; otherwise it installs the native release.
`KAME_VERSION` defaults to `./VERSION`. The source build is rebuilt whenever a
Blood source is newer, so a checkout never builds itself with a different Kame.
It is a plain `blood build` that only runs the Kamefile: the Kamefile builds
`dist/kame` from `build/stamped`, a copy of the sources in which `version.blood`
names the version, the revision and the build mode.

Installation supports Linux on x86-64 and ARM64 and macOS on ARM64. It downloads the
platform asset and `SHA256SUMS` from `KAME_RELEASE_URL` (default: the
`vKAME_VERSION` GitHub release of `KAME_REPOSITORY`) and installs only on a
digest match. Without a trusted key this establishes integrity, not authorship;
`KAME_RELEASE_PUBLIC_KEY` (a PEM path) additionally requires a valid
`SHA256SUMS.sig`. Other platforms fail with a message pointing to npm or `KAME`.

GNU Make (`MAKECMDGOALS`) and BSD make (`.TARGETS`) expose the goal list: the
first goal's recipe runs Kame once with every goal and the others are no-ops.
Other makes reach each goal through `.DEFAULT`, run Kame per goal, and cannot
select a goal naming an existing file. Make's `-n` and `-jN` become `-n` and
`--jobs=N`, and the recipe runs under `-n` so Kame performs the dry run.
Command-line assignments, read from `MAKEFLAGS`, are forwarded except the
bootstrap settings (`KAME`, `KAME_VERSION`, `KAME_REPOSITORY`,
`KAME_RELEASE_URL`, `KAME_BOOTSTRAP`, `KAME_MAKEFILE`). A goal containing
`/` is prefixed with `./` so it names a file. GNU Make normalizes away a
leading `./`, so a top-level file goal without another `/` reaches Kame as a
bare target name; invoke Kame directly for those. Kame's exit status is make's.

## Package manifests

`make package-manifests` updates `etc/kame.rb` and `etc/kame.json` separately from
release staging, rendering `src/kash/templates/`. For a downloaded published
release, run `src/kash/package-manifests.kash` with `kame do run` instead. Homebrew selects the OS and CPU-specific native binary and its
checksum. Scoop installs the Windows archive and declares its Node dependency.
Both definitions pin the release version and asset digest. They are source
artifacts, not signed release attachments.

## Publication

`kame release [repo=OWNER/REPO] [notes=FILE]` is an explicit operator action.
It builds the release assets, then runs `release-publish` from the Kash library
`src/kash/release.kash`. Publication validates version agreement, repository
state and remote release state before loading keys or staging. Dirty tracked
sources, conflicting tags, existing drafts and API failures stop publication.
Key paths can be provided directly (`KAME_RELEASE_PUBLIC_KEY`,
`KAME_RELEASE_SIGNING_KEY`) or retrieved from the configured secrets tool after
preflight. Relative note and key paths resolve against the project.

It stages and signs the built assets with `release-manifest`, verifies them,
creates a draft GitHub release, uploads every staged file, then publishes it. It
also publishes the npm runtime package from immutable tagged metadata and
uploaded WASM assets. A published GitHub release can be resumed solely to finish
missing npm publication; that recovery neither rebuilds nor replaces release
artifacts. Registry errors are not treated as proof that an npm version is
missing. Exit status 3 means npm accepted the upload but has not finished
processing it; do not republish.

The `release` task declares `{tty: true, foreground: true}`
(`051-kash-session-authority.md`), so its foreground commands, notably
`npm publish` prompting for authentication, receive the terminal even when Kame
itself runs in a background process group. Publication therefore requires a
controlling terminal. `src/kash/release-publish.kash` runs the same function as
a direct Kash session (`--repo`, `--notes-file`) against assets already built in
`dist/`; it keeps ordinary pipes, as direct sessions cannot grant the terminal.
No build or test target publishes a release automatically.

### Release notes

Release notes start with the changes since the previous release, then describe
platform downloads, Node requirements and signature verification. `notes=FILE`
(`--notes-file`) supplies the changes. Otherwise, once the assets are staged,
publication summarises them with the project's Auto task
`.auto/catalogue/task/release-notes.md` (`auto run release-notes`):

- The previous release is the latest published, non-prerelease GitHub release.
  Its commit is resolved through the GitHub API and fetched if the checkout
  lacks it.
- The task receives `version`, `previous`, `base` (the previous release
  commit), `revision` (the release commit) and `into`. It reads the commit log
  and diff statistics between them. It writes only a bulleted body without `#`
  or `##` headings, and only once its checks accept the reply. Its last line
  must be complete, so a truncated reply is rejected.
- Publication places the body under `## Changes since PREVIOUS` in
  `dist/release-notes-vVERSION.md`, with Auto's log beside it. A rejected reply
  is retried once.
- If Auto is not installed, there is no previous release, its commit cannot be
  fetched or both attempts fail, publication warns and falls back to GitHub's
  generated notes. Nothing has been published at that point.

After the GitHub release is published, the change notes (supplied or
generated) are attached to the release commit as a git note in
`refs/notes/release` and pushed. The remote notes ref is fetched first and
replaces the local one, so the push fast-forwards. A failure to attach or push
the note only warns. GitHub-generated notes are not attached. Clones read them
with `git fetch origin refs/notes/release:refs/notes/release` and
`git log --notes=release`. An npm-only rerun of a published release neither
regenerates nor reattaches notes.

## Verification

Package tests, native/Node conformance and signed fixture tests cover the shipped
implementations. Release-script tests mock GitHub, npm and secrets; they must
never contact a real publishing service.
