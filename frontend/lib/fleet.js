// How old is the fleet snapshot, and should the reader trust it?
//
// WHY THIS EXISTS. Nothing schedules a capture — it needs a logged-in portal
// session, so it cannot be a cron job (see example-project/scripts/fleet-snapshot.py).
// The data itself barely moves: 2026-11-12 to 11-15 was +0.9% of endpoints with the
// distribution mix shifting by single machines. So the danger is not a stale
// snapshot. It is a stale snapshot that LOOKS current — month-old counts presented
// in the same voice as this morning's.
//
// The rule lives here, in one place, because the badge, the muting and the prompt
// must not be able to disagree about what "stale" means. The page derives it against
// the READER'S clock, not the writer's, so the read-only mirror ages a snapshot
// correctly even when it was pushed days after it was captured.

/** Under this many days old, the snapshot reads as current. */
export const AGEING_DAYS = 14;
/** At or over this many days old, the numbers are muted and the page says so. */
export const STALE_DAYS = 30;

const DAY_MS = 86400000;

/**
 * staleness(snapshot, now) -> { state, days, reason }
 *
 * state is one of:
 *   "absent" — no scan has been recorded. NEVER the same as a scan that counted
 *              zero: the page must say "no scan recorded", not show a 0.
 *   "fresh"  — under AGEING_DAYS old.
 *   "ageing" — AGEING_DAYS to STALE_DAYS; worth retaking at the next release reconcile.
 *   "stale"  — STALE_DAYS or older, or a capturedAt we cannot read.
 *
 * An unreadable or missing capturedAt is STALE, never fresh. That is the absence
 * rule again: a date nobody can parse must not buy the numbers credibility they
 * have not earned.
 */
export function staleness(snapshot, now = Date.now()) {
  if (!snapshot || !snapshot.present) {
    return { state: "absent", days: null, reason: "no scan recorded" };
  }
  const t = Date.parse(snapshot.capturedAt);
  if (!Number.isFinite(t)) {
    return { state: "stale", days: null, reason: "the capture date cannot be read" };
  }
  // A capture dated in the future is a clock disagreement, not freshness. Clamping
  // to 0 keeps small skew quiet; it cannot make an OLD snapshot look new.
  const days = Math.max(0, Math.floor((now - t) / DAY_MS));
  if (days >= STALE_DAYS) return { state: "stale", days, reason: "" };
  if (days >= AGEING_DAYS) return { state: "ageing", days, reason: "" };
  return { state: "fresh", days, reason: "" };
}

/** The age in words. "2 days ago" is read faster than a timestamp. */
export function ageWords(days) {
  if (days === null || days === undefined) return "age unknown";
  if (days <= 0) return "today";
  if (days === 1) return "yesterday";
  if (days < 14) return `${days} days ago`;
  if (days < 60) return `${Math.floor(days / 7)} weeks ago`;
  return `${Math.floor(days / 30)} months ago`;
}

/** The one-line prompt under the heading. Each state earns a different sentence. */
export function stalenessNote(s) {
  switch (s.state) {
    case "absent":
      return "No scan has been recorded. This is not the same as having no endpoints — " +
             "run scripts/fleet-snapshot.py to capture one.";
    case "stale":
      return s.reason
        ? `${s.reason} — treat these numbers as unverified and retake the capture.`
        : `Captured ${ageWords(s.days)}. Retake it before relying on these numbers.`;
    case "ageing":
      return `Captured ${ageWords(s.days)}. Worth retaking at the next release reconcile.`;
    default:
      return "";
  }
}

/** Percentage of a total, for the share column. Guards the empty-board divide. */
export function share(n, total) {
  if (!total) return null;
  return (100 * n) / total;
}

/**
 * A breakdown with more values than this does not fit on screen beside the
 * others, so its section starts SHUT and says in its heading what is inside.
 *
 * This number used to be a truncation point: the page drew twelve rows and
 * then the sentence "122 more values", which named a gap it would not fill.
 * Showing twelve of 134 is a worse answer than showing none and saying 134,
 * because only one of the two admits what it is leaving out.
 */
export const FITS_ROWS = 12;

