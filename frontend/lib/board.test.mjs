// Run with: npm test (node --test lib/*.test.mjs)

import test from "node:test";
import assert from "node:assert/strict";
import { pickLandingFeature, resolveTicket } from "./board.js";

const f = (ref, ws, counts, total) => ({ ref, slug: ref.toLowerCase(), workspace: ws, counts, total });

test("lands on the feature with open work, not the first one the API returned", () => {
  const features = [
    f("F22", "example", { todo: 0, doing: 0, review: 0, done: 0 }, 0),   // a proposal
    f("F01", "example", { todo: 85, doing: 5, review: 10, done: 41 }, 179),
    f("F09", "example", { todo: 0, doing: 0, review: 0, done: 8 }, 8),   // finished
  ];
  assert.equal(pickLandingFeature(features, "example").ref, "F01");
});

test("a feature whose work is all done is not a landing place either", () => {
  const features = [
    f("F09", "ws", { done: 40 }, 40),
    f("F10", "ws", { todo: 2 }, 2),
  ];
  assert.equal(pickLandingFeature(features, "ws").ref, "F10");
});

test("terminal stages come from the workspace's own columns", () => {
  // This board calls its terminal column "shipped"; "done" is an ordinary one.
  const columns = [{ id: "todo" }, { id: "done" }, { id: "shipped", terminal: true }];
  const features = [
    f("F01", "ws", { shipped: 50 }, 50),
    f("F02", "ws", { done: 3 }, 3),
  ];
  assert.equal(pickLandingFeature(features, "ws", columns).ref, "F02");
});

test("every feature empty still returns one, so the board renders", () => {
  const features = [f("F01", "ws", {}, 0), f("F02", "ws", {}, 0)];
  assert.equal(pickLandingFeature(features, "ws").ref, "F01");
});

test("another workspace's features are never chosen", () => {
  const features = [f("F01", "other", { todo: 99 }, 99), f("F02", "ws", { todo: 1 }, 1)];
  assert.equal(pickLandingFeature(features, "ws").ref, "F02");
});

test("a workspace with no features returns null rather than throwing", () => {
  assert.equal(pickLandingFeature([f("F01", "other", { todo: 1 }, 1)], "ws"), null);
});

import { riskBadge } from "./board.js";

const tk = (over = {}) => ({ id: "01", priority: "medium", gates: [], blocked_by: [], ...over });

test("a failing code review is the thing to say about a card", () => {
  assert.equal(riskBadge(tk({ gates: [{ name: "code-review", state: "fail" }], priority: "critical" })).key,
    "review-failed");
});

test("severity outranks a pending gate", () => {
  const t = tk({ priority: "critical", gates: [{ name: "security-test", state: "pending" }] });
  assert.equal(riskBadge(t).key, "critical");
});

test("a blocker outranks a pending gate but not severity", () => {
  assert.equal(riskBadge(tk({ blocked_by: ["03"], gates: [{ name: "threat-model", state: "pending" }] })).key, "blocked");
});

test("an ordinary card says nothing at all", () => {
  assert.equal(riskBadge(tk()), null);
  assert.equal(riskBadge(tk({ priority: "low" })), null);
});

test("every badge is a word, not a colour", () => {
  for (const t of [tk({ priority: "critical" }), tk({ blocked_by: ["1"] }),
                   tk({ gates: [{ name: "code-review", state: "fail" }] })]) {
    assert.match(riskBadge(t).label, /[a-z]/);
  }
});

import { laneGroups, LANE_NONE } from "./board.js";

const byId = {
  a: { id: "a", releases: ["p@2"], priority: "high" },
  b: { id: "b", releases: [], priority: "critical" },
  c: { id: "c", releases: ["p@1"], priority: "low" },
};

test("no grouping returns null, so the board renders exactly as before", () => {
  assert.equal(laneGroups(["a", "b"], byId, "none"), null);
  assert.equal(laneGroups(["a", "b"], byId, null), null);
});

test("release lanes are alphabetical with 'no release' last", () => {
  const g = laneGroups(["a", "b", "c"], byId, "release");
  assert.deepEqual(g.map((x) => x.key), ["p@1", "p@2", LANE_NONE]);
});

