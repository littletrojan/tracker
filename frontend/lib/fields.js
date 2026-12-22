// The field reference's reading rules: where a field's name came from, who
// depends on it, and whether it needs explaining at all.
//
// WHY THIS IS A LIB AND NOT THE COMPONENT. Every judgement on this page is a claim
// about ops' data — "no rule reads this", "this came from Sysmon", "this is safe to
// drop". Those have to be testable, and they have to say "not recorded" rather than
// guess. The component renders what these functions decide and decides nothing
// itself.
//
// THE ABSENCE RULE, three times over. A field with no origin says so. A board with
// no ops-rule-usage.json says rule use was NOT CHECKED, which is not the same as no
// rule using the field. A field absent from production says so rather than showing
// a zero. Each of those was a sentence someone could have read as a decision.

/** The origin precedence, highest first. Exported so the page can show it. */
export const ORIGIN_SOURCES = ["note", "namespace", "ecs", "none"];

/**
 * originFor(fieldName, notes, ecsStatus) -> {origin, from, note, sysmon, plan, derived}
 *
 * A hand-written note beats a namespace prefix; a prefix beats the ECS fallback;
 * and nothing at all is "origin not recorded", never a guess. `derived` marks the
 * two lower tiers so the page can show a hand-written origin as the stronger claim
 * it is.
 */
export function originFor(fieldName, notes, ecsStatus) {
  const hand = notes?.fields?.[fieldName]?.origin;
  if (hand?.source) {
    return {
      origin: hand.source, from: "note", note: hand.note || "",
      sysmon: !!hand.sysmon, plan: notes.fields[fieldName].plan || "", derived: false,
    };
  }
  // THE MOST SPECIFIC PREFIX WINS, not the first one listed. `example.tamper.`
  // and `example.` both match a tamper field and they say different things —
  // one names the collector, the other only names the namespace. Scanning in file
  // order would hand the answer to whichever happened to be written first, so
  // adding a narrower entry later would silently do nothing and the editor would
  // have no way to tell. An exact entry is maximally specific and beats every
  // prefix.
  let best = null;
  for (const p of notes?.namespaces?.prefixes || []) {
    for (const m of p.match || []) {
      // A prefix entry is either a prefix ("winlog.") or a whole field name
      // ("fields.class", "@version"): a dot-terminated entry is a prefix, anything
      // else must match exactly, or "log.offset" would also claim "log.offsetXYZ".
      const isPrefix = m.endsWith(".");
      if (isPrefix ? fieldName.startsWith(m) : fieldName === m) {
        const score = isPrefix ? m.length : Infinity;
        if (!best || score > best.score) best = { score, p };
      }
    }
  }
  if (best) {
    return { origin: best.p.origin, from: "namespace", note: best.p.note || "", sysmon: false, plan: "", derived: true };
  }
  if (ecsStatus === "ecs" && notes?.namespaces?.ecsFallback) {
    return { origin: "ECS standard", from: "ecs", note: notes.namespaces.ecsFallback, sysmon: false, plan: "", derived: true };
  }
  return { origin: "origin not recorded", from: "none", note: "", sysmon: false, plan: "", derived: false };
}

/**
 * ruleUseFor(field, ruleUse) -> {checked, rules, asExclusion, eventFilter, titles}
 *
 * The counts come from the line file, which reaches the mirror. The titles come
 * from the local-only file and are simply absent there — hence `checked`, which
 * the page must print instead of a zero when nobody has looked.
 */
export function ruleUseFor(field, ruleUse) {
  const u = field?.opsUse || {};
  const rules = (u.rulesLinux || 0) + (u.rulesWindows || 0);
  const out = {
    checked: !!ruleUse?.checked,
    rules, linux: u.rulesLinux || 0, windows: u.rulesWindows || 0,
    asExclusion: u.asExclusion || 0, eventFilter: u.eventFilter || 0,
    titles: [],
  };
  if (ruleUse?.checked && ruleUse.local && ruleUse.byField) {
    out.titles = ruleUse.byField[field.field] || [];
  }
  return out;
}

