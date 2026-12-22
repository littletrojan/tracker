# tracker

A file-backed issue tracker that an agent and a person can both read, with a
third axis — **gates** — that can refuse to let a ticket move.

**There is no database.** Every ticket, feature, release and column set is a
Markdown or JSON file in a directory you point the server at. That is the whole
design: your board diffs, reviews and backs up like source, and any tool that can
read a file can read your board.

**On a workstation there is no login either.** Served to an intranet, it signs
people in from an account file of its own — see
[Serving a board on an intranet](#serving-a-board-on-an-intranet).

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
./tracker --workspaces "mine=/path/to/board" --addr 127.0.0.1:8787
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

## Serving a board on an intranet

On a workstation the board needs no login: it listens on `127.0.0.1`, and the
person at the keyboard is the author of everything it writes (`-user name`, or
the OS account). To serve one board to several people, turn sign-in on.

```bash
# 1. Accounts live in one file OUTSIDE every board. Each `add` prints a
#    one-time password; the person chooses their own at first sign-in.
./tracker users add cipher -display "Cipher" -users /srv/tracker/users.json
./tracker users add rebecca -role viewer   -users /srv/tracker/users.json

# 2. Serve over HTTPS on the network address.
./tracker --workspaces "rebake=/srv/boards/rebake" --addr 0.0.0.0:8443 \
  --users /srv/tracker/users.json \
  --tls-cert /srv/tracker/cert.pem --tls-key /srv/tracker/key.pem \
  --allow-host tracker.lan
```

**What sign-in does.** Every `/api` request except health, config, sign-in and
sign-out needs an identity: a session cookie for a person, or a bearer token for
a script or agent. The identity is the author of what the request writes; a
`who` or `by` in a request body is ignored. An `editor` can change the board, a
`viewer` can read it and change only their own password. Five wrong passwords
lock the name and the address for a minute, doubling to 16 minutes.

**Managing accounts.** On the server, with `tracker users`:

| command | does |
|---|---|
| `add <name> [-role viewer] [-display "Name"]` | adds an account, prints a one-time password |
| `list` | lists accounts, roles, tokens and state |
| `reset <name>` | prints a new one-time password and signs them out everywhere |
| `token <name> [-label text]` | prints a new API token (shown once): `Authorization: Bearer <token>` |
| `revoke-tokens <name>` | deletes all of an account's tokens |
| `disable` / `enable <name>` | refuses sign-in and signs them out / undoes it |
| `remove <name>` | deletes the account |

The server re-reads the file when it changes, so these take effect on the next
request without a restart. Sessions are kept in memory: a restart signs
everyone out.

**Keep the account file and the activity log out of every board.** A board is a
git repository people clone and push; the account file holds password hashes and
the log names people and addresses. Make the directory readable only by the
account that runs the server (on Windows, set the folder's ACL).

**HTTPS is required on a network address.** Without `-tls-cert`/`-tls-key` the
server refuses to start sign-in on anything but loopback, because the password
would cross the network readable. `-allow-plain-http` overrides that if you
accept it. For a certificate, use your intranet's CA, or create one with
`mkcert` and install its root on each client; a self-signed certificate works
but every browser will warn. Serve TLS from the tracker itself rather than
behind a reverse proxy: the review endpoint trusts the TCP peer address
(`isLoopback`), and a proxy on the same machine would make every caller look
local.

**Accounting.** With `-users`, sign-ins, refused sign-ins, sign-outs, password
changes and every write request are appended as JSON lines to `activity.log`
beside the account file (`-activity-log` to move it). Reads are not logged.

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

**The author is the server's to decide.** With sign-in it is the signed-in
account; without it, the request's own `who` or else the operator. Never a
hard-coded name: the board once signed every comment with one, which attributed
the whole board to one person.

## Tests

```bash
go test ./...                              # Go
cd frontend && npm test                    # frontend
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