test("priority lanes are severity order, not alphabetical", () => {
  const g = laneGroups(["a", "b", "c"], byId, "priority");
  assert.deepEqual(g.map((x) => x.key), ["critical", "high", "low"]);
});

test("every card lands in exactly one lane", () => {
  const g = laneGroups(["a", "b", "c"], byId, "release");
  assert.equal(g.reduce((n, x) => n + x.ids.length, 0), 3);
});

import { group } from "./board.js";

test("group puts every ticket in its stage, and names every column even when empty", () => {
  const cols = group(
    [{ id: "1", stage: "todo" }, { id: "2", stage: "done" }, { id: "3", stage: "todo" }],
    ["todo", "doing", "done"],
  );
  assert.deepEqual(Object.keys(cols), ["todo", "doing", "done"]);
  assert.deepEqual(cols.todo, ["1", "3"]);
  assert.deepEqual(cols.doing, []);
  assert.deepEqual(cols.done, ["2"]);
});

test("a ticket whose stage is not a column is not silently dropped", () => {
  const cols = group([{ id: "9", stage: "migrate4x" }], ["todo", "done"]);
  const all = Object.values(cols).flat();
  assert.equal(all.includes("9"), true, "a ticket in an unknown stage must still be reachable");
});

// ---------------------------------------------------- which ticket is open
//
// Ticket ids are allocated PER FEATURE — five features on this board each hold
// a #01 — so resolving an id against the wrong feature's list opens the wrong
// record. Selecting a ticket in another feature changes `feature` first and
// loads its tickets after, which is exactly the gap this guards.

test("resolveTicket finds the ticket when the loaded list is the right feature's", () => {
  const ts = [{ id: "01", title: "a" }, { id: "02", title: "b" }];
  assert.equal(resolveTicket(ts, "f1", "f1", "02").title, "b");
});

test("resolveTicket refuses to resolve against ANOTHER feature's list", () => {
  // The hazard in one line: both features have a #01, and they are not the
  // same ticket. Opening the wrong one silently is worse than opening none.
  const stale = [{ id: "01", title: "the OTHER feature's #01" }];
  assert.equal(resolveTicket(stale, "f1", "f2", "01"), null);
});

test("resolveTicket returns null rather than guessing on missing input", () => {
  const ts = [{ id: "01", title: "a" }];
  assert.equal(resolveTicket(ts, "f1", "f1", null), null, "no id selected");
  assert.equal(resolveTicket(ts, "f1", null, "01"), null, "no feature loaded");
  assert.equal(resolveTicket(null, "f1", "f1", "01"), null, "no list yet");
  assert.equal(resolveTicket(ts, "f1", "f1", "99"), null, "id not in the list");
  assert.equal(resolveTicket([null], "f1", "f1", "01"), null, "junk entry");
});

test("resolveTicket compares ids as strings", () => {
  // The API sends strings; a caller holding a number must still match.
  const ts = [{ id: "7", title: "seven" }];
  assert.equal(resolveTicket(ts, "f1", "f1", 7).title, "seven");
});

// --- CSS guard --------------------------------------------------------------
// The features board is a grid that reuses the main board's `.column`. The main
// board is flex and gives columns a 264px floor so they stay readable while the
// board scrolls sideways. A grid item cannot shrink below its min-width, so
// that floor made columns overlap by 27px on /features at 1228px wide.

import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const css = readFileSync(
  join(dirname(dirname(fileURLToPath(import.meta.url))), "styles", "globals.css"),
  "utf8",
);

test("a features column takes its grid track instead of the board's flex floor", () => {
  const floor = /\.board > \.column \{[^}]*min-width:\s*(\d+)px/.exec(css);
  if (!floor) return; // the flex floor is gone; nothing left to override
  const reset = /\.board-features > \.column \{([^}]*)\}/.exec(css);
  assert.ok(
    reset,
    `.board > .column sets a ${floor[1]}px min-width and .board-features reuses that class, ` +
      "so without a reset every features column overlaps the next",
  );
  assert.match(reset[1], /min-width:\s*0/, "the features column must be allowed to shrink to its track");
  // Order matters: equal-or-higher specificity still loses if it comes first.
  assert.ok(
    css.indexOf(".board-features > .column") > css.indexOf(".board > .column"),
    "the reset must come after the rule it overrides",
  );
});
