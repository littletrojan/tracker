// Run with: npm test (node --test lib/*.test.mjs)

import test from "node:test";
import assert from "node:assert/strict";
import { rankMatches } from "./search.js";

const rows = [
  { kind: "ticket", id: "158", ref: "F01", title: "PoC: eBPF sensor emits tamper events", feature: "backlog" },
  { kind: "ticket", id: "02", ref: "F13", title: "A review's findings live only in a machine-scoped file", feature: "code-review-page" },
  { kind: "ticket", id: "02", ref: "F14", title: "The board opens on a feature with no tickets", feature: "ui-organise" },
  { kind: "ticket", id: "15", ref: "F01", title: "Install record survives uninstall", feature: "backlog" },
  { kind: "feature", id: "F13", ref: "F13", title: "A Code review page beside Releases" },
  { kind: "release", id: "agent-3.x@3.3.0.4", title: "agent-3.x" },
];

const first = (q) => rankMatches(rows, q)[0];

test("an exact id wins over titles that merely contain it", () => {
  assert.equal(first("158").id, "158");
});

test("a qualified ref names exactly one of two tickets sharing an id", () => {
  assert.equal(first("F13-02").ref, "F13");
  assert.equal(first("F14-02").ref, "F14");
});

test("a bare shared id returns both, tickets first", () => {
  const hits = rankMatches(rows, "02").filter((r) => r.kind === "ticket");
  assert.equal(hits.length, 2);
});

test("a version alone finds the release", () => {
  assert.equal(first("3.3.0.4").kind, "release");
});

test("a feature ref finds the feature", () => {
  assert.equal(first("F13").kind, "feature");
});

test("every word must appear, so two words narrow", () => {
  const hits = rankMatches(rows, "install record");
  assert.equal(hits.length, 1);
  assert.equal(hits[0].id, "15");
});

test("nothing matching returns nothing, rather than everything", () => {
  assert.equal(rankMatches(rows, "zzzz").length, 0);
});

test("an empty query lists everything without throwing", () => {
  assert.equal(rankMatches(rows, "").length, rows.length);
});
