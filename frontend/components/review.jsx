// The Code review page: follow a review while it runs, and track every finding
// until someone has actually dealt with it.
//
// WHY IT IS A PAGE AND NOT A SETTINGS PANEL. Settings → Code review answers
// "is the worker healthy", which is a question about the MACHINE. This page
// answers "what did the reviewer say about my work, and what is still open",
// which is a question about the WORK — and until it existed the only way to ask
// it was `commit-review-ctl status` in a shell, or opening tickets one at a time.
//
// Three views, and they are deliberately different shapes:
//   Live      — what is happening right now. Polled, never cached.
//   Findings  — one row per finding across the whole board. The cross-ticket
//               question ("what is still open in this release") lives here.
//   Ticket    — every commit reviewed for one ticket, and its findings.
//
// Live reads the worker's status file, which exists only on the machine that
// runs the reviewer; the mirror says so instead of rendering an empty dashboard.
// Findings and Ticket read the workspace sidecars, so they work identically on
// the mirror — which is the reason the findings live in the workspace at all.
import { useCallback, useEffect, useMemo, useState } from "react";
import { api, currentUser } from "../lib/api";
import { attribution, qualifiedRef, refIsQualified, splitByBoard, elsewhereWords } from "../lib/review";

const STATES = ["open", "fixed", "accepted", "false-positive"];

// The reviewer's enum, in words. A page that prints `pass_with_comments` is
// showing its database to the reader.
const VERDICT_WORDS = {
  pass: "pass",
  pass_with_comments: "pass, with comments",
  needs_changes: "needs changes",
  fail: "fail",
  skipped: "skipped",
  duplicate: "already reviewed",
  error: "error",
};
const verdictWords = (v) => VERDICT_WORDS[v] || String(v || "").replace(/_/g, " ");

const SEVERITIES = ["critical", "high", "medium", "low", "info"];

// The rule the gate uses, said once, where the badge is.
const BLOCKS_RULE = "critical or high severity AND confidence ≥ 0.8 — this one can fail the gate";

// The first sentence of a finding, for a table that has to be scannable. The
// rest is one click away; nothing is dropped.
function firstSentence(text) {
  const t = String(text || "").trim();
  const m = /^(.{40,}?[.!?])\s/.exec(t);
  if (m) return { head: m[1], rest: t.slice(m[1].length).trim() };
  return { head: t, rest: "" };
}

function SevChip({ value, confidence }) {
  const sev = (value || "").toLowerCase();
  const title = confidence != null
    ? `${sev || "unrated"} severity, confidence ${Number(confidence).toFixed(2)}`
    : sev;
  return (
    <span className={`sev-chip sv-${SEVERITIES.includes(sev) ? sev : "other"}`} title={title}>
      {sev || "—"}
    </span>
  );
}

// Whether a finding can fail the gate is THE SERVER'S ANSWER (`blocking`), not
// a rule re-implemented here. This page exists to explain the gate, so a second
// copy of the threshold in JavaScript would start explaining a different gate
// the day the first one changes.
function blocks(f) {
  return !!f.blocking;
}

function StateChip({ value }) {
  const s = value || "open";
  return <span className={`fs-chip fs-${STATES.includes(s) ? s : "unknown"}`}>{s}</span>;
}

