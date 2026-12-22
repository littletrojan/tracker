import { test } from "node:test";
import assert from "node:assert/strict";
import { parseRoute, formatRoute, ROUTE_VIEWS } from "./route.js";

test("/fleet parses to the fleet view", () => {
  assert.equal(parseRoute("/fleet").view, "fleet");
  assert.equal(parseRoute("/fleet", "").notFound, null);
  // Tolerant on input, like every other view.
  assert.equal(parseRoute("/FLEET").view, "fleet");
});

test("the fleet view formats back to /fleet", () => {
  assert.equal(formatRoute({ view: "fleet" }), "/fleet");
});

test("fleet round-trips", () => {
  assert.equal(parseRoute(formatRoute({ view: "fleet" })).view, "fleet");
});

// The switch in parseRoute is the real dispatcher; ROUTE_VIEWS is a separate list.
// Adding a view to one and not the other is exactly the bug this catches: /fleet
// rendered the nav tab and then refused the URL.
test("every view in ROUTE_VIEWS is reachable by its own path", () => {
  for (const v of ROUTE_VIEWS) {
    const path = v === "queue" ? "/" : `/${v}`;
    const r = parseRoute(path);
    assert.equal(r.notFound, null, `${path} should be a known page`);
    assert.equal(r.view, v, `${path} should select the ${v} view`);
  }
});

test("an unknown page is still reported, not silently swallowed", () => {
  const r = parseRoute("/nope");
  assert.deepEqual(r.notFound, { kind: "page", what: "nope" });
});

// A ticket opened from the Releases page must be in the URL. It was not: the
// drawer opened and the address bar still named only the release, so the one
// link people actually send — "check the progress on this case" — could not be
// written. See openTicketFromRelease in pages/index.jsx.

test("a release URL carries the ticket open on top of it", () => {
  const r = parseRoute("/release/support/2026.10", "?ticket=F01-204");
  assert.equal(r.view, "releases");
  assert.deepEqual(r.release, { product: "support", version: "2026.10" });
  assert.equal(r.featureRef, "F01");
  assert.equal(r.ticketId, "204");
  assert.equal(r.notFound, null);
});

test("the release page's open ticket round-trips", () => {
  const url = formatRoute({
    view: "releases", release: { product: "support", version: "2026.10" },
    featureRef: "F01", ticketId: "204",
  });
  assert.equal(url, "/release/support/2026.10?ticket=F01-204");
  const back = parseRoute("/release/support/2026.10", "?ticket=F01-204");
  assert.equal(formatRoute({ view: back.view, release: back.release,
    featureRef: back.featureRef, ticketId: back.ticketId }), url);
});

test("the ticket survives a collapsed release", () => {
  // The drawer is an overlay, so collapsing the release it came from must not
  // close it — which is why this is a param and not a path segment.
  const r = parseRoute("/releases", "?ticket=F01-204");
  assert.equal(r.view, "releases");
  assert.equal(r.release, null);
  assert.equal(r.ticketId, "204");
  assert.equal(formatRoute({ view: "releases", featureRef: "F01", ticketId: "204" }),
    "/releases?ticket=F01-204");
});

test("a bare ticket id on a release link is refused, not guessed at", () => {
  // Ids are per-feature: `204` alone would resolve against whichever feature
  // happens to be loaded. Silently ignoring it is the worse failure.
  const r = parseRoute("/release/support/2026.10", "?ticket=204");
  assert.deepEqual(r.notFound, { kind: "ticket", what: "204" });
  assert.equal(r.ticketId, null);
});

test("a broken release path keeps its own message when the ticket is also bad", () => {
  const r = parseRoute("/release/support", "?ticket=nonsense");
  assert.deepEqual(r.notFound, { kind: "release", what: "support" });
});

test("the ticket param is confined to the releases view", () => {
  // The board has a path form and must not grow a second spelling.
  assert.equal(formatRoute({ view: "board", featureRef: "F01", ticketId: "91" }), "/ticket/F01-91");
  assert.equal(parseRoute("/board/F01", "?ticket=F01-204").ticketId, null);
});

test("the ticket leads the query string, ahead of the filters", () => {
  assert.equal(
    formatRoute({ view: "releases", release: { product: "support", version: "2026.10" },
      featureRef: "F01", ticketId: "204", query: "audit", line: "support" }),
    "/release/support/2026.10?ticket=F01-204&q=audit&line=support");
});

// The Performance page deep-links and survives a reload, like Releases and
// Fleet. Round-tripping both ways is the test that matters: a view that parses
// but does not format leaves the address bar lying about the screen.
test("the performance view round-trips through the URL", () => {
  assert.equal(parseRoute("/performance", "").view, "performance");
  assert.equal(formatRoute({ view: "performance" }), "/performance");
  assert.equal(parseRoute(formatRoute({ view: "performance" }), "").view, "performance");
});

