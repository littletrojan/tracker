// Reading what a version costs on the endpoints in the field (F28-04).
//
// Pure, and in lib/ because lib/ is the only place this frontend has tests
// (`npm test` = `node --test lib/*.test.mjs`). Every judgement a reader could be misled by
// is made here, under test; the component arranges them.
//
// THE RULE THIS FILE KEEPS, and it is the whole reason it exists: a zero is a
// measurement, and so nothing that is not a measurement may render as one. Three
// different kinds of nothing arrive in the same shape:
//
//   no capture at all        nobody has run scripts/fleet-snapshot.py
//   reported 0              not one endpoint in the group sent the field
//   zero == reported        every endpoint sent 0 — the version does not send it
//
// The third is the trap. Agent 2.0.x, 3.1.0.18 and 3.2.0.4 report agent_cpu as 0
// on every endpoint they run on. "0 % of one core" would be this page's most
// confident lie: it is not a free agent, it is an agent that does not report its
// cost. A null median is the same statement and must never print as 0 either.
//
// AND THESE NUMBERS ARE NOT THE REFERENCE SERIES. A performance record is one run
// we made on a known host with a known method. This is thousands of machines we do
// not control, each reporting a lifetime average since its own process started, on
// a different customer's workload. Nothing here is ever joined to lib/perf.js, and
// the two share no function on purpose.

/** The metric is not in this group's record at all. */
export const METRIC_ABSENT = "absent";
/** Every endpoint sent 0, or none sent anything: the version does not report it. */
export const METRIC_NOT_SENT = "not-sent";
/** Reported, but no non-zero value existed, so there is no statistic. */
export const METRIC_NO_VALUE = "no-value";
/** A real measurement. */
export const METRIC_VALUE = "value";

/** Which version of a group a product line is about. */
export const AXIS_AGENT = "agent";
export const AXIS_SENSOR = "sensor";

const num = (v) => (v === null || v === undefined || Number.isNaN(Number(v)) ? null : Number(v));

/**
 * metricState(metric) -> { state, label, reason, reported, zero, notReported }
 *
 * `label` is what the page prints in place of a number, and it is produced here
 * rather than in the component so the words and the test sit together. A caller
 * that wants the number asks whether state === METRIC_VALUE first; there is no
 * value to read in any other state.
 */
export function metricState(metric) {
  if (!metric) {
    return { state: METRIC_ABSENT, label: "not in this capture", reason:
      "this version group has no record of the metric at all", reported: 0, zero: 0, notReported: 0 };
  }
  const reported = Number(metric.reported || 0);
  const zero = Number(metric.zero || 0);
  const notReported = Number(metric.notReported || 0);
  const base = { reported, zero, notReported };

  // Checked FIRST, and before the median: an all-zero group also has a null
  // median, and "not reported by this version" is the more useful of the two
  // true statements. Order mattered the other way round too — reading the
  // median first would have rendered these as "no value recorded", which sounds
  // like a gap in the capture rather than a version that does not send the field.
  if (reported > 0 && zero === reported) {
    return { ...base, state: METRIC_NOT_SENT,
      label: "not reported by this version",
      reason: `all ${reported} endpoints report 0, which is how this version says it does not measure this` };
  }
  if (reported === 0) {
    return { ...base, state: METRIC_NOT_SENT,
      label: "not reported by this version",
      reason: notReported > 0
        ? `none of the ${notReported} endpoints sent this field`
        : "no endpoint in this group sent this field" };
  }
  if (num(metric.median) === null) {
    return { ...base, state: METRIC_NO_VALUE,
      label: "no value recorded",
      reason: "the field was reported but no non-zero value existed, so there is no median" };
  }
  return { ...base, state: METRIC_VALUE, label: "", reason: "" };
}

/** True when a reader may read a number off this metric. */
export function hasValue(metric) {
  return metricState(metric).state === METRIC_VALUE;
}

const majorOf = (v) => {
  const m = /^(\d+)\./.exec(String(v ?? ""));
  return m ? Number(m[1]) : null;
};

