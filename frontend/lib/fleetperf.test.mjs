import test from "node:test";
import assert from "node:assert/strict";
import {
  metricState, hasValue, lineAxis, groupsForLine, fieldRows, metricNames, rowMetric,
  metricUnit, coverage, unmatched, fieldTrend, numberLabel, pct,
  METRIC_ABSENT, METRIC_NOT_SENT, METRIC_NO_VALUE, METRIC_VALUE, AXIS_AGENT, AXIS_SENSOR,
} from "./fleetperf.js";

// A metric in the shape the producer writes. The default is a healthy one; each
// test overrides only the part it is about.
const metric = (over = {}) => ({
  name: "agent_cpu", unit: "% of one core", reported: 10, notReported: 0, zero: 0,
  median: 0.04, p90: 0.2, p99: 0.5, max: 1.0, ...over,
});

const group = (over = {}) => ({
  agentVersion: "3.3.0.6", sensorVersion: "3.3.0.1", sensorKind: "probe (eBPF)",
  endpoints: 10, orgs: 2, metrics: [metric()], ...over,
});

// The real capture's population, so the reconciliation test is about real numbers.
const board = (over = {}) => ({
  present: true, schema: "fleet-perf/1", capturedAt: "2026-12-16T08:32:24Z",
  population: { endpoints: 59301, linux: 2405, alive: 2317, aliveWindowDays: 7,
                ourOrgsExcluded: 91, groupMinEndpoints: 5, inSmallGroups: 29 },
  caveats: ["CPU is a lifetime average since the process started."],
  groups: [], historyDates: [], history: [], ...over,
});

// ------------------------------------------------------------ the three nothings

test("a measured metric reports its value", () => {
  const s = metricState(metric());
  assert.equal(s.state, METRIC_VALUE);
  assert.equal(s.label, "", "a real measurement needs no words in place of a number");
  assert.ok(hasValue(metric()));
});

// THE trap. Agent 2.0.x, 3.1.0.18 and 3.2.0.4 report agent_cpu as 0 on every
// endpoint. That is not an agent that costs nothing.
test("every endpoint reporting zero means the version does not send the field", () => {
  const s = metricState(metric({ reported: 97, zero: 97, median: null, p90: null, p99: null, max: null }));
  assert.equal(s.state, METRIC_NOT_SENT);
  assert.equal(s.label, "not reported by this version");
  assert.match(s.reason, /all 97 endpoints report 0/);
  assert.equal(hasValue(metric({ reported: 97, zero: 97, median: null })), false);
});

test("a group where nobody sent the field is not sent either, and says how many", () => {
  const s = metricState(metric({ reported: 0, notReported: 97, zero: 0, median: null }));
  assert.equal(s.state, METRIC_NOT_SENT);
  assert.match(s.reason, /none of the 97 endpoints/);
});

// An all-zero metric ALSO has a null median, so the order of the two checks is
// what decides which of two true statements the reader gets. "not reported by this
// version" names the cause; "no value recorded" sounds like a hole in the capture.
test("an all-zero metric is reported as not sent, not as a missing value", () => {
  const s = metricState(metric({ reported: 5, zero: 5, median: null }));
  assert.equal(s.state, METRIC_NOT_SENT);
  assert.notEqual(s.state, METRIC_NO_VALUE);
});

test("a null median is never a zero", () => {
  // Reported, some non-zero endpoints counted, yet no median: not a 0.
  const s = metricState(metric({ reported: 10, zero: 3, median: null }));
  assert.equal(s.state, METRIC_NO_VALUE);
  assert.equal(s.label, "no value recorded");
  assert.equal(numberLabel(null), "");
});

test("a metric absent from the capture is absent, not zero", () => {
  const s = metricState(null);
  assert.equal(s.state, METRIC_ABSENT);
  assert.equal(s.label, "not in this capture");
});

test("a null p99 renders as nothing at all", () => {
  // p99 is null below 100 non-zero values, which is most groups.
  assert.equal(numberLabel(metric({ p99: null }).p99), "");
  assert.equal(numberLabel(0), "0", "a real zero still prints — it is a measurement");
});