/** prodShare(field) -> number|null. null means "not seen in production", never 0. */
export function prodShare(field) {
  const p = field?.seenIn?.prod;
  if (!p || typeof p.share !== "number") return null;
  return p.share;
}

/**
 * whyFor(field, ruleUse) -> {verdict, words}
 *
 * The question the page exists to answer: why are we collecting this?
 *
 * `needed` — ops rules read it, so removing it breaks detection.
 * `filter`  — only the sensor's own event_filter keys on it.
 * `unread`  — it rides on production events and nothing reads it. This is the
 *             user.uid case (#216) and the only verdict that suggests an action.
 * `absent`  — not seen in production at all, so nothing can be concluded.
 * `unknown` — rule use was never checked; saying "unread" here would be a lie.
 */
export function whyFor(field, ruleUse) {
  const use = ruleUseFor(field, ruleUse);
  const share = prodShare(field);
  if (use.rules > 0) {
    const parts = [`${use.rules} ops rule${use.rules === 1 ? "" : "s"} read it`];
    if (use.asExclusion > 0) parts.push(`${use.asExclusion} as an exclusion`);
    return { verdict: "needed", words: parts.join(", ") };
  }
  if (use.eventFilter > 0) {
    return { verdict: "filter", words: `no rule reads it; the sensor's event_filter keys on it in ${use.eventFilter} place${use.eventFilter === 1 ? "" : "s"}` };
  }
  if (!use.checked) return { verdict: "unknown", words: "rule use not checked" };
  if (share === null) return { verdict: "absent", words: "not seen in production" };
  return { verdict: "unread", words: `on ${pct(share)} of production events, no rule reads it` };
}

/**
 * pct(0.9996) -> "99.96%". Kept here so the table and the summary cannot disagree.
 *
 * ROUNDING MUST NOT REACH 100. One decimal turns 99.96% into "100.0%", and
 * "user.uid rides on 100% of production events" is a different, wronger sentence
 * than "99.96%" — the gap is the whole reason anyone looked. So anything above 99
 * keeps two decimals, and only a share at or past the threshold prints 100%.
 */
export function pct(share) {
  if (typeof share !== "number") return "—";
  if (share >= 0.9999) return "100%";
  const v = share * 100;
  if (v >= 99) return `${v.toFixed(2)}%`;
  return `${v >= 10 ? v.toFixed(1) : v.toFixed(2)}%`;
}

/**
 * needsExplanation(field, notes) -> boolean
 *
 * Decision 1 of the spec: the page is the full schema reference, but a field that
 * is ECS-clean and uncontroversial is collapsed, so the ones that need a human are
 * the ones you see. A field is open if any of these is true:
 *
 *   - it is not in ECS at all;
 *   - it is in ECS but we send a different type (the event.code long-vs-keyword case);
 *   - someone wrote a note about it;
 *   - ops' rules or the sensor's own filters depend on it.
 */
export function needsExplanation(field, notes) {
  if (!field) return false;
  if (field.ecs?.status !== "ecs") return true;
  if (field.ecs?.typeDiffers) return true;
  if (notes?.fields?.[field.field]) return true;
  const u = field.opsUse || {};
  return (u.rulesLinux || 0) + (u.rulesWindows || 0) + (u.eventFilter || 0) > 0;
}

/**
 * historyFor(fieldName, notes) -> entries[]
 *
 * The link back from a field to the history entries that explain it. An entry
 * names its fields, so this is a reverse lookup rather than a second list to keep
 * in step.
 */
export function historyFor(fieldName, notes) {
  return (notes?.history || []).filter((h) => (h.fields || []).includes(fieldName));
}

