# AGENTS.md

Instructions for an AI agent working in this repository. A human picking it up
should read [`README.md`](README.md) first; this file is the operating manual
for the parts that are easy to get wrong.

## Build and test, in order

The Go binary **embeds the built frontend**, so the frontend is not optional:

```bash
cd frontend && npm ci && npm run build && cd ..
CGO_ENABLED=0 go build -o tracker .
```

Skipping step one gives `pattern all:frontend/out: no matching files found`.
That error means "you did not build the frontend", not "the embed is broken".

```bash
go test ./...                    # Go
cd frontend && npm test          # frontend — 375 tests at the time of writing
go vet ./...
```

Against a real board:

```bash
AUDIT_ROOT=/path/to/board go test ./internal/store/ -run Audit -count=1 -v
```

**`-count=1` is mandatory.** Go caches test results, and without it you will
read a stale pass and believe you checked something you did not.

## Invariants — breaking these fails quietly

**Absence is never a deliberate value.** Absent `gates:` means n/a; absent
`columns.json` means the default set; a nil `Pushed` means *unrecorded*, not
"failed". A plain bool once made nine already-pushed releases render as
warnings. When you add a field, decide what absence means and write it down.

**Two stage-write paths, not one.** `Store.Update` is the dropdown;
`Store.Reorder -> setStageRank` is drag-and-drop and does not pass through
`Update`. A rule enforced in only one is a rule the board's main gesture
bypasses.

**One definition of terminal** — `Store.isTerminalStage`. Do not reintroduce a
second notion; both the gate check and the completion stamp read it.

**Comments are single lines** starting `- `. Flatten newlines before writing
one, or the continuation is lost permanently on the next body edit.

**Frontmatter round-trips byte-identically.** Serialize canonically. Never let
a new field rewrite files that do not use it. The audit test above is what
catches this.

**Server-side enforcement only.** The API is reachable directly, so a
frontend-only check is not a check.

**The author comes from the server.** `Handler.actor` decides who wrote
something: the signed-in account when sign-in is on, else the request's `who`,
else the operator. Never default an author to a name in code, and never trust a
body's `who` or `by` on a board with sign-in.

**Credentials never live in a workspace.** The account file and the activity
log are named by flags and sit outside every board, because boards are
committed and pushed.

**Absence is `notExist`, never bare `os.IsNotExist`.** On Windows a file
sitting where a directory belongs reads as "path not found", which
`os.IsNotExist` accepts — so a broken board would read as an empty one.
`notExist(path, err)` in `internal/store` confirms against the disk.

## Never fabricate a verdict

A gate set to `pass` that nobody performed is a false record. **Set a gate only
for a check you actually ran**, and say in a comment what you ran. The same
applies to anything the UI presents as verified. If you set gates to
demonstrate behaviour, clear them afterwards.

## Writing for human readers

Tickets, specs and comments here are read by a person deciding what to do next,
usually skimming.

**One idea per paragraph, blank line between paragraphs.** Lead each with a
short bold label — `**Setup.**`, `**Result.**`, `**Caveat.**`. Put the headline
number on its own line. State the conclusion first and the evidence under it.

Inside a Markdown list item, a continuation paragraph needs a blank line **and**
two-space indentation. Without both, it collapses into one block. That is the
single commonest cause of unreadable tickets.

## Boards are not in this repo

A board is a directory you pass with `--workspaces`. **Do not commit one.**
`/.scratch/` is gitignored for that reason: a board is the thing most likely to
carry private content, and this repository is public.

If you need fixtures, write them in `testdata/` with obviously invented names.
