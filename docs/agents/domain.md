# Domain Docs

How the engineering skills should consume this repo's domain documentation when exploring the codebase.

## Before exploring, read these

- **`CONTEXT.md`** at the repo root (single-context repo).
- **`docs/adr/`** — read ADRs that touch the area you're about to work in.

If any of these files don't exist, **proceed silently**. Don't flag their absence; don't suggest
creating them upfront. The `/domain-modeling` skill creates them lazily when terms or decisions
actually get resolved.

## File structure

Single-context repo:

```
/
├── CONTEXT.md
├── docs/adr/
└── (backend/ frontend/ …)
```

## Use the glossary's vocabulary

When output names a domain concept (issue title, refactor proposal, test name), use the term as
defined in `CONTEXT.md`. Don't drift to synonyms the glossary avoids. If a concept isn't in the
glossary yet, that's a signal — either you're inventing language the project doesn't use, or
there's a real gap (note it for `/domain-modeling`).

## Flag ADR conflicts

If output contradicts an existing ADR, surface it explicitly rather than silently overriding.
