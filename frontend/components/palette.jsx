// Ctrl-K: go to a ticket, a feature or a release by name.
//
// WHY. Finding #158 meant knowing which feature holds it, switching the board
// to that feature, then searching — or editing the URL by hand. The board's
// search is a filter on the feature you are already in; this is the way to
// something you are NOT looking at.
//
// WHERE THE DATA COMES FROM. `GET /api/changes?since=0` already returns one
// compact record per ticket across every workspace — id, title, feature,
// workspace, stage, status — which is exactly the index this needs. No new
// endpoint, and nothing cached between openings: the board is edited from a
// terminal as often as from here, and a stale palette sending someone to a
// ticket that moved is worse than a 150 ms wait.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api } from "../lib/api";
import { rankMatches } from "../lib/search";

export default function Palette({ features = [], releases = [], onPick, onClose }) {
  const [rows, setRows] = useState([]);
  const [q, setQ] = useState("");
  const [sel, setSel] = useState(0);
  const [err, setErr] = useState(null);
  const inputRef = useRef(null);
  const listRef = useRef(null);

  useEffect(() => {
    let alive = true;
    api.changes(0)
      .then((d) => {
        if (!alive) return;
        const bySlug = Object.fromEntries(features.map((f) => [f.slug, f]));
        // /api/changes answers { changed, now, since } — the list is `changed`.
        const tickets = (d.changed || [])
          .filter((c) => c.kind === "ticket")
          .map((c) => ({
            kind: "ticket",
            id: c.id,
            title: c.title,
            feature: c.feature,
            workspace: c.workspace,
            stage: c.stage,
            ref: bySlug[c.feature]?.ref || "",
          }));
        const feats = features.map((f) => ({
          kind: "feature", id: f.ref, title: f.title, feature: f.slug,
          workspace: f.workspace, stage: f.state, ref: f.ref,
        }));
        const rels = releases.map((r) => ({
          kind: "release", id: `${r.product}@${r.version}`, title: r.notesTitle || r.product,
          product: r.product, version: r.version, stage: r.status, ref: "",
        }));
        setRows([...tickets, ...feats, ...rels]);
      })
      .catch((e) => { if (alive) setErr(e.message); });
    return () => { alive = false; };
  }, [features, releases]);

  useEffect(() => { inputRef.current?.focus(); }, []);

  const hits = useMemo(() => rankMatches(rows, q).slice(0, 30), [rows, q]);
  useEffect(() => { setSel(0); }, [q]);

  const pick = useCallback((row) => { if (row) { onPick(row); onClose(); } }, [onPick, onClose]);

  const onKey = (e) => {
    if (e.key === "Escape") { e.preventDefault(); onClose(); return; }
    if (e.key === "ArrowDown") { e.preventDefault(); setSel((i) => Math.min(i + 1, hits.length - 1)); }
    if (e.key === "ArrowUp") { e.preventDefault(); setSel((i) => Math.max(i - 1, 0)); }
    if (e.key === "Enter") { e.preventDefault(); pick(hits[sel]); }
  };

  // Keep the highlighted row in view when the keyboard moves past the fold.
  useEffect(() => {
    const el = listRef.current?.querySelector(`[data-i="${sel}"]`);
    el?.scrollIntoView({ block: "nearest" });
  }, [sel]);

  return (
    <div className="modal pal-modal" onMouseDown={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      <div className="pal" role="dialog" aria-label="Go to">
        <input ref={inputRef} className="pal-in" value={q} placeholder="go to — 158, F13-02, 3.3.0.4, or words from a title"
          onChange={(e) => setQ(e.target.value)} onKeyDown={onKey} aria-label="Go to" />
        {err && <div className="empty">could not read the board — {err}</div>}
        {!err && rows.length === 0 && <div className="empty">loading…</div>}
        {!err && rows.length > 0 && hits.length === 0 && <div className="empty">nothing matches</div>}
        <div className="pal-list" ref={listRef}>
          {hits.map((r, i) => (
            <button key={`${r.kind}-${r.feature || r.product}-${r.id}`} data-i={i}
              className={`pal-row ${i === sel ? "on" : ""}`}
              onMouseEnter={() => setSel(i)} onClick={() => pick(r)}>
              <span className={`pal-kind k-${r.kind}`}>{r.kind}</span>
              <span className="card-id">
                {r.kind === "ticket" ? (r.ref ? `${r.ref}-${r.id}` : `#${r.id}`) : r.id}
              </span>
              <span className="pal-title">{r.title}</span>
              <span className="rv-dim">{r.stage}</span>
              {r.workspace && <span className="rv-dim pal-ws">{r.workspace}</span>}
            </button>
          ))}
        </div>
        <div className="pal-foot rv-dim">
          ↑↓ to move · Enter to open · Esc to close — an exact id wins, then a ref, then a release, then title words
        </div>
      </div>
    </div>
  );
}
