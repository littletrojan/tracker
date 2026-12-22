// The Field reference: every field a product line sends, where its name came from,
// and who depends on it.
//
// WHY IT IS A PAGE. Our field names were inherited, not designed, and nobody wrote
// down from where. A maintainer who meets `user.uid` or `event.code: 1` has no way
// to learn that the first is collector 6.x's pre-ECS spelling and the second is a
// Sysmon event ID, short of asking the person who happens to remember. The evidence
// existed only in worknotes and in what ops' rules match. This page is that evidence,
// joined to the fields themselves, where the next agent will look for it.
//
// IT ANSWERS TWO QUESTIONS PER FIELD. Where did this come from, and why are we
// collecting it. The second one has a measured answer: how many of ops' rules read
// the field. A field no rule reads, riding on 99.96% of production events, is the
// `user.uid` case (#216) — and it is the only verdict here that suggests an action.
//
// IT READS FILES, NOT ELASTICSEARCH. Dated records under .scratch/.fields/ written
// by example-project/scripts/fields-snapshot.py. The tracker binds 0.0.0.0 and has
// no authentication, so no credential for production ES may live anywhere near it —
// the same rule as the Fleet page, for the same reason.
//
// WHAT THE MIRROR SEES. The per-field rule COUNTS live in the line files and are
// pushed. The rule TITLES live in ops-rule-usage.json, which push-mirror.sh leaves
// behind, so the mirror renders this page with counts and no titles. Nothing here
// branches on which side it is running — it renders `ruleUse.checked` and
// `ruleUse.local` as it finds them.
//
// EVERY JUDGEMENT IS IN lib/fields.js so it can be tested. "No rule reads this" is
// a claim about ops' data and must never be produced by a component.
import {
  useEffect, useMemo, useState } from "react"; import {   originFor, ruleUseFor, whyFor, pct, prodShare, needsExplanation, historyFor, summarise, filterFields, FILTERS, ecsAdviceFor, ECS_ALIGNED, ECS_RETYPE, ECS_NAMESPACED, COST_OPS, COST_FREE, COST_UNKNOWN,
} from "../lib/fields";

const VERDICT_WORDS = {
  needed: "ops rules read it",
  filter: "only the sensor's filters",
  unread: "sent, nothing reads it",
  absent: "not in production",
  unknown: "rule use not checked",
};

/** The event codes a field appears in, deduplicated across dev and production. */
function codesOf(field) {
  const seen = new Set();
  for (const env of ["prod", "dev"]) {
    for (const c of field?.seenIn?.[env]?.codes || []) seen.add(String(c));
  }
  // Numeric where possible: "1, 3, 11, 1000" reads as a sequence, "1, 1000, 11, 3"
  // reads as noise.
  return [...seen].sort((a, b) => {
    const na = Number(a), nb = Number(b);
    if (Number.isFinite(na) && Number.isFinite(nb)) return na - nb;
    return a.localeCompare(b);
  });
}

function Stat({ n, label, tone }) {
  return (
    <div className="fd-stat">
      <b className={tone ? `fd-tone-${tone}` : ""}>{n}</b>
      <span>{label}</span>
    </div>
  );
}

