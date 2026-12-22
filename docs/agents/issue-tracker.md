# Issue tracker: Local Markdown (customized for the tracker app)

Issues and specs for this repo live as markdown files under `.scratch/`. This repo is
**also the app that renders these files as a board**, so the format below is a hard
contract the Go backend parses — not just a loose convention.

## Layout

- One feature per directory: `.scratch/<feature-slug>/`
- The spec (PRD) is `.scratch/<feature-slug>/spec.md`
- One file per ticket: `.scratch/<feature-slug>/issues/<NN>-<slug>.md`, numbered from `01`
  in dependency order (blockers first) — never a single combined tickets file.

A directory counts as a feature if it has **either** an `issues/` dir or a `spec.md`. A
*proposed* feature is a `spec.md` with **no `issues/` dir at all** — that absence is precisely
what marks it as an idea nobody has committed to building yet.

## Feature lifecycle (spec.md frontmatter)

The ticket stages answer "how far along is this?" — they cannot answer "should we build this
at all?", because every ticket that exists is already committed work, and because deciding
*yes* turns one idea into *N* tickets (a card can never multiply as it crosses a column). So
the decision axis lives one level up, on the feature:

```markdown
---
state: proposed          # proposed | accepted | active | shipped | declined
status: needs-triage     # same five triage roles as a ticket
created: 2026-07-31
updated: 2026-07-31
---

# logserver high availability

logserver is a single point of failure in the whole workflow.

## Decision
_Whatever analysis settled it — SWOT, a cost sketch, a spike. Record it here
before moving the card to Accepted or Declined._

## Comments
- 2026-07-31 alice: proposed
```

- **`proposed`** — an idea on the board. No tickets, no commitment.
- **`accepted`** — decided yes; the next step is splitting it into tickets.
- **`active`** — has tickets in flight. **Written for you** the moment the feature's first
  ticket is created; you never set it by hand.
- **`shipped`** — all tickets done and verified. A deliberate move, not automatic.
- **`declined`** — decided no. The spec is **kept**, not deleted, so in six months the
  reasoning is still there.

The title is **not** a frontmatter field — it stays derived from the body's first `# ` heading,
so there is only one place to edit it. Frontmatter is optional: a legacy `spec.md` with no
fences parses fine and resolves to `active` if it has tickets, `proposed` if it does not.

Concurrency works exactly as it does for tickets: `spec.md`'s sha256 is its `version`, and a
stale write gets `409 Conflict`.

## Ticket file format (the parse contract)

Each ticket file is **YAML frontmatter + a markdown body**. The frontmatter carries every
machine-read field; the body carries the prose and the coworking trace.

```markdown
---
id: 01
title: Set up the Go module + static file server
status: ready-for-agent      # triage axis — one of the five roles below
stage: todo                  # progress axis — a live column id (see CLAUDE.md: columns are
                             #   per-workspace/user-editable; default set todo|doing|review|done)
priority: medium             # low | medium | high
tags: [infra]
blocked_by: []               # list of ticket ids, e.g. [01, 02]; [] = can start now
created: 2026-07-28
updated: 2026-07-28
completed: 2026-08-19         # optional — stamped when the ticket enters the terminal (done) stage
releases: [agent-3.x@3.2.0.5] # optional — product@version keys this ticket ships in (see CLAUDE.md)
gates: [code-review:pass:human:2026-10-23, security-test:pending]  # optional — see "The gate dimension"
---

## What to build
End-to-end behaviour this ticket makes work, from the user's perspective.

## Acceptance
- [ ] criterion one
- [ ] criterion two

## Comments
- 2026-07-28 claude: created ticket
```

### Two status axes (deliberate)

- **`status`** — the *triage / routing* axis. One of the five canonical roles (see
  `triage-labels.md`): `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`,
  `wontfix`. Owned by the triage flow / the human. Answers **"who should act, is it ready?"**
- **`stage`** — the *progress* axis: `todo`, `doing`, `review`, `done`. Owned by the app / whoever
  is doing the work. Answers **"how far along is it?"** These are the board's columns. **`review`** =
  the work is finished and evidence given, waiting for a human check — the coworking verify handoff.
  Protocol: when Claude finishes a ticket it moves `doing → review` AND flips `status → ready-for-human`
  ("→ You"); the human verifies → `done` (or bounces it back to `doing` with a comment).

Keeping them separate means moving a ticket into `doing` never erases whether it was routed to
the agent or the human.

A feature carries the **same `status` axis** as a ticket, which is how the coworking handoff
works during the decision phase: `status: ready-for-agent` + a comment on a `proposed` spec
means "help me think this through"; Claude writes its analysis into the `## Decision` section
and flips `status: ready-for-human`. The human then moves the card to `accepted` or `declined`.

### The gate dimension (added 2026-10-23)

`status` and `stage` answer *whose move* and *how far along*. Neither answers **"is this fit to
move on?"** — a ticket can sit in Review with no review having happened. Gates are that third
axis.

```
gates: [code-review:pass:human:2026-10-23, security-test:pending]
```

Each entry is `name:state`, optionally `name:state:by` or `name:state:by:date`. The five gate
names are `sec-requirements`, `threat-model`, `code-review`, `security-test`,
`dependency-check`. `by` is `human`, `agent` or `tool`.

**ABSENCE IS `n/a`.** A gate at rest is never written, and clearing the last gate removes the
key entirely. So a ticket with no `gates:` line has no gates, is blocked by nothing, and is
byte-identical to what it was before this feature existed. That is what makes gates **opt-in
per ticket with no backfill** — the example board's 118 tickets were untouched.

**A gate at `pending` or `fail` blocks the terminal stage.** The refusal is enforced in the
store, returns **422** (not 409 — the file did not change, the move was refused on policy), and
names the offending gate. It runs *before* the completion date is stamped, so a refused move
never leaves a `completed:` behind.

**States** are `n/a | pending | pass | fail`. Setting a gate to `n/a` is how it is cleared.

**Reading is liberal, writing is strict.** An unrecognised gate name survives a read — dropping
it would make the loss permanent on the next write — but the API refuses to write one.

**Gates serialize in canonical order**, whatever order they are set in, so a write never churns
the file.

**Setting a gate.** By hand in the ticket drawer, or by an automated reviewer through
`POST /api/features/{slug}/tickets/{id}/review`, which sets the `code-review` gate and attaches
findings as one comment in a single write. That endpoint is **loopback-only** and the read-only
mirror refuses it outright.

**Querying.** `gate:code-review:fail`, `gate:fail` (any failing gate), `gate:*-test:pass`,
`-gate:code-review:pass`, `is:gated`, `is:ungated` — combinable with `status:` and `tag:`.