/**
 * lineAxis(productId) -> { axis, major } | null
 *
 * WHICH GROUPS BELONG TO A PRODUCT LINE, derived from the line's id and nothing
 * else. `agent-3.x` is the agent major 3; `sensor-3.x` is the sensor major 3.
 *
 * Derived on purpose, and narrowly. The alternative was a field on each
 * products.json entry, and products.json is the one board file with no version
 * token and no undo — PUT replaces the whole list. A line that does not match
 * this shape gets NO field groups and the page says so, which is a thing someone
 * can read and fix; a looser guess would quietly attach 2,317 customer machines
 * to the wrong line, and nothing on the page would show that it had.
 */
export function lineAxis(productId) {
  const m = /^(agent|sensor)-(\d+)\.x$/.exec(String(productId ?? ""));
  if (!m) return null;
  return { axis: m[1] === "agent" ? AXIS_AGENT : AXIS_SENSOR, major: Number(m[2]) };
}

const groupVersion = (g, axis) => (axis === AXIS_AGENT ? g?.agentVersion : g?.sensorVersion);
const pairedVersion = (g, axis) => (axis === AXIS_AGENT ? g?.sensorVersion : g?.agentVersion);

/** The groups in a capture that belong to this product line. */
export function groupsForLine(groups, productId) {
  const sel = lineAxis(productId);
  if (!sel) return [];
  return (groups || []).filter((g) => majorOf(groupVersion(g, sel.axis)) === sel.major);
}

/**
 * The capture's own rows for one axis and one major, with no product line in
 * sight.
 *
 * THE CAPTURE IS THE VERSION SPACE, not products.json. Every agent version the
 * fleet runs is in here whether or not the board has a line for it — which is
 * why the page can already say "1,706 captured endpoints are on no product line
 * here". fieldRows() is this, with a product id resolved to an axis first.
 *
 * ONE mapping, used by both paths. It was briefly two — a copy here and the
 * original in fieldRows — which is a row shape that has to be changed in two
 * places and a filter that can drift apart silently. Raised by the reviewer
 * against 5fe0924.
 */
function rowsForAxisMajor(perf, axis, major) {
  return (perf?.groups || [])
    .filter((g) => majorOf(groupVersion(g, axis)) === major)
    .map((g) => ({
      key: `${g.agentVersion}\u0000${g.sensorVersion}`,
      version: groupVersion(g, axis) || "",
      paired: pairedVersion(g, axis) || "",
      pairedLabel: axis === AXIS_AGENT ? "sensor" : "agent",
      sensorKind: g.sensorKind || "",
      endpoints: Number(g.endpoints || 0),
      orgs: Number(g.orgs || 0),
      metrics: g.metrics || [],
    }));
}

/**
 * fieldRows(perf, productId) -> rows
 *
 * One row per (agent, sensor) group, NOT per version. The groups cannot be merged:
 * a median is not something you can average, and summing two groups' percentiles
 * would invent a statistic nobody measured. So a sensor line shows the sensor
 * version in its own column and carries the agent it was paired with beside it.
 *
 * Endpoints and orgs travel with every row, because a p90 over 59 endpoints in 4
 * orgs may be one busy customer rather than the release.
 */
export function fieldRows(perf, productId) {
  const sel = lineAxis(productId);
  if (!sel) return [];
  return rowsForAxisMajor(perf, sel.axis, sel.major);
}

/** The metric names present across a line's rows, in the order first seen. */
export function metricNames(perf, productId) {
  const out = [];
  const seen = new Set();
  for (const g of groupsForLine(perf?.groups, productId)) {
    for (const m of g.metrics || []) {
      if (m?.name && !seen.has(m.name)) { seen.add(m.name); out.push(m.name); }
    }
  }
  return out;
}

/** One metric off a row, by name. */
export function rowMetric(row, name) {
  return (row?.metrics || []).find((m) => m?.name === name) || null;
}

/** The unit a metric is reported in, taken from the first row that states one. */
export function metricUnit(perf, productId, name) {
  for (const g of groupsForLine(perf?.groups, productId)) {
    const m = (g.metrics || []).find((x) => x?.name === name);
    if (m?.unit) return m.unit;
  }
  return "";
}

