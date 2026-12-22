import { test } from "node:test";
import assert from "node:assert/strict";
import {
  inReferenceSeries, referenceRecord, fieldRecords, buildNote, comparabilityNote,
  staleNote, isStale, headlineMetrics, missingMetrics, deltaLabel, numberLabel,
  metricLabel, summary, trend, gaps, compare, metricKeyId, sameMetric,
  BUILD_DIFFERS, BUILD_NOT_RECORDED, COMP_FIELD, COMP_NOT_COMPARABLE, COMP_UNKNOWN,
} from "./perf.js";

const metric = (name, phase, value, baseline, unit = "% of one core") => ({
  name, phase, unit, value,
  baseline: baseline ?? undefined,
  delta: baseline == null ? undefined : value - baseline,
});

const rec = (over = {}) => ({
  measured: "2026-12-02",
  baseline: "sensor-3.x@3.3.0.2",
  build: "sensor 0d68f81",
  host: "Ubuntu 20.04 box",
  method: "idle + load",
  evidence: "#180",
  limits: "file events not exercised (#225)",
  state: "measured",
  buildState: "match",
  comparability: "reference",
  metrics: [metric("sensor_cpu_mean", "load", 21.57, 21.25), metric("threads_peak", "load", 30, 28, "threads")],
  ...over,
});

const point = (version, over = {}) => ({
  version, status: "released", recorded: true, records: [rec()], ...over,
});

const reference = { host: "Ubuntu 20.04 box", method: "idle + load", headline: ["sensor_cpu_mean", "threads_peak"] };

// A record whose comparability is UNKNOWN belongs in the series: the line
// declares no reference, so we cannot claim the record differs from anything.
test("a record with unknown comparability stays in the series", () => {
  assert.equal(inReferenceSeries(rec({ comparability: COMP_UNKNOWN })), true);
  assert.equal(inReferenceSeries(rec({ comparability: COMP_NOT_COMPARABLE })), false);
  assert.equal(inReferenceSeries(rec({ comparability: COMP_FIELD })), false);
});

test("a field entry never speaks for a release", () => {
  const p = point("3.3.0.3", { records: [rec({ comparability: COMP_FIELD, host: "org 771" })] });
  assert.equal(referenceRecord(p), null);
  assert.equal(fieldRecords(p).length, 1);
});

// THE test for rule 3 on the frontend: an absent commit must never be described
// as a disagreement.
test("an absent release commit is not reported as a build mismatch", () => {
  const note = buildNote(rec({ buildState: BUILD_NOT_RECORDED }));
  assert.match(note, /records no commit/);
  assert.doesNotMatch(note, /differ/);
});

test("a real build mismatch says so, and a match says nothing", () => {
  assert.match(buildNote(rec({ buildState: BUILD_DIFFERS })), /different build/);
  assert.equal(buildNote(rec({ buildState: "match" })), "");
});

test("a carried record reads as stale and names the version it came from", () => {
  const r = rec({ state: "carried", fromVersion: "3.3.0.2" });
  assert.equal(isStale(r), true);
  assert.match(staleNote(r), /carried from 3\.3\.0\.2/);
  assert.match(staleNote(r), /not re-run/);
  assert.equal(staleNote(rec()), "");
});

test("comparability explains itself for every case that is not the reference", () => {
  assert.match(comparabilityNote(rec({ comparability: COMP_NOT_COMPARABLE })), /another host/);
  assert.match(comparabilityNote(rec({ comparability: COMP_FIELD })), /client/);
  assert.match(comparabilityNote(rec({ comparability: COMP_UNKNOWN })), /no reference host/);
  assert.equal(comparabilityNote(rec()), "");
});

// With no declaration the page must NOT invent a pick: it would be arbitrary,
// and it would change the day a metric is added.
test("headline metrics are empty when the line declares none", () => {
  assert.deepEqual(headlineMetrics(rec(), undefined), []);
  assert.deepEqual(headlineMetrics(rec(), { headline: [] }), []);
});

test("headline metrics come back in the declared order", () => {
  const got = headlineMetrics(rec(), { headline: ["threads_peak", "sensor_cpu_mean"] });
  assert.deepEqual(got.map((m) => m.name), ["threads_peak", "sensor_cpu_mean"]);
});

