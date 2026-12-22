import { test } from "node:test";
import assert from "node:assert/strict";
import { originFor, ruleUseFor, whyFor, pct, needsExplanation, historyFor, summarise, filterFields, prodShare, ecsAdviceFor, ECS_ALIGNED, ECS_RETYPE, ECS_NAMESPACED, ECS_MOVE, COST_UNKNOWN, COST_OPS, COST_PROD, COST_FREE } from "./fields.js";

const notes = {
  fields: {
    "user.uid": {
      origin: { source: "collector 6.x", sysmon: false, note: "7.0 renamed it user.id" },
      plan: "keep only user.id (#216)",
    },
    "event.code": { origin: { source: "Sysmon event IDs", sysmon: true } },
  },
  namespaces: {
    prefixes: [
      { match: ["winlog."], origin: "winlogbeat standard" },
      { match: ["pipeline.", "fields.class", "@version"], origin: "our 3.x log pipeline" },
      { match: ["example.", "tamper."], origin: "our sensor" },
      { match: ["log.offset", "agent."], origin: "the beat that shipped it" },
    ],
    ecsFallback: "in the ECS reference",
  },
  history: [
    { date: "2019", claim: "Sysmon heritage", fields: ["event.code", "event.action"] },
    { date: "2025-04-07", claim: "flat to nested", fields: ["user.uid", "pid"] },
  ],
};

const f = (field, over = {}) => ({
  field, type: "keyword", ecs: { status: "ecs" }, opsUse: {},
  seenIn: { prod: { share: 0.9999 } }, ...over,
});

test("a hand-written origin beats a prefix, and a prefix beats the ECS fallback", () => {
  const hand = originFor("user.uid", notes, "not-ecs");
  assert.equal(hand.origin, "collector 6.x");
  assert.equal(hand.from, "note");
  assert.equal(hand.derived, false);
  assert.equal(hand.plan, "keep only user.id (#216)");

  const pre = originFor("winlog.event_data.Details", notes, "not-ecs");
  assert.equal(pre.origin, "winlogbeat standard");
  assert.equal(pre.from, "namespace");
  assert.equal(pre.derived, true);

  const ecs = originFor("destination.ip", notes, "ecs");
  assert.equal(ecs.origin, "ECS standard");
  assert.equal(ecs.from, "ecs");
});

test("no note, no prefix and not in ECS says so instead of guessing", () => {
  const o = originFor("command_line", notes, "not-ecs");
  assert.equal(o.origin, "origin not recorded");
  assert.equal(o.from, "none");
  // And it must not borrow the ECS fallback just because the fallback exists.
  assert.equal(originFor("batch", notes, undefined).from, "none");
});

test("a whole-name prefix entry matches exactly, never as a prefix", () => {
  assert.equal(originFor("log.offset", notes, "not-ecs").from, "namespace");
  // "log.offsetXYZ" is a different field and must not inherit the claim.
  assert.equal(originFor("log.offsetXYZ", notes, "not-ecs").from, "none");
  assert.equal(originFor("fields.class", notes, "not-ecs").origin, "our 3.x log pipeline");
  assert.equal(originFor("fields.classification", notes, "not-ecs").from, "none");
});

test("the Sysmon flag only comes from a hand-written note", () => {
  assert.equal(originFor("event.code", notes, "ecs").sysmon, true);
  assert.equal(originFor("winlog.event_data.Details", notes, "not-ecs").sysmon, false);
});

test("rule use: counts survive without the local file, titles do not", () => {
  const field = f("event.code", { opsUse: { rulesLinux: 24, rulesWindows: 279, asExclusion: 0, eventFilter: 0 } });

  const mirror = ruleUseFor(field, { checked: false });
  assert.equal(mirror.rules, 303, "counts live in the line file and reach the mirror");
  assert.equal(mirror.checked, false);
  assert.deepEqual(mirror.titles, [], "no titles without the local-only file");

  const local = ruleUseFor(field, {
    checked: true, local: true, byField: { "event.code": [{ id: "a", title: "a rule" }] },
  });
  assert.equal(local.checked, true);
  assert.equal(local.titles.length, 1);
});

