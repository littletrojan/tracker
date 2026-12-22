// "What is waiting on a person?" — the rules behind the task-queue page.
//
// Pure, so Node's own test runner checks them (queue.test.mjs) and so the
// page cannot quietly disagree with the board: every section states its rule
// in one line on screen, and that line is the function below.
//
// THE PAGE IS OPINIONATED ON PURPOSE. "Waiting on you" is 59 tickets on the
// example board; a list of 59 reproduces the 85-card column one page
// earlier. Each section shows its top slice, worst first, and says how many
// more there are.

export const SECTIONS = [
  {
    id: "blocking-findings",
    label: "Open blocking findings",
    rule: "the code-review gate is failing — findings nobody has resolved",
    test: (t) => (t.gates || []).some((g) => g.name === "code-review" && g.state === "fail"),
  },
  {
    id: "gates",
    label: "Failing or pending gates",
    rule: "any other gate at fail or pending",
    test: (t) => (t.gates || []).some((g) =>
      g.name !== "code-review" ? (g.state === "fail" || g.state === "pending") : g.state === "pending"),
  },
  {
    id: "review",
    label: "Review to verify",
    rule: "stage: review — finished, waiting for a human check",
    test: (t) => t.stage === "review",
  },
  {
    id: "waiting",
    label: "Waiting on a person",
    rule: "status: ready-for-human",
    test: (t) => t.status === "ready-for-human",
  },
  {
    id: "blocked",
    label: "Blocked",
    rule: "blocked_by names a ticket that is not done",
    test: (t, ctx) => (t.blocked_by || []).some((b) => ctx.notDone.has(String(b).replace(/^#/, ""))),
  },
  {
    id: "triage",
    label: "Needs info or triage",
    rule: "status: needs-info or needs-triage",
    test: (t) => t.status === "needs-info" || t.status === "needs-triage",
  },
];

const SEVERITY = { critical: 0, high: 1, medium: 2, low: 3 };

// Worst first, then oldest: a critical that has sat for a month is the thing
// to look at, and "oldest" is the only signal here that gets worse on its own.
export function queueOrder(a, b) {
  const sa = SEVERITY[(a.priority || "").toLowerCase()] ?? 4;
  const sb = SEVERITY[(b.priority || "").toLowerCase()] ?? 4;
  if (sa !== sb) return sa - sb;
  const ua = a.updated || "";
  const ub = b.updated || "";
  if (ua !== ub) return ua < ub ? -1 : 1;
  return String(a.id).localeCompare(String(b.id), undefined, { numeric: true });
}

// A ticket appears in ONE section — the first that claims it — so the page is
// a queue rather than the same ticket six times. Terminal work never appears:
// it is not waiting on anyone.
export function buildQueue(tickets, { terminalIds = new Set(["done"]), limit = 8 } = {}) {
  const live = tickets.filter((t) => t.kind !== "feature" && !terminalIds.has(t.stage));
  const notDone = new Set(live.map((t) => String(t.id)));
  const ctx = { notDone };

  const taken = new Set();
  const sections = [];
  for (const sec of SECTIONS) {
    const rows = [];
    for (const t of live) {
      const key = `${t.feature}\u0000${t.id}`;
      if (taken.has(key)) continue;
      if (!sec.test(t, ctx)) continue;
      taken.add(key);
      rows.push(t);
    }
    rows.sort(queueOrder);
    sections.push({ ...sec, total: rows.length, rows: rows.slice(0, limit), more: Math.max(0, rows.length - limit) });
  }
  return sections;
}

// Grouped by release inside a section: tickets in no release go last, under
// "no release", which doubles as the visible scope gap the release workflow
// warns about.
export function groupByRelease(rows) {
  const groups = new Map();
  for (const t of rows) {
    const keys = (t.releases || []).length ? t.releases : ["— no release"];
    for (const k of keys) {
      if (!groups.has(k)) groups.set(k, []);
      groups.get(k).push(t);
    }
  }
  return [...groups.entries()]
    .sort((a, b) => (a[0] === "— no release" ? 1 : b[0] === "— no release" ? -1 : a[0].localeCompare(b[0])))
    .map(([release, rows]) => ({ release, rows }));
}
