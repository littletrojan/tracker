// Ranking for the Ctrl-K palette. Pure, so Node's own test runner covers it
// (search.test.mjs) — the board's own query engine is a FILTER over tickets
// you are already looking at, which is a different job from "take me to the
// thing I named".
//
// The order is the point: an exact id beats a ref, which beats a release key,
// which beats words in a title. Someone who types "158" means #158, not the
// nineteen tickets whose titles contain 158.

const TICKET_REF = /^([A-Za-z]\d+)-(\d+)$/;

function scoreRow(row, q) {
  const needle = q.trim().toLowerCase();
  if (!needle) return row.kind === "ticket" ? 50 : 60; // stable, uninteresting order
  const id = String(row.id || "").toLowerCase();
  const ref = String(row.ref || "").toLowerCase();
  const title = String(row.title || "").toLowerCase();
  const qualified = row.kind === "ticket" && ref ? `${ref}-${id}` : "";

  const m = TICKET_REF.exec(needle);
  if (m && row.kind === "ticket") {
    // "F13-02" names exactly one ticket on the whole board.
    if (qualified === needle) return 0;
    if (ref === m[1].toLowerCase() && id === m[2].toLowerCase()) return 0;
  }
  if (row.kind === "ticket" && id === needle) return 1;          // "158"
  if (row.kind === "ticket" && id.replace(/^0+/, "") === needle.replace(/^0+/, "") && needle !== "") return 2;
  if (row.kind === "feature" && (id.toLowerCase() === needle || ref === needle)) return 3;  // "F13"
  if (row.kind === "release" && id === needle) return 4;         // "agent-3.x@3.3.0.4"
  if (row.kind === "release" && id.endsWith(`@${needle}`)) return 5;  // "3.3.0.4"
  if (qualified.startsWith(needle) || id.startsWith(needle)) return 6;
  if (row.kind === "release" && id.includes(needle)) return 7;

  // Title words: every word in the query must appear, so "install record"
  // narrows rather than widening like an OR would.
  const words = needle.split(/\s+/).filter(Boolean);
  if (words.length && words.every((w) => title.includes(w))) {
    return title.startsWith(words[0]) ? 8 : 9;
  }
  return Infinity;
}

export function rankMatches(rows, q) {
  const scored = [];
  for (const row of rows) {
    const s = scoreRow(row, q);
    if (s !== Infinity) scored.push([s, row]);
  }
  scored.sort((a, b) => {
    if (a[0] !== b[0]) return a[0] - b[0];
    // Same score: tickets before features before releases, then by id, so the
    // list does not reshuffle between keystrokes.
    const kind = (r) => ({ ticket: 0, feature: 1, release: 2 }[r.kind] ?? 3);
    if (kind(a[1]) !== kind(b[1])) return kind(a[1]) - kind(b[1]);
    return String(a[1].id).localeCompare(String(b[1].id), undefined, { numeric: true });
  });
  return scored.map(([, r]) => r);
}