test("'nobody looked' is never reported as 'nothing reads it'", () => {
  const unread = f("user.uid", { ecs: { status: "not-ecs" }, seenIn: { prod: { share: 0.9996 } } });
  assert.equal(whyFor(unread, { checked: true }).verdict, "unread");
  // The same field, on a board where rule use was never checked.
  assert.equal(whyFor(unread, { checked: false }).verdict, "unknown");
  assert.equal(whyFor(unread, null).verdict, "unknown");
  assert.equal(whyFor(unread, { checked: false }).words, "rule use not checked");
});

test("the four live verdicts", () => {
  const checked = { checked: true };
  assert.equal(whyFor(f("a", { opsUse: { rulesWindows: 3 } }), checked).verdict, "needed");
  assert.equal(whyFor(f("b", { opsUse: { eventFilter: 2 } }), checked).verdict, "filter");
  assert.equal(whyFor(f("c", { seenIn: {} }), checked).verdict, "absent");
  assert.equal(whyFor(f("d"), checked).verdict, "unread");
  // A field ops rules read is "needed" even when it is also in a filter.
  assert.equal(whyFor(f("e", { opsUse: { rulesLinux: 1, eventFilter: 9 } }), checked).verdict, "needed");
});

test("an exclusion is named in the words, because it is the opposite of a match", () => {
  const field = f("process.parent.executable", { opsUse: { rulesWindows: 48, asExclusion: 34 } });
  assert.match(whyFor(field, { checked: true }).words, /48 ops rules read it, 34 as an exclusion/);
});

test("not seen in production is its own answer, not a zero", () => {
  assert.equal(prodShare(f("x", { seenIn: { prod: { share: 0 } } })), 0);
  assert.equal(prodShare(f("x", { seenIn: {} })), null);
  assert.equal(prodShare(f("x", { seenIn: { prod: {} } })), null);
  // 0 and null must not render the same way.
  assert.equal(pct(0), "0.00%");
  assert.equal(pct(null), "—");
});

test("percentages read the way the worknotes quote them", () => {
  assert.equal(pct(0.9996), "99.96%");
  assert.equal(pct(1), "100%");
  assert.equal(pct(0.99999), "100%");
  assert.equal(pct(0.0512), "5.12%");
});

test("ECS-clean and uncontroversial collapses; anything else opens", () => {
  assert.equal(needsExplanation(f("destination.ip"), notes), false);
  assert.equal(needsExplanation(f("user.uid", { ecs: { status: "not-ecs" } }), notes), true);
  assert.equal(needsExplanation(f("event.code", { ecs: { status: "ecs", typeDiffers: "long" } }), notes), true);
  assert.equal(needsExplanation(f("event.code"), notes), true, "a field with a note always opens");
  assert.equal(needsExplanation(f("file.path", { opsUse: { rulesWindows: 41 } }), notes), true);
  assert.equal(needsExplanation(f("x", { opsUse: { eventFilter: 1 } }), notes), true);
});

test("a field links back to the history entries that name it", () => {
  assert.equal(historyFor("event.code", notes).length, 1);
  assert.equal(historyFor("user.uid", notes)[0].date, "2025-04-07");
  assert.deepEqual(historyFor("destination.ip", notes), []);
});

test("the summary counts the rows on screen, not the generator's totals", () => {
  const rows = [
    f("destination.ip"),
    f("user.uid", { ecs: { status: "not-ecs" }, seenIn: { prod: { share: 0.9996 } } }),
    f("event.code", { opsUse: { rulesWindows: 279 } }),
    f("command_line", { ecs: { status: "not-ecs" }, seenIn: {} }),
  ];
  const s = summarise(rows, notes, { checked: true });
  assert.equal(s.fields, 4);
  assert.equal(s.ecs, 2);
  assert.equal(s.notEcs, 2);
  assert.equal(s.needed, 1);
  assert.equal(s.unread, 2, "destination.ip is ECS but nothing reads it either");
  assert.equal(s.absent, 1);
  assert.equal(s.noOrigin, 1, "only command_line has no origin at any tier");
});