**Do not fabricate a verdict.** A `pass` nobody performed is a false record on a board that ops
and CI/CD read. If you set a gate, say in a comment what you actually checked.

### The support matrix (added 2026-11-11)

Each RELEASE can record what it **claims** to support and, per claim, what was actually
**verified**. It lives in a sidecar beside the release record, never in front matter:

```
.scratch/.releases/<product>@<version>.support.json
```

```json
{
  "product": "agent-3.x",
  "version": "3.3.0.6",
  "rows": [
    {
      "dimension": "systemd",
      "claim": ">= 219",
      "note": "EL7 / Amazon Linux 2 floor.",
      "verified": [
        { "date": "2026-11-11", "path": "collector",
          "target": "CentOS 7.9, systemd 219",
          "evidence": "example #144; verification/results/3306-2026-11-11 t1-t4" }
      ]
    }
  ]
}
```

**`dimension`** is `arch | cpu | kernel | kernel-config | systemd | glibc | toolchain | distro`. **`path`** is
`ebpf | collector | n/a` — the two sensor paths are different code, so a check on one says
nothing about the other. **`result`** is `pass | broken`; a `broken` entry needs a `ticket` or
`evidence`. Rows are stored in dimension order — architecture first, because it decides
everything below it — so two releases line up when read side by side.

**`arch` and `cpu` are two dimensions, not one** (added 2026-11-14, F16). They fail differently
and they are verified differently:

| | `arch` | `cpu` |
|---|---|---|
| asks | which instruction-set **family** the binaries are built for | which **extensions** within it the code needs at minimum |
| claim | `x86_64` | `x86-64 baseline (v1); AVX / AES-NI only behind runtime CPU detection` |
| how it breaks | the binary does not load — `Exec format error` | it loads, then dies with SIGILL on an older CPU, often on a path nobody exercises |
| verified by | installing and running on that architecture | running on a CPU with only the claimed baseline, real or `qemu -cpu qemu64` |

The second is the subtle one, and it is the glibc-floor trap again: a build host's `-march`, or
one library compiled for a newer level, raises what a customer needs and nobody writes it down.

**Reading the binary is a `claimed` row, not a `verified` one.** `file`, `go version -m` and
`objdump` tell you what was built; only running it on the hardware tells you it works. And an
absent `arch` row means **architecture not recorded** — never "every architecture", and never
"x86_64, obviously".

**`kernel` and `kernel-config` are two dimensions, not one** (added 2026-11-16). The version
says what a kernel *can* do; the build options say what the distro *chose to build in*. A 6.x
kernel with `CONFIG_KPROBES` off passes "kernel >= 5.15" and still cannot attach a kprobe.

| | `kernel` | `kernel-config` |
|---|---|---|
| asks | which kernel version / BTF the sensor is selected on | which `CONFIG_*` options the sensor's hooks need |
| claim | `>= 5.15 with BTF` | `CONFIG_KPROBES, CONFIG_KPROBE_EVENTS, CONFIG_BPF_EVENTS, CONFIG_DEBUG_INFO_BTF = y` |
| how it breaks | sensor not selected, or the verifier refuses it | it loads, then a hook does not attach — silently, if nobody logs it |
| verified by | running on that kernel | attaching the hooks on that distro's kernel |

**Reading a distro's published config is `claimed`, not `verified`** — exactly as reading a
binary is for `arch`/`cpu`. A config says an option is built in; it cannot say the hooked
function exists, is not inlined, or that lockdown allows kprobes. Name the distros read in the
note, and leave out the ones nobody read: an unread distro is **not recorded**, never "fine".

**A row's STATE is computed by the server** and arrives in the API response as `state`:

| state | means |
|---|---|
| `verified` | checked on THIS release |
| `carried` | checked only on an earlier release — stale, shown as a warning |
| `claimed` | claimed, nobody tested it |
| `broken` | a check found it does not hold |

`broken` beats `verified` beats `carried` beats `claimed`: a row with one pass and one known
failure is not a passing row. **Never compute this in a client.** The read-only mirror serves
the same JSON, and a second implementation of "is this stale" would drift from the first.

**Three things that will bite you:**

**1. An absent sidecar means "no matrix recorded", NOT "nothing supported".** Same invariant as
an absent `gates:` or a nil `Release.Pushed`. A file that cannot be parsed reads the same way,
with the problem stated — a corrupt sidecar must never take the Product lines page down.

**2. An absent `result` means `pass`.** This is the one deliberate exception to the absence
rule, and it is defensible because the list is named `verified`: an entry means a check was
performed, so a check that FAILED is the exception and has to say so.

**3. Carrying a matrix forward marks every verification as carried.**
`POST /api/releases/support/carry-over?workspace=&product=&version=&from=<version>` copies the
claims verbatim and stamps each verification with the version it was actually run against, so it
reads as `carried` until someone re-runs it. **It refuses (409) to overwrite an existing
matrix** — silently replacing real verifications with borrowed ones would be the worst bug this
feature could have. Evidence already carried from an older version keeps THAT version; copying a
sidecar by hand to another version is detected on read and shown as carried too.

**API.** `GET`/`PUT /api/releases/support?workspace=&product=&version=`; the matrix also travels
on every row of `GET /api/releases`. A PUT replaces the whole file; a PUT with no rows clears it.
An unknown release is **404**, while a known release with no matrix is **200 with
`recorded: false`** — those are different answers and conflating them makes a typo read as an
untested release.

**Do not write a verification nobody performed.** Same rule as a gate verdict: this record is
read by ops deciding whether a customer can run the product, and a matrix that inflates once is
worth nothing afterwards.

### Priority, phases and rank — three fields, three different jobs (added 2026-11-13)

They get confused constantly, so here is the division. Getting it wrong puts the plan's order
in a field that cannot express it.

| field | lives on | answers | who writes it |
|---|---|---|---|
| `priority` | a ticket | **how bad** it is if nobody fixes it (severity) | triage |
| `phases:` | a RELEASE | **what order** the work is done in | whoever plans the release |
| `rank` | a ticket | where the card sits in its board column | drag-and-drop |

**`priority` is severity, not schedule.** `low | medium | high`, and `critical` where the three
under-state it. The example board reads all four.

A high-severity ticket can legitimately be done last. On `build-box@2026.11`, #170 ("certificate
verification is disabled on outbound calls") is `high` and sits in **P3**, behind `medium`
tickets in P1 — correctness first, then size, then hardening. Anyone sorting that release by
priority gets the plan exactly backwards, which is why phases exist.

