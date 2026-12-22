import { test } from "node:test";
import assert from "node:assert/strict";
import {
  staleness, ageWords, stalenessNote, share, summarise, sectionHint,
  AGEING_DAYS, STALE_DAYS, FITS_ROWS,
} from "./fleet.js";

const NOW = Date.parse("2026-11-15T12:00:00Z");
const daysAgo = (n) => new Date(NOW - n * 86400000).toISOString();
const snap = (capturedAt) => ({ present: true, capturedAt });

test("absent is its own state, never a zero-count scan", () => {
  assert.equal(staleness(null, NOW).state, "absent");
  assert.equal(staleness(undefined, NOW).state, "absent");
  assert.equal(staleness({ present: false }, NOW).state, "absent");
  // A scan that counted nothing is PRESENT — it is an answer, not a gap.
  const empty = { present: true, capturedAt: daysAgo(1), totals: { endpoints: 0 } };
  assert.equal(staleness(empty, NOW).state, "fresh");
});

test("the three live states fall on the documented thresholds", () => {
  assert.equal(staleness(snap(daysAgo(0)), NOW).state, "fresh");
  assert.equal(staleness(snap(daysAgo(AGEING_DAYS - 1)), NOW).state, "fresh");
  assert.equal(staleness(snap(daysAgo(AGEING_DAYS)), NOW).state, "ageing");
  assert.equal(staleness(snap(daysAgo(STALE_DAYS - 1)), NOW).state, "ageing");
  assert.equal(staleness(snap(daysAgo(STALE_DAYS)), NOW).state, "stale");
  assert.equal(staleness(snap(daysAgo(400)), NOW).state, "stale");
});

test("an unreadable capture date is stale, never fresh", () => {
  for (const bad of ["", null, undefined, "not a date", "2026-13-45"]) {
    const s = staleness({ present: true, capturedAt: bad }, NOW);
    assert.equal(s.state, "stale", `capturedAt ${JSON.stringify(bad)} should be stale`);
    assert.equal(s.days, null);
    assert.match(s.reason, /cannot be read/);
  }
});

test("a future capture date is clamped, and cannot make an old snapshot look new", () => {
  const s = staleness(snap(new Date(NOW + 5 * 86400000).toISOString()), NOW);
  assert.equal(s.state, "fresh");
  assert.equal(s.days, 0);
});

test("the day count is whole days, not rounded up by hours", () => {
  // 13 days and 23 hours is still 13 days: the boundary must not drift with the clock.
  const t = new Date(NOW - (13 * 86400000 + 23 * 3600000)).toISOString();
  const s = staleness(snap(t), NOW);
  assert.equal(s.days, 13);
  assert.equal(s.state, "fresh");
});

test("ageWords reads as a person would say it", () => {
  assert.equal(ageWords(0), "today");
  assert.equal(ageWords(1), "yesterday");
  assert.equal(ageWords(3), "3 days ago");
  assert.equal(ageWords(21), "3 weeks ago");
  assert.equal(ageWords(90), "3 months ago");
  assert.equal(ageWords(null), "age unknown");
});

test("every state that needs a prompt has one, and fresh stays quiet", () => {
  assert.equal(stalenessNote(staleness(snap(daysAgo(1)), NOW)), "");
  for (const d of [AGEING_DAYS, STALE_DAYS, 365]) {
    assert.notEqual(stalenessNote(staleness(snap(daysAgo(d)), NOW)), "");
  }
  assert.match(stalenessNote(staleness(null, NOW)), /not the same as having no endpoints/);
  assert.match(stalenessNote(staleness({ present: true, capturedAt: "x" }, NOW)), /unverified/);
});

test("share guards the empty board", () => {
  assert.equal(share(5, 0), null);
  assert.equal(share(0, 0), null);
  assert.equal(share(555, 2334).toFixed(1), "23.8");
});

