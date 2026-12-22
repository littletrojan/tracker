# Writing guideline: release provenance

When you create or edit a **release** on the Product lines page, the **Notes** must capture the exact build
provenance for **every component that ships in that version** — so the release is reproducible and any
endpoint's build can be traced back to source. A release is **multi-component**; the form's single
`commit`/`tag` fields aren't enough on their own.

## What to record

**Every release (3.x and 4.x):**
- **agent** (`app-linux-agent`) — commit hash + tag + branch
- **sensor** (`ebpf_linux_sensor`) — commit hash + tag (or `src/version.h` `GIT_TAG_*`)

**4.x releases additionally:**
- **logserver** — version + commit/tag
- **shipper** — version + commit/tag

## Template — paste into the release **Notes**

```
Components:
- agent:        <tag>       <short-commit>   (branch <branch>)
- sensor:       <tag>       <short-commit>
# 4.x only ↓
- logserver: <version>   <short-commit/tag>
- shipper:   <version>   <short-commit/tag>

<one line: what this version delivers>
```

Use the form's **`commit`/`tag` fields for the PRIMARY component (the agent)**; put the full
per-component list in Notes.

## How to gather each value

| component | commit | tag / version |
|---|---|---|
| agent | `git -C app-linux-agent rev-parse --short release` | matching version tag, e.g. `3.2.0.6` (3.x tags are **unprefixed**) |
| sensor | `git -C ebpf_linux_sensor rev-parse --short main` | `git -C ebpf_linux_sensor describe --tags` / `src/version.h` `GIT_TAG_*` (e.g. `3.1.0.20`) |
| logserver (4.x) | its repo `rev-parse --short <release-ref>` | its version string / tag |
| shipper (4.x) | its repo `rev-parse --short <release-ref>` | its version string / tag |

## Worked example — `agent-3.x @ 3.2.0.6`

```
Components:
- agent:  3.2.0.6  84b5651  (branch release)
- sensor: 3.1.0.20 c063909  (branch main)

Bundled default collector config -> collector-v3.1.0.yml (footgun-corrected); version bump.
```

(3.x has no logserver/shipper lines — those are the 4.x delivery split.)

## Notes
- Keep tag naming consistent: **3.x agent tags are unprefixed** (`3.2.0.5`, `3.2.0.6`); sensor uses
  `x.x.x.x` from its git tag (`3.1.0.20`). 2.x used a `v` prefix (`v2.1.2.0`) — don't carry that to 3.x/4.x.
- A `planned` release may have partial/placeholder provenance; a `released` one must have the exact,
  final commits+tags of what CI/CD actually built.
- This complements the tracker's existing `commit`/`tag`/`mergedTo`/`pushed` release fields — those track
  the primary (agent) line; the Notes carry the multi-component detail.
