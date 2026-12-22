# Triage Labels

The skills speak in terms of five canonical triage roles. In this repo those roles are the
values of the **`status`** frontmatter field on each ticket (see `issue-tracker.md`).

| Role (mattpocock)  | `status:` value    | Meaning                                  |
| ------------------ | ------------------ | ---------------------------------------- |
| `needs-triage`     | `needs-triage`     | Maintainer needs to evaluate this issue  |
| `needs-info`       | `needs-info`       | Waiting on reporter for more information |
| `ready-for-agent`  | `ready-for-agent`  | Fully specified, ready for an AFK agent  |
| `ready-for-human`  | `ready-for-human`  | Requires human implementation            |
| `wontfix`          | `wontfix`          | Will not be actioned                     |

When a skill mentions a role (e.g. "apply the AFK-ready triage label"), set the `status:` field
to the matching value.

## Note — the second axis

This repo adds a separate **`stage`** field (`todo` / `doing` / `done`) for *progress*, which is
independent of the triage `status` above. The five roles are unchanged and remain the sole triage
vocabulary; `stage` is never a triage label. See `issue-tracker.md` for why the two axes are split.