function fmtWhen(iso) {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

/* ----------------------------------------------------------------- Live */

function LiveView({ workspace }) {
  const [st, setSt] = useState(null);
  const [err, setErr] = useState(null);

  useEffect(() => {
    let alive = true;
    const load = () => api.reviewStatus()
      .then((d) => { if (alive) { setSt(d); setErr(null); } })
      .catch((e) => { if (alive) setErr(e.message); });
    load();
    const iv = setInterval(load, 4000);
    return () => { alive = false; clearInterval(iv); };
  }, []);

  if (err) return <div className="empty">could not read the reviewer status — {err}</div>;
  if (!st) return <div className="empty">loading…</div>;
  if (!st.installed) {
    return (
      <div className="empty">
        <b>Live is not available here.</b>
        <div className="rv-dim">
          It reads the reviewer&rsquo;s status file on the machine that runs the worker. A mirror
          runs no worker, so there is nothing to follow — Findings and the per-ticket view below
          work as normal, because they read the board itself.
        </div>
      </div>
    );
  }

  const ageMs = st.updated_at ? Date.now() - Date.parse(st.updated_at) : null;
  const stale = ageMs === null || ageMs > 20000;
  const state = stale ? "stale" : st.paused ? "paused" : "running";
  const q = st.queue || { depth: 0, cap: 0 };
  const atCap = q.cap > 0 && q.depth >= q.cap;
  // The reviewer is shared by every board on this machine, so its rows must be
  // attributed before any of them are shown as this board's.
  const curWhere = st.current ? attribution(st.current, workspace) : null;
  const split = splitByBoard(st.recent, workspace);
  // The window comes FROM the worker, which is what filters by it. Hardcoding
  // a number here would let the page claim a window the data does not have.
  const windowWords = st.recent_window_days
    ? `the last ${st.recent_window_days} day${st.recent_window_days === 1 ? "" : "s"}`
    : "this window";

  return (
    <div className="rv">
      <div className="rv-row">
        <span className={`rv-dot st-${state}`} />
        <b>
          {state === "running" ? "Reviewer running"
            : state === "paused" ? "Paused" : "Worker not reporting"}
        </b>
        <span className="rv-dim">
          {stale
            ? "no update for over 20s — it is probably stopped"
            : `updated ${Math.round(ageMs / 1000)}s ago · queue ${q.depth}/${q.cap}`}
          {st.paused && st.pause_reason ? ` · ${st.pause_reason}` : ""}
          {atCap && " · AT CAP — the commit hook has stopped enqueuing"}
        </span>
        {(st.failures_24h ?? 0) > 0 && (
          <span className="rv-bad">{st.failures_24h} failure(s) in 24h</span>
        )}
      </div>

      <div className="cr-now">
        {st.current ? (
          <>
            <span className="cr-pulse" />
            <b>Reviewing now</b>
            <code>{String(st.current.sha).slice(0, 10)}</code>
            <span>{st.current.repo}</span>
            {/* The ref is QUALIFIED and attributed. This line used to print a
                bare "#01" with no workspace check at all, on whichever board you
                happened to be viewing — the one ref format the rest of the
                system forbids, in the most prominent place on the page. */}
            {qualifiedRef(st.current) && (
              <span
                className={curWhere === "mine" && refIsQualified(st.current) ? "card-id" : "rv-dim"}
                title={curWhere === "other"
                  ? `on the ${st.current.ticket_workspace} board — open that board to see it`
                  : curWhere === "unattributed"
                    ? "this review records no board"
                    : refIsQualified(st.current) ? ""
                      : "unresolved — a bare id is not unique across this board's features"}>
                {qualifiedRef(st.current)}
                {curWhere === "mine" ? (refIsQualified(st.current) ? "" : " ?") : " ↗"}
              </span>
            )}
            {curWhere === "other" && (
              <span className="rv-dim">
                on the <b>{st.current.ticket_workspace}</b> board, not this one
              </span>
            )}
            {curWhere === "unattributed" && (
              <span className="rv-dim">board not recorded</span>
            )}
            <span className="rv-dim">since {fmtWhen(st.current.started_at)}</span>
          </>
        ) : (
          <span className="rv-dim">idle — nothing is being reviewed</span>
        )}
      </div>

      <h3 className="rv-h">
        Recent on <b>{workspace}</b>
        {split.mineTotal > split.mine.length && (
          <span className="rv-dim"> — newest {split.mine.length} of {split.mineTotal}</span>
        )}
      </h3>
      {split.mine.length === 0 ? (
        /* "Nothing on THIS board" is not "nothing reviewed". Saying the second
           when only the first is true is how a quiet board looked broken. */
        <div className="empty">
          nothing reviewed on <b>{workspace}</b> in {windowWords}
        </div>
      ) : (
        <table className="rv-table">
          <thead>
            <tr><th>time</th><th>commit</th><th>repo</th><th>ticket</th><th>verdict</th><th>gate</th><th>took</th></tr>
          </thead>
          <tbody>
            {split.mine.map((r, i) => {
              const bad = !["reviewed", "skipped", "duplicate"].includes(r.outcome);
              return (
                <tr key={`${r.sha}-${i}`} className={bad ? "rv-r-bad" : ""}>
                  <td className="rv-dim">{fmtWhen(r.ts)}</td>
                  <td><code>{String(r.sha).slice(0, 8)}</code></td>
                  <td>{r.repo}</td>
                  <td>
                    {qualifiedRef(r)
                      ? <span
                          className={refIsQualified(r) ? "card-id" : "rv-dim"}
                          title={refIsQualified(r) ? ""
                            : "unresolved — a bare id is not unique across this board's features"}>
                          {qualifiedRef(r)}{refIsQualified(r) ? "" : " ?"}
                        </span>
                      : <span className="rv-dim">—</span>}
                  </td>
                  <td className={bad ? "rv-bad" : ""}>{verdictWords(r.verdict || r.outcome)}</td>
                  <td><span className={`rv-gate g-${r.gate || "none"}`}>{r.gate || "—"}</span></td>
                  <td className="rv-dim">{r.duration_s ?? "—"}s</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
      {/* The shared worker is still worth knowing about — it explains a queue
          and a wait. It is reported as a COUNT, so other boards can no longer
          crowd this board's rows out of the table the way they did. */}
      {split.elsewhere > 0 && (
        <p className="rv-elsewhere">
          One reviewer serves every board on this machine. {elsewhereWords(split)}{" "}
          Open that board to see them.
        </p>
      )}
      <p className="rv-foot">
        Bounds, rubric layers and the prompts are in <b>Settings → Code review</b>, read-only.
        Pausing or re-running a review is <code>commit-review-ctl</code>, on the machine: this board has
        no authentication.
      </p>
    </div>
  );
}

/* ------------------------------------------------------------- Findings */

// The resolve form. Which fields it asks for IS the policy — and the server
// refuses the same combinations with a 422, so a determined `curl` gets the
// same answer as the page.
function ResolveForm({ finding, onApply, onCancel, busy }) {
  const [state, setState] = useState(finding.state === "open" ? "fixed" : finding.state);
  // The server's refusal is shown HERE, not only as a toast. A 422 says exactly
  // which field is missing, and that belongs next to the field — a toast at the
  // bottom of a long table is missed, which is how a refusal starts to look
  // like a page that silently does nothing.
  const [err, setErr] = useState(null);
  const [sha, setSha] = useState(finding.resolution?.sha || "");
  const [reason, setReason] = useState(finding.resolution?.reason || "");
  // NOT pre-filled with a name. Whoever records the decision is part of the
  // record, and a default would quietly attribute it to someone who was not
  // the one clicking. Empty is stored as "human".
  const [by, setBy] = useState(finding.resolution?.by || "");

  const needsSha = state === "fixed";
  const needsReason = state === "accepted" || state === "false-positive";

  return (
    <div className="cr-resolve">
      <select value={state} onChange={(e) => setState(e.target.value)} aria-label="New state">
        {STATES.map((s) => <option key={s} value={s}>{s}</option>)}
      </select>
      {needsSha && (
        <input className="cr-in" placeholder="commit that fixed it (sha)" value={sha}
          onChange={(e) => setSha(e.target.value)} />
      )}
      {needsReason && (
        <input className="cr-in cr-in-wide" placeholder="why — one line, it goes on the ticket too"
          value={reason} onChange={(e) => setReason(e.target.value)} />
      )}
      {/* With sign-in the server records the signed-in account and ignores a
          typed name, so the field is not offered — a box whose contents are
          thrown away would tell you something was recorded that was not. */}
      {state !== "open" && !currentUser() && (
        <input className="cr-in cr-in-sm" placeholder="who" value={by}
          onChange={(e) => setBy(e.target.value)} />
      )}
      {state !== "open" && currentUser() && (
        <span className="rv-dim">as {currentUser().name}</span>
      )}
      <button className="btn btn-primary btn-sm" disabled={busy}
        onClick={async () => {
          setErr(null);
          const e = await onApply({ state, sha: sha.trim(), reason: reason.trim(), by: by.trim() });
          if (e) setErr(e);
        }}>
        Record
      </button>
      <button className="btn btn-ghost btn-sm" onClick={onCancel}>Cancel</button>
      {state === "open" && <span className="rv-dim">reopening clears the recorded resolution</span>}
      {err && <span className="cr-err" role="alert">{err}</span>}
    </div>
  );
}

function FindingRow({ row, readOnly, onResolve, onOpenTicket, showTicket = true, busy }) {
  const [open, setOpen] = useState(false);
  const [editing, setEditing] = useState(false);
  const loc = row.file ? (row.line ? `${row.file}:${row.line}` : row.file) : "";
  const { head, rest } = firstSentence(row.issue);

  return (
    <>
      <tr className={row.state === "open" ? "" : "cr-resolved"}>
        {showTicket && (
          <td>
            <button className="card-id as-link" onClick={() => onOpenTicket?.(row)}
              title="open this ticket on the board">
              {row.featureRef ? `${row.featureRef}-${row.ticket}` : `#${row.ticket}`}
            </button>
          </td>
        )}
        <td><code title={row.sha}>{String(row.sha || "").slice(0, 8) || "—"}</code></td>
        <td className="cr-sev">
          <SevChip value={row.severity} confidence={row.confidence} />
          {blocks(row) && <span className="cr-blocks" title={BLOCKS_RULE}>blocks</span>}
        </td>
        {/* Confidence as a column, not only a tooltip: without it there is no
            way to see why one HIGH blocks and the next one does not. */}
        <td className="cr-conf" title={`the reviewer's confidence (${BLOCKS_RULE})`}>
          {row.confidence == null ? "—" : Number(row.confidence).toFixed(2)}
        </td>
        <td className="cr-issue">
          <button className="as-link disc" aria-expanded={open} onClick={() => setOpen((v) => !v)}
            title={rest ? "show the whole finding" : "show the details"}>
            <span className="disc-mark" aria-hidden="true" />
            {loc && <code className="cr-loc">{loc}</code>}{" "}
            <span className="disc-label plain">{open ? row.issue : head}</span>
            {rest && !open && <span className="rv-dim"> … </span>}
          </button>
          {row.priorId && (
            <div className="rv-dim cr-prior">
              possibly the same as <code>{row.priorId}</code> on an earlier commit — kept as its own row
            </div>
          )}
        </td>
        <td>
          <StateChip value={row.state} />
          {row.shipped && row.state === "open" && (
            <span className="cr-shipped" title="this ticket's code has already shipped — an open finding here may just be a fix nobody recorded">
              shipped
            </span>
          )}
        </td>
        <td className="cr-res">
          {row.resolution
            ? (
              <span className="rv-dim" title={row.resolution.reason || ""}>
                {row.resolution.sha
                  ? <>fixed in <code>{row.resolution.sha.slice(0, 8)}</code></>
                  : row.resolution.reason}
                {row.resolution.by ? ` · ${row.resolution.by}` : ""}
                {row.resolution.at ? ` · ${row.resolution.at}` : ""}
              </span>
            )
            : <span className="rv-dim">—</span>}
        </td>
        {!readOnly && (
          <td className="cr-act">
            <button className="btn btn-ghost btn-sm" onClick={() => setEditing((v) => !v)}>
              {row.state === "open" ? "Resolve" : "Change"}
            </button>
          </td>
        )}
      </tr>
      {open && (
        <tr className="cr-detail">
          <td colSpan={readOnly ? 7 : 8}>
            <div className="cr-issue-full">{row.issue}</div>
            {row.suggestion && <div className="cr-sugg"><b>Suggested.</b> {row.suggestion}</div>}
            <div className="rv-dim">
              raised {row.raised || "—"} · finding <code>{row.id}</code>
              {row.releases?.length ? ` · ships in ${row.releases.join(", ")}` : ""}
            </div>
          </td>
        </tr>
      )}
      {editing && !readOnly && (
        <tr className="cr-detail">
          <td colSpan={readOnly ? 7 : 8}>
            <ResolveForm finding={row} busy={busy}
              onCancel={() => setEditing(false)}
              onApply={async (d) => {
                const err = await onResolve(row, d);
                if (!err) setEditing(false);
                return err;
              }} />
          </td>
        </tr>
      )}
    </>
  );
}

function FindingsView({ workspace, readOnly, onOpenTicket, flash }) {
  const [rows, setRows] = useState([]);
  const [err, setErr] = useState(null);
  const [busy, setBusy] = useState(false);
  const [state, setState] = useState("open");
  const [severity, setSeverity] = useState("all");
  const [release, setRelease] = useState("all");
  // Work still in flight vs work already out. An open finding on shipped code
  // usually means nobody recorded the fix (see F13-06), which is a different
  // question from "what is still being worked on".
  const [scope, setScope] = useState("all");
  const [grouped, setGrouped] = useState(true);

  const load = useCallback(() => {
    api.findings(workspace)
      .then((d) => { setRows(d.findings || []); setErr(null); })
      .catch((e) => setErr(e.message));
  }, [workspace]);
  useEffect(() => { load(); }, [load]);

  const releases = useMemo(() => {
    const s = new Set();
    for (const r of rows) for (const k of r.releases || []) s.add(k);
    return [...s].sort();
  }, [rows]);

  const shown = useMemo(() => rows.filter((r) => {
    if (state === "open" && r.state !== "open") return false;
    if (state === "resolved" && r.state === "open") return false;
    if (state !== "all" && state !== "open" && state !== "resolved" && r.state !== state) return false;
    if (severity === "blocking" && !blocks(r)) return false;
    if (severity !== "all" && severity !== "blocking" && r.severity !== severity) return false;
    if (release !== "all" && !(r.releases || []).includes(release)) return false;
    if (scope === "open-work" && r.shipped) return false;
    if (scope === "shipped" && !r.shipped) return false;
    return true;
  }), [rows, state, severity, release, scope]);

  const resolve = async (row, d) => {
    setBusy(true);
    try {
      await api.setFindingState(row.feature, row.ticket, row.id, d);
      load();
      flash?.(`Finding marked ${d.state}`);
      return null;
    } catch (e) {
      flash?.(e.message, true);
      return e.message;
    } finally {
      setBusy(false);
    }
  };

  const groups = useMemo(() => {
    if (!grouped) return [["", shown]];
    const m = new Map();
    for (const r of shown) {
      const key = `${r.featureRef || r.feature}-${r.ticket}`;
      if (!m.has(key)) m.set(key, []);
      m.get(key).push(r);
    }
    return [...m.entries()];
  }, [shown, grouped]);

  if (err) return <div className="empty">could not read the findings — {err}</div>;

  const openBlocking = rows.filter((r) => r.state === "open" && blocks(r)).length;

  return (
    <div className="cr-findings">
      <div className="cr-filters">
        <label>
          state
          <select value={state} onChange={(e) => setState(e.target.value)}>
            <option value="open">open</option>
            <option value="resolved">resolved</option>
            <option value="all">all</option>
            {STATES.filter((s) => s !== "open").map((s) => <option key={s} value={s}>{s}</option>)}
          </select>
        </label>
        <label>
          severity
          <select value={severity} onChange={(e) => setSeverity(e.target.value)}>
            <option value="all">all</option>
            <option value="blocking">blocking only</option>
            {SEVERITIES.map((s) => <option key={s} value={s}>{s}</option>)}
          </select>
        </label>
        <label>
          release
          <select value={release} onChange={(e) => setRelease(e.target.value)}>
            <option value="all">all</option>
            {releases.map((k) => <option key={k} value={k}>{k}</option>)}
          </select>
        </label>
        <label title="work already in customers' hands, versus work still in flight">
          scope
          <select value={scope} onChange={(e) => setScope(e.target.value)}>
            <option value="all">all</option>
            <option value="open-work">not shipped yet</option>
            <option value="shipped">already shipped</option>
          </select>
        </label>
        <label className="cr-check">
          <input type="checkbox" checked={grouped} onChange={(e) => setGrouped(e.target.checked)} />
          group by ticket
        </label>
        <span className="spacer" />
        <button className={`btn btn-sm ${severity === "blocking" ? "btn-primary" : "btn-ghost"}`}
          title={BLOCKS_RULE}
          onClick={() => setSeverity(severity === "blocking" ? "all" : "blocking")}>
          blocking only
        </button>
        <span className="rv-dim">
          {shown.length} shown · {rows.length} recorded · <b className={openBlocking ? "rv-bad" : ""}>{openBlocking}</b> open and blocking
        </span>
        <button className="btn btn-ghost btn-sm" onClick={load}>Refresh</button>
      </div>

      {rows.length === 0 && (
        <div className="empty">
          <b>No findings recorded on this board.</b>
          <div className="rv-dim">
            That is not the same as &ldquo;nothing found&rdquo;: a review only lands here when the
            reviewer could resolve the commit&rsquo;s ticket reference. Import the reviewer&rsquo;s
            own records with <code>tracker -import-reviews auto</code> (it reports first; add
            <code>-apply</code> to write).
          </div>
        </div>
      )}

      {shown.length === 0 && rows.length > 0 && (
        <div className="empty">nothing matches these filters</div>
      )}

      {groups.map(([key, list]) => (
        list.length === 0 ? null : (
          <div key={key || "all"} className="cr-group">
            {key && (
              <div className="cr-group-head">
                <button className="card-id as-link" onClick={() => onOpenTicket?.(list[0])}>{key}</button>
                <span className="cr-group-title">{list[0].ticketTitle}</span>
                <span className="rv-dim">{list[0].stage}</span>
                {list[0].releases?.length > 0 && (
                  <span className="rv-dim">{list[0].releases.join(", ")}</span>
                )}
              </div>
            )}
            <table className="rv-table cr-table">
              <thead>
                <tr>
                  {!key && <th>ticket</th>}
                  <th>commit</th><th>severity</th><th title={BLOCKS_RULE}>conf</th>
                  <th>finding</th><th>state</th><th>resolution</th>
                  {!readOnly && <th />}
                </tr>
              </thead>
              <tbody>
                {list.map((r) => (
                  <FindingRow key={`${r.feature}-${r.ticket}-${r.id}`} row={r} busy={busy}
                    readOnly={readOnly} showTicket={!key}
                    onResolve={resolve} onOpenTicket={onOpenTicket} />
                ))}
              </tbody>
            </table>
          </div>
        )
      ))}
    </div>
  );
}

/* --------------------------------------------------------- Per ticket */

function TicketView({ slug, ticketRef, id, readOnly, onOpenTicket, flash }) {
  const [doc, setDoc] = useState(null);
  const [err, setErr] = useState(null);
  const [busy, setBusy] = useState(false);

  const load = useCallback(() => {
    if (!slug || !id) return;
    api.ticketFindings(slug, id)
      .then((d) => { setDoc(d); setErr(null); })
      .catch((e) => setErr(e.message));
  }, [slug, id]);
  useEffect(() => { load(); }, [load]);

  if (!slug) return <div className="empty">no such ticket on this board</div>;
  if (err) return <div className="empty">could not read this ticket&rsquo;s reviews — {err}</div>;
  if (!doc) return <div className="empty">loading…</div>;

  const resolve = async (row, d) => {
    setBusy(true);
    try {
      await api.setFindingState(slug, id, row.id, d);
      load();
      flash?.(`Finding marked ${d.state}`);
      return null;
    } catch (e) {
      flash?.(e.message, true);
      return e.message;
    } finally { setBusy(false); }
  };

  const findings = [...(doc.findings || [])].sort((a, b) => {
    if ((a.state === "open") !== (b.state === "open")) return a.state === "open" ? -1 : 1;
    return 0;
  });
  // An absent gate arrives as "", null or undefined depending on the path it
  // took; normalising first stops the page from announcing a disagreement
  // between two ways of saying "nothing recorded". And with no reviews there
  // is nothing to derive, so there is nothing to disagree with either.
  const norm = (g) => (g == null || g === "" ? "n/a" : g);
  const agree = norm(doc.gateStored) === norm(doc.gateDerived) || !doc.gateDerived;

  return (
    <div className="cr-ticket">
      <div className="cr-ticket-head">
        <button className="card-id as-link" onClick={() => onOpenTicket?.({ feature: slug, ticket: id })}>
          {ticketRef ? `${ticketRef}-${id}` : `#${id}`}
        </button>
        <span className="rv-dim">{doc.reviews?.length || 0} commit(s) reviewed</span>
        <span className={`rv-gate g-${doc.gateDerived || "none"}`} title="derived from the open findings">
          derived: {doc.gateDerived || "—"}
        </span>
        <span className={`rv-gate g-${doc.gateStored || "none"}`} title="the gate currently stored on the ticket">
          stored: {doc.gateStored || "—"}
        </span>
        {!agree && (
          <span className="rv-bad" title="the stored gate has not caught up with the findings">
            they disagree — the stored gate predates these findings
          </span>
        )}
      </div>

      <h3 className="rv-h">Commits reviewed</h3>
      {(doc.reviews || []).length === 0 ? (
        <div className="empty">
          <b>No review recorded for this ticket.</b>
          <div className="rv-dim">Which is not the same as a clean review.</div>
        </div>
      ) : (
        <table className="rv-table">
          <thead><tr><th>commit</th><th>verdict</th><th>by</th><th>when</th><th>findings</th></tr></thead>
          <tbody>
            {doc.reviews.map((r) => (
              <tr key={r.sha || "nosha"}>
                <td><code title={r.sha}>{String(r.sha || "").slice(0, 10) || "—"}</code></td>
                <td className={r.verdict === "fail" ? "rv-bad" : ""}>{r.verdict}</td>
                <td className="rv-dim">{r.by}</td>
                <td className="rv-dim">{r.at}</td>
                <td className="rv-dim">{r.findings}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      <h3 className="rv-h">Findings — {doc.blockingOpen || 0} open and blocking</h3>
      {findings.length === 0 ? (
        <div className="empty">no findings recorded</div>
      ) : (
        <table className="rv-table cr-table">
          <thead>
            <tr>
              <th>commit</th><th>severity</th><th title={BLOCKS_RULE}>conf</th>
              <th>finding</th><th>state</th><th>resolution</th>
              {!readOnly && <th />}
            </tr>
          </thead>
          <tbody>
            {findings.map((f) => (
              <FindingRow key={f.id} row={{ ...f, feature: slug, ticket: id }} showTicket={false}
                readOnly={readOnly} busy={busy} onResolve={resolve} />
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}

/* ------------------------------------------------------------- the page */

export default function CodeReviewPage({
  workspace, readOnly, features = [], tab = "live", onTab,
  ticket = null, onOpenTicket, flash,
}) {
  const slug = useMemo(() => {
    if (!ticket) return null;
    if (ticket.feature) return ticket.feature;
    const f = features.find((x) => (x.ref || "").toUpperCase() === (ticket.ref || "").toUpperCase());
    return f ? f.slug : null;
  }, [ticket, features]);

  return (
    <div className="cr-page">
      {/* The row carries the divider; the inner track is the control, the same
          .seg-tabs the drawer uses. */}
      <div className="cr-tabs">
        <div className="seg-tabs" role="tablist" aria-label="Code review views">
          <button role="tab" aria-selected={tab === "live"} className={tab === "live" ? "on" : ""}
            onClick={() => onTab("live")}>Live</button>
          <button role="tab" aria-selected={tab === "findings"} className={tab === "findings" ? "on" : ""}
            onClick={() => onTab("findings")}>Findings</button>
          {ticket && (
            <button role="tab" aria-selected={tab === "ticket"} className={tab === "ticket" ? "on" : ""}
              onClick={() => onTab("ticket")}>
              {ticket.ref ? `${ticket.ref}-${ticket.id}` : `#${ticket.id}`}
            </button>
          )}
        </div>
      </div>

      {tab === "live" && <LiveView workspace={workspace} />}
      {tab === "findings" && (
        <FindingsView workspace={workspace} readOnly={readOnly} flash={flash}
          onOpenTicket={onOpenTicket} />
      )}
      {tab === "ticket" && (
        <TicketView slug={slug} ticketRef={ticket?.ref} id={ticket?.id} readOnly={readOnly}
          flash={flash} onOpenTicket={onOpenTicket} />
      )}
    </div>
  );
}
