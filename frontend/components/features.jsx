// The Features board: one zoom level above the ticket board. A card here is a
// whole feature — an idea that has not earned tickets yet, or a body of work in
// flight. Dragging a card left-to-right answers "should we build this?", which
// is deliberately not a question the ticket stages can express: one accepted
// feature becomes N tickets, and a stage transition can never multiply a card.
import { useEffect, useState } from "react";
import {
  DndContext, DragOverlay, PointerSensor, KeyboardSensor,
  useSensor, useSensors, closestCorners, useDroppable,
} from "@dnd-kit/core";
import { SortableContext, useSortable, verticalListSortingStrategy } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { api } from "../lib/api";
import {
  Badge, CloseIcon, Comment, ExpandIcon, Markdown, ReadingView, StatusSelect,
  ViewEditToggle, CopyLink, STATUSES, STATUS_META,
  parseComments, bodyWithoutComments, joinBody, flipCheckbox,
} from "../lib/ui";

export const FEATURE_STATES = ["intake", "proposed", "accepted", "active", "shipped", "declined"];
export const FEATURE_STATE_LABEL = {
  intake: "Issues synced from portal",
  proposed: "Proposed",
  accepted: "Accepted",
  active: "Active",
  shipped: "Shipped",
  declined: "Declined",
};
const FEATURE_STATE_HINT = {
  intake: "a customer report, straight from the portal — triage it, then split it into tickets",
  proposed: "an idea — not committed work yet",
  accepted: "decided yes; needs splitting into tickets",
  active: "has tickets in flight",
  shipped: "all tickets done and verified",
  declined: "decided no — kept so the reasoning survives",
};

// Open tickets, counting every stage the board does not call terminal. The
// page is read to find where work IS, and the Active column sorted by
// whatever order the API returned put a finished feature above the one
// holding 138 open tickets.
function openOf(f) {
  let n = 0;
  for (const [stage, count] of Object.entries(f.counts || {})) {
    if (stage !== "done") n += count || 0;
  }
  return n;
}

function groupFeatures(features) {
  const c = Object.fromEntries(FEATURE_STATES.map((s) => [s, []]));
  const sorted = [...features].sort((a, b) => {
    const oa = openOf(a), ob = openOf(b);
    if (oa !== ob) return ob - oa;                       // where the work is
    if ((a.total || 0) !== (b.total || 0)) return (b.total || 0) - (a.total || 0);
    return String(b.updated || "").localeCompare(String(a.updated || "")); // then freshest
  });
  for (const f of sorted) (c[f.state] || c.proposed).push(f.slug);
  return c;
}

export function FeatureBoard({ features, onMove, onStatus, onOpen, onSplit }) {
  const [cols, setCols] = useState(() => groupFeatures(features));
  const [activeId, setActiveId] = useState(null);
  const bySlug = Object.fromEntries(features.map((f) => [f.slug, f]));

  // Resync from server data whenever not mid-drag.
  useEffect(() => { if (!activeId) setCols(groupFeatures(features)); }, [features, activeId]);

  // A mirror passes onMove = null; no sensors means the cards never drag.
  const allSensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
    useSensor(KeyboardSensor),
  );
  const sensors = onMove ? allSensors : [];

  const findContainer = (id, c) => (id in c ? id : Object.keys(c).find((k) => c[k].includes(id)));

  const onDragEnd = ({ active, over }) => {
    setActiveId(null);
    if (!over) return;
    const from = findContainer(active.id, cols);
    const to = findContainer(over.id, cols);
    if (!from || !to || from === to) return;
    // Optimistic: move the card now, let the PATCH reconcile (or bounce) after.
    setCols((prev) => ({
      ...prev,
      [from]: prev[from].filter((s) => s !== active.id),
      [to]: [...prev[to], active.id],
    }));
    onMove(bySlug[active.id], to);
  };

  // 1.3 — a brand-new workspace used to show six empty columns and a Board tab
  // leading to a blank page, which reads as broken rather than as "start here".
  // The reason the gate exists is in this file's header comment and had never
  // reached a screen; it is the only thing worth saying at this moment.
  if (features.length === 0) {
    return (
      <div className="first-run">
        <h2>Nothing here yet — start with a feature</h2>
        <p>
          Tickets live <em>under</em> a feature, which is why the Board is empty until one exists.
          The split is deliberate: a feature answers <b>“should we build this?”</b>, and one accepted
          feature becomes many tickets — a question a board column can never express, because moving
          a card between stages can never multiply it.
        </p>
        <p className="first-run-flow">
          <span>Propose</span><span>→</span><span>Accept</span><span>→</span>
          <span>Split into tickets</span><span>→</span><span>Board</span>
        </p>
        <p className="hint">
          Use <b>New feature</b> above. Customer reports arrive on their own, in
          <b> Issues synced from portal</b>, and get split the same way.
        </p>
      </div>
    );
  }

  return (
    <DndContext sensors={sensors} collisionDetection={closestCorners}
      onDragStart={({ active }) => setActiveId(active.id)}
      onDragEnd={onDragEnd} onDragCancel={() => setActiveId(null)}>
      <div className="board board-features">
        {FEATURE_STATES.map((state) => (
          <FeatureColumn key={state} state={state} slugs={cols[state] || []} bySlug={bySlug}
            onStatus={onStatus} onOpen={onOpen} onSplit={onSplit} />
        ))}
      </div>
      <DragOverlay>
        {activeId && bySlug[activeId] ? (
          <div className="card dragging-overlay"><FeatureCardInner f={bySlug[activeId]} /></div>
        ) : null}
      </DragOverlay>
    </DndContext>
  );
}