test("search matches the field name, and a filter narrows what is left", () => {
  const rows = [
    f("user.uid", { ecs: { status: "not-ecs" } }),
    f("user.id"),
    f("event.code", { opsUse: { rulesWindows: 279 } }),
  ];
  const u = { checked: true };
  assert.deepEqual(filterFields(rows, { query: "user." }, notes, u).map((r) => r.field),
    ["user.uid", "user.id"]);
  assert.deepEqual(filterFields(rows, { filter: "notEcs" }, notes, u).map((r) => r.field), ["user.uid"]);
  assert.deepEqual(filterFields(rows, { filter: "needed" }, notes, u).map((r) => r.field), ["event.code"]);
  // Search and filter compose rather than replacing each other.
  assert.deepEqual(filterFields(rows, { query: "user.", filter: "needed" }, notes, u), []);
});

test("an empty notes file degrades to 'origin not recorded' everywhere", () => {
  assert.equal(originFor("winlog.x", {}, "not-ecs").from, "none");
  assert.equal(originFor("winlog.x", null, "ecs").from, "none");
  assert.deepEqual(historyFor("user.uid", null), []);
});

// The most specific prefix wins, whatever order the entries are written in.
// `example.tamper.` names the collector; `example.` names only the namespace,
// and answering with the second when the first matches loses the useful half.
test("a narrower namespace prefix beats a wider one, in either file order", () => {
  const wide = { match: ["example."], origin: "our sensor" };
  const narrow = { match: ["example.tamper."], origin: "the tamper collector" };
  for (const prefixes of [[wide, narrow], [narrow, wide]]) {
    const notes = { namespaces: { prefixes } };
    assert.equal(originFor("example.tamper.syscall", notes, "not-ecs").origin, "the tamper collector");
    assert.equal(originFor("example.sensor.uptime", notes, "not-ecs").origin, "our sensor");
  }
});

// An exact entry is maximally specific: `fields.class` must not lose to a longer
// prefix that also happens to match it.
test("an exact namespace entry beats any prefix", () => {
  const notes = { namespaces: { prefixes: [
    { match: ["fields.class"], origin: "our 3.x log pipeline" },
    { match: ["fields.cla"], origin: "a longer prefix that should lose" },
  ] } };
  assert.equal(originFor("fields.class", notes, "not-ecs").origin, "our 3.x log pipeline");
});

// ---------------------------------------------------------------- ECS advice

const CHECKED = { checked: true, local: true };
const fld = (field, ecs, opsUse, share) => ({
  field, ecs, opsUse: opsUse || {},
  seenIn: share === undefined ? {} : { prod: { share } },
});

test("an ECS field is already aligned and says so without hedging", () => {
  const a = ecsAdviceFor(fld("process.executable", { status: "ecs", type: "keyword", fieldSet: "process", level: "extended" },
    { rulesLinux: 63, rulesWindows: 54 }, 0.99), CHECKED, {});
  assert.equal(a.verdict, ECS_ALIGNED);
  assert.match(a.headline, /Already ECS/);
});

// The name can be right and the mapping wrong. Saying "already ECS" there would
// hide the only thing that is actually out of line.
test("an ECS name with a different mapping asks for a retype, not a rename", () => {
  const a = ecsAdviceFor(fld("event.code", { status: "ecs", type: "keyword", typeDiffers: true }, {}, 0.99), CHECKED, {});
  assert.equal(a.verdict, ECS_RETYPE);
  assert.match(a.headline, /mapping is not/);
  assert.match(a.headline, /keyword/);
});

// Our own namespaced telemetry is ALREADY what ECS asks for. Advising a move
// would send someone looking for an ECS field that does not exist.
test("a field under example. is left alone, not moved", () => {
  const a = ecsAdviceFor(fld("example.tamper.health.hooks_attached", { status: "not-ecs" }, {}), CHECKED, {});
  assert.equal(a.verdict, ECS_NAMESPACED);
  assert.match(a.headline, /under our own namespace/);
});

test("a bare top-level non-ECS name is the one to move", () => {
  const a = ecsAdviceFor(fld("tamper.syscall", { status: "not-ecs" }, {}), CHECKED, {});
  assert.equal(a.verdict, ECS_MOVE);
  assert.match(a.headline, /namespace ECS reserves/);
});

// The cost half is about ops, and it is independent of the verdict.
test("ops rules make the change theirs to make, and the count is quoted", () => {
  const a = ecsAdviceFor(fld("process.name", { status: "not-ecs" }, { rulesLinux: 12, rulesWindows: 70, asExclusion: 9 }, 0.98), CHECKED, {});
  assert.equal(a.cost, COST_OPS);
  assert.match(a.costWords, /82 ops rules read it/);
  assert.match(a.costWords, /9 of them as an exclusion/);
});