/**
 * coverage(perf, productId) -> how much of the captured fleet this line is
 *
 * Orgs are NOT summed — one customer runs several versions, so adding the
 * per-group counts double-counts them. The largest single group's org count is
 * given instead, and the page labels it as that.
 *
 * `share` is of `grouped`, not of `alive`, because grouped is the denominator
 * that actually adds up:
 *
 *	alive - ourOrgsExcluded - inSmallGroups == grouped
 *
 * `reconciles` checks that identity against the capture's own numbers. It is not
 * decoration: if the producer ever changes what `alive` counts, a share of the
 * wrong denominator would still render as a confident percentage, and this is
 * what makes that visible instead.
 */
export function coverage(perf, productId) {
  const rows = fieldRows(perf, productId);
  const endpoints = rows.reduce((n, r) => n + r.endpoints, 0);
  const pop = perf?.population || {};
  const alive = Number(pop.alive || 0);
  const ours = Number(pop.ourOrgsExcluded || 0);
  const small = Number(pop.inSmallGroups || 0);
  const grouped = (perf?.groups || []).reduce((n, g) => n + Number(g.endpoints || 0), 0);
  return {
    groups: rows.length,
    endpoints,
    maxOrgs: rows.reduce((n, r) => Math.max(n, r.orgs), 0),
    alive, ourOrgsExcluded: ours, inSmallGroups: small, grouped,
    share: grouped > 0 ? endpoints / grouped : null,
    reconciles: alive > 0 ? alive - ours - small === grouped : null,
  };
}


/**
 * unmatched(perf, products) -> { groups, endpoints, versions }
 *
 * What the capture holds that NO product line on this board claims.
 *
 * This exists because of what the real data says. Agent 2.x is about 1,650 of the
 * 2,317 alive endpoints and has no product line at all — we do not own 2.x. Shown
 * per line and nowhere else, two thirds of the fleet would silently vanish from a
 * page about the fleet, and the finding that motivated the whole ticket (agent CPU
 * 2.x ~0.77 % against 3.x ~0.05 %) would be invisible precisely because the
 * expensive side of it is the unowned one.
 */
export function unmatched(perf, products) {
  const claimed = new Set();
  for (const p of products || []) {
    for (const g of groupsForLine(perf?.groups, p?.id)) {
      claimed.add(`${g.agentVersion}\u0000${g.sensorVersion}`);
    }
  }
  const left = (perf?.groups || []).filter(
    (g) => !claimed.has(`${g.agentVersion}\u0000${g.sensorVersion}`));
  const versions = [];
  const seen = new Set();
  for (const g of left) {
    if (!seen.has(g.agentVersion)) { seen.add(g.agentVersion); versions.push(g.agentVersion); }
  }
  return {
    groups: left.length,
    endpoints: left.reduce((n, g) => n + Number(g.endpoints || 0), 0),
    versions,
    rows: left,
  };
}

/**
 * fieldTrend(perf, productId, name) -> { dates, rows }
 *
 * One metric across the dated captures, per VERSION GROUP — never a single line
 * across the whole fleet. A fleet-wide average of medians is not a statistic, and
 * a single line would move when the rollout moved rather than when the cost did.
 *
 * A version absent from a capture is null, not a gap closed by interpolation: it
 * means that version was not in the field that day, which is the rollout, and the
 * page says so in words.
 */
export function fieldTrend(perf, productId, name) {
  const sel = lineAxis(productId);
  const captures = perf?.history || [];
  const dates = captures.map((c) => c.date);
  if (!sel || captures.length === 0) return { dates, rows: [] };

  const order = [];
  const byKey = new Map();
  for (const c of captures) {
    for (const g of groupsForLine(c.groups, productId)) {
      const key = `${g.agentVersion}\u0000${g.sensorVersion}`;
      if (!byKey.has(key)) {
        order.push(key);
        byKey.set(key, {
          key, version: groupVersion(g, sel.axis) || "", paired: pairedVersion(g, sel.axis) || "",
          points: new Map(),
        });
      }
      const m = (g.metrics || []).find((x) => x?.name === name);
      const st = metricState(m);
      byKey.get(key).points.set(c.date, {
        state: st.state,
        median: st.state === METRIC_VALUE ? num(m.median) : null,
        endpoints: Number(g.endpoints || 0),
      });
    }
  }
  const rows = order.map((k) => {
    const r = byKey.get(k);
    return {
      key: r.key, version: r.version, paired: r.paired,
      points: dates.map((d) => r.points.get(d) || null),
    };
  });
  return { dates, rows };
}