// ------------------------------------------------------------- line -> groups

test("an agent line takes the agent major, a sensor line the sensor major", () => {
  assert.deepEqual(lineAxis("agent-3.x"), { axis: AXIS_AGENT, major: 3 });
  assert.deepEqual(lineAxis("sensor-3.x"), { axis: AXIS_SENSOR, major: 3 });
  assert.deepEqual(lineAxis("agent-4.x"), { axis: AXIS_AGENT, major: 4 });
});

// A line whose id does not say which version it is about gets NO groups. The
// alternative — guessing — would attach customer machines to the wrong line with
// nothing on the page showing that it had.
test("a line that does not name a version axis claims no groups", () => {
  for (const id of ["logserver", "support", "build-box", "sensor-config", "", null]) {
    assert.equal(lineAxis(id), null, `${id} should not resolve to an axis`);
  }
  const b = board({ groups: [group()] });
  assert.deepEqual(groupsForLine(b.groups, "logserver"), []);
  assert.deepEqual(fieldRows(b, "sensor-config"), []);
});

test("groups are filtered by the line's own version, not the other one", () => {
  const b = board({ groups: [
    group({ agentVersion: "3.3.0.6", sensorVersion: "8.17.0", sensorKind: "collector" }),
    group({ agentVersion: "2.1.0.0", sensorVersion: "8.17.0", sensorKind: "collector" }),
    group({ agentVersion: "3.3.0.5", sensorVersion: "3.3.0.1" }),
  ]});
  assert.deepEqual(groupsForLine(b.groups, "agent-3.x").map((g) => g.agentVersion),
    ["3.3.0.6", "3.3.0.5"]);
  // The sensor line takes only the eBPF sensor 3.x — collector 8.17.0 is major 8
  // and belongs to neither sensor-3.x nor sensor-4.x.
  assert.deepEqual(groupsForLine(b.groups, "sensor-3.x").map((g) => g.sensorVersion),
    ["3.3.0.1"]);
});

test("a row leads with the line's version and carries the one it was paired with", () => {
  const b = board({ groups: [group({ agentVersion: "3.3.0.6", sensorVersion: "3.3.0.2" })] });
  const [agentRow] = fieldRows(b, "agent-3.x");
  assert.equal(agentRow.version, "3.3.0.6");
  assert.equal(agentRow.paired, "3.3.0.2");
  assert.equal(agentRow.pairedLabel, "sensor");
  const [sensorRow] = fieldRows(b, "sensor-3.x");
  assert.equal(sensorRow.version, "3.3.0.2");
  assert.equal(sensorRow.paired, "3.3.0.6");
  assert.equal(sensorRow.pairedLabel, "agent");
});

// A version runs on several sensor pairings, and the groups must NOT be merged: a
// median cannot be averaged, and summing percentiles would invent a statistic.
test("two pairings of one version stay two rows", () => {
  const b = board({ groups: [
    group({ agentVersion: "3.3.0.6", sensorVersion: "3.3.0.2", endpoints: 21, orgs: 12 }),
    group({ agentVersion: "3.3.0.6", sensorVersion: "8.17.0", endpoints: 45, orgs: 8 }),
  ]});
  const rows = fieldRows(b, "agent-3.x");
  assert.equal(rows.length, 2);
  assert.deepEqual(rows.map((r) => r.paired), ["3.3.0.2", "8.17.0"]);
  assert.notEqual(rows[0].key, rows[1].key, "the key must separate the pairings");
});

test("endpoints and orgs travel with every row", () => {
  const b = board({ groups: [group({ endpoints: 59, orgs: 4 })] });
  const [r] = fieldRows(b, "agent-3.x");
  assert.equal(r.endpoints, 59);
  assert.equal(r.orgs, 4, "a p90 over 59 endpoints in 4 orgs may be one busy customer");
});