**Don't write `rank: <id>` when you file a ticket.** Agents have been doing this, and it is why
rank carries no meaning a release can use: it is the manual drag order *within one board column*,
shared by every release. Omit it unless you are ordering something on purpose.

#### Release `status:` — `planned | released | retired | closed`

**`planned`** is an open plan and sorts at the top. **`released`** shipped.

**`retired`** (added 2026-11-16) is a version number that was reserved and will never ship,
usually because a different binary already reported it somewhere (dev portal, ES), so reusing it
would make one version name two builds. First use: `sensor-3.x@3.3.0.4`.

A retired release sorts with the shipped history, **never counts as released** (support matrix,
findings import, Phase 4 all test for `released` only), and should hold no tickets: its page
exists to explain the gap in the numbering.

**`closed`** (added 2026-11-16) is a release that **ended without delivering anything**: every
ticket in it was resolved by a decision — a column with a `resolution`, e.g. Risk accepted — and
none was delivered. First use: `rules@2026.11` (the planned changes were declined).

The server accepts `closed` **only when that is true right now**: at least one ticket, `done` = 0,
and every ticket resolved. Anything delivered makes it a `released` release; anything open makes it
still `planned`. It cannot be set at create time (a new release has no scope). Like `retired`, it
sorts with history and never counts as released.

**On a `kind: cases` line, `closed` means something different** (added 2026-11-19, F21). A cases
line ships nothing, so "nothing was delivered" is not a test it can pass — its cases finish in the
terminal column. There, `closed` means **the period is over: every case in it is finished**,
whether it was handled (`done`) or dismissed by a decision (`resolved`):

```
software line   Total > 0  &&  Done == 0  &&  resolved == Total
cases line      Total > 0  &&  Done + resolved == Total
```

Both keep the two tests that mean the same thing either way: never close a period with nothing in
it, and never close one with work still open. That second test is why this reads the real state
rather than trusting the line's kind — `support@2026.11` is refused while two of its three cases
sit in `todo`.

Without it a support month could never be closed at all, and `planned` — a plan, for a month
already past — was the only status it could hold. First use: `support@2026.09`.

| status | means |
|---|---|
| `released` | something was delivered |
| `retired` | the version number was abandoned; no tickets |
| `closed` | software line: the scope was resolved by decisions, nothing delivered. Cases line: the period is over, every case finished |

#### `phases:` — the only multi-line key in the release format

```yaml
---
product: build-box
version: 2026.11
status: planned
date: 2026-11-13
phases:
  - name: P1 correctness
    tickets: [165, 164, 166, 167, 168]
  - name: P2 size
    tickets: [169]
  - name: P3 security
    tickets: [170, 171]
---
```

It is written **last** in the front matter, and the reader consumes the block until a line that
is not one of its own. `- P1 correctness` without `name:` is accepted, and `#165` is normalised
to `165`.

**Both orders are the data:** the order of the phases, and the order inside each phase. Nothing
re-sorts them — the API returns them as written, and the page renders them as returned.

**Three rules, because each one is a way to get this wrong:**

**Absence is not an order.** No `phases:` key means the release records no plan, and it renders
grouped by feature exactly as before. It never means "one empty phase".

**Scope stays in `releases:`.** A phase ORDERS the scope; it never defines it. A phase naming a
ticket whose own `releases:` does not include this release is shown as **not in scope** and
counted towards nothing. Phases cannot add a ticket to a release — edit the ticket's field.

**An in-scope ticket no phase lists appears under "unphased".** The moment a release gains a
plan, anything missing from the plan has to become *more* visible, not disappear.

**A phase names a bare id, which is ambiguous across a workspace** (five features here each hold
a `#01`), so an id is resolved only against that release's own scope. An unresolvable one is
shown flagged and without a title rather than guessed at.

**API.** `GET /api/releases` returns `phases` per release (with `done`/`total` per phase) and
`priority`, `status` and `gates` on every ticket row. `PATCH /api/releases` takes
`phasesPatch: [{name, tickets}]`; `[]` removes the plan, and omitting the key leaves it alone.
Validation is server-side: one ticket cannot be in two phases, a phase cannot be unnamed, and a
rejected plan does not touch the stored one.

**Audit.** `AUDIT_ROOT=<a .scratch tree> go test ./internal/store/ -run Audit -v -count=1` now
also round-trips every release file and reports phase/scope disagreements per release.

### Code-review findings and their state (added 2026-11-14)

A review used to reach a human as three things: the `code-review` gate, a one-line comment and a
markdown attachment. That is enough to see **a** verdict and not enough to follow the work —
nothing recorded whether a finding was fixed, accepted as a known limit, or judged wrong.

Findings now live in a **sidecar beside the ticket**:

```
.scratch/<feature>/reviews/<ticket-id>.json
```

```json
{
  "schema": "tracker/review-findings/1",
  "ticket": "01",
  "reviews": [
    { "sha": "ebd40fc…", "verdict": "fail", "by": "agent", "at": "2026-11-13", "findings": 3 }
  ],
  "findings": [
    {
      "id": "ebd40fc-db63ff65",
      "sha": "ebd40fc…",
      "severity": "high",
      "confidence": 0.9,
      "file": "internal/store/releases.go",
      "line": 665,
      "issue": "…",
      "suggestion": "…",
      "raised": "2026-11-13",
      "state": "fixed",
      "resolution": { "sha": "039f3a2…", "by": "claude", "at": "2026-11-14" }
    }
  ]
}
```

**Why in the workspace and not in `commit-review/var`.** The reviewer's own record per commit is
machine-scoped: not backed up with the board, not pushed to the mirror, and different on every
machine that reviews the same repo. A human decision ("accepted as a PoC limit") is a record of
the work, like a comment, so it belongs where the board's backup, git and the mirror already
carry it.

**The four states.** `open` · `fixed` · `accepted` · `false-positive`. Only a human sets anything
but `open`; the reviewer's loopback-only endpoint can raise a finding and has no route to a state.

| to record | you must supply | refused with |
|---|---|---|
| `fixed` | the commit that fixed it | **422** |
| `accepted` | a reason **and** a name | **422** |
| `false-positive` | a reason **and** a name | **422** |
| back to `open` | nothing — it clears the resolution | — |

Enforced in the store, not the page: the API is reachable directly, and a resolved finding with
no trace of why is indistinguishable from one nobody looked at. `accepted` and `false-positive`
also leave a one-line comment on the ticket, so a decision to live with a finding is visible
where people read. A malformed request (an undefined state, a non-sha) is a **400**; a well-formed
one that policy declines is the **422**.