function FeatureColumn({ state, slugs, bySlug, onStatus, onOpen, onSplit }) {
  const { setNodeRef, isOver } = useDroppable({ id: state });
  return (
    <div className={`column col-f-${state} ${isOver ? "drag-over" : ""}`}>
      <div className="column-head" title={FEATURE_STATE_HINT[state]}>
        <span className="col-mark" />
        {FEATURE_STATE_LABEL[state]}
        <span className="count">{slugs.length}</span>
      </div>
      <SortableContext id={state} items={slugs} strategy={verticalListSortingStrategy}>
        <div className="column-body" ref={setNodeRef}>
          {slugs.length === 0 && (
            <div className="empty col-hint">{FEATURE_STATE_HINT[state]}</div>
          )}
          {slugs.map((slug) => bySlug[slug] && (
            <SortableFeatureCard key={slug} f={bySlug[slug]} onStatus={onStatus} onOpen={onOpen} onSplit={onSplit} />
          ))}
        </div>
      </SortableContext>
    </div>
  );
}

function SortableFeatureCard({ f, onStatus, onOpen, onSplit }) {
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({ id: f.slug });
  const style = { transform: CSS.Transform.toString(transform), transition, opacity: isDragging ? 0.4 : 1 };
  return (
    <div ref={setNodeRef} style={style} {...attributes} {...listeners}
      className={`card feature-card ${f.state === "declined" ? "declined" : ""}`}
      onClick={() => onOpen(f.slug)}>
      <FeatureCardInner f={f} onStatus={onStatus} onSplit={onSplit} />
    </div>
  );
}

function FeatureCardInner({ f, onStatus, onSplit }) {
  const done = f.counts?.done || 0;
  const open = openOf(f);
  const pct = f.total > 0 ? Math.round((done / f.total) * 100) : 0;
  const stop = (e) => e.stopPropagation();
  return (
    <>
      <div className="card-top">
        {f.ref && <span className="card-id feat-ref" title="Feature handle — stable, never reused">{f.ref}</span>}
        {onStatus ? <StatusSelect value={f.status} onChange={(s) => onStatus(f, s)} /> : <Badge status={f.status} />}
      </div>
      <div className="card-title">{f.title}</div>

      {f.total > 0 ? (
        <div className="progress" title={`${done} of ${f.total} done · ${open} still open`}>
          <div className="progress-bar"><div className="progress-fill" style={{ width: `${pct}%` }} /></div>
          {/* Open first: "9 open" is what someone scanning this page is
              looking for, and "0/8 done" reads as nothing having happened. */}
          <span className="progress-label">{open > 0 ? `${open} open` : "all done"} · {done}/{f.total}</span>
        </div>
      ) : (
        /* A proposal with no tickets is a proposal awaiting a decision, not
           an empty project — the old "no tickets yet" tag read as the latter
           on fifteen cards at once. */
        <div className="card-meta">
          <span className="rv-dim feat-await">
            {f.state === "proposed" ? "awaiting a decision" : f.state === "accepted" ? "needs splitting" : "no tickets"}
          </span>
        </div>
      )}

      {/* The one-becomes-many step, made explicit: accepted work needs splitting. */}
      {f.state === "accepted" && f.total === 0 && onSplit && (
        <button className="btn btn-primary btn-sm split-btn"
          onClick={(e) => { stop(e); onSplit(f); }} onPointerDown={stop}>
          Split into tickets →
        </button>
      )}
    </>
  );
}

