# CLAUDE.md

Project instructions for Claude Code working in this repository.

**Read [`AGENTS.md`](AGENTS.md) — it is the operating manual**, and everything in
it applies here. This file adds only what is specific to running Claude Code
against this codebase.

## Before you change anything

Build the frontend first, or the Go build fails in a way that looks like a code
error and is not:

```bash
cd frontend && npm ci && npm run build && cd ..
CGO_ENABLED=0 go build -o tracker .
```

## Scope discipline

**`internal/store` is the only place that touches disk.** If a change needs new
on-disk state, it belongs there and it needs an entry in
`docs/agents/issue-tracker.md`, which is the single specification of the format.
Two descriptions of the format is how they drift.

**The frontend may not enforce anything.** It may hide a control, but the server
decides. The API is reachable directly and people point tools at it.

## When you finish a change

Run all three, and report what actually happened rather than what you expected:

```bash
go test ./... && go vet ./...
cd frontend && node --test lib/
AUDIT_ROOT=/path/to/board go test ./internal/store/ -run Audit -count=1
```

If a test fails, say so with the output. A change is not done because the code
compiles.

## Do not invent board state

This tracker's whole value is that its records are true. Do not set a gate, a
support-matrix row, or any other verification marker for a check that was not
performed. If you need to demonstrate behaviour, do it in a scratch board and
clear it afterwards.
