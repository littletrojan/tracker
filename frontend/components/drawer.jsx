// The ticket drawer: one ticket, everything about it, without leaving the board.
//
// Extracted from pages/index.jsx with F14-08, which is what F14-12 asks for —
// the split rides along with the change that touches the area, so it lands
// with a behavioural diff and a screenshot beside it rather than as a silent
// 400-line move.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { shipState } from "../lib/lines";
import { api } from "../lib/api";
import {
  attachmentUrl, isImage, hasThumb, isText, sizeLabel, dimsLabel,
  imageFilesFrom, uploadFresh,
} from "../lib/attachments";
import {
  Badge, CloseIcon, Comment, ExpandIcon, LockIcon, Markdown, PlusIcon, ReadingView,
  StatusSelect, ViewEditToggle, PRIORITIES, STATUSES, STATUS_META, PriorityChip,
  parseComments, bodyWithoutComments, joinBody, flipCheckbox, CopyLink,
  GATES, GATE_STATES, GATE_GLYPH, gateOf,
} from "../lib/ui";

function Detail({ feature, featureRef, ticket, columns, stageLabel, releaseOptions = [], products = [], siblings = [], readOnly = false, onClose, onPatch, onLocalUpdate, onOpenReviews, onOpenSibling, flash }) {
  const [body, setBody] = useState(bodyWithoutComments(ticket.body));
  const [dirty, setDirty] = useState(false);
  const [mode, setMode] = useState("view"); // ticket bodies are read far more often than edited
  const [expanded, setExpanded] = useState(false);
  // The image being looked at full size, or null. It lives HERE and not in the
  // attachment list because the Escape key is owned by this component (see
  // below) and because the viewer has to sit above the drawer, not inside its
  // scroll area.
  const [viewing, setViewing] = useState(null);
  const [comment, setComment] = useState("");
  // Details · Description · Comments. Status and stage stay ABOVE the tabs:
  // they are the two edits made from the board, and burying them to make
  // reading nicer would just move the annoyance. Description is the default
  // because the drawer is opened to read far more often than to edit.
  // Comments are newest-first here and appended in order on disk — display
  // only. They stay single lines in the file, because parseComments keeps
  // only "- " lines and a body edit would make any loss permanent.
  const [allComments, setAllComments] = useState(false);
  const [adding, setAdding] = useState(false);
  // Lines showing a second, empty release slot. Transient UI state only — the
  // common case is one version per line, so the extra slot is opt-in per visit.
  const [extraLines, setExtraLines] = useState([]);
  const comments = parseComments(ticket.body);

  // What the code-review findings say about THIS ticket. Fetched when the
  // drawer opens rather than carried on every ticket in the list: the board
  // reads 179 files already, and a sidecar read per card would double that for
  // a value only the open drawer shows.
  //
  // A failure is not an error here — most tickets have no reviews, and the
  // gate row simply stays as it is.
  const [reviewDoc, setReviewDoc] = useState(null);
  useEffect(() => {
    let alive = true;
    setReviewDoc(null);
    api.ticketFindings(feature, ticket.id)
      .then((d) => { if (alive) setReviewDoc(d); })
      .catch(() => { if (alive) setReviewDoc(null); });
    return () => { alive = false; };
  }, [feature, ticket.id]);
  // Derived only once a review exists; absence is not a verdict, so an
  // unreviewed ticket keeps the dropdown it has always had.
  const derivedCR = !!(reviewDoc && reviewDoc.gateDerived);

  // One Escape listener for all THREE layers, so they can't race: the image
  // viewer closes first and leaves the sheet or the drawer up, then the reading
  // sheet, then the drawer. Each layer registering its own handler on `window`
  // is how a single Escape ends up closing two of them.
  useEffect(() => {
    const onKey = (e) => {
      if (e.key !== "Escape") return;
      if (viewing) setViewing(null);
      else if (expanded) setExpanded(false);
      else onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose, expanded, viewing]);

  // The ticket's files, and the one way to add one. Held at drawer level so a
  // paste works on any tab, not only the one the list happens to be on.
  const { items: attachments, busy: attBusy, upload: attUpload } = useAttachments(feature, ticket.id, flash);

  // PASTE IS THE GESTURE FOR A SCREENSHOT — it is already on the clipboard, and
  // a file dialog means saving it somewhere first just to pick it again.
  //
  // It only acts when the clipboard carries image FILES, so pasting text into
  // the body or a comment is untouched. Hijacking an image paste costs nothing:
  // a textarea does nothing with image bytes today.
  useEffect(() => {
    if (readOnly) return;
    const onPaste = (e) => {
      const files = imageFilesFrom(e.clipboardData);
      if (!files.length) return;
      e.preventDefault();
      attUpload(files);
    };
    window.addEventListener("paste", onPaste);
    return () => window.removeEventListener("paste", onPaste);
  }, [readOnly, attUpload]);

  const patchField = (patch) => onPatch(ticket.id, { version: ticket.version, ...patch });

  const relKeys = ticket.releases || [];
  const blockKeys = (ticket.blocked_by || []).map(String);
  const [addingBlock, setAddingBlock] = useState(false);
  // The question a ticket answers is "which version of each product carries this
  // fix", so the control is one row per product LINE — bounded by lines (3) rather
  // than by releases (12 and growing). Shipping twice on one line is possible but
  // has never happened in this workspace, so it costs an extra click, not a row.
  const lineOf = (key) => String(key).split("@")[0];
  const picksFor = (lineId) => relKeys.filter((k) => lineOf(k) === lineId);
  // Lines are independent: replacing one line's pick must not disturb another's.
  const setLinePicks = (lineId, picks) => {
    const next = [...relKeys.filter((k) => lineOf(k) !== lineId), ...picks.filter(Boolean)];
    patchField({ releases: next });
  };
  const setPick = (lineId, idx, key) => {
    const picks = [...picksFor(lineId)];
    if (key) picks[idx] = key; else picks.splice(idx, 1);
    setLinePicks(lineId, [...new Set(picks)]);
    if (!key) setExtraLines((xs) => xs.filter((x) => x !== lineId));
  };
  // A line with no configured product entry can still appear in `releases:` —
  // show it rather than hiding a value the ticket actually carries.
  const orphanLines = [...new Set(relKeys.map(lineOf))].filter((id) => !products.some((p) => p.id === id));

  const saveBody = async () => {
    const res = await onPatch(ticket.id, { version: ticket.version, body: joinBody(body, comments) });
    if (res) { setDirty(false); flash("Body saved"); }
  };

  // Ticking a review checkbox auto-saves that one flip through the versioned
  // patch (it carries any unsaved manual edits along, since `body` is the live
  // buffer). A conflict leaves the box as-is — onPatch reloads + flashes retry.
  const toggleCheckbox = async (idx) => {
    const next = flipCheckbox(body, idx);
    if (next === body) return;
    const res = await onPatch(ticket.id, { version: ticket.version, body: joinBody(next, comments) });
    if (res) setBody(next);
  };

  const addComment = async () => {
    if (!comment.trim()) return;
    try {
      const t = await api.comment(feature, ticket.id, { who: "alice", text: comment });
      onLocalUpdate(t); setComment(""); flash("Comment added");
    } catch (e) { flash(e.message, true); }
  };

  return (
    <>
      {viewing && (
        <ImageViewer feature={feature} ticketId={ticket.id} item={viewing}
          onClose={() => setViewing(null)} />
      )}
      {expanded && (
        <ReadingView
          label={`Ticket ${ticket.id}`}
          title={ticket.title}
          body={body}
          comments={comments}
          onToggleCheckbox={readOnly ? undefined : toggleCheckbox}
          onClose={() => setExpanded(false)}
          meta={
            <>
              <span className="card-id">#{ticket.id}</span>
              <Badge status={ticket.status} />
              <span className="reading-chip">{stageLabel[ticket.stage] || ticket.stage}</span>
              <span className="reading-chip">{ticket.priority}</span>
              {(ticket.tags || []).map((t) => <span key={t} className="tag">{t}</span>)}
              {ticket.blocked_by?.length > 0 && (
                <span className="blocked"><LockIcon /> blocked by {ticket.blocked_by.map((b) => `#${b}`).join(", ")}</span>
              )}
            </>
          }
        />
      )}
      <div className="overlay" onClick={onClose} />
      <aside className="drawer" role="dialog" aria-label={`Ticket ${ticket.id}`}>
        <div className="drawer-head">
          {/* Ticket ids are allocated PER FEATURE, so "#02" exists in several of
              them. The qualified form F07-02 is the one that is safe to quote. */}
          <span className="card-id" title={featureRef ? `${featureRef}-${ticket.id} — the unambiguous reference` : undefined}>
            {featureRef ? `${featureRef}-${ticket.id}` : `#${ticket.id}`}
          </span>
          <Badge status={ticket.status} />
          <div className="spacer" />
          {featureRef && <CopyLink path={`/ticket/${featureRef}-${ticket.id}`} title="Copy link to this ticket" />}
          <button className="btn btn-ghost" onClick={() => setExpanded(true)}
            aria-label="Enlarge" title="Enlarge (read the whole issue)"><ExpandIcon /></button>
          <button className="btn btn-ghost" onClick={onClose} aria-label="Close"><CloseIcon /></button>
        </div>
        <div className="drawer-body">
          <div className="detail-title">{ticket.title}</div>

          {/* Two axes, and people conflate them constantly. Status is a BATON
              (whose move is it), stage is PROGRESS (how far along) — two tickets
              can both sit in "In progress" with different people holding them,
              which is the whole reason these are separate fields. */}
          <div className="field-row">
            <div className="field">
              <label>Status <span className="label-gloss">whose move</span></label>
              <select value={ticket.status} disabled={readOnly} onChange={(e) => patchField({ status: e.target.value })}>
                {STATUSES.map((s) => <option key={s} value={s}>{STATUS_META[s]?.label || s} ({s})</option>)}
              </select>
            </div>
            <div className="field">
              <label>Stage <span className="label-gloss">how far along</span></label>
              <select value={ticket.stage} disabled={readOnly} onChange={(e) => patchField({ stage: e.target.value })}
                title={columns.find((c) => c.id === ticket.stage)?.description || undefined}>
                {columns.map((c) => <option key={c.id} value={c.id}>{c.label}</option>)}
              </select>
            </div>
          </div>

          {/* NO TABS (F14-17, 2026-12-07). Details, Description and Comments used
              to be three tabs in a 480px drawer, so you could never see the
              categorisation and the body at once, and the drawer opened on
              Description — the tab alice least wanted first (F14-18). The drawer
              is now wide and every section is simply present, in the order the
              work happens: what kind of ticket is this, what does it say, what
              was found. The read-only Enlarge sheet stays for distraction-free
              reading; it is no longer the only way to see a whole ticket. */}
          <div className="field-row">
            <div className="field">
              <label>Priority</label>
              <select value={ticket.priority} disabled={readOnly} onChange={(e) => patchField({ priority: e.target.value })}>
                {PRIORITIES.map((p) => <option key={p} value={p}>{p}</option>)}
              </select>
            </div>
            <div className="field">
              <label>Tags (comma-separated)</label>
              <input defaultValue={(ticket.tags || []).join(", ")} readOnly={readOnly} disabled={readOnly}
                onBlur={(e) => {
                  const tags = e.target.value.split(",").map((x) => x.trim()).filter(Boolean);
                  if (tags.join(",") !== (ticket.tags || []).join(",")) patchField({ tags });
                }} />
            </div>
          </div>

          <div className="field">
            <label>Releases (ships in) <span className="label-gloss">the scope</span></label>
            {/* CHIPS, not one dropdown per product line. Seven lines meant seven
                selects, six of them reading "— not in this line", for a field
                that usually holds one value. The field itself is unchanged: this
                still writes `releases:`, which is still what defines the scope. */}
            <div className="rel-chips">
              {relKeys.length === 0 && <span className="rv-dim">not in any release</span>}
              {relKeys.map((key) => {
                const line = products.find((pp) => pp.id === lineOf(key));
                const known = releaseOptions.some((o) => o.key === key);
                // IS THE FIX PLANNED, OR OUT? The version alone cannot say, and
                // on a customer support case that is the only question the
                // reader has. The rule lives in lib/lines.js, where it is tested.
                const ship = shipState(key, releaseOptions, line?.kind);
                return (
                  <span key={key} className={`rel-chip-big ${known ? "" : "missing"}`}
                    title={`${line?.label || lineOf(key)} — ${key}\n${ship.hint}`}>
                    <span className="swatch" style={{ background: line?.color || "var(--text-muted)" }} />
                    {line?.label || lineOf(key)} <b>{String(key).split("@")[1] || key}</b>
                    {/* --text, not --text-muted: this chip sits on --surface-2,
                        where --text-muted measures 4.34 against a 4.5 floor
                        (lib/contrast.test.mjs). A quieter grey here would be a
                        new accessibility failure, so the state is separated by
                        size and a separator instead of by dimming. */}
                    <span className={`rc-state${ship.bad ? " bad" : ""}`}>· {ship.label}</span>
                    {!readOnly && (
                      <button className="rel-x" aria-label={`remove ${key}`} title="remove from this release"
                        onClick={() => patchField({ releases: relKeys.filter((k) => k !== key) })}>×</button>
                    )}
                  </span>
                );
              })}
              {!readOnly && (adding ? (
                <select autoFocus className="rel-add-pick" defaultValue=""
                  onChange={(e) => {
                    const key = e.target.value;
                    setAdding(false);
                    if (key && !relKeys.includes(key)) patchField({ releases: [...relKeys, key] });
                  }}
                  onBlur={() => setAdding(false)}>
                  <option value="">pick a release…</option>
                  {releaseOptions.filter((o) => !relKeys.includes(o.key)).map((o) => (
                    <option key={o.key} value={o.key}>
                      {(products.find((pp) => pp.id === o.product)?.label) || o.product} {o.version} — {o.status}
                    </option>
                  ))}
                </select>
              ) : (
                <button className="rel-add" onClick={() => setAdding(true)}
                  disabled={releaseOptions.length === 0}
                  title={releaseOptions.length === 0 ? "no releases defined — create them on the Product lines page" : "add this ticket to a release"}>
                  + add release
                </button>
              ))}
            </div>
          </div>

          {/* THE TICKET-TO-TICKET LINK. `releases:` above joins this ticket to a
              RELEASE and can say nothing about another ticket, so this is how a
              customer support case points at the product ticket that fixes it:
              two separate tickets, with different done-conditions, one waiting
              on the other.

              Ids are BARE and resolve within this feature, which is also how
              they are allocated — the server refuses one that names nothing, so
              a typo cannot sit here forever reading as "blocked by #999" while
              the task queue counts it as not done.

              It records and navigates; it does NOT refuse a stage move. */}
          <div className="field">
            <label>Blocked by <span className="label-gloss">waiting on another ticket</span></label>
            <div className="rel-chips">
              {blockKeys.length === 0 && <span className="rv-dim">not blocked</span>}
              {blockKeys.map((b) => {
                const sib = siblings.find((x) => String(x.id) === b);
                const title = sib ? sib.title : "";
                return (
                  <span key={b} className={`rel-chip-big ${sib ? "" : "missing"}`}>
                    <button type="button" className="blk-open" disabled={!sib || !onOpenSibling}
                      title={sib ? `Open #${b} — ${title}` : `#${b}: no ticket with that id in this feature`}
                      onClick={() => sib && onOpenSibling && onOpenSibling(b)}>
                      <b>#{b}</b> {sib ? (title.length > 38 ? title.slice(0, 38) + "…" : title) : "no such ticket"}
                    </button>
                    {sib && <span className="rc-state">· {stageLabel[sib.stage] || sib.stage}</span>}
                    {!readOnly && (
                      <button className="rel-x" aria-label={`remove #${b}`} title="no longer blocked by this"
                        onClick={() => patchField({ blocked_by: blockKeys.filter((k) => k !== b) })}>×</button>
                    )}
                  </span>
                );
              })}
              {!readOnly && (addingBlock ? (
                <select autoFocus className="rel-add-pick" defaultValue=""
                  onChange={(e) => {
                    const id = e.target.value;
                    setAddingBlock(false);
                    if (id && !blockKeys.includes(id)) patchField({ blocked_by: [...blockKeys, id] });
                  }}
                  onBlur={() => setAddingBlock(false)}>
                  <option value="">pick a ticket…</option>
                  {siblings
                    .filter((x) => String(x.id) !== String(ticket.id) && !blockKeys.includes(String(x.id)))
                    .map((x) => (
                      <option key={x.id} value={x.id}>#{x.id} — {x.title}</option>
                    ))}
                </select>
              ) : (
                <button className="rel-add" onClick={() => setAddingBlock(true)}
                  disabled={siblings.length < 2}
                  title={siblings.length < 2 ? "no other ticket in this feature to wait on" : "this ticket is waiting on another one"}>
                  + add blocking ticket
                </button>
              ))}
            </div>
          </div>

          <div className="field">
            <label>Gates <span className="label-gloss">fit to move on?</span></label>
            <div className="gate-rows">
              {GATES.map((g) => {
                const cur = gateOf(ticket, g.id);
                const state = cur?.state || "n/a";
                return (
                  <div className={`gate-row st-${state.replace("/", "")}`} key={g.id}>
                    <span className="gate-name">{g.label}</span>
                    {/* On a mirror the gates READ but no control is interactive —
                        a disabled input would still be a control, and the last
                        time readOnly was threaded through this drawer four
                        replacements silently no-opped. */}
                    {/* The code-review gate has ONE owner. Once this ticket has
                        recorded reviews the value is computed from its open
                        blocking findings, so offering a dropdown here would be a
                        second way to write one value — and the store refuses it
                        anyway (422). The way to change it is to resolve a
                        finding, where a reason and a name are required.
                        A ticket with no reviews keeps the dropdown: absence is
                        not a verdict. */}
                    {derivedCR && g.id === "code-review" ? (
                      // The chip shows the STORED state, so it may only be
                      // labelled "derived" when the two agree. They can differ
                      // on a hand-edited file, or on a gate written before the
                      // findings existed — and saying "derived" over a value
                      // that is not would be the quiet lie this whole feature
                      // is against. (Reviewer, 3218e9c.)
                      reviewDoc.gateStored !== reviewDoc.gateDerived ? (
                        <span className="gate-chip disagree"
                          title="the stored gate does not match what the findings say — the next review or decision will recompute it">
                          {GATE_GLYPH[state]} {state} <span className="gate-derived-tag warn">findings say {reviewDoc.gateDerived}</span>
                        </span>
                      ) : (
                        <span className="gate-chip derived" title={`derived from ${reviewDoc.reviews.length} review(s) — resolve the findings to change it`}>
                          {GATE_GLYPH[state]} {state} <span className="gate-derived-tag">derived</span>
                        </span>
                      )
                    ) : readOnly ? (
                      <span className="gate-chip">{GATE_GLYPH[state]} {state}</span>
                    ) : (
                      <select value={state}
                        onChange={(e) => patchField({ gate: { name: g.id, state: e.target.value, by: "human" } })}>
                        {GATE_STATES.map((s) => <option key={s} value={s}>{GATE_GLYPH[s]} {s}</option>)}
                      </select>
                    )}
                    <span className="gate-by">{cur?.by ? `${cur.by}${cur.at ? " · " + cur.at : ""}` : ""}</span>
                    {/* The code-review gate is the one with a record behind it:
                        the findings it was derived from. Everything else on this
                        row is a state; this is the way to the evidence — and the
                        counts say whether it is worth the click. */}
                    {g.id === "code-review" && featureRef && onOpenReviews && (
                      <button className="gate-why as-link"
                        onClick={() => onOpenReviews(featureRef, ticket.id)}
                        title="the findings behind this gate">
                        {reviewDoc && reviewDoc.findings.length > 0
                          ? `${reviewDoc.findings.filter((f) => f.state === "open").length} open · ${reviewDoc.blockingOpen} blocking →`
                          : "findings →"}
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
          </div>

          <div className="field dw-sec">
            <div className="field-head">
              <label>Description</label>
              {!readOnly && <ViewEditToggle mode={mode} onMode={setMode} />}
            </div>
            {/* The toggle switches the presentation, not the buffer: `body` holds
                any unsaved edits, so View renders what you just typed and the
                save bar stays reachable from either mode. */}
            {readOnly || mode === "view" ? (
              /* No checkbox handler on a mirror: ticking one issues a PATCH, which
                 would fail — better that the box simply is not clickable. */
              body.trim() ? <Markdown onToggleCheckbox={readOnly ? undefined : toggleCheckbox}>{body}</Markdown> : <div className="empty">no description yet</div>
            ) : (
              <textarea className="body-edit" value={body} autoFocus
                onChange={(e) => { setBody(e.target.value); setDirty(true); }} />
            )}
            {dirty && !readOnly && (
              <div className="dialog-actions">
                <button className="btn btn-ghost" onClick={() => { setBody(bodyWithoutComments(ticket.body)); setDirty(false); }}>Cancel</button>
                <button className="btn btn-primary" onClick={saveBody}>Save body</button>
              </div>
            )}
          </div>

          <div className="dw-sec">
            <Attachments feature={feature} ticketId={ticket.id} items={attachments}
              busy={attBusy} onUpload={attUpload} onOpenImage={setViewing} readOnly={readOnly} />
          </div>

          <div className="field dw-sec">
            <div className="section-title">Comments <span className="label-gloss">newest first</span></div>
            <div className="comments">
              {comments.length === 0 && <div className="empty">no comments yet</div>}
              {[...comments].reverse().slice(0, allComments ? comments.length : 5)
                .map((c, i) => <Comment key={i} raw={c} />)}
              {comments.length > 5 && (
                <button className="btn btn-ghost btn-sm" onClick={() => setAllComments((v) => !v)}>
                  {allComments ? "show the latest 5" : `show ${comments.length - 5} older`}
                </button>
              )}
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
            created {ticket.created} · updated {ticket.updated}
          </div>
        </div>
      </aside>
    </>
  );
}

// useAttachments holds one ticket's files: the list, and the upload.
//
// Fetched when the drawer opens rather than carried on the ticket. Attachments
// are deliberately not part of a ticket's content hash (internal/store), so
// adding one must not invalidate an edit someone has half-typed.
function useAttachments(feature, ticketId, flash) {
  const [items, setItems] = useState([]);
  const [busy, setBusy] = useState(false);

  // Two readers, because the two callers need opposite things from a failure.
  //
  // DISPLAY can treat "could not read" as "nothing to show" — the drawer still
  // opens and the rest of the ticket is readable.
  //
  // UPLOAD cannot. The list is what the next `shot-N` name is counted from, so
  // an empty list after a failed fetch would name a pasted screenshot shot-1.png
  // and the store would REPLACE an existing shot-1.png — the overwrite that
  // makes the chat relay's re-syncs idempotent would quietly eat a screenshot here.
  // (commit-review f450bf5-ccd0cdac)
  const read = useCallback(async () => (await api.attachments(feature, ticketId)) || [], [feature, ticketId]);
  const load = useCallback(async () => {
    try { return await read(); } catch { return []; }
  }, [read]);

  // Which ticket the hook is currently about. An upload is several awaits long,
  // and switching tickets in the middle must not write the old ticket's list
  // into the new ticket's drawer.
  const shownRef = useRef(`${feature}/${ticketId}`);
  useEffect(() => { shownRef.current = `${feature}/${ticketId}`; }, [feature, ticketId]);
  const stillShowing = useCallback((key) => shownRef.current === key, []);

  useEffect(() => {
    let alive = true;
    setItems([]);
    load().then((a) => { if (alive) setItems(a); });
    return () => { alive = false; };
  }, [load]);

  // Sequential on purpose: two screenshots pasted together are named from one
  // list, so each upload extends it before the next is named. The server refuses
  // a taken name (409, F26-04) and uploadFresh retries an invented one, so a
  // stale list — a second tab — can no longer replace anything.
  const upload = useCallback(async (files) => {
    if (!files || !files.length) return;
    const key = `${feature}/${ticketId}`;
    setBusy(true);
    try {
      // read(), not load(): an unreadable list ABORTS the upload rather than
      // being treated as an empty ticket. Refusing to attach is recoverable;
      // overwriting somebody's screenshot is not.
      let known = await read();
      for (const f of files) {
        const r = await uploadFresh({
          file: f, known,
          upload: (name, file) => api.uploadAttachment(feature, ticketId, name, file),
          reread: read,
        });
        const a = r.attachment;
        known = r.known;
        if (stillShowing(key)) setItems(known);
        flash(`${a.name} attached`);
      }
      // Re-read at the end: the labels that decide what renders (kind, thumb,
      // the dimensions) are the server's, taken from the bytes it actually
      // stored, and the upload reply is the only place they could be guessed.
      const fresh = await load();
      if (stillShowing(key)) setItems(fresh);
    } catch (e) {
      flash(e.message || "could not attach that file", true);
    } finally {
      setBusy(false);
    }
  }, [feature, ticketId, read, load, flash, stillShowing]);

  return { items, busy, upload };
}

// The attachment panel: images as tiles, everything else as the rows it has
// always been.
function Attachments({ feature, ticketId, items = [], busy, onUpload, onOpenImage, readOnly }) {
  // The expanded TEXT attachment. Unchanged: a markdown review report renders
  // in place, which is how the code-review reports have always been read.
  const [open, setOpen] = useState(null);
  const [text, setText] = useState(null);
  const fileRef = useRef(null);

  useEffect(() => { setOpen(null); setText(null); }, [feature, ticketId]);

  const show = async (name) => {
    if (open === name) { setOpen(null); setText(null); return; }
    setOpen(name); setText(null);
    try {
      const res = await fetch(attachmentUrl(feature, ticketId, name));
      // Without this, an error page is rendered AS the attachment: a 404 or 500
      // body goes straight through <Markdown> and reads like content.
      if (!res.ok) {
        setText(`could not read this attachment — HTTP ${res.status} ${res.statusText}`);
        return;
      }
      const body = await res.text();
      // Clicking a second attachment while the first is still loading used to
      // let the slower response overwrite the newer selection. Drop a response
      // that is no longer the one being shown.
      setOpen((cur) => { if (cur === name) setText(body); return cur; });
    } catch (e) {
      setOpen((cur) => { if (cur === name) setText(`could not read this attachment — ${e.message}`); return cur; });
    }
  };

  // ABSENCE STAYS ABSENCE on the mirror: a ticket with nothing attached renders
  // exactly as it did before this feature, which is the surface other people
  // read. On the owning machine an empty panel is the only place the first image
  // could be added from, so there the label and the control stand alone.
  if (!items.length && readOnly) return null;

  const images = items.filter(isImage);
  const files = items.filter((a) => !isImage(a));

  return (
    <div className="field">
      <div className="field-head">
        <label>Attachments</label>
        {!readOnly && (
          <>
            <input ref={fileRef} type="file" accept="image/*" multiple hidden
              onChange={(e) => {
                onUpload(Array.from(e.target.files || []));
                e.target.value = ""; // so the same file can be picked twice
              }} />
            <button className="btn btn-ghost btn-sm" disabled={busy}
              onClick={() => fileRef.current?.click()}
              title="attach an image — or just paste one while this ticket is open">
              {busy ? "attaching…" : "Add image"}
            </button>
          </>
        )}
      </div>

      {items.length === 0 && (
        <div className="rv-dim">nothing attached — paste a screenshot, or use Add image</div>
      )}

      {images.length > 0 && (
        <div className="att-tiles">
          {images.map((a) => (
            <button type="button" className="att-tile" key={a.name}
              onClick={() => onOpenImage(a)}
              title={[a.name, dimsLabel(a), sizeLabel(a.size)].filter(Boolean).join(" · ")}>
              <span className="att-tile-stage">
                {hasThumb(a) ? (
                  /* The TILE, not the image. A drawer listing four screenshots
                     must not pull four full-size files, and `loading="lazy"`
                     alone would not help — they are all on screen at once. */
                  <img src={attachmentUrl(feature, ticketId, a.name, "thumb")}
                    alt={a.name} loading="lazy" decoding="async" />
                ) : (
                  /* No decoder for this format, so there is no tile to show.
                     Saying which format it is beats a broken-image icon. */
                  <span className="att-tile-none">
                    {(a.mime || "").replace("image/", "").toUpperCase() || "image"}
                    <small>no preview</small>
                  </span>
                )}
              </span>
              <span className="att-tile-name">{a.name}</span>
            </button>
          ))}
        </div>
      )}

      {files.length > 0 && (
        <div className="att-list">
          {files.map((a) => {
            const isOpen = open === a.name;
            return (
              <div className="att" key={a.name}>
                <div className="att-row">
                  {isText(a) ? (
                    <button className="disc" aria-expanded={isOpen} onClick={() => show(a.name)}>
                      <span className="disc-mark" aria-hidden="true" />
                      <span className="disc-label">{a.name}</span>
                    </button>
                  ) : (
                    <span>{a.name}</span>
                  )}
                  <span className="att-size">{sizeLabel(a.size)}</span>
                  <a className="linkbtn" href={attachmentUrl(feature, ticketId, a.name)}
                    target="_blank" rel="noopener">open</a>
                </div>
                {isOpen && (
                  <div className="att-body markdown-body">
                    {text === null ? <span className="rv-dim">loading…</span> : <Markdown>{text}</Markdown>}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

// ImageViewer shows one attachment at full size, above the drawer.
//
// A separate layer rather than an expansion in the list, because the drawer is a
// 520px column and a screenshot of a console is unreadable at that width. It
// does NOT register an Escape handler — the drawer owns the one listener for all
// three layers (see Detail).
function ImageViewer({ feature, ticketId, item, onClose }) {
  // Lock the page behind the viewer, compensating for the scrollbar so the board
  // does not shift sideways as it disappears. Same as ReadingView.
  useEffect(() => {
    const gap = window.innerWidth - document.documentElement.clientWidth;
    const { overflow, paddingRight } = document.body.style;
    document.body.style.overflow = "hidden";
    if (gap > 0) document.body.style.paddingRight = `${gap}px`;
    return () => {
      document.body.style.overflow = overflow;
      document.body.style.paddingRight = paddingRight;
    };
  }, []);

  return (
    <div className="modal img-modal" onClick={onClose}>
      <div className="img-sheet" role="dialog" aria-modal="true" aria-label={item.name}
        onClick={(e) => e.stopPropagation()}>
        <div className="img-head">
          <span className="img-name">{item.name}</span>
          <span className="rv-dim">{[dimsLabel(item), sizeLabel(item.size)].filter(Boolean).join(" · ")}</span>
          <div className="spacer" />
          {/* The download is still here. Inline rendering is a way to READ it,
              not a replacement for having the file. */}
          <a className="btn btn-ghost btn-sm" href={attachmentUrl(feature, ticketId, item.name)}
            target="_blank" rel="noopener">Download</a>
          <button className="btn btn-ghost" onClick={onClose} aria-label="Close image">
            <CloseIcon />
          </button>
        </div>
        <div className="img-stage">
          {/* ?inline=1 is a REQUEST, not a decision: the server serves it inline
              only if the bytes sniff as one of four raster types, and sends it
              as a download otherwise. See internal/preview. */}
          <img src={attachmentUrl(feature, ticketId, item.name, "inline")} alt={item.name} />
        </div>
      </div>
    </div>
  );
}

export default Detail;