test("metric names and units come off the line's own groups", () => {
  const b = board({ groups: [group({ metrics: [
    metric({ name: "sensor_cpu", unit: "% of one core" }),
    metric({ name: "sensor_rss", unit: "MB" }),
  ]})]});
  assert.deepEqual(metricNames(b, "agent-3.x"), ["sensor_cpu", "sensor_rss"]);
  assert.equal(metricUnit(b, "agent-3.x", "sensor_rss"), "MB");
  assert.equal(metricUnit(b, "agent-3.x", "nope"), "");
  assert.equal(rowMetric(fieldRows(b, "agent-3.x")[0], "sensor_rss").unit, "MB");
});

// ------------------------------------------------------------------- coverage

test("coverage reconciles against the capture's own population", () => {
  // The real identity: 2317 alive - 91 ours - 29 in small groups = 2197 grouped.
  const b = board({ groups: [
    group({ agentVersion: "3.3.0.6", endpoints: 1000, orgs: 9 }),
    group({ agentVersion: "2.1.0.0", sensorVersion: "8.17.0", endpoints: 1197, orgs: 59 }),
  ]});
  const c = coverage(b, "agent-3.x");
  assert.equal(c.grouped, 2197);
  assert.equal(c.reconciles, true);
  assert.equal(c.endpoints, 1000, "only the line's own groups count toward the line");
  assert.equal(c.share, 1000 / 2197, "the share is of what was grouped, which adds up");
  assert.equal(c.maxOrgs, 9, "orgs are not summed across groups — one customer runs several versions");
});

test("a population that does not add up says so rather than rendering a share anyway", () => {
  const b = board({
    population: { alive: 2317, ourOrgsExcluded: 91, inSmallGroups: 29 },
    groups: [group({ endpoints: 5 })],  // 5, not 2197
  });
  assert.equal(coverage(b, "agent-3.x").reconciles, false);
});

test("coverage on an empty capture divides by nothing", () => {
  const c = coverage(board(), "agent-3.x");
  assert.equal(c.endpoints, 0);
  assert.equal(c.share, null, "no share rather than a 0%");
});

// --------------------------------------------------------------- the unowned

// Agent 2.x is about 1,650 of the 2,317 alive endpoints and has NO product line —
// we do not own 2.x. Shown per line and nowhere else, two thirds of the fleet would
// vanish from a page about the fleet, taking the finding that motivated the ticket
// (agent CPU 2.x ~0.77 % against 3.x ~0.05 %) with it.
test("groups on no product line are counted, not dropped", () => {
  const products = [{ id: "agent-3.x" }, { id: "sensor-3.x" }, { id: "logserver" }];
  const b = board({ groups: [
    group({ agentVersion: "3.3.0.6", sensorVersion: "3.3.0.1", endpoints: 21 }),
    group({ agentVersion: "2.1.0.0", sensorVersion: "8.17.0", endpoints: 849 }),
    group({ agentVersion: "2.1.2.0", sensorVersion: "8.17.0", endpoints: 806 }),
  ]});
  const u = unmatched(b, products);
  assert.equal(u.groups, 2);
  assert.equal(u.endpoints, 1655);
  assert.deepEqual(u.versions, ["2.1.0.0", "2.1.2.0"]);
});

test("a group claimed by any line is not unmatched", () => {
  const b = board({ groups: [group({ agentVersion: "3.3.0.6", sensorVersion: "8.17.0" })] });
  // Claimed by agent-3.x on the agent axis, even though no sensor line wants
  // collector 8.17.0. Being on one line is enough.
  assert.equal(unmatched(b, [{ id: "agent-3.x" }]).groups, 0);
  assert.equal(unmatched(b, [{ id: "sensor-3.x" }]).groups, 1);
});

// ----------------------------------------------------------------- the trend

test("a trend with no history is empty, not a flat line", () => {
  const t = fieldTrend(board({ groups: [group()] }), "agent-3.x", "agent_cpu");
  assert.deepEqual(t.dates, []);
  assert.deepEqual(t.rows, []);
});

