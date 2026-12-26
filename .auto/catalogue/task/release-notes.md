---
kind: task
identity: auto:catalogue/task/release-notes
title: Write release notes
description: Summarises the changes between the previous published release (commit `base`) and the release commit `revision` as the body of Markdown release notes, written to `into` when given. `kame release` runs it before publishing; the notes become the GitHub release body and a `refs/notes/release` git note on the release commit.
access: read
output:
  format: markdown
inputs:
  version: ~
  previous: ~
  base: ~
  revision: ~
  into: ""
# Accept only a bulleted body without title headings whose last line is
# complete, so a truncated reply is rejected rather than published.
post:
  - "grep -q '^- '"
  - "! grep -q '^#\\{1,2\\} '"
  - "awk 'NF { last = $0 } END { exit !(last ~ /[.!?)`*]$/) }'"
apply:
  - "test -z {{ into }} || cat > {{ into }}"
---
## Process

You are writing the release notes for Kame {{ version }}. They cover every
change from the previous published release {{ previous }} (commit `{{ base }}`)
up to the release commit `{{ revision }}`. Readers are Kame users who decide
whether to upgrade and what to watch for.

### Commits

Each commit is one change. Subjects follow `[Kind] area: Summary`, where Kind
is `New`, `Update`, `Fix` or `Refactor`.

!git log --no-merges --format='- %h %s%n%w(0,2,2)%b' {{ base }}..{{ revision }}

### Changed files

!git diff --stat=120 {{ base }} {{ revision }}

### Method

1. Group the changes by what users notice, not commit by commit. Merge commits
   that build one feature, and leave out pure internal refactors, test-only and
   tooling changes unless they change behaviour, performance or distribution.
2. If needed, read the commit messages in full (`git show --stat COMMIT`) or
   the specifications under `docs/spec/` they touch. Never describe a change
   the commits do not show.
3. Name commands, options, functions and files in backticks, as users type them.
4. Do not change files, commit or publish anything.

### Output

Emit only the body of the release notes in Markdown, with no title, preamble
or commentary: the release script places it under a `## Changes since
{{ previous }}` heading and appends the downloads and usage section. Do not
use `#` or `##` headings. Write, omitting empty sections:

- one short paragraph with the release's main themes;
- `### Highlights`: new features and notable improvements;
- `### Behaviour changes`: anything that can break or change existing Kame
  programs, Kash scripts, Python client or CLI usage, with what to do;
- `### Fixes`: user-visible bug fixes;
- `### Performance`: measurable speed or memory improvements.

Every section is a list of `- ` bullets of one or two lines each. Finish the
last bullet; do not stop mid-sentence.
