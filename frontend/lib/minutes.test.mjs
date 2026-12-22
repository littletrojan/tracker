import test from "node:test";
import assert from "node:assert/strict";
import {
  PRIVATE, SHARED, visibilityLabel, visibilityHint, onMirror, confirmed,
  resolveMinuteId, monthOf, groupByMonth, counts, attendeeLabel,
  sourceLabel, recordingLabel,
} from "./minutes.js";

// A real-board shape: one published-and-reviewed record, one awaiting review on
// the mirror (the case that matters), and two still local.
function list() {
  return [
    { id: "2026-12-16-tech-meeting", date: "2026-12-16", title: "Tech meeting", visibility: PRIVATE, confirmed: false, attendees: ["Alice Example", "Bob Example"] },
    { id: "2026-12-07-tech-meeting", date: "2026-12-07", title: "Tech meeting", visibility: SHARED, confirmed: true },
    { id: "2026-12-02-incident", date: "2026-12-02", title: "Org 41 incident", visibility: SHARED, confirmed: false },
    { id: "2026-11-28-ops-sync", date: "2026-11-28", title: "Ops sync", visibility: PRIVATE, confirmed: true, attendees: [] },
  ];
}

test("visibility is stated as where it can be read, not as a directory name", () => {
  assert.equal(visibilityLabel(SHARED), "On the intranet mirror");
  assert.equal(visibilityLabel(PRIVATE), "Workstation only");
  // Absence is private, the same rule as the store's.
  assert.equal(visibilityLabel(undefined), "Workstation only");
  assert.equal(visibilityLabel(""), "Workstation only");
  // "Internal" reads as "internal to the company", the opposite of private/.
  for (const v of [SHARED, PRIVATE, undefined]) {
    assert.ok(!/internal to|^Internal$/i.test(visibilityLabel(v)), `"${visibilityLabel(v)}" is ambiguous`);
  }
  assert.match(visibilityHint(SHARED), /Colleagues can read/);
  assert.match(visibilityHint(PRIVATE), /excluded from the mirror push/);
});

test("onMirror matches the store: absent visibility is private", () => {
  assert.equal(onMirror({ visibility: SHARED }), true);
  assert.equal(onMirror({ visibility: PRIVATE }), false);
  assert.equal(onMirror({}), false);
  assert.equal(onMirror(undefined), false);
  // Nothing else promotes a record.
  assert.equal(onMirror({ visibility: "Shared" }), false);
  assert.equal(onMirror({ shared: true }), false);
});

test("confirmed needs exactly true", () => {
  assert.equal(confirmed({ confirmed: true }), true);
  for (const v of [undefined, false, "true", "True", 1, null]) {
    assert.equal(confirmed({ confirmed: v }), false, `${JSON.stringify(v)} must not confirm a record`);
  }
});

test("resolveMinuteId is tolerant in, canonical out", () => {
  const l = list();
  assert.equal(resolveMinuteId(l, "2026-12-16-tech-meeting"), "2026-12-16-tech-meeting");
  assert.equal(resolveMinuteId(l, "2026-12-16-TECH-MEETING"), "2026-12-16-tech-meeting");
  assert.equal(resolveMinuteId(l, "  2026-12-16-tech-meeting  "), "2026-12-16-tech-meeting");
  assert.equal(resolveMinuteId(l, "2026-01-01-nope"), null);
  assert.equal(resolveMinuteId(l, ""), null);
  assert.equal(resolveMinuteId(l, undefined), null);
});

// An empty list means "not loaded yet" at least as often as "none recorded".
// Guessing there is how a deep link loses its record on first paint.
test("an empty or unloaded list resolves nothing rather than guessing", () => {
  assert.equal(resolveMinuteId([], "2026-12-16-tech-meeting"), null);
  assert.equal(resolveMinuteId(undefined, "2026-12-16-tech-meeting"), null);
  assert.equal(resolveMinuteId(null, "2026-12-16-tech-meeting"), null);
});

test("groupByMonth sections the history newest first", () => {
  const g = groupByMonth(list());
  assert.deepEqual(g.map((s) => s.month), ["2026-12", "2026-11"]);
  assert.deepEqual(g[0].items.map((m) => m.id),
    ["2026-12-16-tech-meeting", "2026-12-07-tech-meeting", "2026-12-02-incident"]);
  assert.equal(g[1].items.length, 1);
});

// A record the page refuses to show is a record nobody can fix.
test("a record with an unusable date is kept in its own group, last", () => {
  const g = groupByMonth([...list(), { id: "x", date: "", title: "No date" }]);
  assert.equal(g.at(-1).month, "");
  assert.equal(g.at(-1).label, "No date recorded");
  assert.deepEqual(g.at(-1).items.map((m) => m.id), ["x"]);
  assert.equal(g.reduce((n, s) => n + s.items.length, 0), 5, "nothing was dropped");
  assert.equal(monthOf({ date: "not-a-date" }), "");
  assert.equal(monthOf({}), "");
});