test("a trend is per version group, never one line across the fleet", () => {
  const b = board({ history: [
    { date: "2026-12-15", groups: [
      group({ agentVersion: "3.3.0.5", metrics: [metric({ median: 0.06 })] }),
      group({ agentVersion: "3.3.0.6", metrics: [metric({ median: 0.08 })] }),
    ]},
    { date: "2026-12-16", groups: [
      group({ agentVersion: "3.3.0.6", metrics: [metric({ median: 0.05 })] }),
    ]},
  ]});
  const t = fieldTrend(b, "agent-3.x", "agent_cpu");
  assert.deepEqual(t.dates, ["2026-12-15", "2026-12-16"]);
  assert.equal(t.rows.length, 2, "one row per version group, not one row for the line");
  const byVersion = Object.fromEntries(t.rows.map((r) => [r.version, r]));
  assert.deepEqual(byVersion["3.3.0.6"].points.map((p) => p && p.median), [0.08, 0.05]);
  // 3.3.0.5 left the field on the 16th. That is the rollout, and it is null — not
  // carried forward, and not interpolated.
  assert.deepEqual(byVersion["3.3.0.5"].points.map((p) => p && p.median), [0.06, null]);
});

test("a trend point on an all-zero metric carries no median", () => {
  const b = board({ history: [
    { date: "2026-12-16", groups: [group({ agentVersion: "3.2.0.4",
      metrics: [metric({ reported: 17, zero: 17, median: null })] })] },
  ]});
  // Asked for as an agent-3.x version, which 3.2.0.4 is.
  const t = fieldTrend(b, "agent-3.x", "agent_cpu");
  assert.equal(t.rows[0].points[0].state, METRIC_NOT_SENT);
  assert.equal(t.rows[0].points[0].median, null);
});

// ------------------------------------------------------------------ labelling

test("numbers keep the precision a reader would quote", () => {
  assert.equal(numberLabel(0.04), "0.04");
  assert.equal(numberLabel(115.04), "115.04");
  assert.equal(numberLabel(30), "30");
  assert.equal(numberLabel(undefined), "");
});

test("a share that rounds to nothing says so rather than showing 0%", () => {
  assert.equal(pct(0.5), "50%");
  assert.equal(pct(0.0004), "<0.1%");
  assert.equal(pct(0), "0%");
  assert.equal(pct(null), "");
});

// ---------------------------------------------------------------- the chart

import { chartRows, largestGroup, lineEndpoints, shortUnit } from "./fleetperf.js";

// The real capture's sensor_cpu rows for agent-3.x, so the scale and the
// outlier rule are exercised against the shape they actually meet: thirteen
// groups, spreads of 4x to 9x as a matter of course, and one row that is not
// like the others.
const SENSOR_CPU = [
  ["3.3.0.6", "8.17.0",  45,  8, 2.1,  8.94],
  ["3.3.0.6", "3.3.0.2", 20, 11, 0.93, 5.0],
  ["3.3.0.5", "8.17.0",   6,  3, 0.89, 14.23],
  ["3.3.0.5", "3.3.0.1", 195, 5, 0.9,  7.21],
  ["3.3.0.3", "3.3.0.1",  57, 3, 2.21, 31.94],
  ["3.3.0.2", "3.3.0.1",   7, 1, 2.62, 9.36],
  ["3.3.0.1", "3.3.0.1",   7, 2, 1.17, 5.33],
  ["3.2.0.12", "8.17.0",   7, 4, 1.18, 1.55],
  ["3.2.0.12", "3.1.0.20", 9, 4, 1.06, 9.67],
  ["3.2.0.8", "8.17.0",   38, 8, 1.34, 5.44],
  ["3.2.0.8", "3.1.0.20", 41, 5, 1.4,  4.13],
  ["3.2.0.4", "3.1.0.20", 16, 5, 1.43, 4.51],
  ["3.1.0.18", "1.0.0.0", 43, 2, 1.21, 4.26],
];
// A VERSION IS NOT A ROW IDENTITY: 3.3.0.6 runs with two different sensors, so a
// lookup by version alone silently keeps whichever came last.
const pick = (c, version, paired) =>
  c.rows.find((r) => r.version === version && r.paired === paired);

