// The task queue — "what is waiting on a person", across the whole workspace.
//
// The board answers "where is the work in THIS feature". Nothing answered the
// question people actually open the tracker with, so the answer lived in a
// person's head: 59 tickets are ready-for-human on the example board, 10
// are in review, two have a gate in play, and none of that was visible from
// one place.
//
// IT IS OPINIONATED, or it is a second backlog. Each section shows its worst
// eight — severity first, then the oldest, because age is the only signal
// here that gets worse on its own — and says how many more there are.
//
// EVERY SECTION IS A FIELD ON THE TICKET, never who is looking. Sign-in arrived
// on 2026-12-22 (internal/server/auth.go) for boards served on an intranet; it
// decides who may read and write and who is the author of a write. It does NOT
// decide what this page lists: the rule that selects each section is printed
// next to its name, so any count can be checked by hand against the board, and
// that stops being true the moment a section depends on the reader. Per-person
// queues need a field on the ticket naming the person, not the account table.
import { useCallback, useEffect, useMemo, useState } from "react";
import { api } from "../lib/api";
import { buildQueue, groupByRelease } from "../lib/queue";
import { riskBadge } from "../lib/board";

function Row({ t, refOf, onOpen }) {
  const risk = riskBadge(t);
  const age = t.updated || "";
  return (
    <button className="q-row" onClick={() => onOpen(t)}>
      <span className="card-id">{refOf(t.feature) ? `${refOf(t.feature)}-${t.id}` : `#${t.id}`}</span>
      <span className="q-title">{t.title}</span>
      {risk && <span className={`risk-badge rb-${risk.key}`} title={risk.title}>{risk.label}</span>}
      <span className="rv-dim q-stage">{t.stage}</span>
      <span className="rv-dim q-age" title={`last changed ${age}`}>{age}</span>
    </button>
  );
}

export default function QueuePage({ workspace, features = [], columns = [], onOpenTicket }) {
  const [rows, setRows] = useState(null);
  const [err, setErr] = useState(null);
  const [showAll, setShowAll] = useState({});

  const load = useCallback(() => {
    api.changes(0)
      .then((d) => setRows((d.changed || []).filter((c) => c.kind === "ticket" && c.workspace === workspace)))
      .catch((e) => setErr(e.message));
  }, [workspace]);
  useEffect(() => { setRows(null); load(); }, [load]);

  const terminalIds = useMemo(() => {
    const ids = columns.filter((c) => c.terminal).map((c) => c.id);
    return new Set(ids.length ? ids : ["done"]);
  }, [columns]);

  const refOf = useCallback(
    (slug) => features.find((f) => f.slug === slug)?.ref || "", [features]);

  // Built unsliced; the page decides how much of each section to show, so
  // "show all 59" has something to show. buildQueue's own limit is still what
  // the tests pin.
  // "Open" means not in a terminal stage — the same rule the sections use.
  // Saying "179 open" while 41 of them are done would be the page's first
  // sentence contradicting its own contents.
  const liveCount = useMemo(
    () => (rows || []).filter((t) => !terminalIds.has(t.stage)).length, [rows, terminalIds]);
  const sections = useMemo(
    () => (rows ? buildQueue(rows, { terminalIds, limit: Infinity }) : []), [rows, terminalIds]);
  const TOP = 8;

  if (err) return <div className="empty">could not read the board — {err}</div>;
  if (!rows) return <div className="empty">loading…</div>;

  const open = (t) => onOpenTicket?.(t.feature, t.id);
  const nothing = sections.every((s) => s.total === 0);

  return (
    <div className="queue">
      <div className="q-head">
        <h2>Task queue</h2>
        <span className="rv-dim">
          {liveCount} open ticket{liveCount === 1 ? "" : "s"} in <b>{workspace}</b> ·
          every section says the rule it uses, so a count can be checked against the board
        </span>
        <span className="spacer" />
        <button className="btn btn-ghost btn-sm" onClick={load}>Refresh</button>
      </div>

      {nothing && <div className="empty">nothing is waiting — the whole workspace is clear</div>}

      {sections.map((s) => {
        const all = showAll[s.id];
        const shown = all ? s.rows : s.rows.slice(0, TOP);
        const more = Math.max(0, s.rows.length - TOP);
        return (
          <section key={s.id} className="q-sec">
            <div className="q-sec-head">
              <h3>{s.label}</h3>
              <span className={`q-count ${s.total ? "" : "zero"}`}>{s.total}</span>
              <span className="rv-dim q-rule">{s.rule}</span>
            </div>
            {s.total === 0 ? (
              <div className="empty q-empty">nothing here</div>
            ) : (
              groupByRelease(shown).map((g) => (
                <div key={g.release} className="q-group">
                  <div className="q-group-head">{g.release}</div>
                  {g.rows.map((t) => (
                    <Row key={`${t.feature}-${t.id}`} t={t} refOf={refOf} onOpen={open} />
                  ))}
                </div>
              ))
            )}
            {more > 0 && (
              <button className="btn btn-ghost btn-sm q-more"
                onClick={() => setShowAll((m) => ({ ...m, [s.id]: !m[s.id] }))}
                title="the rest of this section, same order">
                {all ? "show fewer" : `show all ${s.total} (${more} more)`}
              </button>
            )}
          </section>
        );
      })}
    </div>
  );
}
