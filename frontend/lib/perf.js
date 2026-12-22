// Reading a release's performance records (F28-02).
//
// Everything here is pure, and it lives in lib/ because lib/ is the only place
// this frontend has tests (`npm test` = `node --test lib/*.test.mjs`). The page component
// stays presentational: every judgement a reader could be misled by — which
// record speaks for a release, whether it belongs in the trend, what an absent
// commit means, which metric leads a summary — is decided here, under test.
//
// THE ONE RULE THESE FUNCTIONS KEEP: nothing absent is ever rendered as a
// value. No record means "not recorded", a metric the series has and a record
// lacks is reported as missing rather than skipped, and a release with no
// commit is never described as disagreeing with the record.

export const BUILD_MATCH = "match";
export const BUILD_DIFFERS = "differs";
export const BUILD_NOT_RECORDED = "release-build-not-recorded";

export const COMP_REFERENCE = "reference";
export const COMP_NOT_COMPARABLE = "not-comparable";
export const COMP_UNKNOWN = "unknown";
export const COMP_FIELD = "field";

const lower = (v) => String(v ?? "").toLowerCase();

// inReferenceSeries: may this record sit in the trend?
//
// `unknown` is IN. It means the line declares no reference host, so we do not
// know that the record differs from anything — excluding it would be a claim we
// cannot support, and it would empty the page for every line that has not been
// configured yet. Only a record we KNOW was made elsewhere, and one explicitly
// filed as a field entry, stay out.
export function inReferenceSeries(record) {
  const c = record?.comparability;
  return c === COMP_REFERENCE || c === COMP_UNKNOWN;
}

// referenceRecord: the record that speaks for a release in the series.
//
// The server sorts records newest measurement first, so this is the most recent
// run that belongs in the series. A release whose only records are field entries
// or runs from another host has NONE — which is not the same as "not measured",
// and the page says so differently.
export function referenceRecord(point) {
  return (point?.records || []).find(inReferenceSeries) || null;
}

export function fieldRecords(point) {
  return (point?.records || []).filter((r) => r?.comparability === COMP_FIELD);
}

export function offReferenceRecords(point) {
  return (point?.records || []).filter((r) => r?.comparability === COMP_NOT_COMPARABLE);
}

// buildNote: what to say about which build a record measured.
//
// Three cases, deliberately, and the third is the one this function exists for:
// a release with no commit recorded is NOT a release that disagrees with the
// record. Saying "differs" there would invent a mismatch for most planned
// releases.
export function buildNote(record) {
  switch (record?.buildState) {
    case BUILD_DIFFERS:
      return "measured a different build from the commit this release records";
    case BUILD_NOT_RECORDED:
      return "this release records no commit, so which build was measured cannot be confirmed";
    default:
      return ""; // a match has nothing to report
  }
}

// comparabilityNote: why a record is or is not part of the series.
export function comparabilityNote(record) {
  switch (record?.comparability) {
    case COMP_NOT_COMPARABLE:
      return "run on another host, so it is not comparable with the reference series";
    case COMP_FIELD:
      return "measured on a client's host — kept apart from the reference series on purpose";
    case COMP_UNKNOWN:
      return "this line declares no reference host, so comparability is unknown";
    default:
      return "";
  }
}

// staleNote: a carried record is borrowed evidence and must read as stale.
export function staleNote(record) {
  if (record?.state !== "carried") return "";
  const from = record?.fromVersion;
  return from
    ? `carried from ${from} and not re-run against this release`
    : "carried from an earlier release and not re-run";
}

export function isStale(record) {
  return record?.state === "carried";
}

// headlineMetrics: the metrics that lead a one-line summary, in the order the
// line declared them.
//
// With NO declaration this returns [] on purpose. A record can hold twenty
// metrics; picking two would be arbitrary, and the pick would change the day
// someone adds a metric. The page says "no headline metrics declared" instead,
// which is a thing someone can fix.
export function headlineMetrics(record, reference) {
  const names = reference?.headline || [];
  if (!names.length) return [];
  const byName = new Map();
  for (const m of record?.metrics || []) {
    if (!byName.has(lower(m?.name))) byName.set(lower(m?.name), m);
  }
  return names.map((n) => byName.get(lower(n))).filter(Boolean);
}

// metricKeyId: a stable string for a {name, phase} pair, for React keys and
// <select> values. Name alone is NOT an identity — sensor_cpu_mean is measured
// idle and under load, and the two are different measurements.
export function metricKeyId(key) {
  return `${lower(key?.name)}\u0000${lower(key?.phase)}`;
}

export function sameMetric(a, b) {
  return metricKeyId(a) === metricKeyId(b);
}

// missingMetrics: metrics the series has that THIS record does not.
//
// Reported rather than skipped. A renamed metric otherwise just stops appearing,
// which is indistinguishable from "we stopped measuring it" — the tension the
// free-form metric names create.
export function missingMetrics(seriesMetrics, record) {
  const have = new Set((record?.metrics || []).map(metricKeyId));
  return (seriesMetrics || []).filter((k) => !have.has(metricKeyId(k)));
}

// numberLabel keeps a measured value readable without rounding a small
// difference away: 21.57 stays 21.57, 30 stays 30.
export function numberLabel(v) {
  if (v === null || v === undefined || Number.isNaN(Number(v))) return "";
  const n = Number(v);
  if (Number.isInteger(n)) return String(n);
  return String(Math.round(n * 100) / 100);
}