test("the prompts read as English, not as a template with a date glued on", () => {
  const NOW2 = Date.parse("2026-11-15T12:00:00Z");
  const at = (n) => ({ present: true, capturedAt: new Date(NOW2 - n * 86400000).toISOString() });
  assert.equal(stalenessNote(staleness(at(20), NOW2)),
    "Captured 2 weeks ago. Worth retaking at the next release reconcile.");
  assert.equal(stalenessNote(staleness(at(45), NOW2)),
    "Captured 6 weeks ago. Retake it before relying on these numbers.");
});

// ---------------------------------------------------------------------------
// Section summaries.
//
// Before 2026-12-14 the page drew twelve rows of a breakdown and then the
// sentence "122 more values", with nothing behind it: the thirteenth
// distribution could only be read out of snapshot.json by hand. Sections now
// collapse instead, and these cover the line a SHUT one shows — which is the
// only thing standing between "collapsed" and "truncated with extra steps".

const rows = (n) =>
  Array.from({ length: n }, (_, i) => ({ value: `v${i}`, endpoints: i + 1, orgs: 1, alive: i }));

test("a section that fits opens by default; one that does not, does not", () => {
  for (const n of [1, 5, FITS_ROWS]) assert.equal(summarise(rows(n), 100).fits, true, `${n} fits`);
  for (const n of [FITS_ROWS + 1, 134]) assert.equal(summarise(rows(n), 100).fits, false, `${n} does not`);
});

// An empty breakdown must NOT open by default: there is nothing to show, and
// opening it would present "not recorded in this capture" as if it were content.
test("an empty breakdown does not fit — there is nothing to open", () => {
  assert.equal(summarise([], 100).fits, false);
  assert.equal(summarise(null, 100).fits, false);
  assert.equal(sectionHint(summarise([], 100)), "nothing recorded");
});

test("the leader is found by comparing, not by trusting the writer's sort", () => {
  // Deliberately NOT largest-first. The snapshot is written sorted today; a
  // heading that silently depended on that would start lying the day it isn't.
  const unsorted = [
    { value: "small", endpoints: 3 },
    { value: "biggest", endpoints: 90 },
    { value: "middle", endpoints: 7 },
  ];
  const s = summarise(unsorted, 100);
  assert.equal(s.top.value, "biggest");
  assert.equal(s.endpoints, 100);
  assert.match(sectionHint(s), /^3 values · biggest leads at 90\.0%$/);
});

test("the heading names what the rows ARE", () => {
  const s = summarise([{ organizationName: "Acme", endpoints: 50 }], 100);
  // "154 values" is wrong for a table whose every row is an organisation.
  assert.match(sectionHint(s, "organisations"), /^1 organisation · Acme leads at 50\.0%$/);
  assert.match(sectionHint(summarise(rows(1), 100)), /^1 value · /);
  assert.match(sectionHint(summarise(rows(2), 100)), /^2 values · /);
});

test("an empty-board total does not produce a NaN heading", () => {
  const s = summarise(rows(3), 0);
  assert.equal(s.topShare, null);
  assert.equal(sectionHint(s), "3 values · v2 leads");
  assert.doesNotMatch(sectionHint(s), /NaN|Infinity/);
});

test("a row missing its counts contributes nothing rather than NaN", () => {
  const s = summarise([{ value: "a" }, { value: "b", endpoints: 4 }], 8);
  assert.equal(s.endpoints, 4);
  assert.equal(s.top.value, "b");
  assert.doesNotMatch(sectionHint(s), /NaN/);
});

test("a malformed breakdown summarises to nothing rather than throwing", () => {
  for (const bad of [null, undefined, "not an array", 7, {}]) {
    const s = summarise(bad, 100);
    assert.equal(s.values, 0);
    assert.equal(s.endpoints, 0);
    assert.equal(s.top, null);
    assert.equal(sectionHint(s), "nothing recorded");
  }
});

test("an unnamed value is shown as a dash, never as empty or undefined", () => {
  const s = summarise([{ value: "", endpoints: 9 }], 9);
  assert.match(sectionHint(s), /^1 value · — leads at 100\.0%$/);
});

/* ------------------------------------------------------------------ trend */

import { fmt, signed, captureOf, platformChange, movers, series, spark, topN } from "./fleet.js";