/**
 * numberLabel keeps a measured value readable without rounding a small difference
 * away: 0.04 stays 0.04, 115 stays 115.
 *
 * A null answers "", and that is load-bearing rather than incidental: p99 is null
 * below 100 non-zero values, so most cells in that column have no statistic, and
 * a caller reaching for `?? 0` would print a zero somebody could quote.
 */
export function numberLabel(v) {
  const n = num(v);
  if (n === null) return "";
  if (Number.isInteger(n)) return String(n);
  return String(Math.round(n * 100) / 100);
}

/** A share as a percentage, for the coverage line. */
export function pct(x) {
  if (x === null || x === undefined || Number.isNaN(Number(x))) return "";
  const n = Number(x) * 100;
  if (n > 0 && n < 0.1) return "<0.1%";
  return `${Math.round(n * 10) / 10}%`;
}

/**
 * A row's p90 is this many times the TYPICAL p90 on its metric before the page
 * remarks on it, and at least this many rows must carry one before "typical"
 * means anything.
 *
 * Relative, not a constant, because the first attempt used p90/median >= 4 and
 * that fires on 10 of 13 real rows — sensor_cpu spreads run 4x to 9x as a matter
 * of course, so a marker on all of them marks nothing. Against the line's own
 * median p90 (5.44 on the real capture), only 3.3.0.3's 31.94 stands out, which
 * is the row a reader should actually look at.
 */
export const OUTLIER_FACTOR = 3;
export const OUTLIER_MIN_ROWS = 4;

/**
 * chartRows(perf, productId, name) -> { max, unit, rows }
 *
 * The geometry for one metric's small multiple: every row scaled against the
 * LARGEST value in this metric, on this line. Here rather than in the component
 * because a scale is arithmetic, and because the three ways it can lie are all
 * arithmetic too.
 *
 * ONE SCALE PER METRIC, NEVER ONE ACROSS METRICS. sensor_rss runs to 170 MB and
 * agent_cpu to 0.08 %; a shared axis would draw every CPU row as a flat zero. The
 * four metrics are four panels with four maxima, which is the small-multiple
 * answer to what would otherwise be a dual axis.
 *
 * A NOT-REPORTED ROW CONTRIBUTES NOTHING TO THE MAX and gets no mark. Letting its
 * null read as 0 would be harmless for the max and wrong for the row — a dot at
 * the left edge is a measurement of zero, which is the one thing these versions
 * did not report.
 *
 * `spread` is p90/median, and it is a RATIO, not a verdict. 3.3.0.3's sensor_cpu
 * p90 is 31.94 against a 2.21 median — 14x — over 57 endpoints in 3 orgs. That is
 * probably one busy customer rather than the release, which is why the page states
 * the ratio and the org count together and calls neither of them bad. This page
 * renders no verdicts: for CPU higher is worse, for throughput better, and it
 * cannot know which it is looking at.
 */