// The field reference carries its product line in the path, not in `?line=`:
// that parameter already means the Releases page's line filter, and one link
// cannot mean both.
test("/fields parses, with and without a line", () => {
  assert.equal(parseRoute("/fields").view, "fields");
  assert.equal(parseRoute("/fields").fieldsLine, null);
  assert.equal(parseRoute("/fields/linux-ebpf").fieldsLine, "linux-ebpf");
  assert.equal(parseRoute("/fields/LINUX-EBPF").fieldsLine, "linux-ebpf");
  assert.equal(parseRoute("/fields/linux-ebpf").notFound, null);
});

test("the field reference round-trips, line and all", () => {
  assert.equal(formatRoute({ view: "fields" }), "/fields");
  assert.equal(formatRoute({ view: "fields", fieldsLine: "windows" }), "/fields/windows");
  const r = parseRoute(formatRoute({ view: "fields", fieldsLine: "windows" }));
  assert.equal(r.view, "fields");
  assert.equal(r.fieldsLine, "windows");
});

// `?line=` belongs to the Releases filter and must not be mistaken for the
// field reference's line.
test("the Releases line filter and the field line stay separate", () => {
  const r = parseRoute("/fields/linux-ebpf", "?line=sensor-3.x");
  assert.equal(r.fieldsLine, "linux-ebpf");
  assert.equal(r.line, "sensor-3.x");
});

// ---- the Performance page's product line (F28-08) -------------------------
// Asked for 2026-12-16: clicking a line changed nothing in the address bar, so
// "look at this line" could not be sent to anyone.

test("a performance line round-trips through the URL", () => {
  const r = parseRoute("/performance/agent-3.x");
  assert.equal(r.view, "performance");
  assert.equal(r.perfLine, "agent-3.x");
  assert.equal(formatRoute(r), "/performance/agent-3.x");
});

test("/performance alone still works and names no line", () => {
  const r = parseRoute("/performance");
  assert.equal(r.view, "performance");
  assert.equal(r.perfLine, null);
  // Every link that exists today keeps working and the page picks its default.
  assert.equal(formatRoute(r), "/performance");
});

// Ids the UI generates are lowercase, but one written into products.json by hand
// need not be. Lowercasing in the parser would turn a valid line into a 404.
test("the segment is passed through, not lowercased", () => {
  assert.equal(parseRoute("/performance/Agent-3.X").perfLine, "Agent-3.X");
});

// `?line=` is the Product lines page's filter. If the performance line used it
// too, one link could not carry both, which is why /fields took a path segment.
test("a performance line does not collide with the ?line= filter", () => {
  const r = parseRoute("/performance/sensor-3.x", "?line=agent-3.x");
  assert.equal(r.perfLine, "sensor-3.x");
  assert.equal(r.line, "agent-3.x");
});

test("a line is only written on the performance view", () => {
  assert.equal(formatRoute({ view: "fleet", perfLine: "agent-3.x" }), "/fleet");
  assert.equal(formatRoute({ view: "performance", perfLine: null }), "/performance");
});

test("a line with a character needing escaping survives the round trip", () => {
  const out = formatRoute({ view: "performance", perfLine: "a b" });
  assert.equal(out, "/performance/a%20b");
  assert.equal(parseRoute(out).perfLine, "a b", "segments are decoded on the way back");
});

// ---- the Product lines page's line filter (F28-10) ------------------------
// The page NAMED "Product lines" was the last one whose view could not be sent
// to anyone: its filter lived in local state and put nothing in the URL.

test("a Product lines filter round-trips", () => {
  const r = parseRoute("/releases/agent-3.x");
  assert.equal(r.view, "releases");
  assert.equal(r.releasesLine, "agent-3.x");
  assert.equal(formatRoute(r), "/releases/agent-3.x");
});

// "all" is the ABSENCE of a filter, so the plain /releases already linked from
// tickets, docs and the mirror keeps meaning exactly what it means today.
test("no filter writes no segment", () => {
  assert.equal(parseRoute("/releases").releasesLine, null);
  assert.equal(formatRoute({ view: "releases", releasesLine: "all" }), "/releases");
  assert.equal(formatRoute({ view: "releases", releasesLine: null }), "/releases");
});

// ?line= is the BOARD's filter and feeds boardview. If this page reused it,
// picking a line here would silently re-filter the board.
test("the Product lines filter is independent of the board's ?line=", () => {
  const r = parseRoute("/releases/sensor-3.x", "?line=agent-3.x");
  assert.equal(r.releasesLine, "sensor-3.x");
  assert.equal(r.line, "agent-3.x");
  assert.equal(formatRoute(r), "/releases/sensor-3.x?line=agent-3.x");
});