**Finding identity is `sha + file + line + hash(issue)`.** Re-posting the same commit replaces
that commit's findings instead of doubling them, and carries any decision across — so
`commit-review-ctl retry` is safe. The same issue reported again on a LATER commit is a new row that
points at the earlier one (`priorId`), never a silent merge: two rows with a link is honest, one
row is a guess.

**Absence means no findings recorded.** Never "reviewed and clean", never "fixed". That is why
the reviews list is stored as well as the findings: a ticket nobody reviewed and a ticket whose
findings are all resolved must not look alike.

#### The gate is DERIVED from the findings

**The bug this closes.** example #158: the review of `b59fc8a` failed with 6 findings; hours
later a passing review of the one-function follow-up `1ad8be7` **overwrote the gate**. The ticket
read PASS with all six findings still open.

**The rule.** `code-review` is `fail` while any **blocking** finding is `open` — today's
definition, a critical/major finding the reviewer was confident about (`severity` critical or
high, `confidence >= 0.8`; the poster maps the reviewer's `high` to 0.9). It is `pass` once every
blocking finding is `fixed`, `accepted` or `false-positive`.

**A failing verdict is only answered by evidence.** A review that said `fail` while recording no
blocking finding — a human verdict, a tool with a different rule — is **not** argued away into a
pass by the absence of findings. It stands until a later review of the same commit replaces it.

**A ticket with no reviews is not touched at all**, not even to add a gate. Absence is not a
verdict.

**And it cannot be hand-set against the findings** (added 2026-11-14, F14-01). Once a ticket has
reviews, a `PATCH .../tickets/{id}` carrying a `code-review` gate that contradicts the derived
value is refused with **422**, naming the ticket's review page; setting it to the value it already
derives is a no-op, and the other four gates are unaffected. The drawer shows it as a state marked
`derived` rather than a dropdown — but the drawer is not the check. The store is, because the API
is reachable directly and **the stored gate is what blocks Done**: a hand-set `pass` would
otherwise close a ticket with a blocking finding open, and the next review would rewrite it
afterwards. The way to change it is to resolve a finding, where a reason and a name are required
and the audit checks them.

#### API

| | |
|---|---|
| `GET /api/review-findings?workspace=…` | every recorded finding on the board, joined to its ticket (title, stage, `releases:`) |
| `GET /api/features/{slug}/tickets/{id}/findings` | one ticket's reviews and findings, plus `gateStored` and `gateDerived` side by side |
| `POST /api/features/{slug}/tickets/{id}/findings/{fid}/state` | record a decision: `{state, sha?, reason?, by?}` |

The state endpoint is **not** loopback-only — it is a human editing their own board from a
browser, like every other write here — and a mirror refuses it with 403 like every other write.

#### Importing what the reviewer already recorded

```bash
tracker -workspaces "tracker=$HOME/experiments/tracker" -import-reviews auto          # reports
tracker -workspaces "tracker=$HOME/experiments/tracker" -import-reviews auto -apply   # writes
tracker -workspaces "tracker=$HOME/experiments/tracker" -gate-report                  # stored vs derived
tracker -workspaces "tracker=$HOME/experiments/tracker" -gate-report -apply
```

Both runs **report by default and write only with `-apply`**: one adds files to the workspace, the
other changes what a gate says on tickets people are already looking at. The import is idempotent,
processes records oldest-first, and **refuses to guess** which feature a bare `#06` belongs to —
five features here each hold one, so those records are listed as problems instead.

**Work that already shipped is flagged, and its gate write is held.** A ticket counts as shipped
when it ships in a release whose record says `status: released`, when it sits in a terminal stage,
or when it carries a `completed:` date. Importing history onto such a ticket still records the
findings as `open` — absence of a fix record is not a fix, and inferring one from "the ticket
looks finished" is the fabrication the gate rules forbid — but the import names those tickets,
`-gate-report` marks the row **HELD**, and `-apply` skips it. `-include-shipped` applies them once
a human has looked. The Findings view marks the same rows `shipped`.

This exists because of example **#48**: its blocking finding (`systemctl show --value`,
systemd 230+) was the defect that became #114 and was fixed in `15b5b83`, shipped in agent
3.3.0.4. The imported record knew nothing about the fix, so a six-week-old fix read as open and
failed the gate on code customers were already running.

#### The page

**Code review**, next to Product lines. **Live** follows the worker (polled; it reads the machine's
status file, so a mirror says it is not available there). **Findings** is one row per finding
across the board, filterable by state, severity and release, grouped by ticket. **Per ticket**
shows every commit reviewed and both gates, so a disagreement is visible rather than theoretical.
Bounds, layers and prompts stay in **Settings → Code review**, read-only.

**Audit.** `AUDIT_ROOT=<a .scratch tree> go test ./internal/store/ -run Audit -v -count=1` also
round-trips every sidecar and reports any finding whose state is not one of the four, or whose
resolution is missing the field that state requires.

### Attachments, and which ones render (added 2026-11-30)

A ticket can carry files at `.scratch/<slug>/attachments/<ticket-id>/<name>`. They are **side
data**: deliberately not part of a ticket's content hash, so adding one never invalidates an
in-flight edit. **An upload never replaces a file of the same name** (since 2026-12-01, F26-04):
`POST …/attachments` answers **409** and leaves the existing file untouched. Only the board's own
writers replace (`SaveAttachment`: the code-review report for a re-reviewed commit). the external sync
never relied on replacing: it lists what is there and uploads only missing names.

**Three ways to read one**, all on the same route:

| request | response |
|---|---|
| `GET …/attachments/{name}` | a download — `Content-Disposition: attachment` |
| `…?inline=1` | rendered in the page, **only if the bytes allow it** |
| `…?thumb=1` | a 320px-long-edge copy, re-encoded by the server; `415` when it cannot be made |

**The bytes decide, never the name.** An attachment here can arrive from a LINE user by way of
the chat relay, possibly forwarded from a customer, so `shot-2.jpg` holding `<svg onload=…>` is a thing
that happens. Only JPEG, PNG, GIF and WebP — recognised by magic number, in
`internal/preview` — are served inline. **SVG and HTML never are**, whatever the extension says,
because they would execute in the board's own origin and the board has no authentication.
`X-Content-Type-Options: nosniff` goes on every attachment response.

`?inline=1` on anything else is not an error: it **falls back to the download**, which is the
behaviour that was there before.

**The list carries the verdict**, so the drawer never has to fetch a file to find out what it is:

| field | set when | absent means |
|---|---|---|
| `kind: "image"` | the bytes sniff as one of the four | not an image this board renders |
| `mime` | alongside `kind` | — |
| `thumb: true` | that format can be downscaled here | no tile (a **WebP** is an image with no thumbnail: there is no stdlib decoder and this repo has no dependencies) |
| `width` / `height` | the header parsed | size not known — never "zero" |

**Where it shows** (per *"A new field must say where it shows"*): the **drawer only**. Images
are tiles that open full size in a viewer above the drawer; text attachments (`.md`, `.txt`)
still expand in place; everything else is a row with a download link. Not the card, not the task
queue, not the release page.

**Thumbnails exist so a drawer stays cheap**, and are generated, never stored: a ticket with four
screenshots would otherwise pull four full-size files to draw a list. A tile is 1–30 kB against
an original that is routinely 150 kB. The thumbnailer reads the image **header first** and
refuses anything past a 30 Mpx budget rather than decoding it — a 40-byte PNG header can declare
30000×30000 and ask for 3.6 GB.

**Uploads** are `POST …/attachments`, multipart or a raw body with `?name=`, capped at 64 MiB. In
the GUI: an **Add image** button, or just **paste** a screenshot while a ticket is open — a paste
carrying anything other than image files is left alone. A pasted screenshot is named `shot-N`
from the list the drawer has; on a 409 (another tab got there first) it re-reads and tries the next
number. A file you picked keeps its name, and a 409 tells you to rename it: names are cited in
ticket bodies, so the board never renames silently. The read-only mirror refuses every upload
by method, before routing, and hides the control.

**A name must hold on every filesystem** (since 2026-12-22). A board travels between Linux and
Windows by git, and Windows refuses names Linux accepts, so one such file stops the whole board
checking out there. An upload whose name contains `< > : " | ? *` or a control character, or
ends in a dot or a space, is refused with **400** and a message naming the character — on every
platform, and never repaired, for the same reason as the 409: names are cited. A `:` is the
dangerous one: NTFS reads `a:b` as a hidden stream on a file named `a`. A file already on a board
keeps working wherever its filesystem can hold it; asking for such a name on Windows answers 404,
not 500. **`rel_path` is slash-separated on every OS**, because a ticket body links to it from
any machine.

**The mirror carries attachments.** `push-mirror.sh` stages all of `.scratch/` and excludes only
key material, so customer screenshots reach 203.0.113.5 and render there. alice's decision,
2026-11-30, on the same reasoning as the fleet snapshot shipping with customer org names: it is
the dev team's own intranet view. Recorded here because it used to be true by accident.

**Nothing in the GUI turns a screenshot into text.** No OCR into the body, no transcription. Text
inside an image is something a person reads, not words the ticket is taken to have said.

### The performance record (added 2026-12-02, F28-01)

Each RELEASE can record what it **costs**, measured. It is the support matrix's twin — the
matrix says what a release *claims to support*, this says what it *costs to run* — and it lives
in a sidecar beside the release record, never in front matter:

```
.scratch/.releases/<product>@<version>.perf.json
```

```json
{
  "product": "sensor-3.x",
  "version": "3.3.0.3",
  "updated": "2026-12-02",
  "records": [
    {
      "measured": "2026-12-02",
      "baseline": "sensor-3.x@3.3.0.2",
      "build": "sensor 0d68f81",
      "host": "Ubuntu 20.04 box, kernel 5.15.0-139, 8 vCPU, VirtualBox",
      "method": "10 min idle + 10 min load (exec 100/s, file 100/s, connect 20/s); costrun/",
      "evidence": "example #180 attachment cost-run-2026-12-02-report.md",
      "limits": "file events not exercised (7-9 of ~60,000; example #225)",
      "by": "claude",
      "metrics": [
        { "name": "sensor_cpu_mean", "unit": "% of one core", "phase": "load",
          "value": 21.57, "baseline": 21.25 }
      ]
    }
  ]
}
```