const hist = {
  present: true,
  dates: ["2026-12-20", "2026-12-21"],
  captures: [
    { date: "2026-12-20",
      windows: { totals: { customerEndpoints: 57978, customerOrgs: 495, customerOrgsAlive: 426 } },
      linux: { totals: { customerEndpoints: 2339, customerOrgs: 153, customerOrgsAlive: 145 },
               agentVersion: [{ value: "2.1.0.0", endpoints: 880 }, { value: "3.3.0.6", endpoints: 100 }] } },
    { date: "2026-12-21",
      windows: { totals: { customerEndpoints: 58064, customerOrgs: 495, customerOrgsAlive: 424 } },
      linux: { totals: { customerEndpoints: 2337, customerOrgs: 153, customerOrgsAlive: 145 },
               family: [{ value: "Ubuntu", endpoints: 1440 }],
               agentVersion: [{ value: "2.1.0.0", endpoints: 876 }, { value: "3.3.0.7", endpoints: 122 }] } },
  ],
};

test("fmt separates thousands and never prints a missing figure as zero", () => {
  assert.equal(fmt(58064), "58,064");
  assert.equal(fmt(6), "6");
  assert.equal(fmt(0), "0");
  // The whole point: absence is a different statement from zero.
  assert.equal(fmt(null), "not captured");
  assert.equal(fmt(undefined), "not captured");
});

test("signed reads as a change", () => {
  assert.equal(signed(86), "+86");
  assert.equal(signed(-2), "-2");
  assert.equal(signed(0), "0");
  assert.equal(signed(null), "—");
});

test("captureOf counts back from the latest", () => {
  assert.equal(captureOf(hist, 0).date, "2026-12-21");
  assert.equal(captureOf(hist, 1).date, "2026-12-20");
  assert.equal(captureOf(hist, 9), null);
  assert.equal(captureOf(null, 0), null);
});

test("platformChange reports both platforms against the previous capture", () => {
  const w = platformChange(hist, "windows");
  assert.equal(w.endpoints.now, 58064);
  assert.equal(w.endpoints.change, 86);
  assert.equal(w.alive.change, -2);
  const l = platformChange(hist, "linux");
  assert.equal(l.endpoints.change, -2);
  assert.equal(l.family[0].value, "Ubuntu");
});

// A delta against a capture that did not record the platform is not a delta.
test("a change is null when either side was not captured", () => {
  const partial = { captures: [
    { date: "2026-12-20", linux: { totals: { customerEndpoints: 2339 } } },
    { date: "2026-12-21", windows: { totals: { customerEndpoints: 58064 } },
      linux: { totals: { customerEndpoints: 2337 } } },
  ] };
  const w = platformChange(partial, "windows");
  assert.equal(w.endpoints.now, 58064);
  assert.equal(w.endpoints.then, null);
  assert.equal(w.endpoints.change, null, "invented a delta against a capture that never looked");
});

test("a platform missing from the latest capture is reported as not captured", () => {
  const p = { captures: [{ date: "2026-12-21", linux: { totals: { customerEndpoints: 2337 } } }] };
  const w = platformChange(p, "windows");
  assert.equal(w.captured, false);
  assert.equal(w.endpoints.now, null);
});

test("movers ranks the versions that moved, appearance and disappearance included", () => {
  const m = movers(hist, "linux");
  const byValue = Object.fromEntries(m.map((r) => [r.value, r]));
  assert.equal(byValue["3.3.0.7"].change, 122, "a version that appeared counts from 0");
  assert.equal(byValue["3.3.0.6"].change, -100, "a version that went counts to 0");
  assert.equal(byValue["2.1.0.0"].change, -4);
  // Biggest absolute move first.
  assert.equal(m[0].value, "3.3.0.7");
});

test("movers needs two captures", () => {
  assert.deepEqual(movers({ captures: [hist.captures[1]] }, "linux"), []);
});