/**
 * summarise(line, notes) -> counts the page prints above the table.
 *
 * Every number here is derived from the rows on screen rather than from the
 * generator's own `counts` block, so a filtered view cannot show a total that
 * disagrees with what is under it.
 */
export function summarise(fields, notes, ruleUse) {
  const out = {
    fields: fields.length, ecs: 0, notEcs: 0, explained: 0,
    needed: 0, unread: 0, filter: 0, absent: 0, unknown: 0, noOrigin: 0,
  };
  for (const f of fields) {
    if (f.ecs?.status === "ecs") out.ecs++; else out.notEcs++;
    if (needsExplanation(f, notes)) out.explained++;
    if (originFor(f.field, notes, f.ecs?.status).from === "none") out.noOrigin++;
    out[whyFor(f, ruleUse).verdict]++;
  }
  return out;
}

/** The filters the page offers, as a single source for the buttons and the logic. */
export const FILTERS = {
  all: { label: "Every field", keep: () => true },
  explain: { label: "Needs explaining", keep: (f, notes) => needsExplanation(f, notes) },
  notEcs: { label: "Not in ECS", keep: (f) => f.ecs?.status !== "ecs" },
  needed: { label: "Ops rules read it", keep: (f, n, u) => whyFor(f, u).verdict === "needed" },
  unread: { label: "Sent but unread", keep: (f, n, u) => whyFor(f, u).verdict === "unread" },
  noOrigin: { label: "Origin not recorded", keep: (f, n) => originFor(f.field, n, f.ecs?.status).from === "none" },
};

/** Apply the search box and one filter. Search matches the field name only. */
export function filterFields(fields, { query = "", filter = "all" } = {}, notes, ruleUse) {
  const q = query.trim().toLowerCase();
  const keep = (FILTERS[filter] || FILTERS.all).keep;
  return fields.filter((f) => {
    if (q && !f.field.toLowerCase().includes(q)) return false;
    return keep(f, notes, ruleUse);
  });
}

// ---------------------------------------------------------------- ECS advice

export const ECS_ALIGNED = "aligned";       // already an ECS name, mapped as ECS says
export const ECS_RETYPE = "retype";         // ECS name, different mapping
export const ECS_NAMESPACED = "namespaced"; // ours, and correctly out of ECS's way
export const ECS_MOVE = "move";             // a bare name sitting in ECS's namespace

// What it would COST to change the field, which is a question about ops, not us.
export const COST_UNKNOWN = "unknown";      // nobody has checked who reads it
export const COST_OPS = "ops";              // rules read it: ops' call, not ours
export const COST_PROD = "prod";            // no rule, but it is in production
export const COST_FREE = "free";            // nothing reads it, never shipped

/**
 * ecsAdviceFor(field, ruleUse, notes) -> {verdict, headline, cost, costWords, plan}
 *
 * What it would take to bring one field in line with ECS, and what that would
 * break. Two independent halves, deliberately:
 *
 *   WHAT is wrong with the name — ours to decide, read off the ECS status.
 *   WHAT IT COSTS to fix — ops', read off how many of their rules depend on it.
 *
 * They are kept apart because they disagree all the time. `process.executable`
 * is ECS-clean and 117 rules read it; `tamper.syscall` is a bare top-level name
 * nothing reads. The first needs no change at any price, the second needs one
 * and is free today. A single "should we fix this" score would average those two
 * facts into a number that is wrong about both.
 *
 * THE COST IS UNKNOWN UNLESS SOMEBODY LOOKED. On the mirror the rule export is
 * absent by design, so ruleUse.checked is false and this must say "not checked"
 * rather than read a missing count as zero and advise a rename that would break
 * ops' rules. That is the same rule the rest of this page follows for absence,
 * and it is the one that would do real damage if it were broken here.
 */