/**
 * summarise(rows, total) -> { values, endpoints, top, topShare, fits }
 *
 * What a section's heading says while it is shut. A collapsed section that
 * reported nothing would just be the old truncation with extra clicks, so the
 * heading carries the two facts a reader actually scans for: how many distinct
 * values there are, and which one leads.
 *
 * `top` is found by comparing endpoints rather than taken as rows[0]. The
 * snapshot is written largest-first today, but a heading that silently depends
 * on the writer's sort order would start lying the day that changes, and it is
 * one comparison to not depend on it.
 *
 * No subtotal of the `orgs` column is offered: across the values of a breakdown
 * one org appears in several rows, so adding that column up would report more
 * organisations than the fleet has.
 */
export function summarise(rows, total) {
  const all = Array.isArray(rows) ? rows : [];
  let endpoints = 0;
  let top = null;
  for (const r of all) {
    const n = Number(r && r.endpoints) || 0;
    endpoints += n;
    if (!top || n > (Number(top.endpoints) || 0)) top = r;
  }
  return {
    values: all.length,
    endpoints,
    top,
    topShare: top ? share(Number(top.endpoints) || 0, total) : null,
    // An empty breakdown does NOT fit: there is nothing to open, and starting
    // it open would show "not recorded in this capture" as if it were content.
    fits: all.length > 0 && all.length <= FITS_ROWS,
  };
}

/**
 * The heading line for a section, as one string.
 *
 * `noun` is what the rows are — "values", "organisations" — because "154
 * values" is wrong for a table whose every row IS an organisation.
 */
export function sectionHint(s, noun = "values") {
  if (!s || s.values === 0) return "nothing recorded";
  const n = `${s.values} ${s.values === 1 ? noun.replace(/s$/, "") : noun}`;
  if (!s.top) return n;
  const name = s.top.value || s.top.organizationName || s.top.organizationId || "—";
  if (s.topShare === null) return `${n} · ${name} leads`;
  return `${n} · ${name} leads at ${s.topShare.toFixed(1)}%`;
}

/* ------------------------------------------------------------------ trend --
 *
 * The Fleet page was built on snapshot.json alone, which is Linux-only and
 * carries one date. So it could not answer either of the two questions a fleet
 * page is actually opened for — what changed, and how far has this release
 * spread — and it could not mention Windows at all, which is 58,064 of the
 * 60,401 customer endpoints. The helpers below read /api/fleet/history.
 */

/**
 * fmt(n) -> "58,064", or "not captured" for a missing figure.
 *
 * Thousands separators everywhere, because the page mixes 6 and 58,064 in one
 * column and an unseparated 58064 is read as a different magnitude at a glance.
 *
 * null/undefined is NOT zero. A capture that did not record a platform must say
 * so, which is the same absence rule the store keeps with a nil platform.
 */
export function fmt(n) {
  if (n === null || n === undefined || Number.isNaN(Number(n))) return "not captured";
  return Number(n).toLocaleString("en-US");
}

/** signed(n) -> "+86" / "-2" / "0", for a change column. */
export function signed(n) {
  if (n === null || n === undefined || Number.isNaN(Number(n))) return "—";
  const v = Number(n);
  return v > 0 ? `+${v.toLocaleString("en-US")}` : v.toLocaleString("en-US");
}

/** The platforms the page reports, in the order they are read. Windows first:
 *  it is 25x the Linux fleet, and a page that buries it is answering a
 *  different question from the one its title asks. */
export const PLATFORMS = [
  { key: "windows", label: "Windows" },
  { key: "linux", label: "Linux" },
];

/**
 * captureOf(history, i) -> the i-th capture from the END (0 = latest).
 * Returns null rather than throwing on a short or absent history.
 */
export function captureOf(history, i = 0) {
  const caps = (history && history.captures) || [];
  return caps[caps.length - 1 - i] || null;
}

/**
 * platformChange(history, key) -> what changed for one platform since the
 * previous capture.
 *
 * Every field is independently nullable, because "this capture did not record
 * Windows" and "Windows has no endpoints" are different facts and the page must
 * never print the second when it means the first. `change` is null whenever
 * EITHER side is missing — a delta against a capture that did not record the
 * platform is not a delta, it is an invention.
 */