export function chartRows(perf, productId, name, bench = null) {
  const rows = fieldRows(perf, productId).map((r) => {
    const m = rowMetric(r, name);
    const st = metricState(m);
    const ok = st.state === METRIC_VALUE;
    const median = ok ? num(m.median) : null;
    const p90 = ok ? num(m.p90) : null;
    return {
      key: r.key, version: r.version, paired: r.paired, pairedLabel: r.pairedLabel,
      sensorKind: r.sensorKind, endpoints: r.endpoints, orgs: r.orgs,
      state: st.state, label: st.label, reason: st.reason,
      median, p90, p99: ok ? num(m.p99) : null, max: ok ? num(m.max) : null,
    };
  });
  // The largest value any row actually HAS. A null never widens the scale, and a
  // row with a median but no p90 still sets the max from its median.
  //
  // THE BENCHMARK IS ON THIS SCALE, which is the point of it and also its cost.
  // 2.x agent_cpu runs to a p90 of 2.27 against 0.13 across all of 3.x, so
  // including it squeezes every 3.x row into the left twentieth of the panel.
  // That squeeze IS the finding — the agent rewrite is roughly fifteen times
  // cheaper — and the alternative is worse: a benchmark drawn beside the scale
  // but not on it is a second axis in the same panel, which is the one thing
  // this page must never draw.
  const b = benchmarkMetric(bench, name);
  let max = 0;
  for (const r of [...rows, ...(b ? [b] : [])]) {
    if (r.median !== null) max = Math.max(max, r.median);
    if (r.p90 !== null) max = Math.max(max, r.p90);
  }
  const frac = (v) => (max > 0 && v !== null ? Math.min(1, v / max) : null);

  // The typical p90 on this metric, for this line. Below OUTLIER_MIN_ROWS there is
  // no peer group to stand out from, so nothing is marked at all — a lone row is
  // not an outlier from itself. The benchmark is NOT in this: it belongs to
  // another line, and letting it set what is typical here would mark this line's
  // rows against a version they are meant to be read against.
  const p90s = rows.map((r) => r.p90).filter((v) => v !== null).sort((a, b) => a - b);
  const typical = p90s.length >= OUTLIER_MIN_ROWS ? p90s[Math.floor(p90s.length / 2)] : null;
  const far = (v) => typical !== null && typical > 0 && v !== null && v >= typical * OUTLIER_FACTOR;

  return {
    max, unit: metricUnit(perf, productId, name), typical,
    bench: b ? { ...b, medianAt: frac(b.median), p90At: frac(b.p90) } : null,
    rows: rows.map((r) => ({
      ...r, medianAt: frac(r.median), p90At: frac(r.p90),
      // STANDS OUT, which is a comparison, not a judgement. The page renders no
      // verdicts: higher is worse for CPU and better for throughput, and it
      // cannot know which it is looking at. The org count travels with the flag
      // because 57 endpoints in 3 orgs is as likely one busy customer as it is
      // the release.
      standsOut: far(r.p90),
    })),
  };
}

/**
 * largestGroup(perf, productId) -> the biggest version group on this line, or null
 *
 * What the summary at the top of the page leads with. The biggest group, not the
 * newest: the newest release is routinely a handful of endpoints, and a median over
 * 7 machines is not the line's cost.
 */
export function largestGroup(perf, productId) {
  let best = null;
  for (const r of fieldRows(perf, productId)) {
    if (!best || r.endpoints > best.endpoints) best = r;
  }
  return best;
}

/**
 * lineLabels(perf, products) -> Map(id -> endpoints)
 *
 * How many captured endpoints each line accounts for, so the picker can say which
 * lines have field data. Stated as a count rather than as a "no data" marker: the
 * count is information, and marking a line that ships nothing as deficient is a
 * judgement the picker has no business making.
 */
export function lineEndpoints(perf, products) {
  const out = new Map();
  for (const p of products || []) {
    const n = fieldRows(perf, p?.id).reduce((t, r) => t + r.endpoints, 0);
    if (n > 0) out.set(p.id, n);
  }
  return out;
}

/**
 * shortUnit("% of one core, lifetime average since the sensor started") -> "%"
 *
 * A column head has room for a unit, not for a sentence. The producer's unit
 * strings are prose — they explain the measurement, which belongs in the caveats
 * and the tooltip, not in a header that has to stay one line tall.
 *
 * THE HEIGHT IS THE POINT. The four panels share one set of version rows, so a
 * head that wraps to two lines in one panel and three in another slides that
 * panel's rows out of step with its neighbours, and a reader scanning one version
 * across four metrics reads four different versions. The first build did exactly
 * that.
 */
export function shortUnit(unit) {
  const u = String(unit ?? "").split(",")[0].trim();
  if (/^%/.test(u)) return "%";
  if (/^MB\b/i.test(u)) return "MB";
  return u.length > 12 ? u.slice(0, 12) + "…" : u;
}