// One row, expandable. Shut it shows the answer; open it shows the evidence.
function Row({ field, notes, ruleUse, open, onToggle }) {
  const origin = originFor(field.field, notes, field.ecs?.status);
  const use = ruleUseFor(field, ruleUse);
  const why = whyFor(field, ruleUse);
  const share = prodShare(field);
  const hist = historyFor(field.field, notes);
  const note = notes?.fields?.[field.field];
  const ecs = ecsAdviceFor(field, ruleUse, notes);
  const codes = codesOf(field);

  return (
    <>
      <tr className={open ? "fd-row fd-open" : "fd-row"} onClick={onToggle}>
        <td className="fd-name">
          <button className="fd-disc" aria-expanded={open} aria-label={`Details for ${field.field}`}>
            {open ? "–" : "+"}
          </button>
          <code>{field.field}</code>
          {origin.sysmon && <span className="fd-chip fd-chip-sysmon" title="Sysmon heritage">Sysmon</span>}
        </td>
        <td className={origin.from === "none" ? "fd-dim" : ""}>
          {origin.origin}
          {origin.derived && <span className="fd-derived" title="derived from the namespace prefix map, not written by hand"> ·&nbsp;derived</span>}
        </td>
        <td>
          {field.ecs?.status === "ecs"
            ? <span className="fd-ecs">ECS{field.ecs.typeDiffers ? <span className="fd-chip fd-chip-warn" title={`ECS says ${field.ecs.type}, we send ${field.ecs.typeDiffers}`}>type differs</span> : null}</span>
            : <span className="fd-dim">not in ECS</span>}
        </td>
        <td className="fd-num">{share === null ? <span className="fd-dim">—</span> : pct(share)}</td>
        <td className="fd-codes">{codes.length ? codes.join(" ") : <span className="fd-dim">—</span>}</td>
        <td>
          <span className={`fd-why fd-why-${why.verdict}`}>{VERDICT_WORDS[why.verdict]}</span>
        </td>
      </tr>
      {open && (
        <tr className="fd-detail">
          <td colSpan={6}>
            <div className="fd-detail-grid">
              <div>
                <b>Why we collect it</b>
                <p>{why.words}.</p>
                {use.checked && use.rules > 0 && (
                  <p className="fd-sub">
                    {use.linux} Linux {use.linux === 1 ? "rule" : "rules"}, {use.windows} Windows
                    {use.eventFilter > 0 && <> · the sensor's event_filter keys on it in {use.eventFilter} place{use.eventFilter === 1 ? "" : "s"}</>}
                  </p>
                )}
                {!use.checked && (
                  <p className="fd-sub fd-dim">
                    ops-rule-usage.json is not on this board, so which rules read it was never
                    checked here. This is what the mirror shows.
                  </p>
                )}
                {use.titles.length > 0 && (
                  <details className="fd-rules">
                    <summary>{use.titles.length} rule{use.titles.length === 1 ? "" : "s"} by name (local board only)</summary>
                    <ul>
                      {use.titles.slice(0, 40).map((r) => (
                        <li key={r.id}>
                          <span className={`fd-as fd-as-${r.as || "match"}`}>{r.as || "match"}</span>
                          {r.title || r.id}
                          {r.os && <span className="fd-dim"> · {r.os}</span>}
                        </li>
                      ))}
                      {use.titles.length > 40 && <li className="fd-dim">… {use.titles.length - 40} more</li>}
                    </ul>
                  </details>
                )}
              </div>
              <div>
                <b>Where the name came from</b>
                <p>
                  {origin.origin}
                  {origin.from === "namespace" && <span className="fd-dim"> — by namespace prefix</span>}
                  {origin.from === "ecs" && <span className="fd-dim"> — it is in the ECS reference</span>}
                  {origin.from === "none" && <span className="fd-dim"> — nobody has written this down</span>}
                </p>
                {origin.note && <p className="fd-sub">{origin.note}</p>}
                {note?.linux && <p className="fd-sub"><b>Linux:</b> {note.linux}</p>}
                {note?.windows && <p className="fd-sub"><b>Windows:</b> {note.windows}</p>}
                {origin.plan && <p className="fd-plan"><b>Plan:</b> {origin.plan}</p>}
                {hist.length > 0 && (
                  <ul className="fd-hist-links">
                    {hist.map((h, i) => <li key={i}><span className="fd-date">{h.date}</span> {h.claim}</li>)}
                  </ul>
                )}
              </div>

              {/* Aligning to ECS, in two halves that are allowed to disagree: what is
                  wrong with the name (ours to decide) and what changing it would break
                  (ops'). The cost line quotes the rule count rather than a verdict word,
                  because "82 rules read it" is the fact someone acts on. */}
              <div className="fd-ecsadvice">
                <b>If we align it to ECS</b>
                <p className={`fd-ecs-${ecs.verdict}`}>{ecs.headline}</p>
                <p className={`fd-sub fd-cost-${ecs.cost}`}>
                  <b>{ecs.costLabel}</b>{" "}
                  {ecs.costWords}
                </p>
                {ecs.plan && <p className="fd-plan"><b>Decided:</b> {ecs.plan}</p>}
              </div>
            </div>
          </td>
        </tr>
      )}
    </>
  );
}

// The History panel: the story the rules reveal, in dated entries, each naming the
// fields it explains. It sits above the table because it is the part a person reads
// once and the table is the part they come back to.
function History({ notes, onField }) {
  const entries = notes?.history || [];
  if (!entries.length) return null;
  return (
    <details className="fd-history" open>
      <summary>
        <b>How these names came to be</b>
        <span className="fd-dim"> — {entries.length} recorded entries</span>
      </summary>
      <ol>
        {entries.map((h, i) => (
          <li key={i}>
            <span className="fd-date">{h.date}</span>
            <b>{h.claim}</b>
            <p>{h.evidence}</p>
            {(h.fields || []).length > 0 && (
              <p className="fd-hist-fields">
                {h.fields.map((f) => (
                  <button key={f} className="fd-fieldlink" onClick={() => onField(f)}>{f}</button>
                ))}
              </p>
            )}
          </li>
        ))}
      </ol>
    </details>
  );
}

export default function FieldsPage({ workspace, index, line, data, error, onLine, onRefresh }) {
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState("explain");
  const [open, setOpen] = useState(() => new Set());

  // A new line is a new table: an id expanded on one line means nothing on another.
  useEffect(() => { setOpen(new Set()); }, [line]);

  const notes = data?.notes || null;
  const ruleUse = data?.ruleUse || { checked: false };
  const all = useMemo(() => (Array.isArray(data?.fields) ? data.fields : []), [data]);
  const rows = useMemo(
    () => filterFields(all, { query, filter }, notes, ruleUse),
    [all, query, filter, notes, ruleUse],
  );
  const totals = useMemo(() => summarise(all, notes, ruleUse), [all, notes, ruleUse]);

  // Clicking a field in the History panel jumps to it: search for it, drop the
  // filter that might hide it, and open its row.
  const jumpTo = (f) => {
    setQuery(f); setFilter("all");
    setOpen(new Set([f]));
  };

  const toggle = (f) => setOpen((prev) => {
    const next = new Set(prev);
    next.has(f) ? next.delete(f) : next.add(f);
    return next;
  });

  return (
    <section className="fd">
      <div className="fd-head">
        <h2>Field reference</h2>
        {data?.asOf && <span className="fd-asof">read {data.asOf}</span>}
        <span className="fd-spacer" />
        <button className="btn-ghost" onClick={onRefresh}>Refresh</button>
      </div>

      <p className="fd-lede">
        Every field each line <em>has sent</em>, where its name came from, and which of
        ops’ rules depend on it. Written by <code>fields-snapshot.py</code>; this page
        only reads it.
        {/* "has sent", not "sends": this is built from what the index has RECEIVED, so a
            field the sensor only writes under some condition is missing entirely until
            that condition happens once. example.tamper.health.suppressed.<kind> is the
            worked example — it is written only when that kind's count is non-zero, so the
            kinds that have never been suppressed are absent from this page while being
            perfectly present in the product. Absence here is a fact about the index. */}
      </p>

      {index?.lines?.length > 1 && (
        <div className="fd-lines" role="tablist">
          {index.lines.map((l) => (
            <button key={l.line} role="tab" aria-selected={l.line === line}
              className={l.line === line ? "on" : ""} onClick={() => onLine(l.line)}>
              {l.line}
              {l.fields > 0 && <span className="fd-dim"> {l.fields}</span>}
            </button>
          ))}
        </div>
      )}

      {/* A failed request is not an absent record, and must never render as one. */}
      {error && (
        <div className="fd-absent fd-error">
          <b>The field reference could not be loaded</b>
          {error}. This says nothing about whether a reference exists — try Refresh.
        </div>
      )}

      {!error && index && !index.present && (
        <div className="fd-absent">
          <b>No field reference recorded on this board</b>
          Only the example board carries one. It is generated by
          <code> example-project/scripts/fields-snapshot.py build</code>, which writes
          <code> .scratch/.fields/</code>.
        </div>
      )}

      {!error && index?.present && data && !data.present && (
        <div className="fd-absent">
          <b>No record for “{line}”</b>
          The directory has no <code>lines/{line}.json</code>. That is not the same as the
          line sending no fields.
        </div>
      )}

      {!error && data?.present && (
        <>
          <div className="fd-totals">
            <Stat n={totals.fields} label="fields" />
            <Stat n={totals.ecs} label="in ECS" />
            <Stat n={totals.notEcs} label="not in ECS" />
            <Stat n={totals.needed} label="ops rules read" tone="needed" />
            <Stat n={totals.unread} label="sent, unread" tone="unread" />
            <Stat n={totals.noOrigin} label="origin not recorded" tone="dim" />
            <div className="fd-src">
              {data.indexPattern && <div><code>{data.indexPattern}</code></div>}
              {data.agentType && <div className="fd-dim">shipped by {data.agentType}</div>}
              {data.ecsVersion && <div className="fd-dim">checked against ECS {data.ecsVersion}</div>}
              <div className={ruleUse.checked ? "fd-dim" : "fd-warn"}>
                {ruleUse.checked
                  ? `${ruleUse.rules} ops rules, read ${ruleUse.asOf}`
                  : "rule use not checked on this board"}
              </div>
            </div>
          </div>

          <History notes={notes} onField={jumpTo} />

          <div className="fd-controls">
            <input className="fd-search" value={query} placeholder="Find a field…"
              onChange={(e) => setQuery(e.target.value)} aria-label="Find a field" />
            <div className="fd-filters" role="tablist">
              {Object.entries(FILTERS).map(([key, f]) => (
                <button key={key} role="tab" aria-selected={filter === key}
                  className={filter === key ? "on" : ""} onClick={() => setFilter(key)}>
                  {f.label}
                </button>
              ))}
            </div>
            <span className="fd-count">
              {rows.length === all.length ? `${all.length} fields` : `${rows.length} of ${all.length}`}
            </span>
          </div>

          <table className="fd-table">
            <thead>
              <tr>
                <th>Field</th><th>Origin</th><th>ECS</th>
                <th className="fd-num">In production</th><th>Event codes</th><th>Why we collect it</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((f) => (
                <Row key={f.field} field={f} notes={notes} ruleUse={ruleUse}
                  open={open.has(f.field)} onToggle={() => toggle(f.field)} />
              ))}
              {rows.length === 0 && (
                <tr><td colSpan={6} className="fd-dim fd-empty">
                  No field matches. {filter !== "all" && <button className="fd-fieldlink" onClick={() => setFilter("all")}>Show every field</button>}
                </td></tr>
              )}
            </tbody>
          </table>
        </>
      )}
    </section>
  );
}