test("a declared headline metric the record lacks is dropped, not rendered empty", () => {
  const got = headlineMetrics(rec(), { headline: ["sensor_cpu_mean", "not_measured_here"] });
  assert.deepEqual(got.map((m) => m.name), ["sensor_cpu_mean"]);
});

// A renamed metric must be visible as missing, not silently absent.
test("a metric the series has and the record lacks is reported missing", () => {
  const r = rec({ metrics: [metric("sensor_cpu_mean", "load", 21.57, 21.25)] });
  const got = missingMetrics(
    [{ name: "sensor_cpu_mean", phase: "load" }, { name: "threads_peak", phase: "load" }], r);
  assert.deepEqual(got.map(metricLabel), ["threads_peak (load)"]);
  assert.deepEqual(missingMetrics([{ name: "SENSOR_CPU_MEAN", phase: "LOAD" }], r), []);
});

// The same name in another PHASE is a different measurement, so it is missing.
test("a metric present in another phase still counts as missing", () => {
  const r = rec({ metrics: [metric("sensor_cpu_mean", "load", 21.57, 21.25)] });
  const got = missingMetrics([{ name: "sensor_cpu_mean", phase: "idle" }], r);
  assert.deepEqual(got.map(metricLabel), ["sensor_cpu_mean (idle)"]);
});

test("a metric key is identified by name AND phase", () => {
  assert.equal(sameMetric({ name: "a", phase: "load" }, { name: "A", phase: "LOAD" }), true);
  assert.equal(sameMetric({ name: "a", phase: "load" }, { name: "a", phase: "idle" }), false);
  assert.notEqual(metricKeyId({ name: "a", phase: "load" }), metricKeyId({ name: "a", phase: "idle" }));
});

test("a delta is signed, and an absent delta is not a zero", () => {
  assert.equal(deltaLabel(0.32), "+0.32");
  assert.equal(deltaLabel(-0.15), "-0.15");
  assert.equal(deltaLabel(0), "0");
  assert.equal(deltaLabel(undefined), "");
  assert.equal(deltaLabel(null), "");
});

test("values keep the precision they were measured at", () => {
  assert.equal(numberLabel(21.57), "21.57");
  assert.equal(numberLabel(30), "30");
  assert.equal(numberLabel(undefined), "");
  assert.equal(metricLabel({ name: "sensor_cpu_mean", phase: "load" }), "sensor_cpu_mean (load)");
  assert.equal(metricLabel({ name: "x" }), "x");
});

test("a release with no record summarises as not recorded, never as zero or fine", () => {
  const s = summary({ version: "3.3.0.9", recorded: false }, reference);
  assert.equal(s.recorded, false);
  assert.equal(s.text, "not recorded");
});

test("the summary carries the headline numbers, the baseline and the limits", () => {
  const s = summary(point("3.3.0.3"), reference);
  assert.match(s.text, /measured 2026-12-02/);
  assert.match(s.text, /vs sensor-3\.x@3\.3\.0\.2/);
  assert.match(s.text, /sensor_cpu_mean \(load\) 21\.57 % of one core \(\+0\.32\)/);
  assert.match(s.text, /threads_peak \(load\) 30 threads \(\+2\)/);
  // The limit travels WITH the headline number — the whole point of rule 5.
  assert.match(s.limits, /file events not exercised/);
});

test("with no headline declared the summary still dates the run and says so", () => {
  const s = summary(point("3.3.0.3"), undefined);
  assert.equal(s.noHeadline, true);
  assert.match(s.text, /measured 2026-12-02/);
});

test("a release measured only on another host is not 'not recorded'", () => {
  const p = point("3.3.0.3", { records: [rec({ comparability: COMP_NOT_COMPARABLE, host: "a laptop" })] });
  const s = summary(p, reference);
  assert.equal(s.recorded, true);
  assert.equal(s.inSeries, false);
  assert.match(s.text, /not comparable/);
});