**One record is one measurement run**; a release may hold several (a re-run, a client's host).

**`build` names the build, not the release.** It is free text and should carry the commit and/or
installer hash AND, where they differ, the version the binary reports for itself. An untagged dev
build of the sensor names itself `<major>.<git rev count>` (e.g. `1.0.301`) rather than the
release version, and a record that hides that cannot be checked against the binary later.

**`state`** is `measured | carried`; absent means `measured`. A `carried` record was copied from
an earlier release and NOT re-run, so it needs **`fromVersion`** — the version its evidence was
actually produced against, which never changes as it is carried onward.

**`series`** is `reference | field`; absent means `reference`. A `field` record was measured on a
client's host. It is shown, labelled, and **never joined to the reference series** — it answers
"is their machine slow, or is our release heavier", which only works while it stays apart.

**`value` is a number and has no default.** A metric with no value is refused rather than stored
as 0, because every metric here is one where zero is a meaningful and reassuring reading.

**Metrics are keyed by `name` AND `phase`.** `sensor_cpu_mean` is 1.09 idle and 21.57 under load
in the same run; keying on the name alone let a trend plot one of them silently.

#### The rules, enforced server-side

**Absence is "not recorded."** No sidecar means nothing was measured. Never "no cost", never
"fine" — the same invariant as `gates:`, `columns.json` and `Release.Pushed`.

**A record needs its evidence.** `method`, `host`, `build` and `evidence` are required, and a
write without one is **422** naming the missing field (`ErrRefused`, not `ErrInvalid`): the
payload is well formed, the *record* is declined, exactly as marking a finding `fixed` with no
commit is.

**An absent release commit is not a build mismatch.** `buildState` has THREE values —
`match`, `differs`, `release-build-not-recorded`. A `planned` release carries no `commit:`, so
treating empty as "differs" would invent a mismatch for most of them.

**Carry-over refuses to overwrite.** Clear the target first and mean it; silently replacing a
real measurement with a borrowed one is the worst thing this format could do.

**`limits` travel with the number.** What a run did NOT cover is part of the record and is shown
next to the headline figure, not behind a click.

**Never record a measurement nobody made** — the same rule as a gate verdict and a support
verification.

#### The product line's reference

A product line in `products.json` may declare how it is measured:

```json
{ "id": "sensor-3.x", "label": "Linux Sensor 3.x",
  "perf": { "host": "Ubuntu 20.04 box, kernel 5.15.0-139, 8 vCPU",
            "method": "10 min idle + 10 min load; costrun/",
            "headline": ["sensor_cpu_mean", "threads_peak"] } }
```

**Absent means no reference declared**, which is NOT "nothing is comparable": a record's
`comparability` is then `unknown` rather than `not-comparable`, because we do not know what it
would differ from. With a reference declared, the **host** decides comparability; a differing
**method** is flagged (`methodDiffers`) rather than ejecting the record, since diffing prose
would turn a reworded sentence into a false "not comparable".

**`headline`** names the metrics that lead a one-line summary. Without it the page shows the date
and baseline only and says so — it will not pick metrics for you, because the pick would be
arbitrary and would change the day someone adds a metric.

#### Where it shows

**The Performance page** (top navigation, beside Product lines and Fleet): per product line, the
reference banner, how many releases have never been measured, a trend per metric, a side-by-side
comparison of any two releases, and every release with its records in full. Releases with no
record are listed there too — the gaps are part of the answer.

#### The API

```
GET  /api/perf?workspace=W&product=P                  one line's whole series, oldest version first
GET  /api/releases/perf?workspace=W&product=P&version=V
PUT  /api/releases/perf?...   { "records": [...] }    replaces wholesale; [] removes the sidecar
POST /api/releases/perf/carry-over?...&from=V         409 if the target already has a record
GET  /api/fleet/perf?workspace=W                      the field capture — see below
```

### Field performance — what a version costs on customers' endpoints (added 2026-12-16, F28-04)

**TL;DR.** A second, separate record of cost, read from every agent's heartbeat across the whole
fleet. The tracker only READS it. It is never joined to the reference series above.

**Why the two are kept apart.** A performance record is one run we made on a known host with a
stated method, and the series compares like with like. The field capture is thousands of machines
we do not control, each reporting a *lifetime average since its own process started*, under a
different customer's workload. There is deliberately no shared axis, no combined chart and no
delta between the two halves of the page.

**Where it lives.** `<ws>/.scratch/.fleet/perf.json`, with earlier captures in
`.fleet/perf-history/<YYYY-MM-DD>.json` — beside the fleet snapshot, dot-prefixed so the
feature-board scan skips it. Written by `example-project/scripts/fleet-snapshot.py perf`.
Schema `fleet-perf/1`. Aggregates only: the producer groups by (agent version, sensor version)
and runs the same `scrub_check` as the snapshot, so no hostname, IP, MAC or endpoint uuid is ever
in the file.

**Three kinds of nothing, and the page must tell them apart.**

| on disk | means | the page says |
|---|---|---|
| no `perf.json` | nobody has run a capture | "no field capture" — never "no cost" |
| `reported` 0 | no endpoint in the group sent the field | "not reported by this version" |
| `zero` == `reported` | every endpoint sent 0 | "not reported by this version" |
| `median` null | no non-zero value existed | never `0` |

The third row is the one that bites: agent 2.0.x, 3.1.0.18 and 3.2.0.4 report `agent_cpu` as 0 on
every endpoint they run on. That is not a free agent, it is an agent that does not report its
cost, and "0 % of one core" would be this page's most confident lie. `p99` is also null below 100
non-zero values, which is most groups. The classification is made once, in
`frontend/lib/fleetperf.js`, under test.

**Which groups belong to a line is DERIVED from the line's id** — `agent-3.x` is the agent major
3, `sensor-3.x` the sensor major 3 — and nothing else. No field was added to `products.json`,
which is the one board file with no version token and no undo. A line whose id does not match
that shape gets no groups and the page says so; a looser guess would attach customer machines to
the wrong line with nothing on the page showing that it had.

**Groups on no line are counted, never dropped.** Agent 2.x is ~1,700 of the 2,200 grouped
endpoints and has no product line at all — we do not own 2.x. Shown per line and nowhere else,
three quarters of the fleet would vanish from a page about the fleet.

**The caveats travel with the numbers**, beside the table and not behind a click — the same rule
`limits` follow on a performance record.

#### Where it shows

**The Performance page, in a "Field — production fleet" section per product line**, after the
reference series and before the per-release list, visibly apart from it.

**The page leads with a summary strip** — field endpoints, the biggest version group, how many
releases carry a lab measurement, and the capture's age — because a reader who stops after the
first screen should still have the answer. The lab half COLLAPSES to one line when it holds no
record, which on every line today is all of them; the run of never-measured releases collapses
the same way. Both still state their count whether or not anyone expands them: the gaps are the
data, and the strip says so in full.

**The four metrics are four small multiples**, one panel each, sharing one set of version rows,
dot at the median and a line out to the p90. Four panels and not one plot because sensor_rss runs
to 848 MB and agent_cpu to 0.13 %: one axis would draw every CPU row flat, and two axes on one
plot invent a correlation that is not in the data. Each panel carries its own maximum beside its
name, and the panel heads are a FIXED two lines — a head that wraps differently in one panel
slides its rows out of step with its neighbours, and a reader scanning one version across four
metrics then reads four different versions.

**A line is read against a benchmark: the same axis, the lowest major PRESENT IN
THE CAPTURE below it** — agent-3.x against agent 2.x. It is drawn as a hollow row
under the line's own versions, on each panel's own scale, and the note states the
comparison in numbers.

**The benchmark does not consult `products.json`, and that is the point.** The
first version did, so a comparison could only be drawn if somebody added a product
line for the version being compared against — and one was, labelled "Linux Agent
2.x (EOL — field benchmark)". A row on the Product lines page carrying no releases
and no tickets, existing only to parameterise a chart. alice caught it on
2026-12-16 and it was removed.

**The rule it leaves behind: a display feature must not need a row in
`products.json` to work.** That file is configuration with no version token and no
undo, on a board that is not a git repo — the worst place on the board to put a
chart's parameter. The capture already holds every agent version the fleet runs,
which is why the page can report endpoints that are on no product line; the
benchmark reads that.

**Agent axis only, deliberately.** On the sensor axis a "major" is not one scale:
`8.17.0` is collector, a third-party collector, while `3.3.0.1` and `1.0.0.0` are
our probe sensor. Taking the lowest major across them is meaningless, and probe 3.x
against probe 1.x is a like-for-like nobody has validated. sensor-3.x shows no
benchmark rather than a misleading one — absent, never zero.

**It is the benchmark major's BIGGEST version group, named on the page, never a
figure pooled across its groups.** A median is not something you can average, so a
"2.x median" summed over four groups would be a statistic nobody measured. 2.1.0.0
carries 848 of the 1,706 2.x endpoints and reports all four metrics, so it is a
figure a reader can check.

**Putting the benchmark on the panel's scale has a cost that is paid on purpose.**
2.x agent_cpu runs to a p90 of 2.27 against 0.13 across all of 3.x, so every 3.x
row is squeezed into the left twentieth of that panel. That squeeze IS the finding
— the agent rewrite is roughly fifteen times cheaper — and the alternative is
worse: a benchmark drawn beside the scale but not on it is a second axis in the
same panel. An all-zero benchmark metric stays "not reported" and never becomes a
0 baseline, which would make every figure on the line look infinitely worse than a
version that measures nothing. The benchmark does not take part in deciding what is
typical on the line, so it can never mark the line's own rows as outliers.

**A row whose p90 stands far above the rest of the line wears a ring, never a colour**, and the
note beneath names it with its org count. Relative to the line's own typical p90, not an absolute
ratio: p90/median >= 4 fires on 10 of 13 real rows, and a marker on almost everything marks
nothing. The ring is not a verdict — for CPU higher is worse, for throughput better, and this
page cannot know which it is looking at, the same reason a trend delta is coloured by direction
and not by judgement. Not the card, not the drawer, not the task queue, not
the Product lines page, and not the Fleet page — the Fleet page answers what customers *run*,
this answers what it *costs* them.

#### The API

```
GET  /api/fleet/perf?workspace=W     the latest capture, plus the dated history
```

Absent answers 200 with `{"present": false}`, like `/api/fleet` and `/api/fields`: "no capture"
is the normal state of a board nobody has run one on, and a 404 would report it as broken. A
corrupt `perf.json` IS a 400. A corrupt file in `perf-history/` is neither — it stays in
`historyDates` and is left out of `history`, so a trend is visibly short rather than quietly
wrong, and one bad dated file cannot take the page down.

### Sign-in and authorship (added 2026-12-22)

**Decided 2026-12-22 by the owner:** the board is deployed as an intranet server
for more than one person, so it signs people in. Sign-in is **off** unless the
server is started with `-users <file>`; a board without it behaves exactly as
before, and nothing below applies.

**The account file** is JSON, named by `-users`, and lives **outside every
workspace** (a board is committed; this holds password hashes):

```json
{ "accounts": [
  { "name": "cipher", "display": "Cipher", "role": "editor",
    "password": "pbkdf2-sha256$600000$<salt>$<key>", "created": "2026-12-22" },
  { "name": "claude", "role": "editor",
    "tokens": [{ "id": "1a2b3c4d", "label": "agent", "hash": "sha256:<hex>", "created": "2026-12-22" }],
    "created": "2026-12-22" }
] }
```

| key | absent means |
|---|---|
| `role` | **refused** — `editor` or `viewer` must be written; either default would be a guess about someone's access |
| `display` | the name is shown |
| `password` | no password sign-in (a token-only agent) |
| `mustChange` | false. Set by `tracker users add`/`reset`, whose passwords are generated: until changed, the API answers only the password change |
| `tokens` | none |
| `disabled` | false |
| `validAfter` | every session valid. A reset, disable or password change moves it forward, which ends every session issued before it |

Names are `^[a-z0-9][a-z0-9._-]{0,31}$`: lower case, so `Cipher` and `cipher`
cannot be two people, and no colon, because a name is the author on a comment line.

**API.** `POST /api/signin {name, password}` sets an HttpOnly, SameSite=Lax
cookie (Secure over TLS). `POST /api/signout`. `POST /api/account/password
{current, next}` (at least 10 characters) signs the account out everywhere else.
`GET /api/config` carries `auth: {enabled, user?}`. A script or agent sends
`Authorization: Bearer <token>` instead of a cookie.

| refusal | when |
|---|---|
| **401** | an `/api` request other than health, config, sign-in, sign-out without a valid session or token; a wrong name or password (the same words for both) |
| **403** | a viewer writing; anyone writing before changing a one-time password |
| **429** | sign-in for a name or address locked after five failures (1, 2, 4, 8, then 16 minutes); carries `Retry-After` |
| **503** | the account file cannot be read — sign-in fails closed |

**Authorship.** Every author the server writes — a comment's `who`, the first
comment on a new ticket or feature, a finding decision's `by` — comes from
`Handler.actor`: the signed-in account with sign-in (a body's `who`/`by` is
ignored), otherwise the body's value, otherwise the operator (`-user`, else the
OS account). The store refuses an empty author or one holding a colon or a line
break, rather than filling one in. **Gate `by` (`human`/`agent`/`tool`) is a
kind, not a person, and is unchanged.**

