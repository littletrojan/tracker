// "Which product line have I not revisited yet?"
//
// WHY THIS EXISTS. A new limitation turns up on an old sensor, and every
// product line's support matrix has to be looked at. The Releases page could
// not answer which lines had already been done: the Support panel renders only
// for a single selected line, so comparing them meant one click per line and
// remembering what the last one said.
//
// The rule lives here, in one module, because the roll-up and the per-line
// panel must not be able to disagree about which version speaks for a line.
//
// TWO QUESTIONS, DELIBERATELY NOT MERGED. The real board is why:
//
//   agent-3.x   latest released 3.3.0.6, matrix on it      -> both answers agree
//   sensor-3.x  latest released 3.3.0.2, no matrix on it;
//               the matrix being worked on is 3.3.0.3, PLANNED
//
// So they are kept apart:
//
//   released — the latest RELEASED version and its matrix. This is what the
//              line claims to support for clients. A plan's matrix is
//              aspirational and presenting it as the line's support is the one
//              lie the support feature exists to stop.
//   activity — the newest matrix write anywhere on the line, naming the version
//              AND its status. This is the revision-pass question. Limiting it
//              to released versions would have reported sensor-3.x as untouched
//              the day after its matrix was written, which is the false signal
//              this whole feature is meant to remove.
//
// Nothing here decides whether a line is STALE. The board cannot know what
// up-to-date means — that depends on the limitation being chased — so it
// reports dates and leaves the judgement to the reader, exactly as the matrix
// reports `carried` instead of colouring a row wrong.

/**
 * A product line whose `kind` is this one records client cases, not shipped
 * software (store.KindCases). Its versions are PERIODS and it has no git
 * commit, no component versions and no support matrix — so the questions this
 * module answers for a software line do not apply to it.
 *
 * ABSENT MEANS SOFTWARE, matching the server's absence rule. Anything that is
 * not exactly this string is software, so a typo cannot turn a software line
 * into a case line here; the server refuses one at the API anyway.
 */
export const KIND_CASES = "cases";

/**
 * fileDay(mtime) -> "YYYY-MM-DD" | null
 *
 * A file's ModTime (UnixNano, as the API sends it) as a calendar day.
 *
 * LOCAL time, not toISOString(): an edit made at 21:00 on the 17th is "the
 * 17th" to the person who made it, and UTC would file it under the 18th. The
 * recorded dates this is compared against only have day precision anyway.
 *
 * Returns null for 0, missing, or unparseable input — never a date. A page that
 * cannot tell "no file date" from a real one is back where it started.
 */