// deltaLabel: signed, or "" when there is no delta. An absent delta is NOT a
// zero — it means there was no baseline to compare against.
export function deltaLabel(delta) {
  if (delta === null || delta === undefined || Number.isNaN(Number(delta))) return "";
  const n = Math.round(Number(delta) * 100) / 100;
  if (n === 0) return "0";
  return (n > 0 ? "+" : "") + String(n);
}

// metricLabel: "sensor_cpu_mean (load)" — the phase matters, the same metric is
// measured idle and under load and they are not interchangeable.
export function metricLabel(metric) {
  const name = metric?.name || "";
  return metric?.phase ? `${name} (${metric.phase})` : name;
}

// summary: the one line a release shows on the Releases page.
//
// Returns structured data rather than a string so the component can mark the
// stale and limits parts; `text` is the plain-language fallback.
export function summary(point, reference) {
  if (!point?.recorded) {
    return { recorded: false, text: "not recorded", limits: "", stale: false, note: "" };
  }
  const rec = referenceRecord(point);
  if (!rec) {
    const field = fieldRecords(point).length;
    return {
      recorded: true, inSeries: false, limits: "", stale: false,
      text: field
        ? `${field} field measurement${field > 1 ? "s" : ""} only — nothing measured on the reference host`
        : "measured on another host only — not comparable with the reference series",
      note: "",
    };
  }
  const heads = headlineMetrics(rec, reference);
  const parts = heads.map((m) => {
    const d = deltaLabel(m.delta);
    const unit = m.unit ? ` ${m.unit}` : "";
    return `${metricLabel(m)} ${numberLabel(m.value)}${unit}${d ? ` (${d})` : ""}`;
  });
  let text = `measured ${rec.measured}`;
  if (rec.baseline) text += ` vs ${rec.baseline}`;
  text += parts.length ? `: ${parts.join(", ")}` : "";
  return {
    recorded: true,
    inSeries: true,
    text,
    // Limits ride along with the headline number rather than sitting behind a
    // click: the seed run reports a clean CPU figure for a run that recorded 7
    // file events out of ~60,000.
    limits: rec.limits || "",
    stale: isStale(rec),
    note: staleNote(rec) || buildNote(rec) || comparabilityNote(rec),
    noHeadline: parts.length === 0,
  };
}

// trend: one metric across a line's releases, oldest first.
//
// `key` is a {name, phase} pair, not a name: matching on the name alone made
// this silently plot sensor_cpu_mean IDLE (1.09) where the reader asked for the
// load figure (21.57), because the idle row sorted first.
//
// Every release appears, including ones nobody measured — "which releases have
// never been measured" is a question this page exists to answer, and dropping
// them would hide exactly the gaps it should show.
export function trend(series, key) {
  const out = [];
  for (const p of series?.releases || []) {
    const rec = referenceRecord(p);
    const row = { version: p.version, status: p.status, recorded: !!p.recorded };
    if (!rec) {
      out.push({ ...row, inSeries: false });
      continue;
    }
    const m = (rec.metrics || []).find((x) => sameMetric(x, key));
    out.push({
      ...row, inSeries: true, stale: isStale(rec), buildState: rec.buildState,
      metric: m || null, missing: !m, value: m ? m.value : null,
      delta: m ? m.delta : null, unit: m?.unit || "", phase: m?.phase || "",
    });
  }
  return out;
}

// gaps: how much of a line has never been measured. The page leads with this,
// because a trend of two points out of thirty invites a conclusion it cannot carry.
export function gaps(series) {
  const rels = series?.releases || [];
  let recorded = 0, inSeries = 0, stale = 0, problems = 0;
  for (const p of rels) {
    if (p.problem) problems++;
    if (!p.recorded) continue;
    recorded++;
    const rec = referenceRecord(p);
    if (!rec) continue;
    inSeries++;
    if (isStale(rec)) stale++;
  }
  return {
    total: rels.length, recorded, inSeries, stale, problems,
    unmeasured: rels.length - recorded,
  };
}

// compare: two releases side by side, over the union of their metrics.
//
// The union, not the intersection: a metric present in one and missing in the
// other is the interesting case, and an intersection would hide it.
export function compare(series, versionA, versionB) {
  const find = (v) => (series?.releases || []).find((p) => p.version === v) || null;
  const a = find(versionA), b = find(versionB);
  const recA = referenceRecord(a), recB = referenceRecord(b);
  const names = [];
  const seen = new Set();
  for (const rec of [recA, recB]) {
    for (const m of rec?.metrics || []) {
      const key = lower(m?.name) + "\u0000" + lower(m?.phase);
      if (!seen.has(key)) {
        seen.add(key);
        names.push({ name: m.name, phase: m.phase || "", unit: m.unit || "" });
      }
    }
  }
  const pick = (rec, n) =>
    (rec?.metrics || []).find((m) => lower(m?.name) === lower(n.name) && lower(m?.phase) === lower(n.phase)) || null;
  const rows = names.map((n) => {
    const ma = pick(recA, n), mb = pick(recB, n);
    // The delta is computed between the two CHOSEN releases, not read off a
    // record's own baseline — that baseline may be a third release entirely.
    const d = ma && mb && ma.value != null && mb.value != null ? Number(mb.value) - Number(ma.value) : null;
    return { ...n, a: ma ? ma.value : null, b: mb ? mb.value : null, delta: d,
             missingA: !ma, missingB: !mb };
  });
  rows.sort((x, y) => (x.name === y.name ? x.phase.localeCompare(y.phase) : x.name.localeCompare(y.name)));
  return {
    a: versionA, b: versionB,
    hasA: !!recA, hasB: !!recB,
    staleA: isStale(recA), staleB: isStale(recB),
    rows,
  };
}