**The read-only mirror** still refuses every write to the workspace; signing in
and out and changing a password write only the account file, so a mirror with
`-users` allows them.

**Activity log.** JSON lines (`time`, `event`, `user`, `method`, `path`,
`status`, `remote`) for `signin`, `signin-refused`, `signout`, `password` and
every `write`. Reads are not logged. Default `activity.log` beside the account
file; `-activity-log` moves it, and also turns it on without sign-in.

**Where it shows:** the sign-in page (before the board loads), the account menu
in the header (name, role, change password, sign out). A viewer's page offers no
write controls. The finding-decision form drops its "who" box when signed in,
because the server would discard what was typed.

**The task queue is unchanged by sign-in.** Every section is still a field on
the ticket, printed next to its name; "Waiting on a person" is `status:
ready-for-human`, whoever is reading. Per-person queues need a field naming the
person on the ticket.

### Who may call the API from a browser (added 2026-12-01, F27-01)

**The board had no login (sign-in is optional since 2026-12-22, above), and until 2026-12-01 it also answered every origin with `Access-Control-Allow-Origin: *`.** So any web page open in a browser that could reach a board could read it and write to it, including posting a code-review verdict, because a browser on this PC is a loopback caller. Three server-side checks, in `internal/server/access.go`:

| check | rule | refusal |
|---|---|---|
| **Host** | an IP literal or `localhost` always; a DNS name only if given with `-allow-host` | 421 |
| **Origin on writes** | absent, the board's own origin, or given with `-allow-origin`; `Sec-Fetch-Site: cross-site` without an Origin is refused | 403 |
| **CORS** | headers only for `-allow-origin` origins; any other preflight is refused | 403 |

**JSON bodies must say so.** Every JSON endpoint requires `Content-Type: application/json`, and refuses anything else with a 400 that names the header. A JSON body labelled `text/plain` is a request a browser sends cross-site with no preflight, which is why this is a rule and not a nicety. **A hand-typed `curl -d` needs `-H 'Content-Type: application/json'`.**

**Why the Host rule goes by shape.** DNS rebinding points a hostile *name* at 127.0.0.1, so refusing unconfigured names closes it. An IP cannot be rebound, so IPs pass unconfigured; that matters because this workstation's address differs between home and office, and the mirror and the career board are served by IP.

**Who is unaffected:** the SPA served by the binary (same origin), and server-side callers (the chat relay, the commit-review worker, scripts), which send no Origin. The only cross-origin caller is `next dev`; see the README for its flag.