test("a release with only field measurements says that, counted", () => {
  const p = point("3.3.0.3", { records: [rec({ comparability: COMP_FIELD }), rec({ comparability: COMP_FIELD })] });
  const s = summary(p, reference);
  assert.match(s.text, /2 field measurements only/);
});

// The trend must keep unmeasured releases: the gaps are the point.
test("the trend keeps every release, measured or not", () => {
  const series = {
    product: "sensor-3.x",
    releases: [point("3.3.0.2"), { version: "3.3.0.3", recorded: false }, point("3.3.0.4")],
  };
  const rows = trend(series, { name: "sensor_cpu_mean", phase: "load" });
  assert.deepEqual(rows.map((r) => r.version), ["3.3.0.2", "3.3.0.3", "3.3.0.4"]);
  assert.equal(rows[1].recorded, false);
  assert.equal(rows[1].inSeries, false);
  assert.equal(rows[0].value, 21.57);
});

test("a record missing the trend's metric is marked missing, not dropped", () => {
  const series = { releases: [point("3.3.0.2", { records: [rec({ metrics: [metric("threads_peak", "load", 30, 28)] })] })] };
  const rows = trend(series, { name: "sensor_cpu_mean", phase: "load" });
  assert.equal(rows.length, 1);
  assert.equal(rows[0].missing, true);
  assert.equal(rows[0].value, null);
});

test("gaps counts what has never been measured", () => {
  const series = {
    releases: [
      point("3.3.0.2"),
      { version: "3.3.0.3", recorded: false },
      { version: "3.3.0.4", recorded: false },
      point("3.3.0.5", { records: [rec({ state: "carried", fromVersion: "3.3.0.2" })] }),
      point("3.3.0.6", { records: [rec({ comparability: COMP_FIELD })] }),
    ],
  };
  const g = gaps(series);
  assert.equal(g.total, 5);
  assert.equal(g.recorded, 3);
  assert.equal(g.unmeasured, 2);
  assert.equal(g.inSeries, 2);   // the field-only release has no series record
  assert.equal(g.stale, 1);
});

test("comparing two releases uses the union of their metrics", () => {
  const series = {
    releases: [
      point("3.3.0.2", { records: [rec({ metrics: [metric("sensor_cpu_mean", "load", 21.25)] })] }),
      point("3.3.0.3", { records: [rec({ metrics: [metric("sensor_cpu_mean", "load", 21.57), metric("threads_peak", "load", 30, null, "threads")] })] }),
    ],
  };
  const c = compare(series, "3.3.0.2", "3.3.0.3");
  assert.equal(c.rows.length, 2);
  const cpu = c.rows.find((r) => r.name === "sensor_cpu_mean");
  assert.equal(cpu.a, 21.25);
  assert.equal(cpu.b, 21.57);
  assert.ok(Math.abs(cpu.delta - 0.32) < 0.001);
  // Present in one and missing in the other is the interesting case, so the
  // union keeps it instead of an intersection hiding it.
  const threads = c.rows.find((r) => r.name === "threads_peak");
  assert.equal(threads.missingA, true);
  assert.equal(threads.a, null);
  assert.equal(threads.delta, null);
});

test("comparing against a release with no record says so rather than showing blanks", () => {
  const series = { releases: [point("3.3.0.2"), { version: "3.3.0.3", recorded: false }] };
  const c = compare(series, "3.3.0.2", "3.3.0.3");
  assert.equal(c.hasA, true);
  assert.equal(c.hasB, false);
});

// The defect the page showed: sensor_cpu_mean exists for BOTH phases, and
// matching on the name alone plotted the idle figure (1.09) where the reader
// asked for the load one (21.57) — because "idle" sorts first.
test("the trend plots the phase that was asked for, not the first one by name", () => {
  const both = rec({
    metrics: [
      metric("sensor_cpu_mean", "idle", 1.09, 0.99),
      metric("sensor_cpu_mean", "load", 21.57, 21.25),
    ],
  });
  const series = { releases: [point("3.3.0.3", { records: [both] })] };
  assert.equal(trend(series, { name: "sensor_cpu_mean", phase: "load" })[0].value, 21.57);
  assert.equal(trend(series, { name: "sensor_cpu_mean", phase: "idle" })[0].value, 1.09);
});
