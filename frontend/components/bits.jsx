// The small pieces of chrome that are not a page: the query cheatsheet, the
// mirror's freshness badge, and the new-ticket dialog.
//
// Extracted from pages/index.jsx with F14-12, so that file holds routing,
// state and composition.
import { useEffect, useRef, useState } from "react";
import { PRIORITIES, STATUSES, STATUS_META, LockIcon } from "../lib/ui";
import { QUERY_FIELDS, QUERY_IS } from "../lib/query";

function QueryHelp({ onPick, onClose }) {
  const examples = [
    ["status:ready-for-human", "what is waiting on me"],
    ["status:ready-for-agent tag:3.x", "Claude's queue, 3.x only"],
    ["stage:review -tag:4.x", "in review, excluding 4.x"],
    ["tag:verified:*", "anything with a verification tag"],
    ["release:agent-3.x@3.3.0.2", "what shipped in a version"],
    ['title:"glibc floor"', "exact phrase in the title"],
    ['body:"single-pass"', "search the body (opt-in)"],
    ["completed>=2026-10-01", "finished this month"],
    ["is:blocked", "has a blocked_by entry"],
    ["gate:code-review:fail", "a gate that failed review"],
    ["gate:fail", "anything failing any gate"],
    ["is:gated -gate:*:pass", "gated, not yet all passing"],
    ["(stage:review OR stage:doing) tag:3.x", "grouping with OR"],
  ];
  return (
    <div className="query-help" role="dialog" aria-label="Query syntax">
      <div className="qh-head">
        <b>Query syntax</b>
        <button className="btn btn-ghost btn-sm" onClick={onClose} aria-label="Close">✕</button>
      </div>
      <p className="qh-note">
        Plain words still work — <code>linux 4.x</code> matches both, <code>#72</code> finds a ticket.
        Words search id, title and tags; use <code>body:</code> to include the body.
      </p>
      <div className="qh-grid">
        {examples.map(([q, why]) => (
          <button key={q} className="qh-ex" onClick={() => onPick(q)}>
            <code>{q}</code><span>{why}</span>
          </button>
        ))}
      </div>
      <p className="qh-note">
        <b>Fields</b> <code>{QUERY_FIELDS.join(" ")}</code><br />
        <b>is:</b> <code>{QUERY_IS.join(" ")}</code><br />
        <b>Operators</b> <code>AND</code> <code>OR</code> <code>NOT</code> <code>-term</code>{" "}
        <code>( )</code> <code>*</code> <code>&gt;= &lt;=</code>
      </p>
    </div>
  );
}

// A mirror is pushed by hand, so it WILL be stale; the only question is whether
// the reader can tell. The badge states both facts a viewer needs: this is a
// copy, and this is how old it is. "unknown" is shown rather than a guess when
// the push left no stamp.

function MirrorBadge({ mirror = {} }) {
  const when = mirror.pushedAt ? new Date(mirror.pushedAt) : null;
  const ok = when && !Number.isNaN(when.getTime());
  const days = ok ? Math.floor((Date.now() - when.getTime()) / 86400000) : null;
  const age = !ok ? "last push unknown"
    : days >= 1 ? `pushed ${days}d ago`
    : `pushed ${when.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}`;
  return (
    <span className={`mirror-badge ${days !== null && days >= 3 ? "stale" : ""}`}
      title={`Read-only mirror${mirror.source ? ` of ${mirror.source}` : ""}. Edit on the machine that owns the board.${ok ? `\nPushed ${when.toLocaleString()}` : ""}`}>
      <LockIcon />
      <b>Read-only mirror</b>
      <span className="mirror-age">{age}</span>
    </span>
  );
}

// ---------- workspace settings (a page, not a modal) ----------
//
// Columns, the tag vocabulary and product lines are all workspace CONFIGURATION,
// and all three used to open a translucent dialog over whatever you were looking
// at. Three problems with that: the board showed through the sheet you were
// editing, the sheet was narrower than the table it had to hold (the tag editor
// is four columns wide), and each editor was reachable only from one view.
//
// They now share one opaque page with a section rail. Each panel owns a draft and
// only pushes on Save, so a half-typed row never reaches the server, and re-seeds
// from props whenever the saved value changes — which is also what Revert does.

function CreateDialog({ onClose, onCreate }) {
  const [title, setTitle] = useState("");
  const [status, setStatus] = useState("needs-triage");
  const [priority, setPriority] = useState("medium");
  return (
    <div className="modal" onClick={onClose}>
      <div className="dialog" onClick={(e) => e.stopPropagation()}>
        <h2>New ticket</h2>
        <div className="field">
          <label>Title</label>
          <input autoFocus value={title} onChange={(e) => setTitle(e.target.value)} placeholder="What needs doing?"
            onKeyDown={(e) => { if (e.key === "Enter" && title.trim()) onCreate({ title, status, priority }); }} />
        </div>
        <div className="field-row">
          <div className="field">
            <label>Status</label>
            <select value={status} onChange={(e) => setStatus(e.target.value)}>
              {STATUSES.map((s) => <option key={s} value={s}>{STATUS_META[s]?.label || s} ({s})</option>)}
            </select>
          </div>
          <div className="field">
            <label>Priority</label>
            <select value={priority} onChange={(e) => setPriority(e.target.value)}>
              {PRIORITIES.map((p) => <option key={p} value={p}>{p}</option>)}
            </select>
          </div>
        </div>
        <div className="dialog-actions">
          <button className="btn btn-ghost" onClick={onClose}>Cancel</button>
          <button className="btn btn-primary" disabled={!title.trim()} onClick={() => onCreate({ title, status, priority })}>Create</button>
        </div>
      </div>
    </div>
  );
}

export { QueryHelp, MirrorBadge, CreateDialog };