export function fileDay(mtime) {
  if (typeof mtime !== "number" || !Number.isFinite(mtime) || mtime <= 0) return null;
  const d = new Date(mtime / 1e6);
  if (Number.isNaN(d.getTime())) return null;
  const p = (n) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

/**
 * lastChange(record) -> { date, source } | null
 *
 * When this record was last written, from the two facts the API sends:
 *
 *   `updated` — RECORDED in the file when someone wrote it. Authoritative,
 *               diffable, survives a restore.
 *   `mtime`   — the file's own timestamp. Informational; a hand `cp -r` restore
 *               resets it.
 *
 * `source` travels with the date so the page can show which one it got. The
 * two must not be presented alike: one is a record, the other is a property of
 * a file, and the records that predate `updated:` have only the second.
 */
export function lastChange(record) {
  if (!record) return null;
  if (record.updated) return { date: record.updated, source: "recorded" };
  const day = fileDay(record.mtime);
  return day ? { date: day, source: "file" } : null;
}

/**
 * matrixSummary(support) -> { state, counts, total } | null
 *
 * null means NO MATRIX RECORDED. A recorded matrix with zero rows is a
 * different thing and gets its own state, "empty": a file exists and claims
 * nothing.
 *
 * Those two must not collapse into each other, and neither may become
 * "verified". The normal write path cannot produce an empty matrix — an empty
 * row list deletes the sidecar — but a hand-edited `"rows": []` reads back as
 * recorded with nothing in it, and a worst-wins chain over all-zero counts
 * falls through to "verified". That would show a positive claim for a file
 * asserting nothing, which is the exact lie the support feature exists to stop.
 */
export function matrixSummary(support) {
  if (!support || !support.recorded) return null;
  const rows = support.rows || [];
  if (rows.length === 0) {
    return { state: "empty", counts: { broken: 0, carried: 0, claimed: 0, verified: 0 }, total: 0 };
  }
  const n = (st) => rows.filter((r) => r.state === st).length;
  const counts = {
    broken: n("broken"),
    carried: n("carried"),
    claimed: n("claimed"),
    verified: n("verified"),
  };
  // Worst wins, the same precedence the server applies within a single row: a
  // matrix with one known failure is not a "verified" matrix.
  const state = counts.broken ? "broken"
    : counts.carried ? "carried"
    : counts.claimed ? "claimed"
    : "verified";
  return { state, counts, total: rows.length };
}

/**
 * matrixActivity(releases) -> { date, source, version, status } | null
 *
 * The newest matrix write across the releases given, whatever their status.
 *
 * WHATEVER THEIR STATUS is the whole point. sensor-3.x's latest released
 * version carries no matrix at all; the one being worked on sits on a PLANNED
 * version. Restricting this to released versions reports that line as untouched
 * the day after someone edited it.
 *
 * The version and its status travel with the date so a caller cannot print
 * "updated 2026-11-17" without being able to say which version that was, and
 * whether that version shipped.
 *
 * Ties go to a recorded date over a file date: when both name the same day, the
 * record is the better fact.
 *
 * Dates compare as STRINGS, which is only correct because both sources are
 * zero-padded YYYY-MM-DD: the server drops a recorded `updated` that is not a
 * real calendar date in that form (isCalendarDate, support.go), and fileDay
 * above pads what it builds. If either ever relaxes, this comparison silently
 * picks the wrong version rather than failing.
 */
export function matrixActivity(releases) {
  let best = null;
  for (const r of Array.isArray(releases) ? releases : []) {
    if (!r || !r.support || !r.support.recorded) continue;
    const change = lastChange(r.support);
    if (!change) continue;
    const better = !best
      || change.date > best.date
      || (change.date === best.date && change.source === "recorded" && best.source === "file");
    if (better) best = { ...change, version: r.version, status: r.status };
  }
  return best;
}

/**
 * lineRollup(releases, products) -> row[]
 *
 * One row per product line, in the order `products` lists them. A line with
 * releases but no product entry is appended rather than dropped: that is a
 * misconfiguration worth seeing, not data worth hiding.
 *
 * `releases` is the API's release list (newest first, plans above shipped).
 *
 * Every row carries `kind`, and the three software answers (`released`,
 * `support`, `activity`) are still computed for a cases line rather than
 * blanked. This module stays a pure projection of the data and the PAGE decides
 * what to show: blanking here would hide a support matrix that someone had
 * actually recorded on a case line by mistake, and silently hiding a real
 * record is the failure mode this whole feature exists to remove.
 */
export function lineRollup(releases, products) {
  const rels = Array.isArray(releases) ? releases : [];
  const prods = Array.isArray(products) ? products : [];

  const order = [];
  const label = new Map();
  const kind = new Map();
  for (const p of prods) {
    if (!p || !p.id || label.has(p.id)) continue;
    label.set(p.id, p.label || p.id);
    kind.set(p.id, p.kind === KIND_CASES ? KIND_CASES : "software");
    order.push(p.id);
  }
  for (const r of rels) {
    if (r && r.product && !label.has(r.product)) {
      label.set(r.product, r.product);
      // A line with releases but no product entry is a misconfiguration worth
      // seeing. It reads as SOFTWARE, because nothing has claimed otherwise and
      // guessing "cases" would hide its matrix column on no evidence.
      kind.set(r.product, "software");
      order.push(r.product);
    }
  }

  return order.map((id) => {
    const mine = rels.filter((r) => r && r.product === id);

    // The list arrives newest-first with plans above shipped versions, so the
    // first released entry is the latest one — the same assumption the Support
    // panel makes, now in one place.
    const latest = mine.find((r) => r.status === "released") || null;

    // Newest matrix write across EVERY version of the line — shared with the
    // per-line panel, so the two cannot disagree about which version speaks.
    const activity = matrixActivity(mine);

    return {
      id,
      label: label.get(id),
      kind: kind.get(id),
      released: latest ? { version: latest.version, date: latest.date || "" } : null,
      support: latest ? matrixSummary(latest.support) : null,
      activity,
      versions: mine.length,
    };
  });
}

/**
 * shipState(key, options, kind) -> { state, label, bad, hint }
 *
 * What a release key ON A TICKET says about that ticket's fate: is the work
 * planned, or has it shipped?
 *
 * WHY THIS EXISTS. A customer support case carries the release that fixes it,
 * and the one question its reader has is "is the customer's fix coming, or is
 * it already out". The chip showed the version and dropped the status, so
 * "Linux Agent 3.x 3.3.0.7" could equally be a plan, a shipped build, or a
 * version number that was abandoned.
 *
 * `options` is the page's release list — `{key, product, version, status,
 * date}` — so this reads data the drawer already has. `kind` is the PRODUCT
 * LINE's kind (KIND_CASES or absent); it is required because two statuses mean
 * genuinely different things depending on it:
 *
 *   closed   software — ended WITHOUT DELIVERING: resolved by decision, nothing
 *                       shipped. A case pointing here will never get a fix, so
 *                       it is flagged.
 *            cases    — the period is over and every case in it finished. The
 *                       normal, good end state. Flagging it would cry wolf on
 *                       every closed month.
 *   planned  software — a version not yet shipped, "planned for <date>".
 *            cases    — an OPEN PERIOD. "planned for 2026-11-17" reads as a
 *                       promised delivery date for something that is only a
 *                       month label.
 *
 * A KEY THAT NAMES NOTHING IS ITS OWN STATE, never "planned". The drawer can
 * hold a key whose release record was deleted, and reading that as a plan would
 * invent a fix that no one has scheduled.
 *
 * AN UNRECOGNISED STATUS IS ALSO ITS OWN STATE, for the same reason: a `default`
 * branch falling through to "planned" would turn any future status into a
 * promise. `bad` marks the states a reader must not skim past — all of them
 * mean this ticket points at nothing deliverable.
 */
export function shipState(key, options, kind) {
  const o = (Array.isArray(options) ? options : []).find((x) => x && x.key === key);
  if (!o) {
    return { state: "missing", bad: true, label: "no release record",
      hint: `${key}: no release record exists — this key names nothing` };
  }
  const cases = kind === KIND_CASES;
  switch (o.status) {
    case "released":
      return { state: "released", bad: false,
        label: o.date ? `shipped ${o.date}` : "shipped",
        hint: o.date ? `Delivered in ${key} on ${o.date}` : `Delivered in ${key}` };
    case "retired":
      return { state: "retired", bad: true, label: "version retired",
        hint: `${key} was retired: that version number will never ship, so this points at nothing deliverable` };
    case "closed":
      if (cases) {
        return { state: "closed", bad: false, label: "period closed",
          hint: `${key} is closed: every case in that period is finished` };
      }
      return { state: "closed", bad: true, label: "closed, nothing delivered",
        hint: `${key} was closed without delivering anything — its scope was resolved by decision, so no fix shipped here` };
    case "planned":
      if (cases) {
        return { state: "planned", bad: false, label: "period open",
          hint: `${key} is an open period — a month label, not a delivery date` };
      }
      return { state: "planned", bad: false,
        label: o.date ? `planned for ${o.date}` : "planned, no date set",
        hint: o.date ? `Not shipped yet — ${key} is planned for ${o.date}`
                     : `Not shipped yet — ${key} is a plan with no date recorded` };
    default:
      return { state: "unknown", bad: true,
        label: o.status ? `status "${o.status}"` : "status not recorded",
        hint: `${key}: unrecognised status ${JSON.stringify(o.status)}` };
  }
}

/**
 * WHICH ORDERING "after this version" USED. Returned on every result, because a
 * reader in a meeting must be able to tell a date-ordered answer from a
 * version-ordered one — they disagree for a hotfix cut from an older branch.
 */
export const ORDER_BY_SHIP_DATE = "ship-date";

// Every in-scope ticket of a release, flattened out of its feature groups and
// de-duplicated by id: the same ticket can be listed under more than one
// feature group, and a customer has not missed it twice.
function ticketsOf(r) {
  const seen = new Set();
  const out = [];
  for (const f of (r && r.features) || []) {
    for (const t of (f && f.tickets) || []) {
      if (!t || seen.has(String(t.id))) continue;
      seen.add(String(t.id));
      out.push(t);
    }
  }
  return out;
}

/**
 * missedSince(releases, product, version) -> report
 *
 * "A customer is on agent-3.x 3.2.0.9. What have they not got?"
 *
 * ONLY `released` COUNTS. A `planned` version is not something anyone is
 * missing, and `retired` never shipped — the support matrix, the findings
 * import and Phase 4 all test for `released` only, and so does this.
 *
 * ORDERED BY SHIP DATE, and the result says so. That is the honest "what
 * shipped before what", and it is right for every line on this board. It is
 * wrong for a hotfix cut from an older branch, where version lineage and
 * calendar order disagree — hence `order` travelling with the answer rather
 * than the caller having to remember which rule it asked for.
 *
 * A RELEASED VERSION WITH NO DATE CANNOT BE PLACED, so it is reported in
 * `unplaceable` instead of being silently sorted to one end. Sorting it first
 * would hide it from every customer; sorting it last would hand it to all of
 * them.
 *
 * SAME-DAY RELEASES ARE NOT GUESSED AT EITHER. Two versions sharing the
 * baseline's date have no recorded order between them, so they come back in
 * `sameDay` rather than being counted as missed or quietly dropped.
 *
 * `problem` is non-null when the question cannot be answered at all, and the
 * caller must say so rather than render an empty list as "nothing missing" —
 * the difference between "you are up to date" and "I could not tell" is the
 * whole value of this feature in front of a customer.
 */
export function missedSince(releases, product, version) {
  const base = { order: ORDER_BY_SHIP_DATE, from: null, missed: [], sameDay: [],
    unplaceable: [], fixes: 0, problem: null };
  const all = (Array.isArray(releases) ? releases : [])
    .filter((r) => r && r.product === product && r.status === "released");

  const here = all.find((r) => r && r.version === version);
  if (!here) {
    return { ...base, problem: "no-such-released-version" };
  }
  const unplaceable = all.filter((r) => !r.date).map((r) => r.version);
  if (!here.date) {
    return { ...base, from: { version, date: "" }, unplaceable,
      problem: "baseline-has-no-ship-date" };
  }

  const dated = all.filter((r) => r.date);
  const after = dated.filter((r) => r.date > here.date);
  const sameDay = dated
    .filter((r) => r.date === here.date && r.version !== here.version)
    .map((r) => r.version);

  // Dates are zero-padded YYYY-MM-DD, so string order is calendar order — the
  // same assumption matrixActivity documents above.
  after.sort((a, b) => (a.date < b.date ? -1 : a.date > b.date ? 1 : 0));

  const missed = after.map((r) => ({ version: r.version, date: r.date, tickets: ticketsOf(r) }));
  const ids = new Set();
  for (const m of missed) for (const t of m.tickets) ids.add(String(t.id));

  return { order: ORDER_BY_SHIP_DATE, from: { version: here.version, date: here.date },
    missed, sameDay, unplaceable, fixes: ids.size, problem: null };
}

/**
 * symptomOf(body) -> string | null
 *
 * WHAT THE CUSTOMER ACTUALLY EXPERIENCES without a given fix.
 *
 * A closed ticket's TITLE describes what SHIPPED — that is the release
 * workflow's rule, and it is right, because a problem-statement title on a done
 * ticket reads as a live defect. The consequence is that the title is useless
 * for telling a customer what is wrong with their build: "forwarder unit logs by
 * shell redirect, rotated daily" is the fix, not the fault.
 *
 * The fault is preserved by the rename convention as
 * `> **Originally filed as:** …`, which is the sentence an engineer can say out
 * loud in a meeting.
 *
 * RETURNS null WHEN IT IS NOT RECORDED, and the caller must say so. Six of the
 * 24 fixes a customer on agent-3.x 3.2.0.9 is missing closed before the
 * convention existed. Falling back to the title there would hand a customer a
 * confident description of their symptoms that is the opposite of true, which
 * is worse than a visible gap — the same absence rule the rest of the board
 * runs on.
 *
 * The trailing `> Renamed <date> when …` line is the bookkeeping for the rename
 * itself, not part of the symptom, so it is dropped.
 *
 * THE MARKER IS MATCHED LOOSELY, because the convention was applied by hand
 * before it was written down and the real board carries variants. #154 reads
 * `> **Resolved 2026-11-12.** Originally filed as: …` — no bold on the marker
 * and a sentence in front of it. Insisting on the canonical spelling reported
 * that ticket as having no symptom when it has one, and a FALSE gap is just as
 * wrong as a false answer: it tells the engineer there is nothing to say when
 * there is. Anything before the marker on that line is dropped.
 */
const MARKER = /\*{0,2}Originally filed as:?\*{0,2}:?\s*/;
export function symptomOf(body) {
  const lines = String(body || "").split("\n");
  const i = lines.findIndex((l) => MARKER.test(l));
  if (i === -1) return null;

  const parts = [lines[i].split(MARKER)[1] || ""];
  for (let j = i + 1; j < lines.length; j++) {
    const l = lines[j];
    if (!/^\s*>/.test(l)) break;                       // left the blockquote
    const inner = l.replace(/^\s*>\s?/, "");
    if (/^\s*$/.test(inner)) break;                    // blank line inside it
    if (/^Renamed\b/.test(inner.trim())) break;        // rename bookkeeping
    parts.push(inner);
  }
  // Markdown's two-space hard break is invisible once joined.
  const text = parts.join(" ").replace(/\s+/g, " ").trim().replace(/^\*+|\*+$/g, "").trim();
  return text || null;
}

/* THE CASE-ORIGIN CAPSULE — where a support case reached us from.
 *
 * The vocabulary is registered in the workspace's tags.json as six exact names
 * (`from-portal`, `from-ops`, `from-sales`, `from-pre-sales`, `from-si`,
 * `from-other`) and NOT as a `from-` prefix family. That is deliberate: the
 * registry refuses an unregistered `from-reseller`, so the list stays a
 * decision somebody made rather than whatever got typed.
 *
 * This function nevertheless derives the label from the tag instead of reading
 * it out of a fixed map, so a seventh origin added to the registry tomorrow
 * renders on day one. A map would silently drop it, and a row that hides an
 * origin it does not recognise is worse than one showing an unfamiliar word.
 *
 * NULL WHEN THERE IS NO ORIGIN, never a default. #197 and #203 are support
 * cases nobody has placed yet; "where did this come from" is exactly the
 * question that must not be answered by a fallback.
 *
 * MORE THAN ONE is a contradiction, not a choice. A case cannot have reached
 * us from two places at once, so the extras are reported rather than dropped —
 * picking the first silently would hide a hand-edit that needs fixing.
 */
const ORIGIN_PREFIX = "from-";

// Only the exceptions. Anything absent uses the tag's own suffix, which is
// already the readable word for five of the six.
const ORIGIN_LABEL = { si: "SI" };

const ORIGIN_HELP = {
  portal: "Filed as a portal issue (an external issue) — there is a customer thread behind it.",
  ops: "Relayed by ops / CI-CD or the MDR team. No portal issue behind it.",
  sales: "Raised by sales for a customer or a live deal. No portal issue behind it.",
  "pre-sales": "Raised during an evaluation, PoC or bid — not yet in production at this client.",
  si: "Raised by a systems integrator running it for the end customer, so the symptoms are second-hand.",
  other: "No from-* tag fits. The real source should be named in the body.",
};

export function originOf(tags) {
  // DE-DUPLICATED FIRST. The same origin listed twice is a redundant
  // hand-edit, not a contradiction, and reporting it as a conflict would cry
  // wolf on the one signal that is supposed to mean "go fix this file".
  const found = [...new Set((tags || [])
    .filter((t) => typeof t === "string")
    .map((t) => t.trim())
    .filter((t) => t.startsWith(ORIGIN_PREFIX) && t.length > ORIGIN_PREFIX.length))];
  if (found.length === 0) return null;

  const key = found[0].slice(ORIGIN_PREFIX.length);
  const others = found.slice(1);
  const label = ORIGIN_LABEL[key] || key;
  const help = ORIGIN_HELP[key] || `Case origin recorded as "${key}".`;
  return {
    tag: found[0],
    key,
    label,
    others,
    // The tooltip states the origin in words. The full definition lives in the
    // tag registry (Settings -> Tags); this is the reminder, not the contract.
    title: others.length
      ? `CONFLICT: this ticket carries ${found.length} origin tags (${found.join(", ")}). A case reached us from one place — remove the wrong ones.`
      : `Origin: ${label}. ${help}`,
  };
}