/**
 * benchmark(perf, productId) -> { lineLabel, major, row } | null
 *
 * The line a line's figures are READ AGAINST: the same axis, the lowest major
 * PRESENT IN THE CAPTURE below this one.
 *
 * IT DOES NOT CONSULT products.json, AND THAT IS THE POINT. The first version
 * did, which meant a chart could only draw a comparison if somebody added a
 * product line for the version being compared against — so one was added,
 * labelled "Linux Agent 2.x (EOL — field benchmark)". A row on the Product lines
 * page that carried no releases and no tickets, existing only to parameterise a
 * chart. alice caught it (2026-12-16): a product line is a place work is filed,
 * and nobody will ever file work against Dave's EOL 2.x.
 *
 * It was never necessary. The capture holds every agent version the fleet runs,
 * independent of the board's configuration, which is why the page can already
 * report the endpoints that are on no product line. The benchmark reads that.
 *
 * The rule this leaves behind: a display feature must not need a row in
 * products.json to work. That file is configuration with no version token and no
 * undo, on a board that is not a git repo — the worst place on the board to put
 * a chart's parameter.
 *
 * AGENT AXIS ONLY, deliberately. On the sensor axis a "major" is not one scale:
 * 8.17.0 is collector, a third-party collector, while 3.3.0.1 and 1.0.0.0 are
 * our probe sensor. Taking the lowest major across them is meaningless, and
 * comparing probe 3.x against probe 1.x is a like-for-like nobody has validated.
 * Absent, not zero: sensor-3.x shows no benchmark rather than a misleading one.
 */
export function benchmark(perf, productId) {
  const mine = lineAxis(productId);
  if (!mine || mine.axis !== AXIS_AGENT) return null;
  // THE PREDECESSOR THE FLEET ACTUALLY RUNS: among the majors below this one,
  // the one carrying the most endpoints — not merely the lowest.
  //
  // "Lowest" was wrong and would have failed quietly. The capture admits any
  // group of 5 endpoints or more, so a single dev or test build reporting 1.x
  // from six machines would have outranked 2.x's 1,706 and become the thing
  // every 3.x figure was read against. Nothing on the page would have said so.
  // Raised by the reviewer against 5fe0924.
  const byMajor = new Map();
  for (const g of perf?.groups || []) {
    const m = majorOf(groupVersion(g, mine.axis));
    if (m === null || m >= mine.major) continue;
    byMajor.set(m, (byMajor.get(m) || 0) + Number(g.endpoints || 0));
  }
  let major = null;
  for (const [m, n] of byMajor) {
    // Ties break to the LOWER major, so the choice is deterministic rather than
    // dependent on the order groups happen to appear in the capture.
    if (major === null || n > byMajor.get(major) || (n === byMajor.get(major) && m < major)) major = m;
  }
  if (major === null) return null;
  // The BIGGEST group of that major, named on the page — never a figure pooled
  // across its groups, because a median is not something you can average.
  let row = null;
  for (const r of rowsForAxisMajor(perf, mine.axis, major)) {
    if (!row || r.endpoints > row.endpoints) row = r;
  }
  if (!row) return null;
  return { lineLabel: `agent ${major}.x`, major, row };
}

/** One metric off a benchmark row, classified the same way as any other. */
export function benchmarkMetric(bench, name) {
  if (!bench) return null;
  const m = rowMetric(bench.row, name);
  const st = metricState(m);
  const ok = st.state === METRIC_VALUE;
  return {
    version: bench.row.version, paired: bench.row.paired, pairedLabel: bench.row.pairedLabel,
    endpoints: bench.row.endpoints, orgs: bench.row.orgs,
    lineLabel: bench.lineLabel,
    state: st.state, label: st.label, reason: st.reason,
    // An all-zero benchmark is "not reported", never a 0 baseline — 2.0.x reports
    // agent_cpu as 0 on every endpoint, and a 0 baseline would make every 3.x
    // figure look infinitely worse than a version that measures nothing.
    median: ok ? num(m.median) : null,
    p90: ok ? num(m.p90) : null,
  };
}