const chartBoard = () => board({ groups: [
  ...SENSOR_CPU.map(([a, sv, eps, orgs, med, p90]) => group({
    agentVersion: a, sensorVersion: sv, endpoints: eps, orgs,
    metrics: [metric({ name: "sensor_cpu", unit: "% of one core", median: med, p90, p99: null, max: p90 * 3 })],
  })),
  // The two versions that report agent_cpu as 0 on every endpoint also appear
  // above with a real sensor_cpu — a version can report one metric and not
  // another, which is exactly the real shape.
  group({ agentVersion: "3.0.0.1", sensorVersion: "1.0.0.0", endpoints: 16, orgs: 5,
          metrics: [metric({ name: "sensor_cpu", reported: 16, zero: 16, median: null, p90: null })] }),
]});

test("the scale is the largest value any row actually has", () => {
  const c = chartRows(chartBoard(), "agent-3.x", "sensor_cpu");
  assert.equal(c.max, 31.94, "the widest p90 sets the scale");
  assert.equal(pick(c, "3.3.0.3", "3.3.0.1").p90At, 1, "the widest row reaches the end");
  assert.ok(Math.abs(pick(c, "3.3.0.6", "8.17.0").medianAt - 2.1 / 31.94) < 1e-12);
});

// A null must not read as a 0 position. A dot at the left edge IS a measurement of
// zero, which is the one thing these versions did not report.
test("a not-reported row gets no position at all, not a zero one", () => {
  const c = chartRows(chartBoard(), "agent-3.x", "sensor_cpu");
  const none = c.rows.find((r) => r.version === "3.0.0.1");
  assert.equal(none.state, METRIC_NOT_SENT);
  assert.equal(none.medianAt, null, "null, never 0 — 0 would draw a mark");
  assert.equal(none.p90At, null);
  assert.equal(none.label, "not reported by this version");
});

test("a not-reported row does not widen the scale", () => {
  const b = board({ groups: [
    group({ metrics: [metric({ name: "c", median: 1, p90: 2 })] }),
    group({ agentVersion: "3.3.0.5", metrics: [metric({ name: "c", reported: 9, zero: 9, median: null, p90: null })] }),
  ]});
  assert.equal(chartRows(b, "agent-3.x", "c").max, 2);
});

test("a metric nothing reports has no scale, and divides by nothing", () => {
  const b = board({ groups: [
    group({ metrics: [metric({ name: "c", reported: 9, zero: 9, median: null, p90: null })] }),
  ]});
  const c = chartRows(b, "agent-3.x", "c");
  assert.equal(c.max, 0);
  assert.equal(c.rows[0].medianAt, null, "no max means no position — never NaN or Infinity");
});

// Relative to its peers, which is what "outlier" means here, and stated as a
// comparison rather than a judgement.
test("a p90 far above the line's typical one stands out; the ordinary ones do not", () => {
  const c = chartRows(chartBoard(), "agent-3.x", "sensor_cpu");
  const odd = pick(c, "3.3.0.3", "3.3.0.1");
  assert.equal(c.typical, 5.44, "the median p90 across the line");
  assert.equal(odd.standsOut, true, "31.94 against a typical 5.44");
  assert.equal(pick(c, "3.3.0.6", "8.17.0").standsOut, false, "8.94 is an ordinary spread here");
  assert.equal(pick(c, "3.3.0.5", "8.17.0").standsOut, false, "even 14.23 is not 3x the typical");
  assert.equal(c.rows.filter((r) => r.standsOut).length, 1, "one row, not ten");
  assert.equal(odd.orgs, 3, "the org count travels with it — 3 orgs may be one busy customer");
  // Nothing in the row calls it bad. Higher is worse for CPU and better for
  // throughput, and this page cannot know which it is looking at.
  assert.ok(!("bad" in odd) && !("severity" in odd));
});

