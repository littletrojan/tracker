// Meeting minutes: presentation logic for the Minutes page.
//
// Everything the page needs to decide lives here rather than in the component,
// because lib/ is the layer with tests. The component renders what these
// return and makes no judgements of its own.

export const PRIVATE = "private";
export const SHARED = "shared";

// visibilityLabel says where a record can be read, in the words a person would
// use rather than the directory name.
//
// "Workstation only" and not "Private": the question a reader is actually
// asking is "can my colleagues see this", and the honest answer names the
// places. "Internal" is avoided everywhere in this feature because it reads as
// "internal to the company", which is the opposite of what private/ means.
export function visibilityLabel(visibility) {
  return visibility === SHARED ? "On the intranet mirror" : "Workstation only";
}

// visibilityHint is the longer form, for a title attribute.
export function visibilityHint(visibility) {
  return visibility === SHARED
    ? "Colleagues can read this on the intranet mirror after the next push."
    : "This stays on this workstation and the NAS. It is excluded from the mirror push, so colleagues cannot read it.";
}

// onMirror mirrors store.Minute.OnMirror — one definition of "colleagues can
// read this", so the page and the server cannot disagree about it.
export function onMirror(m) {
  return (m?.visibility || PRIVATE) === SHARED;
}

// confirmed is false unless the record says exactly true.
//
// Absent reads as NOT confirmed, matching the store: silence means nobody has
// said they reviewed it, and only an explicit claim may promote a record.
export function confirmed(m) {
  return m?.confirmed === true;
}

// resolveMinuteId turns whatever arrived in the URL into a real id, or null.
//
// Tolerant on input, canonical on output — the same contract as the line
// filters. A record id is generated lower-case, but a hand-written file need
// not be, and a shared link may have been through something that changed its
// case. An id that matches nothing returns null so the caller can fall back to
// the list and tidy the address bar.
//
// Returns null on an EMPTY list rather than guessing, because an empty list
// means "not loaded yet" at least as often as it means "none recorded" — the
// race that F28-10 had to guard against on the Performance page.
export function resolveMinuteId(list, id) {
  const want = String(id ?? "").trim().toLowerCase();
  if (!want || !Array.isArray(list) || !list.length) return null;
  const hit = list.find((m) => String(m?.id ?? "").toLowerCase() === want);
  return hit ? hit.id : null;
}

// monthOf is the YYYY-MM a record belongs to, or "" when its date is unusable.
export function monthOf(m) {
  const d = String(m?.date ?? "");
  return /^\d{4}-\d{2}/.test(d) ? d.slice(0, 7) : "";
}

// groupByMonth turns the flat list into month sections, newest first.
//
// A history page is read by scrolling back through time, and a bare list of
// twenty dated rows gives the eye nothing to land on. Records with an unusable
// date are kept in a final group rather than dropped: a record the page refuses
// to show is a record nobody can fix.
export function groupByMonth(list) {
  const order = [];
  const byMonth = new Map();
  for (const m of Array.isArray(list) ? list : []) {
    const key = monthOf(m);
    if (!byMonth.has(key)) {
      byMonth.set(key, []);
      order.push(key);
    }
    byMonth.get(key).push(m);
  }
  order.sort((a, b) => {
    if (a === b) return 0;
    if (!a) return 1; // undated last
    if (!b) return -1;
    return a < b ? 1 : -1; // newest month first
  });
  return order.map((month) => ({ month, label: month || "No date recorded", items: byMonth.get(month) }));
}

// counts is the summary strip: how many records, how many colleagues can read,
// how many nobody has reviewed.
//
// "onMirror" is stated as a count on purpose. It is the number that should be
// looked at before anyone assumes the board is private, and a number nobody
// shows is a number nobody checks.
export function counts(list) {
  const items = Array.isArray(list) ? list : [];
  let shared = 0;
  let unconfirmed = 0;
  let sharedUnconfirmed = 0;
  for (const m of items) {
    const s = onMirror(m);
    const c = confirmed(m);
    if (s) shared++;
    if (!c) unconfirmed++;
    if (s && !c) sharedUnconfirmed++;
  }
  return { total: items.length, shared, private: items.length - shared, unconfirmed, sharedUnconfirmed };
}

// attendeeLabel renders the attendee list, keeping "not recorded" distinct from
// "nobody came".
//
// Absence is the whole point: the store writes no key when the list is
// unrecorded, and a page that printed "—" for both would erase the difference
// the record format went to trouble to keep.
export function attendeeLabel(m) {
  const a = m?.attendees;
  if (!Array.isArray(a) || a.length === 0) return null; // caller renders "not recorded"
  return a.join("、");
}

// --- provenance -------------------------------------------------------------
// `source` says WHO WROTE the minutes text. `sourceUrl` says where the
// recording lives. They are different claims and the page keeps them apart:
// a Notetaker recording link does not mean Notetaker wrote the summary.

export const SOURCE_LABELS = {
  notetaker: "Notetaker AI summary",
  agent: "An AI agent",
  hand: "A person",
};

// Null when unrecorded, so the caller renders "not recorded" rather than
// guessing. An unknown value is shown AS WRITTEN rather than dropped -- a
// record that says something we do not understand must not look like one that
// says nothing.
export function sourceLabel(m) {
  const s = (m?.source || "").trim();
  if (!s) return null;
  return SOURCE_LABELS[s] || s;
}

// What to call the recording link. The URL's own host, because that is a fact
// the URL carries; `source` is not it. Null when there is no usable link.
export function recordingLabel(m) {
  const u = (m?.sourceUrl || "").trim();
  if (!u) return null;
  try {
    return new URL(u).host || u;
  } catch {
    return u; // not parseable as a URL: show what was recorded, unchanged
  }
}
