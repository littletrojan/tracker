// Attributing a review to a board.
//
// The reviewer is MACHINE-scoped: one worker serves every board on this
// machine, and it writes one status file. The Live tab therefore shows rows
// that belong to boards other than the one being viewed, and the whole job of
// this module is to say which is which — correctly, and out loud.
//
// It lives in lib/ rather than in the component because the two defects it
// fixes were both logic, not markup, and logic that nothing tests is how they
// got shipped in the first place.

// How many of a board's own rows the Live tab shows.
export const PER_BOARD = 10;

// The qualified ticket reference, e.g. "F19-01".
//
// A BARE id is ambiguous and must not be printed on its own: five features on
// the tracker board each hold a #01, which is why commit-review's own rule is to
// write (F06-06) and never (#06). commit-review resolves the qualified ref into
// ticket_path when it can, so prefer that; fall back to the bare id only when
// there is nothing better, and let the caller mark it.
export function qualifiedRef(row) {
  if (!row) return null;
  const m = /\/ticket\/([A-Za-z]\d+-\d+)/.exec(row.ticket_path || "");
  if (m) return m[1].toUpperCase();
  return row.ticket ? `#${row.ticket}` : null;
}

// Whether the ref above is the QUALIFIED form or the bare fallback.
//
// The caller has to mark the fallback. A bare "#01" rendered in the same style
// as "F13-01" asserts a precision it does not have — five features on the
// tracker board each hold a #01 — and the reviewer caught this line of
// review.jsx doing exactly that.
export function refIsQualified(row) {
  return /\/ticket\/[A-Za-z]\d+-\d+/.test((row && row.ticket_path) || "");
}

// Which board a row belongs to. THREE answers, not two.
//
// A row that names no workspace is UNATTRIBUTED. It must not be claimed by
// whichever board happens to be on screen — that is absence read as a
// deliberate value, the one thing this codebase refuses to do anywhere else.
// The previous rule was `!row.ticket_workspace || row.ticket_workspace === ws`,
// which silently answered "mine" for every unattributed row.
export function attribution(row, workspace) {
  const ws = row && row.ticket_workspace;
  if (!ws) return "unattributed";
  return ws === workspace ? "mine" : "other";
}

// Split the reviewer's recent rows into this board's and everyone else's.
//
// The worker's cap used to be applied GLOBALLY, before any such split, so a
// busy board starved a quiet one: with two boards active the example board's
// own Live tab showed nine tracker rows and one of its own. The worker now
// keeps a window per workspace; this takes this board's from that window and
// summarises the rest rather than letting them crowd the table.
export function splitByBoard(rows, workspace, perBoard = PER_BOARD) {
  const all = Array.isArray(rows) ? rows : [];
  const mine = [];
  const elsewhere = [];
  for (const r of all) {
    if (attribution(r, workspace) === "mine") mine.push(r);
    else elsewhere.push(r);
  }
  const counts = new Map();
  for (const r of elsewhere) {
    const k = r.ticket_workspace || "unattributed";
    counts.set(k, (counts.get(k) || 0) + 1);
  }
  return {
    mine: mine.slice(0, perBoard),
    mineTotal: mine.length,
    elsewhere: elsewhere.length,
    // Commonest board first, then alphabetical so the order is stable between
    // polls — a line that reshuffles every four seconds is unreadable.
    boards: [...counts.entries()]
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .map(([workspace, count]) => ({ workspace, count })),
  };
}

// The one-line summary under the table. Returns "" when there is nothing to
// say, so the caller can render it unconditionally.
export function elsewhereWords(split) {
  if (!split || !split.elsewhere) return "";
  const named = split.boards.map((b) => `${b.workspace} (${b.count})`).join(", ");
  const n = split.elsewhere;
  return `${n} other review${n === 1 ? "" : "s"} in the same window — on ${named}.`;
}