test("the sensor's event_filter counts as ops-owned too, with no rule at all", () => {
  const a = ecsAdviceFor(fld("process.working_directory", { status: "ecs" }, { eventFilter: 3 }, 0.5), CHECKED, {});
  assert.equal(a.cost, COST_OPS);
  assert.match(a.costWords, /event_filter keys on it in 3 places/);
});

// Never shipped and unread: this is the tamper case, and the one window where a
// rename is actually free.
test("a field nothing reads that never reached production is free to rename", () => {
  const a = ecsAdviceFor(fld("tamper.result", { status: "not-ecs" }, {}), CHECKED, {});
  assert.equal(a.cost, COST_FREE);
  assert.match(a.costWords, /never reached production/);
});

test("unread but in production is cheap, not free — dashboards are invisible to us", () => {
  const a = ecsAdviceFor(fld("user.uid", { status: "not-ecs" }, {}, 0.9996), CHECKED, {});
  assert.equal(a.cost, COST_PROD);
  assert.match(a.costWords, /99\.96%/);
  assert.match(a.costWords, /dashboards/);
});

// THE ONE THAT MATTERS ON THE MIRROR. The rule export is local-only, so there
// the counts are absent. Reading that absence as zero would have this page
// advise a free rename of a field 117 ops rules depend on.
test("without a rule check the cost is unknown, never free", () => {
  const unchecked = { checked: false, local: false };
  const a = ecsAdviceFor(fld("process.executable", { status: "not-ecs" }, {}), unchecked, {});
  assert.equal(a.cost, COST_UNKNOWN);
  assert.doesNotMatch(a.costWords, /free/i);
  assert.match(a.costWords, /nobody has checked/);
});

// A recorded decision outranks anything this function can infer.
test("a recorded plan travels with the advice", () => {
  const notes = { fields: { "user.uid": { plan: "alice 2026-12-14: keep only user.id" } } };
  const a = ecsAdviceFor(fld("user.uid", { status: "not-ecs" }, {}, 0.99), CHECKED, notes);
  assert.match(a.plan, /keep only user\.id/);
});

// A field that is already ECS must not be handed migration steps. The two halves
// are independent, but "nothing to align" plus "dual-write the new name, let ops
// migrate" is advice to do work the same block just said was unnecessary.
test("an aligned field states the ops dependency without prescribing a migration", () => {
  const a = ecsAdviceFor(fld("process.executable", { status: "ecs", fieldSet: "process", level: "extended" },
    { rulesLinux: 6, rulesWindows: 111, asExclusion: 59, eventFilter: 52 }, 0.9999), CHECKED, {});
  assert.equal(a.verdict, ECS_ALIGNED);
  assert.equal(a.cost, COST_OPS);
  assert.match(a.costWords, /117 ops rules read it/);
  assert.doesNotMatch(a.costWords, /dual-write/);
  assert.doesNotMatch(a.costWords, /drop the old one/);
});

test("a field that does need moving still gets the migration steps", () => {
  const a = ecsAdviceFor(fld("command_line", { status: "not-ecs" }, { rulesLinux: 109 }, 0.99), CHECKED, {});
  assert.equal(a.verdict, ECS_MOVE);
  assert.match(a.costWords, /dual-write/);
});

// The label introduces the sentence, so it must agree with it. "Free to change
// today" over "leave the name alone" is the contradiction this guards.
test("the cost label does not contradict a verdict that asks for no change", () => {
  const a = ecsAdviceFor(fld("example.tamper.syscall", { status: "not-ecs" }, {}), CHECKED, {});
  assert.equal(a.verdict, ECS_NAMESPACED);
  assert.equal(a.costLabel, "For reference:");
  assert.doesNotMatch(a.costLabel, /Free to change/);
});

test("a field that does need moving, and is free, says so in the label", () => {
  const a = ecsAdviceFor(fld("tamper.syscall", { status: "not-ecs" }, {}), CHECKED, {});
  assert.equal(a.verdict, ECS_MOVE);
  assert.equal(a.costLabel, "Free to change today:");
});