// The first attempt used p90/median >= 4 and fired on 10 of 13 real rows. A
// marker that marks almost everything marks nothing.
test("the ordinary four-to-nine-fold spreads are not all flagged", () => {
  const b = board({ groups: [4.26, 8.0, 9.1, 5.2, 4.4, 6.0].map((mult, i) =>
    group({ agentVersion: `3.3.0.${i}`, sensorVersion: "3.3.0.1",
            metrics: [metric({ name: "c", median: 2, p90: 2 * mult })] })) });
  const flagged = chartRows(b, "agent-3.x", "c").rows.filter((r) => r.standsOut);
  assert.equal(flagged.length, 0, "a whole line of ordinary spreads flags nothing");
});

// A lone row is not an outlier from itself.
test("below a peer group nothing stands out", () => {
  const b = board({ groups: [
    group({ agentVersion: "3.3.0.1", metrics: [metric({ name: "c", median: 1, p90: 2 })] }),
    group({ agentVersion: "3.3.0.2", metrics: [metric({ name: "c", median: 1, p90: 900 })] }),
  ]});
  const c = chartRows(b, "agent-3.x", "c");
  assert.equal(c.typical, null, "two rows is not a peer group");
  assert.ok(c.rows.every((r) => !r.standsOut));
});

test("a row with no p90 keeps its median and stands out from nothing", () => {
  const b = board({ groups: [group({ metrics: [metric({ name: "c", median: 5, p90: null })] })] });
  const [r] = chartRows(b, "agent-3.x", "c").rows;
  assert.equal(r.medianAt, 1, "the median alone sets the scale");
  assert.equal(r.p90At, null);
  assert.equal(r.standsOut, false);
});

// The biggest group, not the newest: a median over 7 machines is not the line's cost.
test("the headline group is the biggest, not the newest", () => {
  const g = largestGroup(chartBoard(), "agent-3.x");
  assert.equal(g.version, "3.3.0.5");
  assert.equal(g.endpoints, 195, "195 endpoints, not the newest version's 20");
  assert.equal(largestGroup(board(), "agent-3.x"), null);
});

test("the picker learns which lines have field endpoints, and how many", () => {
  const b = board({ groups: [
    group({ agentVersion: "3.3.0.6", sensorVersion: "3.3.0.1", endpoints: 45 }),
    group({ agentVersion: "2.1.0.0", sensorVersion: "8.17.0", endpoints: 849 }),
  ]});
  const m = lineEndpoints(b, [{ id: "agent-3.x" }, { id: "sensor-3.x" }, { id: "support" }]);
  assert.equal(m.get("agent-3.x"), 45);
  assert.equal(m.get("sensor-3.x"), 45, "the eBPF sensor 3.x group counts on the sensor line too");
  // A line with no field data is ABSENT, not 0: the picker says nothing about it
  // rather than marking a line that ships nothing as deficient.
  assert.equal(m.has("support"), false);
});

// A head that wraps to a different height in one panel slides its rows out of
// step with its neighbours, and the four panels share one set of version rows.
test("a unit in a column head is a unit, not the sentence that explains it", () => {
  assert.equal(shortUnit("% of one core, lifetime average since the sensor started"), "%");
  assert.equal(shortUnit("MB"), "MB");
  assert.equal(shortUnit("MB, resident"), "MB");
  assert.equal(shortUnit(""), "");
  assert.equal(shortUnit(null), "");
  assert.ok(shortUnit("some other very long unit indeed").length <= 13);
});

// ------------------------------------------------------------- the benchmark
//
// REWRITTEN 2026-12-16. These used to pass a products.json list in, because the
// benchmark resolved the line to compare against out of the board's product
// lines — which is why an "agent-2.x (EOL — field benchmark)" line existed at
// all. alice called that out: a product line is a place work is filed, and that
// row carried no releases and no tickets. The capture already holds every agent
// version the fleet runs, so the benchmark reads that and products.json is no
// longer involved.

import { benchmark, benchmarkMetric } from "./fleetperf.js";