test("groupByMonth tolerates an empty board", () => {
  assert.deepEqual(groupByMonth([]), []);
  assert.deepEqual(groupByMonth(undefined), []);
});

// The number that should be looked at before anyone assumes the board is
// private. A number nobody shows is a number nobody checks.
test("counts separates what colleagues can read from what nobody has reviewed", () => {
  const c = counts(list());
  assert.equal(c.total, 4);
  assert.equal(c.shared, 2);
  assert.equal(c.private, 2);
  assert.equal(c.unconfirmed, 2);
  assert.equal(c.sharedUnconfirmed, 1, "on the mirror AND unreviewed is its own number");
  assert.deepEqual(counts([]), { total: 0, shared: 0, private: 0, unconfirmed: 0, sharedUnconfirmed: 0 });
});

// Absence is the whole point: the store writes no key for an unrecorded list,
// and the page must not render the same thing for "nobody came".
test("an unrecorded attendee list is distinct from an empty one", () => {
  assert.equal(attendeeLabel({ attendees: ["Alice Example", "Bob Example"] }), "Alice Example、Bob Example");
  assert.equal(attendeeLabel({ attendees: [] }), null);
  assert.equal(attendeeLabel({}), null);
  assert.equal(attendeeLabel(undefined), null);
});

// ---------------------------------------------------------------------------
// CSS guards. A minute record is the one place on the board that renders a
// WHOLE DOCUMENT -- the real 2026-12-16 minutes carry seven tables -- so two
// rules that nothing else needed have to keep holding.

import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const css = readFileSync(
  join(dirname(dirname(fileURLToPath(import.meta.url))), "styles", "globals.css"),
  "utf8",
);

test("a wide table stays inside the record instead of widening the page", () => {
  // `.markdown-body table` sets up a per-table scroll box, and a LATER global
  // rule takes it away again with `width: max-content` so that one container
  // does the scrolling. Two containers offer that scroll; this page is not one
  // of them, so it restores the width itself.
  const maxContent = css.indexOf(".markdown-body table { width: max-content");
  const restored = css.indexOf(".mi-body table { width: 100%; }");
  assert.ok(maxContent > -1, "the global max-content rule is gone -- re-check whether .mi-body still needs its override");
  assert.ok(restored > -1, ".mi-body table lost its width override; a wide table will push the whole page sideways");
  // Cascade order is the whole mechanism: equal specificity, last one wins.
  assert.ok(
    restored > maxContent,
    ".mi-body table { width: 100% } must come AFTER the global max-content rule, or the global rule wins and the page scrolls sideways",
  );
});

test("the recording link is not left at the browser's default blue", () => {
  // The board styles links only inside `.markdown-body`. The Recording link in
  // the meta row is the one plain <a> on the page, so it needs its own rule.
  assert.match(css, /\.mi-src \{[^}]*color: var\(--accent\)/,
    ".mi-src must take the board's accent; without it the link renders #0000EE");
});

test("a long attendee list cannot push the badges off the row", () => {
  // The row is date | title | attendees | badges on one line. Attendees come
  // from the meeting, so their length is not ours to control -- a 12-person
  // call would otherwise shove "Not reviewed" out of sight, which is the one
  // badge the page exists to show.
  const rule = css.match(/\.mi-who \{[^}]*\}/)?.[0] || "";
  assert.ok(rule, ".mi-who has no rule; attendees in the list row are unconstrained");
  assert.match(rule, /max-width:/, ".mi-who must cap its width");
  assert.match(rule, /text-overflow: ellipsis/, ".mi-who must ellipsise rather than wrap or overflow");
  assert.match(rule, /flex: none/, ".mi-who must not grow into the title's space");
});

// --- provenance: two facts, kept apart --------------------------------------

test("who wrote the minutes is not read off the recording's URL", () => {
  // The regression this split exists for: a Notetaker RECORDING link does not
  // mean Notetaker wrote the summary. The agent that relayed it may have.
  const m = { source: "agent", sourceUrl: "https://notes.example.com/view/01M9" };
  assert.equal(sourceLabel(m), "An AI agent");
  assert.equal(recordingLabel(m), "notes.example.com");
});

test("an unrecorded source reads as not recorded, never as a default", () => {
  assert.equal(sourceLabel({}), null);
  assert.equal(sourceLabel({ source: "" }), null);
  assert.equal(sourceLabel({ source: "   " }), null);
});

test("a source we do not know is shown as written, not dropped", () => {
  // A record that says something we cannot interpret must not render as one
  // that says nothing at all.
  assert.equal(sourceLabel({ source: "otter" }), "otter");
});

test("each known source gets its own words", () => {
  assert.equal(sourceLabel({ source: "notetaker" }), "Notetaker AI summary");
  assert.equal(sourceLabel({ source: "agent" }), "An AI agent");
  assert.equal(sourceLabel({ source: "hand" }), "A person");
});

test("the recording label survives a url that will not parse", () => {
  assert.equal(recordingLabel({ sourceUrl: "not a url" }), "not a url");
  assert.equal(recordingLabel({}), null);
  assert.equal(recordingLabel({ sourceUrl: "  " }), null);
});
