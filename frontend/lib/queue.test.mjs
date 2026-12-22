// Run with: npm test (node --test lib/*.test.mjs)

import test from "node:test";
import assert from "node:assert/strict";
import { buildQueue, queueOrder, groupByRelease } from "./queue.js";

const t = (over = {}) => ({
  kind: "ticket", id: "01", feature: "f", title: "a ticket", status: "ready-for-agent",
  stage: "todo", priority: "medium", gates: [], blocked_by: [], releases: [], updated: "2026-11-01", ...over,
});
const sec = (secs, id) => secs.find((s) => s.id === id);

test("a ticket lands in exactly one section, the first that claims it", () => {
  // ready-for-human AND in review AND a failing gate: the gate is why.
  const secs = buildQueue([t({ status: "ready-for-human", stage: "review",
    gates: [{ name: "code-review", state: "fail" }] })]);
  assert.equal(sec(secs, "blocking-findings").total, 1);
  assert.equal(sec(secs, "review").total, 0);
  assert.equal(sec(secs, "waiting").total, 0);
});

test("finished work is not waiting on anyone", () => {
  const secs = buildQueue([t({ stage: "done", status: "ready-for-human" })]);
  assert.equal(secs.every((s) => s.total === 0), true);
});

test("terminal stages come from the workspace, not from the word 'done'", () => {
  const rows = [t({ stage: "shipped", status: "ready-for-human" })];
  assert.equal(sec(buildQueue(rows), "waiting").total, 1);
  assert.equal(sec(buildQueue(rows, { terminalIds: new Set(["shipped"]) }), "waiting").total, 0);
});

test("blocked means the blocker is still open", () => {
  const open = [t({ id: "01", blocked_by: ["02"] }), t({ id: "02" })];
  assert.equal(sec(buildQueue(open), "blocked").total, 1);
  const closed = [t({ id: "01", blocked_by: ["02"] }), t({ id: "02", stage: "done" })];
  assert.equal(sec(buildQueue(closed), "blocked").total, 0);
});

test("worst first, then oldest", () => {
  const rows = [
    t({ id: "a", priority: "medium", updated: "2026-01-01" }),
    t({ id: "b", priority: "critical", updated: "2026-11-01" }),
    t({ id: "c", priority: "critical", updated: "2026-02-01" }),
  ].sort(queueOrder);
  assert.deepEqual(rows.map((r) => r.id), ["c", "b", "a"]);
});

test("a long section is sliced and says how many more", () => {
  const many = Array.from({ length: 59 }, (_, i) => t({ id: String(i), status: "ready-for-human" }));
  const s = sec(buildQueue(many, { limit: 8 }), "waiting");
  assert.equal(s.rows.length, 8);
  assert.equal(s.total, 59);
  assert.equal(s.more, 51);
});

test("tickets in no release are grouped last, visibly", () => {
  const groups = groupByRelease([t({ id: "1", releases: ["p@2"] }), t({ id: "2" })]);
  assert.deepEqual(groups.map((g) => g.release), ["p@2", "— no release"]);
});

test("an empty board produces every section, each saying nothing is there", () => {
  const secs = buildQueue([]);
  assert.equal(secs.length, 6);
  assert.equal(secs.every((s) => s.total === 0 && s.rule.length > 0), true);
});