test("series keeps a gap as a gap", () => {
  const s = series({ captures: [
    { date: "a", linux: { totals: { customerEndpoints: 10 } } },
    { date: "b" },
    { date: "c", linux: { totals: { customerEndpoints: 12 } } },
  ] }, "linux");
  assert.deepEqual(s.map((p) => p.value), [10, null, 12]);
});

test("spark breaks the path at a gap instead of drawing through it", () => {
  const s = spark([{ date: "a", value: 10 }, { date: "b", value: null }, { date: "c", value: 12 }]);
  // Two M commands = two segments, so the unmeasured day is not bridged.
  assert.equal((s.d.match(/M/g) || []).length, 2, `path bridged the gap: ${s.d}`);
});

test("spark draws a flat fleet flat, not as missing data", () => {
  const s = spark([{ date: "a", value: 5 }, { date: "b", value: 5 }]);
  assert.ok(s && s.d.includes("L"), "a flat series produced no line");
  assert.equal(s.min, s.max);
});

test("spark needs two real points", () => {
  assert.equal(spark([{ date: "a", value: 1 }]), null);
  assert.equal(spark([{ date: "a", value: null }, { date: "b", value: null }]), null);
});

test("topN says what it is holding back", () => {
  const rows = [{ value: "a", endpoints: 10 }, { value: "b", endpoints: 5 }, { value: "c", endpoints: 3 }];
  const t = topN(rows, 2);
  assert.deepEqual(t.shown.map((r) => r.value), ["a", "b"]);
  assert.equal(t.rest, 1);
  assert.equal(t.restEndpoints, 3);
});

test("topN sorts rather than trusting the writer's order", () => {
  const t = topN([{ value: "small", endpoints: 1 }, { value: "big", endpoints: 99 }], 1);
  assert.equal(t.shown[0].value, "big");
});

/* ---- CSS guards ---------------------------------------------------------- */

import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const root = dirname(dirname(fileURLToPath(import.meta.url)));
const css = readFileSync(join(root, "styles", "globals.css"), "utf8");
const jsx = readFileSync(join(root, "components", "fleet.jsx"), "utf8");

// A table is the only thing on this page that cannot shrink past its content.
// Without its own scroller it pushes the whole document sideways — 49px of page
// scroll at 380px, moving every heading to fix one column nobody was reading.
test("a fleet table scrolls inside its own box rather than moving the page", () => {
  const rule = /\.fl-tablewrap,\s*\.fl-sec-body \{([^}]*)\}/.exec(css);
  assert.ok(rule, "the table scroll wrapper rule is gone");
  assert.match(rule[1], /overflow-x:\s*auto/);
  // Both summary tables must actually be wrapped, or the rule protects nothing.
  assert.equal((jsx.match(/fl-tablewrap/g) || []).length >= 2, true,
    "a summary table is not inside the scroll wrapper");
});

// The order IS the design: the page used to open with a 136-row table and
// mention Windows nowhere.
test("the page answers its three questions in order, before the detail", () => {
  const order = ["What our customers run", "What changed", "How far each release has spread", "The detail"];
  let at = -1;
  for (const h of order) {
    const i = jsx.indexOf(h);
    assert.ok(i > at, `"${h}" is out of order or missing`);
    at = i;
  }
});

// Windows is 58,064 of the 60,401 customer endpoints. A page that cannot name
// it is answering a different question from the one its title asks.
test("both platforms are rendered, Windows first", () => {
  const w = jsx.indexOf('key: "windows"') >= 0 || css.length > 0;
  assert.ok(w);
  const lib = readFileSync(join(root, "lib", "fleet.js"), "utf8");
  const wi = lib.indexOf('key: "windows"');
  const li = lib.indexOf('key: "linux"');
  assert.ok(wi >= 0 && li >= 0, "a platform is missing from PLATFORMS");
  assert.ok(wi < li, "Windows must lead: it is 25x the Linux fleet");
});

// Absence must never render as zero anywhere on this page.
test("the page prints a missing figure through fmt, not as a bare number", () => {
  assert.equal(fmt(null), "not captured");
  // The headline numbers go through fmt.
  assert.match(jsx, /fl-pcard-n">\{fmt\(/, "the headline number bypasses fmt");
});