// The real 2.x groups. 2.1.0.0 is the biggest and reports every metric; the
// 2.0.x pair report agent_cpu as 0 on every endpoint they run on.
const withTwoX = () => board({ groups: [
  ...chartBoard().groups,
  group({ agentVersion: "2.1.0.0", sensorVersion: "8.17.0", sensorKind: "collector",
          endpoints: 848, orgs: 58,
          metrics: [metric({ name: "sensor_cpu", median: 0.85, p90: 7.12 }),
                    metric({ name: "agent_cpu", median: 0.77, p90: 2.27 })] }),
  group({ agentVersion: "2.1.2.0", sensorVersion: "8.17.0", sensorKind: "collector",
          endpoints: 761, orgs: 69,
          metrics: [metric({ name: "sensor_cpu", median: 1.45, p90: 9.55 }),
                    metric({ name: "agent_cpu", median: 0.75, p90: 2.25 })] }),
  group({ agentVersion: "2.0.1.0", sensorVersion: "8.17.0", sensorKind: "collector",
          endpoints: 88, orgs: 13,
          metrics: [metric({ name: "sensor_cpu", median: 1.65, p90: 7.68 }),
                    metric({ name: "agent_cpu", reported: 88, zero: 88, median: null, p90: null })] }),
]});

test("a line is read against the lowest major in the CAPTURE, not in products.json", () => {
  const b = benchmark(withTwoX(), "agent-3.x");
  assert.equal(b.major, 2);
  assert.equal(b.lineLabel, "agent 2.x");
  // THE BIGGEST GROUP of that major, named — not a figure pooled across the
  // four, because a median is not something you can average.
  assert.equal(b.row.version, "2.1.0.0");
  assert.equal(b.row.endpoints, 848, "848 of the 1,706 2.x endpoints");
  assert.equal(b.row.orgs, 58);
});

// The point of the rewrite: no board configuration is consulted at all, so the
// comparison cannot be switched off by editing the Product lines page.
test("the benchmark takes no product list and needs no line to exist", () => {
  assert.equal(benchmark.length, 2, "perf and productId only");
  const b = benchmark(withTwoX(), "agent-3.x");
  assert.ok(b, "agent-2.x is not a product line here, and the benchmark is still drawn");
  assert.equal(b.lineId, undefined, "there is no line id to report");
});

test("nothing older in the capture means no benchmark", () => {
  assert.equal(benchmark(withTwoX(), "agent-2.x"), null, "2.x IS the lowest major");
  assert.equal(benchmark(chartBoard(), "agent-3.x"), null, "a capture with only 3.x");
  assert.equal(benchmark(withTwoX(), "support"), null, "not a versioned line at all");
});

// A "major" is not one scale on the sensor axis: 8.17.0 is collector, a
// third-party collector, while 3.3.0.1 and 1.0.0.0 are our probe sensor. Taking
// the lowest across them is meaningless, so it is absent rather than misleading.
test("the sensor axis gets no benchmark, deliberately", () => {
  assert.equal(benchmark(withTwoX(), "sensor-3.x"), null);
});

// The reason this is worth putting on the page at all.
test("the benchmark lands on the panel's own scale", () => {
  const perf = withTwoX();
  const b = benchmark(perf, "agent-3.x");
  const alone = chartRows(perf, "agent-3.x", "agent_cpu");
  const c = chartRows(perf, "agent-3.x", "agent_cpu", b);
  assert.ok(c.max > alone.max, "the benchmark widens the scale rather than overflowing it");
  assert.equal(c.max, 2.27, "2.x's p90");
  assert.equal(c.bench.median, 0.77);
  assert.ok(c.bench.medianAt > 0.3 && c.bench.medianAt <= 1);
  // Every 3.x row is now a sliver, and that is the finding, not a defect.
  assert.ok(c.rows.every((r) => r.medianAt === null || r.medianAt < 0.1));
});