### Board URLs, and what the board opens on (added 2026-11-14)

`/board/<ref-or-slug>`, `/ticket/<ref>-<id>`, `/release/<product>/<version>`, `/review`,
`/review/findings` and `/review/<ref>-<id>` are the canonical paths; `?q=`, `?line=` and
`?status=` carry the board's filters. **`/board?feature=<ref-or-slug>` is tolerated** — links to
it exist in older notes — and is rewritten to the path form on arrival. It is never emitted.

**With nothing given, the board opens on the feature with the most OPEN tickets** in the
workspace, counting every stage the workspace's columns do not mark `terminal`. It used to open
on whichever feature the API returned first, which on the example board is an empty proposal
while all 179 tickets live elsewhere — the main page looked broken on arrival. A feature whose
work is all done is not a landing place either, and an entirely empty workspace still renders a
board.

### A new field must say where it shows (added 2026-11-14)

Every feature so far added a field, and every field took a slot everywhere: status, stage,
gates, priority, phases, rank, releases, the support matrix, review findings. The board ended up
showing everything with equal weight, which is the same as showing nothing.

**So a new field states, at filing time, which of these it appears on** — and the answer may be
"drawer only", which is a perfectly good answer:

| surface | what belongs there |
|---|---|
| **card** | at most three signals: id + title, whose move, and ONE risk badge in words (`lib/board.js riskBadge`). A fourth signal displaces one of those three; say which |
| **drawer** | everything about one ticket — the default home for a new field |
| **the task queue** | only if it answers "is this waiting on me", and then as its own section with its rule printed next to it |
| **release page** | only if it answers "is this release ready" |
| **Code review** | only if it is about a review or a finding |

Worked examples, in the order they were added:

- **gates** — card (one dot, now folded into the risk badge), drawer (a row each), the task queue (a section), release page (per ticket). It earns four because it can refuse a stage move.
- **phases** — release page only. It orders a release's scope and means nothing on a card.
- **review findings** — Code review page, drawer (a count and a link), release page (per ticket).
  Not the card: the gate they derive already speaks for them there.

### Bodies render as GFM — backtick your tags

The GUI renders ticket bodies, spec bodies and comments as sanitized GitHub-flavored
Markdown. That means a **bare tag like `<textarea>` or `<Markdown>` disappears** — markdown
reads it as an HTML tag, and raw HTML is stripped. This is the same behaviour as a GitHub
issue comment, and it matters here because these tickets are full of JSX and HTML tokens.

Wrap literal tags in backticks: `` `<textarea className="body-edit">` ``. Anything inside
backticks or a fenced block is safe, and so is a spaced comparison like `a < b`.

### Robustness fallback

If a ticket file is ever written without frontmatter but with a bare `Status:` line near the
top (the stock mattpocock convention), the backend tolerates it on read and normalizes it into
frontmatter on the next write. Prefer the frontmatter form above.

**Line endings.** Tickets, specs, releases and minutes read CRLF as LF, and every write is LF.
Git for Windows checks a board out with CRLF unless told otherwise, so a board synced through git
should carry `* text=auto eol=lf` in its `.gitattributes`: Windows checkouts then stay LF, and a
write is never a line-ending diff.

## Meeting minutes

A **record of a meeting**, not a ticket: no status, no stage, no gates, nothing to work.
Added 2026-12-16 (F31) so the board is the one place an agent can reach what was decided
instead of asking.

**On disk:** `<ws>/.scratch/.meetings/<visibility>/<YYYY-MM-DD>-<slug>.md`, where
`<visibility>` is `private` or `shared`. The id is the filename stem.

```
---
date: 2026-12-16
title: Tech meeting
confirmed: false
source: notetaker
source_url: https://notes.example.com/view/01M9
attendees: [Alice Example, Bob Example]
received: 2026-12-16T14:10:00Z
---

## Decisions
...
```

Canonical key order is exactly the above. `confirmed` is **always written, even when false**;
everything after it is omitted when unset.

### Three rules, because each is a trap

**`visibility` is the DIRECTORY and is never a key in the file.** This is the whole mechanism:
`scripts/push-mirror.sh` excludes `.meetings/private/` and refuses the push outright if a
private record reaches the staging tree. A `visibility:` key inside a record would be a second,
disagreeing answer to "can colleagues read this", so the round-trip audit **fails** on one.
Move a record with `PUT /api/meetings/{id}/visibility`, which takes the target state and is
therefore idempotent — never by editing a field.

**Absent `confirmed` means NOT confirmed**, and only the exact value `true` confirms. The same
absence rule as everywhere else here: silence is not a claim. A record arrives unconfirmed and
stays that way until a person says otherwise, because what arrives is an AI summary of what
people said on a call.

**An absent `attendees` key means NOT RECORDED, not that nobody came.** An absent `.meetings`
directory means no minutes recorded, never "no meetings happen here".

### Where it shows

Per *"A new field must say where it shows"*: the **Minutes page only** (`/minutes`, and
`/minutes/<id>` for one record). Not the card, not the drawer, not the task queue, not the
release page, not Code review.

On that page every record carries both facts at once — where it can be read
(`Workstation only` / `On the intranet mirror`) and whether anyone has checked it
(`Reviewed` / `Not reviewed`) — and the header states the count on the mirror as a number.
A record that is on the mirror **and** unreviewed is called out separately, because that is
the combination worth noticing.

### Who may publish

**Only a person, on the board.** Publishing moves a meeting in front of colleagues at the next
mirror push, and no agent reaches it: the MCP server's `upload_minutes` sends a literal
`private` and offers no argument that could say otherwise, and the read-only mirror refuses
every write verb. The API keeps the move in its own endpoint, separate from `PATCH`, and
`PATCH` **refuses** a body that so much as names `visibility` — a patch that accepted the field
and ignored it would tell a caller it had published when it had not.

### The format minutes should arrive in

What a producing agent should write: metadata lives in the API fields and not in the body,
the body starts at `##`, links are relative, and decisions, discussion and action items stay
in separate sections.

**Action items are a record, never a queue.** The page renders the body with checkboxes
**disabled**, on purpose. Nothing on the board is created, assigned or moved from them.

## When a skill says "publish to the issue tracker"

Create a new file under `.scratch/<feature-slug>/issues/` (creating the directory if needed),
following the format above.

## When a skill says "fetch the relevant ticket"

Read the file at the referenced path. The user will normally pass the path or the ticket number.

## Comments and conversation history

Append under the `## Comments` heading at the bottom of the file, one dated line per entry:
`- <YYYY-MM-DD> <who>: <note>`.
