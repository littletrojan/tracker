// Pure board helpers: no React, no DOM, so Node's own test runner can exercise
// them (see board.test.mjs). Extracted from pages/index.jsx as F14-12 asks —
// with the ticket that needed it, not as a separate move.

// Which feature the board should open on when the URL does not say.
//
// It used to be `fs.find(f => f.workspace === ws)` — the FIRST feature in API
// order, which on the example board is an empty proposal (F22) while all 179
// tickets live in F01. The board's main page looked broken on arrival.
//
// "Most open tickets" rather than "most tickets": a feature whose work is all
// done is not where someone wants to land either. Terminal stages come from
// the workspace's own columns where they are known — they are user-editable
// per workspace — and fall back to "done", the default set's terminal id.
function openTicketCount(f, terminalIds) {
  const counts = f.counts || {};
  let open = 0;
  for (const [stage, n] of Object.entries(counts)) {
    if (!terminalIds.has(stage)) open += n || 0;
  }
  return open;
}

export function pickLandingFeature(features, ws, columns = []) {
  const terminalIds = new Set(
    columns.filter((c) => c.terminal).map((c) => c.id).concat(columns.length ? [] : ["done"]));
  const mine = features.filter((f) => f.workspace === ws);
  if (mine.length === 0) return null;
  let best = null;
  let bestOpen = -1;
  for (const f of mine) {
    const open = openTicketCount(f, terminalIds);
    // Ties break on total, then on the order the API returned, so the choice
    // is stable between loads rather than depending on map iteration.
    if (open > bestOpen || (open === bestOpen && best && (f.total || 0) > (best.total || 0))) {
      best = f;
      bestOpen = open;
    }
  }
  // Everything empty: fall back to the first, so an empty workspace still
  // renders a board rather than nothing.
  return best || mine[0];
}

// THE ONE RISK BADGE on a card, in words.
//
// A card used to carry six competing signals — status, priority dot, priority
// chip, gate dots, release chips, tags — and the risk one was the least
// readable thing on it. This picks exactly one, by precedence, and it is a
// word rather than a colour so it survives a greyscale screenshot and a
// colour-blind reader.
//
// SEVERITY SITS ABOVE PROCESS STATE. The feature spec proposed
// review-failed > blocked > gate-pending > critical; that would have a
// critical security ticket advertising "gate pending", which is the less
// important of the two things true about it.
export function riskBadge(t) {
  const gate = (name) => (t.gates || []).find((g) => g.name === name);
  const cr = gate("code-review");
  if (cr && cr.state === "fail") return { key: "review-failed", label: "review failed",
    title: "the code-review gate is failing — see the findings" };
  const anyFail = (t.gates || []).find((g) => g.state === "fail");
  if (anyFail) return { key: "gate-failed", label: `${anyFail.name} failed`,
    title: `the ${anyFail.name} gate is failing` };
  if ((t.priority || "").toLowerCase() === "critical") return { key: "critical", label: "critical",
    title: "priority: critical" };
  if ((t.blocked_by || []).length > 0) return { key: "blocked", label: `blocked by #${t.blocked_by[0]}`,
    title: `blocked by ${t.blocked_by.map((b) => `#${b}`).join(", ")}` };
  const pending = (t.gates || []).find((g) => g.state === "pending");
  if (pending) return { key: "gate-pending", label: `${pending.name} pending`,
    title: `the ${pending.name} gate has not been filled` };
  if ((t.priority || "").toLowerCase() === "high") return { key: "high", label: "high",
    title: "priority: high" };
  return null;
}

// Lanes inside a column.
//
// THIS IS NOT THE CLASSIC SWIMLANE and the difference is deliberate. A band
// across every column needs one droppable per (lane, stage), and then a drop
// that crosses a lane means "change this ticket's release" — a scope edit
// disguised as a drag, on the field the release workflow calls the scope.
// Grouping INSIDE each column fixes what the complaint was actually about —
// 85 cards in one unbroken list — and leaves the drag model exactly as it is:
// a drop still only ever changes the stage.
export const LANE_NONE = "— no release";

export function laneOf(t, by) {
  if (by === "priority") return (t.priority || "none").toLowerCase();
  const rels = t.releases || [];
  return rels.length ? rels[0] : LANE_NONE;
}

const PRI_ORDER = ["critical", "high", "medium", "low", "none"];

// Lanes in a stable, meaningful order: by priority it is severity; by release
// it is alphabetical with "no release" last, because that lane is the scope
// gap the release workflow warns about and it belongs at the bottom, visible.
export function laneGroups(ids, byId, by) {
  if (!by || by === "none") return null;
  const lanes = new Map();
  for (const id of ids) {
    const t = byId[id];
    if (!t) continue;
    const key = laneOf(t, by);
    if (!lanes.has(key)) lanes.set(key, []);
    lanes.get(key).push(id);
  }
  const keys = [...lanes.keys()].sort((a, b) => {
    if (by === "priority") {
      const ia = PRI_ORDER.indexOf(a), ib = PRI_ORDER.indexOf(b);
      return (ia < 0 ? 99 : ia) - (ib < 0 ? 99 : ib);
    }
    if (a === LANE_NONE) return 1;
    if (b === LANE_NONE) return -1;
    return a.localeCompare(b);
  });
  return keys.map((key) => ({ key, ids: lanes.get(key) }));
}

export function group(tickets, stageIds) {
  const c = {};
  for (const s of stageIds) c[s] = [];
  const first = stageIds[0];
  // A ticket whose stage isn't a live column (e.g. mid-reassignment) lands in the
  // first column rather than vanishing.
  for (const t of tickets) (c[t.stage] || c[first]).push(t.id);
  return c;
}


/**
 * resolveTicket(tickets, loadedFeature, feature, id) -> ticket | null
 *
 * Which ticket the open drawer is showing.
 *
 * WHY THIS IS NOT JUST `tickets.find(...)`. TICKET IDS ARE ALLOCATED PER
 * FEATURE — five features on the tracker board each hold a `#01` — so an id is
 * only meaningful next to the feature it came from. The page keeps ONE ticket
 * list, for whichever feature is loaded, and selecting a ticket in a different
 * feature changes `feature` first and loads its tickets after.
 *
 * In that gap the old feature's list is still in hand, and a plain find() can
 * match a DIFFERENT ticket that happens to share the id — the drawer would open
 * on the wrong record, briefly and silently. So the list has to say which
 * feature it is for, and a mismatch resolves to nothing rather than to a guess.
 *
 * Returning null here renders no drawer for a frame, which is the correct
 * behaviour: nothing is known yet, and showing nothing is honest where showing
 * the wrong ticket is not.
 */
export function resolveTicket(tickets, loadedFeature, feature, id) {
  if (!id || !feature || loadedFeature !== feature) return null;
  return (tickets || []).find((t) => t && String(t.id) === String(id)) || null;
}