// /release/<product>/<version> is singular and names a different thing.
test("an open release still wins the path over the filter", () => {
  assert.equal(
    formatRoute({ view: "releases", release: { product: "agent-3.x", version: "3.3.0.6" },
                  releasesLine: "agent-3.x" }),
    "/release/agent-3.x/3.3.0.6");
  const r = parseRoute("/release/agent-3.x/3.3.0.6");
  assert.deepEqual(r.release, { product: "agent-3.x", version: "3.3.0.6" });
  // This used to assert releasesLine === null — "the singular path carries no
  // filter" — and that was the defect, not the design: a cold load of
  // /release/<product>/<version> showed "All lines" selected over a list that
  // was about to be filtered. The product segment IS the line id, so the
  // filter was in the path all along.
  assert.equal(r.releasesLine, "agent-3.x", "the product segment is the line id");
});

test("the ticket drawer param still works beside a filtered path", () => {
  const r = parseRoute("/releases/agent-3.x", "?ticket=F01-204");
  assert.equal(r.releasesLine, "agent-3.x");
  assert.equal(r.featureRef, "F01");
  assert.equal(r.ticketId, "204");
  assert.equal(formatRoute(r), "/releases/agent-3.x?ticket=F01-204");
});

// A deep link to one release lands with its line already selected. Reported
// from the live board as "the productline url feature disappear": on
// /release/sensor-config/1.8.0.1 the chips read "All lines" and clicking one
// changed the list without touching the address bar.
test("a release deep link arrives under its own line", () => {
  const r = parseRoute("/release/sensor-config/1.8.0.1");
  assert.equal(r.view, "releases");
  assert.deepEqual(r.release, { product: "sensor-config", version: "1.8.0.1" });
  assert.equal(r.releasesLine, "sensor-config");
});

// Tolerant on input, canonical on output — the same contract as /performance
// and /fields. A capitalised product segment must still resolve to the line.
test("a release deep link is case-tolerant in the line it carries", () => {
  assert.equal(parseRoute("/release/Sensor-Config/1.8.0.1").releasesLine, "Sensor-Config");
});

// The path a deep link writes back must be the one it came from, or a reload
// walks: /release/X/Y -> state -> /release/X/Y, never /releases/X.
test("a release deep link round-trips byte for byte", () => {
  const p = "/release/sensor-config/1.8.0.1";
  const r = parseRoute(p);
  assert.equal(formatRoute({ view: r.view, release: r.release, releasesLine: r.releasesLine }), p);
});

// A release on a line that no longer exists must not invent one. agent-2.x was
// removed from products.json on 2026-12-16; its old links still get parsed, and
// the stale-line fallback in index.jsx is what resolves them to "all".
test("a release deep link on a removed line still parses, and is left to the caller", () => {
  const r = parseRoute("/release/agent-2.x/2.1.0.0");
  assert.deepEqual(r.release, { product: "agent-2.x", version: "2.1.0.0" });
  assert.equal(r.releasesLine, "agent-2.x", "parsing does not check the line exists");
  assert.equal(r.notFound, null);
});

// A release path missing its version is still refused, and now must not leak a
// line out of the half-path it rejected.
test("a half release path sets notFound and no line", () => {
  const r = parseRoute("/release/sensor-config");
  assert.deepEqual(r.notFound, { kind: "release", what: "sensor-config" });
  assert.equal(r.release, null);
  assert.equal(r.releasesLine, null);
});

// Meeting minutes (F31-03). The URL went in with the page, not afterwards --
// F28-10 bolted one onto the Product lines page and shipped two defects that
// were only reachable from the deep-link path.
test("/minutes parses to the minutes view", () => {
  assert.equal(parseRoute("/minutes").view, "minutes");
  assert.equal(parseRoute("/minutes").minuteId, null);
  assert.equal(parseRoute("/MINUTES").view, "minutes", "tolerant on input");
  assert.equal(parseRoute("/minutes").notFound, null);
});

test("/minutes/<id> carries which record is open", () => {
  const r = parseRoute("/minutes/2026-12-16-tech-meeting");
  assert.equal(r.view, "minutes");
  assert.equal(r.minuteId, "2026-12-16-tech-meeting");
});

test("the minutes view round-trips", () => {
  assert.equal(formatRoute({ view: "minutes" }), "/minutes");
  assert.equal(formatRoute({ view: "minutes", minuteId: "2026-12-16-tech-meeting" }),
    "/minutes/2026-12-16-tech-meeting");
  const p = "/minutes/2026-12-16-tech-meeting";
  const r = parseRoute(p);
  assert.equal(formatRoute({ view: r.view, minuteId: r.minuteId }), p);
});

// The open record belongs to THIS view only, so leaving the page cannot leave a
// record id in the address bar of another one.
test("a minute id does not leak into another view's path", () => {
  assert.equal(formatRoute({ view: "releases", minuteId: "2026-12-16-x" }), "/releases");
  assert.equal(formatRoute({ view: "queue", minuteId: "2026-12-16-x" }), "/");
});