/* ---------- feature detail drawer ---------- */
export function FeatureDetail({ slug, onClose, onPatch, flash, onOpenBoard, readOnly = false }) {
  const [f, setF] = useState(null);
  const [body, setBody] = useState("");
  const [dirty, setDirty] = useState(false);
  const [mode, setMode] = useState("view"); // specs are the longest markdown in the app
  const [expanded, setExpanded] = useState(false);
  const [comment, setComment] = useState("");
  const [error, setError] = useState(null);

  useEffect(() => {
    let alive = true;
    api.feature(slug)
      .then((data) => { if (alive) { setF(data); setBody(bodyWithoutComments(data.body)); } })
      .catch((e) => alive && setError(e.message));
    return () => { alive = false; };
  }, [slug]);

  // Single Escape listener for both layers — see the note on ReadingView.
  useEffect(() => {
    const onKey = (e) => {
      if (e.key !== "Escape") return;
      if (expanded) setExpanded(false);
      else onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose, expanded]);

  if (error) {
    return (
      <>
        <div className="overlay" onClick={onClose} />
        <aside className="drawer" role="dialog"><div className="drawer-body">Error: {error}</div></aside>
      </>
    );
  }
  if (!f) return null;

  const comments = parseComments(f.body);

  const patchField = async (patch) => {
    const updated = await onPatch(f.slug, { version: f.version, ...patch });
    if (updated) setF(updated);
    return updated;
  };

  const saveBody = async () => {
    const updated = await patchField({ body: joinBody(body, comments) });
    if (updated) { setBody(bodyWithoutComments(updated.body)); setDirty(false); flash("Spec saved"); }
  };

  // Auto-save a single checkbox flip through the versioned patch; resync from
  // the server's canonical body so the ordinal stays aligned.
  const toggleCheckbox = async (idx) => {
    const next = flipCheckbox(body, idx);
    if (next === body) return;
    const updated = await patchField({ body: joinBody(next, comments) });
    if (updated) setBody(bodyWithoutComments(updated.body));
  };

  const addComment = async () => {
    if (!comment.trim()) return;
    try {
      const updated = await api.featureComment(f.slug, { who: "alice", text: comment });
      setF(updated); setBody(bodyWithoutComments(updated.body)); setComment(""); flash("Comment added");
    } catch (e) { flash(e.message, true); }
  };

  return (
    <>
      {expanded && (
        <ReadingView
          label={`Feature ${f.slug}`}
          title={f.title}
          body={body}
          comments={comments}
          onToggleCheckbox={readOnly ? undefined : toggleCheckbox}
          onClose={() => setExpanded(false)}
          meta={
            <>
              <span className={`state-pill state-${f.state}`}>{FEATURE_STATE_LABEL[f.state]}</span>
              <Badge status={f.status} />
              <span className="reading-chip">{f.workspace}/{f.slug}</span>
              <span className="reading-chip">
                {f.total === 0 ? "no tickets" : `${f.counts.done}/${f.total} done`}
              </span>
            </>
          }
        />
      )}
      <div className="overlay" onClick={onClose} />
      <aside className="drawer" role="dialog" aria-label={`Feature ${f.slug}`}>
        <div className="drawer-head">
          {f.ref && <span className="card-id feat-ref" title="Feature handle — stable, never reused">{f.ref}</span>}
          <span className={`state-pill state-${f.state}`}>{FEATURE_STATE_LABEL[f.state]}</span>
          <Badge status={f.status} />
          <div className="spacer" />
          {f.ref && <CopyLink path={`/feature/${f.ref}`} title="Copy link to this feature" />}
          <button className="btn btn-ghost" onClick={() => setExpanded(true)}
            aria-label="Enlarge" title="Enlarge (read the whole spec)"><ExpandIcon /></button>
          <button className="btn btn-ghost" onClick={onClose} aria-label="Close"><CloseIcon /></button>
        </div>
        <div className="drawer-body">
          <div className="detail-title">{f.title}</div>

          <div className="field-row">
            <div className="field">
              <label>Lifecycle state</label>
              <select value={f.state} disabled={readOnly} onChange={(e) => patchField({ state: e.target.value })}>
                {FEATURE_STATES.map((s) => <option key={s} value={s}>{FEATURE_STATE_LABEL[s]}</option>)}
              </select>
            </div>
            <div className="field">
              <label>Status</label>
              <select value={f.status} disabled={readOnly} onChange={(e) => patchField({ status: e.target.value })}>
                {STATUSES.map((s) => <option key={s} value={s}>{STATUS_META[s]?.label || s} ({s})</option>)}
              </select>
            </div>
          </div>

          <div className="field">
            <label>Tickets</label>
            <div className="feature-tickets">
              <span>{f.total === 0 ? "none yet" : `${f.counts.done || 0}/${f.total} done · ${f.counts.todo || 0} to do · ${f.counts.doing || 0} in progress · ${f.counts.review || 0} in review`}</span>
              <button className="btn btn-sm" onClick={() => onOpenBoard(f.slug)}>Open board →</button>
            </div>
          </div>

          <div className="field">
            <div className="field-head">
              <label>Spec (spec.md)</label>
              {!readOnly && <ViewEditToggle mode={mode} onMode={setMode} />}
            </div>
            {readOnly || mode === "view" ? (
              body.trim() ? <Markdown onToggleCheckbox={readOnly ? undefined : toggleCheckbox}>{body}</Markdown> : <div className="empty">no spec yet</div>
            ) : (
              <textarea className="body-edit spec-edit" value={body} autoFocus
                onChange={(e) => { setBody(e.target.value); setDirty(true); }} />
            )}
            {dirty && !readOnly && (
              <div className="dialog-actions">
                <button className="btn btn-ghost" onClick={() => { setBody(bodyWithoutComments(f.body)); setDirty(false); }}>Cancel</button>
                <button className="btn btn-primary" onClick={saveBody}>Save spec</button>
              </div>
            )}
          </div>

          <div className="field">
            <div className="section-title">Comments</div>
            <div className="comments">
              {comments.length === 0 && <div className="empty">no comments yet</div>}
              {comments.map((c, i) => <Comment key={i} raw={c} />)}
            </div>
            {!readOnly && (
              <div style={{ display: "flex", gap: 8, marginTop: 8 }}>
                <input style={{ flex: 1 }} placeholder="Add a comment…" value={comment}
                  onChange={(e) => setComment(e.target.value)}
                  onKeyDown={(e) => { if (e.key === "Enter") addComment(); }} />
                <button className="btn" onClick={addComment}>Add</button>
              </div>
            )}
          </div>

          <div style={{ color: "var(--text-muted)", fontSize: 12, fontFamily: "var(--mono)" }}>
            {f.workspace}/{f.slug}{f.created ? ` · created ${f.created}` : ""}{f.updated ? ` · updated ${f.updated}` : ""}
          </div>
        </div>
      </aside>
    </>
  );
}

export function CreateFeatureDialog({ workspace, onClose, onCreate }) {
  const [title, setTitle] = useState("");
  const [pitch, setPitch] = useState("");
  return (
    <div className="modal" onClick={onClose}>
      <div className="dialog" onClick={(e) => e.stopPropagation()}>
        <h2>New feature</h2>
        <p className="dialog-hint">
          Starts in <strong>Proposed</strong> — an idea on the board, with no tickets and
          no commitment. Decide it in, and splitting it into tickets is the next step.
        </p>
        <div className="field">
          <label>Title</label>
          <input autoFocus value={title} onChange={(e) => setTitle(e.target.value)}
            placeholder="e.g. logserver high availability" />
        </div>
        <div className="field">
          <label>Pitch — what is the problem, and why might it be worth solving?</label>
          <textarea className="body-edit" style={{ minHeight: 110 }} value={pitch}
            onChange={(e) => setPitch(e.target.value)}
            placeholder="logserver is a single point of failure in the whole workflow…" />
        </div>
        <div className="dialog-actions">
          <button className="btn btn-ghost" onClick={onClose}>Cancel</button>
          <button className="btn btn-primary" disabled={!title.trim()}
            onClick={() => onCreate({ workspace, title, pitch })}>Propose</button>
        </div>
      </div>
    </div>
  );
}