// 2.0.x reports agent_cpu as 0 on every endpoint. A 0 baseline would make every
// 3.x figure look infinitely worse than a version that measures nothing at all.
test("an all-zero benchmark is not reported, never a zero baseline", () => {
  const perf = board({ groups: [
    group({ agentVersion: "3.3.0.6", metrics: [metric({ name: "agent_cpu", median: 0.05, p90: 0.09 })] }),
    group({ agentVersion: "2.0.1.0", sensorVersion: "8.17.0", endpoints: 88, orgs: 13,
            metrics: [metric({ name: "agent_cpu", reported: 88, zero: 88, median: null, p90: null })] }),
  ]});
  const c = chartRows(perf, "agent-3.x", "agent_cpu", benchmark(perf, "agent-3.x"));
  assert.equal(c.bench.state, METRIC_NOT_SENT);
  assert.equal(c.bench.label, "not reported by this version");
  assert.equal(c.bench.median, null);
  assert.equal(c.bench.medianAt, null, "null, never 0 — a 0 would draw a baseline mark");
  assert.equal(c.max, 0.09, "and it does not widen the scale either");
});

// It belongs to another major. Letting it set what is typical here would judge
// this line's rows against the version they exist to be compared with.
test("the benchmark does not decide what is typical on this line", () => {
  const perf = withTwoX();
  const b = benchmark(perf, "agent-3.x");
  const a = chartRows(perf, "agent-3.x", "sensor_cpu");
  const c = chartRows(perf, "agent-3.x", "sensor_cpu", b);
  assert.equal(a.typical, c.typical);
  assert.deepEqual(a.rows.map((r) => r.standsOut), c.rows.map((r) => r.standsOut));
});

test("benchmarkMetric on nothing is nothing", () => {
  assert.equal(benchmarkMetric(null, "agent_cpu"), null);
});

// Raised by the reviewer against 5fe0924. The capture admits any group of 5
// endpoints or more, so "the lowest major below mine" let a single dev build
// become the thing every 3.x figure was read against.
test("the benchmark is the predecessor the fleet RUNS, not merely the lowest major", () => {
  const perf = board({ groups: [
    ...withTwoX().groups,
    // Six machines somewhere still reporting 1.x. Over the floor, so the capture
    // keeps it; nowhere near what 2.x carries.
    group({ agentVersion: "1.4.0.0", sensorVersion: "8.17.0", sensorKind: "collector",
            endpoints: 6, orgs: 1,
            metrics: [metric({ name: "agent_cpu", median: 9.9, p90: 14.2 })] }),
  ]});
  const b = benchmark(perf, "agent-3.x");
  assert.equal(b.major, 2, "2.x carries 1697 endpoints; 1.x carries 6");
  assert.equal(b.row.version, "2.1.0.0");
  // And the stray build does not get to set the scale either.
  assert.equal(chartRows(perf, "agent-3.x", "agent_cpu", b).max, 2.27);
});

test("a tie between majors breaks to the lower one, deterministically", () => {
  const mk = (v, n) => group({ agentVersion: v, sensorVersion: "8.17.0", endpoints: n, orgs: 1,
    metrics: [metric({ name: "agent_cpu", median: 1, p90: 2 })] });
  const rows = [mk("3.3.0.6", 10), mk("2.1.0.0", 50), mk("1.4.0.0", 50)];
  // Same groups, opposite order in the capture: the answer must not move.
  assert.equal(benchmark(board({ groups: rows }), "agent-3.x").major, 1);
  assert.equal(benchmark(board({ groups: [...rows].reverse() }), "agent-3.x").major, 1);
});

// fieldRows and the benchmark share one mapping now; this pins them together.
test("a line's own rows and the same major read through the benchmark path agree", () => {
  const perf = withTwoX();
  const viaLine = fieldRows(perf, "agent-2.x");       // not a product line; still an axis+major
  const viaBench = benchmark(perf, "agent-3.x");
  const biggest = viaLine.reduce((a, r) => (!a || r.endpoints > a.endpoints ? r : a), null);
  assert.deepEqual(viaBench.row, biggest, "one row shape, one filter, one mapping");
});