export function platformChange(history, key) {
  const now = captureOf(history, 0);
  const prev = captureOf(history, 1);
  const cur = now && now[key];
  const was = prev && prev[key];
  const pick = (p, f) => (p && p.totals && p.totals[f] !== undefined ? p.totals[f] : null);

  const field = (f) => {
    const a = pick(cur, f);
    const b = pick(was, f);
    return { now: a, then: b, change: a === null || b === null ? null : a - b };
  };
  return {
    date: now ? now.date : null,
    since: prev ? prev.date : null,
    captured: !!cur,
    endpoints: field("customerEndpoints"),
    orgs: field("customerOrgs"),
    alive: field("customerOrgsAlive"),
    family: (cur && cur.family) || [],
    agentVersion: (cur && cur.agentVersion) || [],
  };
}

/**
 * movers(history, key, limit) -> the agent versions that moved most since the
 * previous capture, biggest absolute change first.
 *
 * A version present in only one of the two captures is reported with the other
 * side as 0 — that IS the fact (it appeared, or it is gone), unlike a missing
 * platform, where the capture never looked.
 */
export function movers(history, key, limit = 6) {
  const now = captureOf(history, 0);
  const prev = captureOf(history, 1);
  const cur = now && now[key];
  const was = prev && prev[key];
  if (!cur || !was) return [];

  const index = (p) => {
    const m = new Map();
    for (const r of (p && p.agentVersion) || []) m.set(r.value, Number(r.endpoints) || 0);
    return m;
  };
  const a = index(cur);
  const b = index(was);
  const out = [];
  for (const v of new Set([...a.keys(), ...b.keys()])) {
    const nowN = a.get(v) || 0;
    const thenN = b.get(v) || 0;
    if (nowN !== thenN) out.push({ value: v, now: nowN, then: thenN, change: nowN - thenN });
  }
  out.sort((x, y) => Math.abs(y.change) - Math.abs(x.change) || y.now - x.now);
  return out.slice(0, limit);
}

/**
 * series(history, key, field) -> [{date, value}] for a trend, oldest first.
 *
 * A capture that did not record the platform contributes a null value rather
 * than being dropped: the gap is part of the trend, and silently closing it
 * would draw a straight line through a day nobody measured.
 */
export function series(history, key, field = "customerEndpoints") {
  return ((history && history.captures) || []).map((c) => {
    const p = c[key];
    const v = p && p.totals && p.totals[field] !== undefined ? p.totals[field] : null;
    return { date: c.date, value: v };
  });
}

/**
 * spark(points, width, height) -> {d, min, max, last} for an inline trend, or
 * null when there is nothing to draw.
 *
 * Nulls break the path into separate segments rather than being interpolated,
 * for the reason in series(). A flat line is drawn mid-height so a fleet that
 * genuinely did not move does not look like a missing measurement.
 */
export function spark(points, width = 120, height = 24) {
  const vals = (points || []).map((p) => p.value).filter((v) => v !== null && v !== undefined);
  if (vals.length < 2) return null;
  const min = Math.min(...vals);
  const max = Math.max(...vals);
  const span = max - min;
  const n = points.length;
  const x = (i) => (n === 1 ? width / 2 : (i * width) / (n - 1));
  const y = (v) => (span === 0 ? height / 2 : height - ((v - min) / span) * height);

  let d = "";
  let pen = false;
  points.forEach((p, i) => {
    if (p.value === null || p.value === undefined) { pen = false; return; }
    d += `${pen ? "L" : "M"}${x(i).toFixed(1)},${y(p.value).toFixed(1)} `;
    pen = true;
  });
  return { d: d.trim(), min, max, last: vals[vals.length - 1], points: n };
}

/**
 * topN(rows, n) -> {shown, rest, restEndpoints}
 *
 * The page shows a top-N and says what it is holding back. This is NOT the old
 * truncation the section collapse replaced: there the tail was unreachable,
 * here the full table is one click away in the detail section below.
 */
export function topN(rows, n = 6) {
  const all = Array.isArray(rows) ? [...rows] : [];
  all.sort((a, b) => (Number(b.endpoints) || 0) - (Number(a.endpoints) || 0));
  const shown = all.slice(0, n);
  const rest = all.slice(n);
  return {
    shown,
    rest: rest.length,
    restEndpoints: rest.reduce((s, r) => s + (Number(r.endpoints) || 0), 0),
  };
}