export function ecsAdviceFor(field, ruleUse, notes) {
  const e = field?.ecs || {};
  const name = field?.field || "";
  const use = ruleUseFor(field, ruleUse);
  const share = prodShare(field);

  let verdict, headline;
  if (e.status === "ecs" && e.typeDiffers) {
    verdict = ECS_RETYPE;
    headline = `The name is ECS; the mapping is not — ECS says ${e.type}. `
      + "Align the mapping, not the name: a type change can still break a range or term query.";
  } else if (e.status === "ecs") {
    verdict = ECS_ALIGNED;
    headline = `Already ECS${e.fieldSet ? ` (${e.fieldSet}, ${e.level})` : ""}. Nothing to align.`;
  } else if (name.startsWith("example.")) {
    verdict = ECS_NAMESPACED;
    headline = "Already follows ECS's rule for vendor data: ours, under our own namespace, "
      + "out of ECS's way. There is no ECS field to move it to — leave the name alone.";
  } else {
    verdict = ECS_MOVE;
    headline = "A bare top-level name, which is the namespace ECS reserves. The ECS-aligned "
      + "move is an ECS field where one fits, otherwise example.* (#216).";
  }

  // Is there actually a change on the table? Only RETYPE and MOVE propose one.
  const needsWork = verdict === ECS_RETYPE || verdict === ECS_MOVE;

  // The cost half. Checked first, because an unchecked count is not a zero.
  let cost, costWords;
  if (!use.checked) {
    cost = COST_UNKNOWN;
    costWords = "Cost unknown: nobody has checked which of ops' rules read this field. "
      + "Do not plan a rename off this page until someone has.";
  } else if (use.rules > 0 || use.eventFilter > 0) {
    cost = COST_OPS;
    const bits = [];
    if (use.rules > 0) bits.push(`${use.rules} ops rule${use.rules === 1 ? "" : "s"} read it`);
    if (use.asExclusion > 0) bits.push(`${use.asExclusion} of them as an exclusion`);
    if (use.eventFilter > 0) bits.push(`the sensor's event_filter keys on it in ${use.eventFilter} place${use.eventFilter === 1 ? "" : "s"}`);
    // THE PRESCRIPTION ONLY APPEARS WHEN THERE IS WORK TO DO. On a field that is
    // already ECS this used to finish "dual-write the new name, let ops migrate" —
    // migration steps for a rename nobody asked for, under a heading saying
    // nothing needs aligning. State the dependency; prescribe only if we are
    // actually proposing a change.
    costWords = `${bits.join(", ")}. Ops own the rules and the filter values.`
      + (needsWork
        ? " So this is their call, not ours: dual-write the new name, let ops migrate,"
          + " then drop the old one (#216)."
        : " Nothing needs changing here, but that dependency is why it must keep working.");
  } else if (share === null) {
    cost = COST_FREE;
    costWords = needsWork
      ? "No ops rule reads it and it has never reached production, so the name "
        + "can change without breaking anything. That stops being true once it ships."
      : "Nothing reads it and it has never reached production, so nothing is at stake either way.";
  } else {
    cost = COST_PROD;
    costWords = `No ops rule reads it, but it is on ${pct(share)} of production events. `
      + (needsWork
        ? "Ops' dashboards and saved searches are not visible to us, so check with them before "
          + "renaming or dropping it (#216)."
        : "Ops' dashboards are not visible to us, so treat the name as load-bearing even though "
          + "no rule reads it.");
  }

  // The label belongs with the sentence it introduces. It used to be chosen in the
  // component, which is how "Free to change today:" ended up over "leave the name
  // alone" — the label read off the cost alone and knew nothing about the verdict.
  const costLabel = cost === COST_UNKNOWN ? "Cost not known here:"
    : cost === COST_OPS ? "Ops depend on it:"
    : !needsWork ? "For reference:"
    : cost === COST_FREE ? "Free to change today:"
    : "Check with ops first:";

  return { verdict, headline, cost, costLabel, costWords, plan: notes?.fields?.[name]?.plan || "" };
}
