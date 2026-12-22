# tracker

A file-backed issue tracker that an agent and a person can both read, with a
third axis — **gates** — that can refuse to let a ticket move.

**There is no database and no login.** Every ticket, feature, release and column
set is a Markdown or JSON file in a directory you point the server at. That is
the whole design: your board diffs, reviews and backs up like source, and any
tool that can read a file can read your board.

## Why it exists

Two axes are not enough. A ticket can sit in a Review column with no review
having happened, and nothing in the board can tell you that. So a ticket here
has three:

| Axis | Answers | Who owns it |
|---|---|---|
| `status` | whose move it is | triage |
| `stage` | how far along it is — the board columns | whoever is doing the work |
| `gates` | **is it fit to move on** | whoever performs the check |

**Only gates can refuse a move.** A gate at `pending` or `fail` blocks entry to
the terminal stage with a 422 naming the gate. Everything else is advisory.

## Quick start

```bash
# 1. Build the frontend first — the Go binary embeds it, and the build
#    fails with "pattern all:frontend/out: no matching files found" if you skip this.
cd frontend && npm ci && npm run build && cd ..

# 2. Build and run, pointing at a board directory.
CGO_ENABLED=0 go build -o tracker .
./tracker --workspaces "mine=/path/to/board" --listen 127.0.0.1:8787
```

Open `http://127.0.0.1:8787`. A board directory starts empty; the server
creates what it needs.

## Windows

The server builds and runs on Windows the same way, in PowerShell syntax:

```powershell
cd frontend; npm ci; npm run build; cd ..
$env:CGO_ENABLED = "0"; go build -o tracker.exe .
.\tracker.exe --workspaces "mine=C:\path\to\board" --addr 127.0.0.1:8787
```

**Sharing a board between Linux and Windows.** Give the board's git repository a
`.gitattributes` with `* text=auto eol=lf`. Without it Git for Windows checks the
files out with CRLF: the tracker reads them correctly and writes LF back, so every
write shows up as a line-ending change. Attachment names that Windows cannot hold
are refused at upload on every platform, so a board written on Linux always checks
out on Windows.

## The shape of a board

```
<board>/.scratch/
├── <feature-slug>/
│   ├── spec.md              # the feature; `state: proposed` and no issues/ means nobody committed to it
│   ├── issues/NN-slug.md    # tickets: YAML frontmatter + Markdown body
│   └── reviews/NN.json      # code-review findings, if you use them
├── .releases/<product>@<version>.md
├── columns.json             # absent means the default column set
└── products.json            # product lines
```

The on-disk format is specified once, in
[`docs/agents/issue-tracker.md`](docs/agents/issue-tracker.md). Read that before
writing a board by hand or from a script.

## Rules the code depends on

These are not style preferences. Each one is load-bearing, and breaking it
makes something fail quietly rather than loudly.

**Absence must never read as a deliberate value.** No `gates:` means n/a, not
"ungated and approved". No `columns.json` means the default set, not none. A
nil `Pushed` on a release means *unrecorded*, not "failed". When you add a
field, decide what its absence means and write it down.

**There are two stage-write paths.** The drawer dropdown goes through
`Store.Update`; drag-and-drop goes through `Store.Reorder -> setStageRank` and
does **not**. Any rule about moving a ticket must be enforced in both, or the
board's main gesture is a way around it.

**"Terminal" has one definition** — `Store.isTerminalStage`. The gate check and
the completion-date stamp both derive from it. They used to have separate
copies, and a `columns.json` missing `terminal: true` switched the gate off
while still stamping a completion date.

**Comments are single lines** beginning `- `. The parser keeps only those, and a
later body edit round-trips through `bodyWithoutComments`/`joinBody`, which makes
a dropped continuation line permanent. Anything writing a comment must flatten
newlines.

**Frontmatter must round-trip byte-identically.** The parser is hand-written and
has been wrong twice. Serialize in canonical order rather than trusting the
caller, and never let a new field alter files that do not use it.

**Enforcement is server-side.** A check that lives only in the frontend is not a
check — the API is reachable directly.

## Tests

```bash
go test ./...                              # Go
cd frontend && node --test lib/            # frontend
AUDIT_ROOT=/path/to/board go test ./internal/store/ -run Audit -count=1 -v
```

The audit reads a whole board and reports any value that would be lost on a
round trip. **`-count=1` is required** or you will read a cached result.

## Status

Extracted from a tracker that has been in daily use on a real backlog. The
history starts here; the integrations that were specific to that deployment —
an external issue-portal sync, an intranet mirror deployment script — were left
behind deliberately.

## Licence

[MIT](LICENSE) — Copyright (c) 2026 Cipher Kuo.

Use it, change it, ship it in something commercial. The one condition is that
**the copyright notice and the licence text travel with every copy or
substantial portion**, including in a fork or a derived work.
