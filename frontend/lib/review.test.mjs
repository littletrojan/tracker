import { test } from "node:test";
import assert from "node:assert/strict";
import {
  attribution, qualifiedRef, refIsQualified, splitByBoard, elsewhereWords, PER_BOARD,
} from "./review.js";

const row = (ws, extra = {}) => ({ ticket_workspace: ws, sha: "deadbeef", ...extra });

test("attribution", async (t) => {
  await t.test("a row on this board is mine", () => {
    assert.equal(attribution(row("example"), "example"), "mine");
  });

  await t.test("a row on another board is other", () => {
    assert.equal(attribution(row("tracker"), "example"), "other");
  });

  // The defect this pins: `!ticket_workspace` used to count as "mine", so a row
  // that named no board was claimed by whichever board was on screen.
  await t.test("a row naming no board is unattributed, never mine", () => {
    assert.equal(attribution(row(null), "example"), "unattributed");
    assert.equal(attribution(row(""), "example"), "unattributed");
    assert.equal(attribution(row(undefined), "example"), "unattributed");
    assert.equal(attribution({}, "example"), "unattributed");
  });

  await t.test("a missing row does not throw", () => {
    assert.equal(attribution(null, "example"), "unattributed");
  });
});

test("qualifiedRef", async (t) => {
  await t.test("prefers the resolved path over the bare id", () => {
    assert.equal(qualifiedRef({ ticket: "01", ticket_path: "/ticket/F19-01" }), "F19-01");
  });

  await t.test("upper-cases the feature ref", () => {
    assert.equal(qualifiedRef({ ticket: "02", ticket_path: "/ticket/f14-02" }), "F14-02");
  });

  await t.test("falls back to the bare id when nothing resolved it", () => {
    assert.equal(qualifiedRef({ ticket: "181" }), "#181");
  });

  await t.test("no ticket at all is null, not an empty ref", () => {
    assert.equal(qualifiedRef({}), null);
    assert.equal(qualifiedRef(null), null);
  });
});

test("splitByBoard", async (t) => {
  // The exact shape that was on screen: nine tracker rows, one example row,
  // viewed from the example board.
  const observed = [
    ...Array.from({ length: 9 }, () => row("tracker")),
    row("example", { ticket: "181" }),
  ];

  await t.test("this board's row is not crowded out by a busy other board", () => {
    const s = splitByBoard(observed, "example");
    assert.equal(s.mine.length, 1);
    assert.equal(s.mine[0].ticket, "181");
    assert.equal(s.elsewhere, 9);
  });

  await t.test("the other board's rows are counted and named, not shown", () => {
    const s = splitByBoard(observed, "example");
    assert.deepEqual(s.boards, [{ workspace: "tracker", count: 9 }]);
  });

  await t.test("viewed from the other board, the split is the mirror image", () => {
    const s = splitByBoard(observed, "tracker");
    assert.equal(s.mine.length, 9);
    assert.equal(s.elsewhere, 1);
    assert.deepEqual(s.boards, [{ workspace: "example", count: 1 }]);
  });

  await t.test("unattributed rows are counted under their own name", () => {
    const s = splitByBoard([row(null), row(null), row("tracker")], "example");
    assert.equal(s.mine.length, 0);
    assert.equal(s.elsewhere, 3);
    assert.deepEqual(s.boards, [
      { workspace: "unattributed", count: 2 },
      { workspace: "tracker", count: 1 },
    ]);
  });

  await t.test("a board's own rows are capped, and the total is still reported", () => {
    const many = Array.from({ length: 25 }, () => row("example"));
    const s = splitByBoard(many, "example");
    assert.equal(s.mine.length, PER_BOARD);
    assert.equal(s.mineTotal, 25);
    assert.equal(s.elsewhere, 0);
  });

  await t.test("board order is stable: commonest first, then alphabetical", () => {
    const rows = [row("zeta"), row("alpha"), row("alpha"), row("beta"), row("beta")];
    const s = splitByBoard(rows, "example");
    assert.deepEqual(s.boards.map((b) => b.workspace), ["alpha", "beta", "zeta"]);
  });

  await t.test("no rows at all is an empty split, not a throw", () => {
    const s = splitByBoard(undefined, "example");
    assert.deepEqual(s.mine, []);
    assert.equal(s.elsewhere, 0);
    assert.deepEqual(s.boards, []);
  });
});

test("elsewhereWords", async (t) => {
  await t.test("says nothing when there is nothing to say", () => {
    assert.equal(elsewhereWords(splitByBoard([row("example")], "example")), "");
    assert.equal(elsewhereWords(null), "");
  });

  await t.test("singular reads correctly", () => {
    const s = splitByBoard([row("tracker")], "example");
    assert.equal(elsewhereWords(s), "1 other review in the same window — on tracker (1).");
  });

  await t.test("plural names every board with its count", () => {
    const s = splitByBoard([row("tracker"), row("tracker"), row("career")], "example");
    assert.equal(elsewhereWords(s), "3 other reviews in the same window — on tracker (2), career (1).");
  });
});

test("refIsQualified", async (t) => {
  await t.test("a resolved path is qualified", () => {
    assert.equal(refIsQualified({ ticket: "01", ticket_path: "/ticket/F19-01" }), true);
  });

  // The point of the flag: these two render the same text shape but one of
  // them is ambiguous, so they must not render the same WAY.
  await t.test("a bare id fallback is not qualified", () => {
    assert.equal(refIsQualified({ ticket: "01" }), false);
    assert.equal(refIsQualified({ ticket: "01", ticket_path: "" }), false);
    assert.equal(refIsQualified({ ticket: "01", ticket_path: "/board/F19" }), false);
  });

  await t.test("no row at all is not qualified, and does not throw", () => {
    assert.equal(refIsQualified(null), false);
    assert.equal(refIsQualified({}), false);
  });
});
