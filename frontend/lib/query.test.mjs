// Run with: node --test frontend/lib/
//
// query.js is pure ESM with no React, so Node's built-in test runner can
// exercise it directly — no jest, no vitest, no new dependency in a repo that
// has deliberately stayed at zero dev-dependencies.

import test from "node:test";
import assert from "node:assert/strict";
import { compileQuery } from "./query.js";

const t = (over = {}) => ({
  id: "01", title: "a ticket", body: "", status: "ready-for-agent", stage: "todo",
  priority: "medium", tags: [], releases: [], blocked_by: [], gates: [], ...over,
});

const match = (q, ticket) => {
  const c = compileQuery(q);
  assert.equal(c.error, null, `query ${q} failed to parse: ${c.error}`);
  return c.test(ticket);
};

const gated = t({
  gates: [
    { name: "code-review", state: "fail", by: "agent" },
    { name: "security-test", state: "pass", by: "tool" },
  ],
});

// The tokenizer splits a term on the FIRST colon only, so the two-colon form
// reaches the field accessor intact. This is the case the ticket called out.
test("gate:<name>:<state> matches the exact pair", () => {
  assert.equal(match("gate:code-review:fail", gated), true);
  assert.equal(match("gate:code-review:pass", gated), false);
  assert.equal(match("gate:security-test:pass", gated), true);
});

test("a partial gate term matches by containment", () => {
  assert.equal(match("gate:code-review", gated), true, "any state of one gate");
  assert.equal(match("gate:fail", gated), true, "any failing gate");
  assert.equal(match("gate:threat-model", gated), false);
});

test("wildcards work inside a gate term", () => {
  assert.equal(match("gate:*:fail", gated), true);
  assert.equal(match("gate:*-test:pass", gated), true);
  assert.equal(match("gate:*:pending", gated), false);
});

test("negation works", () => {
  assert.equal(match("-gate:code-review:pass", gated), true);
  assert.equal(match("-gate:code-review:fail", gated), false);
});

test("gate terms combine with other fields", () => {
  assert.equal(match("status:ready-for-agent gate:code-review:fail", gated), true);
  assert.equal(match("status:wontfix gate:code-review:fail", gated), false);
  assert.equal(match("(gate:code-review:fail OR gate:threat-model:pass) stage:todo", gated), true);
});

test("is:gated / is:ungated", () => {
  assert.equal(match("is:gated", gated), true);
  assert.equal(match("is:ungated", gated), false);
  assert.equal(match("is:ungated", t()), true);
  assert.equal(match("is:gated", t()), false);
});

// A ticket with no gates must not be swept up by a gate query, or the board
// would claim every ungated ticket is failing.
test("an ungated ticket matches no gate term", () => {
  assert.equal(match("gate:code-review:pass", t()), false);
  assert.equal(match("gate:fail", t()), false);
});

// The established rule: a query that does not parse narrows NOTHING, so the
// filter bar can never say "0 tickets hidden" beside an error saying the search
// did not run.
test("a malformed gate term reports an error and is not active", () => {
  const c = compileQuery("gate:");
  assert.notEqual(c.error, null, "empty value after a known field must error");
  const bad = compileQuery("is:gatedd");
  assert.notEqual(bad.error, null, "unknown is: value must error");
});
