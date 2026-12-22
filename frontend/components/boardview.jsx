// The board: columns, cards, and the two per-viewer display choices that go
// with them (collapsed columns, lanes, card order).
//
// Extracted from pages/index.jsx as the last step of F14-12, once every
// behavioural ticket in F14 had landed — the point of that ticket was that
// nine tickets must not queue behind a refactor, not that the file never gets
// split.
import { Fragment, useEffect, useMemo, useRef, useState } from "react";
import {
  DndContext, DragOverlay, PointerSensor, KeyboardSensor,
  useSensor, useSensors, closestCorners, useDroppable,
} from "@dnd-kit/core";
import {
  SortableContext, useSortable, arrayMove, verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { Badge, StatusSelect, liveGates, ticketMatches, isFiltering, priorityRank } from "../lib/ui";
import { riskBadge, laneGroups, group } from "../lib/board";
import { periodKey, periodLabel } from "../lib/period";

// The default terminal column id. Columns are per-workspace and carry their
// own `terminal` flag; this is only the fallback for a workspace that never
// customized them (and the backend's own default).
const TERMINAL_STAGE = "done";
const ORDER_KEY = "tracker-board-order";

function useBoardOrder() {
  const [order, setOrder] = useState("rank");
  // After mount, not in the initializer: the page is statically prerendered and
  // an initializer touching localStorage would mismatch the server markup.
  useEffect(() => {
    try {
      const saved = localStorage.getItem(ORDER_KEY);
      if (saved === "priority" || saved === "rank") setOrder(saved);
    } catch { /* private window */ }
  }, []);
  const set = (next) => {
    setOrder(next);
    try { localStorage.setItem(ORDER_KEY, next); } catch { /* ignore */ }
  };
  return [order, set];
}

/* ---------- dnd board ---------- */
// Which columns are collapsed is a per-viewer display choice, like the theme
// and the card order — localStorage, never board data. Done starts collapsed
// because it is 41 cards on the example board and the first thing cut off at
// 1536 px; everything else starts open.
const COLLAPSE_KEY = "tracker-collapsed-columns";

function useCollapsedColumns() {
  const [collapsed, setCollapsed] = useState(null); // null = not read yet
  useEffect(() => {
    let saved = null;
    try { saved = JSON.parse(localStorage.getItem(COLLAPSE_KEY) || "null"); } catch { /* private window */ }
    setCollapsed(Array.isArray(saved) ? saved : ["done"]);
  }, []);
  const toggle = (id) => {
    setCollapsed((cur) => {
      const base = cur || ["done"];
      const next = base.includes(id) ? base.filter((x) => x !== id) : [...base, id];
      try { localStorage.setItem(COLLAPSE_KEY, JSON.stringify(next)); } catch { /* ignore */ }
      return next;
    });
  };
  return [collapsed || [], toggle];
}

// Grouping is a per-viewer display choice like the theme and the card order.
// It defaults to "release", because an unbroken list of 85 cards is what this
// is for; "none" gives back exactly the board as it was.
const LANE_KEY = "tracker-board-lanes";

function useLanes() {
  const [by, setBy] = useState("release");
  useEffect(() => {
    let saved = null;
    try { saved = localStorage.getItem(LANE_KEY); } catch { /* private window */ }
    if (saved === "none" || saved === "release" || saved === "priority") setBy(saved);
  }, []);
  const choose = (v) => {
    setBy(v);
    try { localStorage.setItem(LANE_KEY, v); } catch { /* ignore */ }
  };
  return [by, choose];
}

function Board({ tickets, columns, queryTest, queryActive, line, products, statuses, onReorder, onStatus, onOpen, order, onOrder }) {
  const [collapsedCols, toggleCollapsed] = useCollapsedColumns();
  const [laneBy, setLaneBy] = useLanes();
  // A mirror passes onReorder = null. Registering NO sensors is what disables
  // drag — leaving it draggable and failing the POST would let a viewer rearrange
  // a board that snaps back on the next poll.
  //
  // Ordering by priority disables it for the same reason: a drop would write a
  // rank that severity immediately overrules, so the card would spring back to
  // where it was. A gesture that silently does nothing is worse than one that
  // is visibly off.
  const byPriority = order === "priority";
  const draggable = !!onReorder && !byPriority;
  const stageIds = columns.map((c) => c.id);
  const [cols, setCols] = useState(() => group(tickets, stageIds));
  const [activeId, setActiveId] = useState(null);
  const [donePeriod, setDonePeriod] = useState(""); // "" = all; else a "YYYY-MM" month the Done column filters to
  const colsRef = useRef(cols);
  colsRef.current = cols;
  const byId = useMemo(() => Object.fromEntries(tickets.map((t) => [t.id, t])), [tickets]);

  // A horizontal scrollbar mirrored at the TOP of the board: the real scroll
  // container (.board) can be taller than the viewport, so its own bottom bar
  // would sit off-screen. `boardRef` is the scroller; `topRef` is a thin proxy
  // bar above it whose spacer width tracks the board's scrollWidth, and the two
  // scroll positions are kept in lockstep.
  const boardRef = useRef(null);
  const topRef = useRef(null);
  const [scrollW, setScrollW] = useState(0);

  useEffect(() => {
    const el = boardRef.current;
    if (!el) return;
    const update = () => setScrollW(el.scrollWidth);
    update();
    const ro = new ResizeObserver(update);
    ro.observe(el);
    return () => ro.disconnect();
  }, [columns, tickets]);

  const onBoardScroll = () => { if (topRef.current) topRef.current.scrollLeft = boardRef.current.scrollLeft; };
  const onTopScroll = () => { if (boardRef.current) boardRef.current.scrollLeft = topRef.current.scrollLeft; };

  // resync from server data whenever not mid-drag (also when the column set changes)
  //
  // The server hands tickets back in rank order, so priority ordering is applied
  // here, over the ids in each column. Severity, then rank, then id — the same
  // comparison the Releases page gets from the store, so the two pages cannot
  // disagree about what "most severe first" means.
  useEffect(() => {
    if (activeId) return;
    const next = group(tickets, columns.map((c) => c.id));
    if (byPriority) {
      const byId = Object.fromEntries(tickets.map((t) => [t.id, t]));
      for (const k of Object.keys(next)) {
        next[k] = [...next[k]].sort((a, b) => {
          const ra = priorityRank(byId[a]?.priority), rb = priorityRank(byId[b]?.priority);
          return ra !== rb ? ra - rb : 0; // stable: the server's rank order survives a tie
        });
      }
    }
    setCols(next);
  }, [tickets, activeId, columns, byPriority]);

  const allSensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
    useSensor(KeyboardSensor),
  );
  const sensors = draggable ? allSensors : [];

  const findContainer = (id, c = colsRef.current) =>
    id in c ? id : Object.keys(c).find((k) => c[k].includes(id));

  const onDragStart = ({ active }) => setActiveId(active.id);

  const onDragOver = ({ active, over }) => {
    if (!over) return;
    const from = findContainer(active.id);
    const to = findContainer(over.id);
    if (!from || !to || from === to) return;
    setCols((prev) => {
      const fromItems = prev[from].filter((i) => i !== active.id);
      const toItems = [...prev[to]];
      const overIdx = toItems.indexOf(over.id);
      toItems.splice(overIdx >= 0 ? overIdx : toItems.length, 0, active.id);
      return { ...prev, [from]: fromItems, [to]: toItems };
    });
  };

  const onDragEnd = ({ active, over }) => {
    setActiveId(null);
    const c = colsRef.current;
    const from = findContainer(active.id, c);
    const to = over ? findContainer(over.id, c) : from;
    let next = c;
    if (from && to && from === to) {
      const items = c[from];
      const oldI = items.indexOf(active.id);
      let newI = over ? items.indexOf(over.id) : oldI;
      if (newI < 0) newI = items.length - 1;
      if (oldI !== newI) next = { ...c, [from]: arrayMove(items, oldI, newI) };
    }
    setCols(next);
    onReorder(next);
  };

  return (
    <DndContext sensors={sensors} collisionDetection={closestCorners}
      onDragStart={onDragStart} onDragOver={onDragOver} onDragEnd={onDragEnd}
      onDragCancel={() => setActiveId(null)}>
      {/* Grouping is display only, so it is offered on a mirror too — unlike
          the order toggle, which is about a value the board writes. */}
      <div className="board-order">
        <span className="bo-label">group</span>
        <span className="seg" role="group" aria-label="Group cards">
          {[["release", "release"], ["priority", "priority"], ["none", "off"]].map(([v, label]) => (
            <button key={v} className={laneBy === v ? "on" : ""} onClick={() => setLaneBy(v)}
              title={v === "none" ? "one unbroken list, as before" : `group each column by ${v}`}>{label}</button>
          ))}
        </span>
      </div>
      {onOrder && (
        <div className="board-order">
          <span className="lbl">order</span>
          <div className="seg" role="group" aria-label="Card order">
            {[["rank", "rank", "The manual drag order stored on each ticket"],
              ["priority", "priority", "Severity first; unset priority last"]].map(([v, label, help]) => (
              <button key={v} className={order === v ? "on" : ""} title={help}
                aria-pressed={order === v} onClick={() => onOrder(v)}>{label}</button>
            ))}
          </div>
          {byPriority && (
            <span className="note">
              severity first — drag to reorder is off, and <b>priority is not the plan</b>:
              a release's execution order lives in its phases
            </span>
          )}
        </div>
      )}
      <div className="board-scrollbar-top" ref={topRef} onScroll={onTopScroll} aria-hidden="true">
        <div style={{ width: scrollW }} />
      </div>
      <div className="board" ref={boardRef} onScroll={onBoardScroll}>
        {columns.map((col) => (
          <Column key={col.id} stage={col.id} label={col.label} description={col.description}
            isDone={!!col.terminal || col.id === TERMINAL_STAGE}
            ids={cols[col.id] || []} byId={byId} onStatus={onStatus} onOpen={onOpen}
            donePeriod={donePeriod} onDonePeriod={setDonePeriod}
            queryTest={queryTest} queryActive={queryActive}
            line={line} products={products} statuses={statuses}
            collapsed={collapsedCols.includes(col.id)} onCollapse={() => toggleCollapsed(col.id)}
            laneBy={laneBy} />
        ))}
      </div>
      <DragOverlay>
        {activeId && byId[activeId] ? (
          <div className="card dragging-overlay"><CardInner t={byId[activeId]} /></div>
        ) : null}
      </DragOverlay>
    </DndContext>
  );
}

function Column({ stage, label, description, isDone, ids, byId, onStatus, onOpen, donePeriod, onDonePeriod, queryTest, queryActive, line, products, statuses, collapsed, onCollapse, laneBy }) {
  const { setNodeRef, isOver } = useDroppable({ id: stage });
  const [info, setInfo] = useState(false);

  // Done column: a dropdown picks a completion month (YYYY-MM) to view, or "All".
  // Cards are ordered newest-first; in "All" mode a month header precedes each group,
  // when a month is picked the column shows only that month. The SortableContext still
  // gets the ids so drag in/out of Done keeps working.
  let orderedIds = ids;
  let periods = [];        // [{key, label, count}] months present in Done, newest first
  let headerBefore = {};
  if (isDone) {
    const byPeriod = {};
    for (const id of ids) {
      const k = periodKey(byId[id]?.completed, "month");
      if (k) byPeriod[k] = (byPeriod[k] || 0) + 1;
    }
    periods = Object.keys(byPeriod).sort().reverse()
      .map((k) => ({ key: k, label: periodLabel(k, "month"), count: byPeriod[k] }));

    orderedIds = [...ids].sort((a, b) => (byId[b]?.completed || "").localeCompare(byId[a]?.completed || ""));
    if (donePeriod) orderedIds = orderedIds.filter((id) => periodKey(byId[id]?.completed, "month") === donePeriod);

    if (!donePeriod) { // month headers only in "All" mode
      let prev = null;
      for (const id of orderedIds) {
        const k = periodKey(byId[id]?.completed, "month");
        if (k !== prev) { headerBefore[id] = k; prev = k; }
      }
    }
  }

  // Text filter, applied LAST and for display only. Space-separated terms are
  // ANDed, so "linux 4.x" narrows rather than widens. Matches id, title, tags,
  // status and priority — a ticket is findable by anything visible on its card.
  // Count before ANY filter, so the header can read "matched/total". Computed
  // here rather than after the line filter, or a line-filtered column would
  // report its filtered size as the total and look complete when it is not.
  const total = orderedIds.length;

  // One shared predicate (lib/ui ticketMatches), so the toolbar's "showing X of
  // Y" and these columns can never disagree about what is hidden.
  const filtering = isFiltering({ queryActive, line, statuses });
  if (filtering) {
    orderedIds = orderedIds.filter((id) => ticketMatches(byId[id], { queryTest, line, products, statuses }));
    headerBefore = {}; // month headers are meaningless once filtered
  }

  // Lanes are computed AFTER filtering, and the SortableContext is given the
  // same order the lanes render in — otherwise a drag would reorder against a
  // list the eye never saw. The Done column keeps its month headers instead:
  // two groupings in one column is one too many.
  const lanes = isDone ? null : laneGroups(orderedIds, byId, laneBy);
  if (lanes) orderedIds = lanes.flatMap((l) => l.ids);

  return (
    <div className={`column col-${stage} ${isOver ? "drag-over" : ""} ${collapsed ? "is-collapsed" : ""}`}>
      <div className="column-head">
        <span className="col-mark" />
        {label}
        {/* The description used to FILL an empty column — which is exactly how
            the board looked on arrival. It is good documentation, so it keeps
            its place behind a marker rather than being deleted. */}
        {description && (
          <button className="col-info" title={description}
            aria-label={`what ${label} means`} onClick={() => setInfo((v) => !v)}>ⓘ</button>
        )}
        <span className="count" title={filtering ? `${orderedIds.length} of ${total} match` : undefined}>
          {filtering ? `${orderedIds.length}/${total}` : (isDone && donePeriod ? orderedIds.length : ids.length)}
        </span>
        {onCollapse && (
          /* The label NAMES the control and never changes; aria-expanded
             carries the state. A label that flipped with state announced as
             "collapse to a count, button, expanded" — the action and the state
             at once, in opposite directions, which is the same double-encoding
             this change removed from the glyph. The title still describes the
             action, for a mouse. */
          <button className="col-collapse disc" aria-expanded={!collapsed} onClick={onCollapse}
            aria-label={`cards in ${label}`}
            title={collapsed ? "show these cards" : "collapse to a count"}>
            <span className="disc-mark" aria-hidden="true" />
          </button>
        )}
      </div>
      {/* The completed-period filter sits on its OWN row, not in the title line.
          A column is a fixed 300px, but a flex item cannot shrink below its
          min-content, so this control (202px of label + select) made Done 388px
          wide and the whole board scrolled 88px whenever Done was open — every
          other column stayed 300. One click away either way; the width is not
          negotiable, the line it lives on is. (F18) */}
      {isDone && periods.length > 0 && !collapsed && (
        <div className="col-subhead">
          <label className="done-filter">
            <span>completed</span>
            <select value={donePeriod} onChange={(e) => onDonePeriod(e.target.value)}>
              <option value="">All ({ids.length})</option>
              {periods.map((p) => <option key={p.key} value={p.key}>{p.label} ({p.count})</option>)}
            </select>
          </label>
        </div>
      )}
      {info && description && <div className="col-info-pop">{description}</div>}
      {/* Collapsed shows the count and nothing else — but the droppable stays
          mounted, so dragging a card into Done still works instead of silently
          doing nothing. */}
      <SortableContext id={stage} items={orderedIds} strategy={verticalListSortingStrategy}>
        <div className={`column-body ${collapsed ? "collapsed" : ""}`} ref={setNodeRef}>
          {collapsed && (
            <button className="col-collapsed-hint" onClick={onCollapse}>
              {orderedIds.length} card{orderedIds.length === 1 ? "" : "s"} — show
            </button>
          )}
          {/* The stage description belongs to a GENUINELY empty column. A column
              emptied by a filter must say so instead — otherwise the hint reads
              as "this stage is empty", which is the opposite of the truth. */}
          {!collapsed && orderedIds.length === 0 && (
            filtering
              ? <div className="empty">nothing matches here</div>
              : description
                ? <div className="empty col-hint">{description}</div>
                : <div className="empty">nothing here</div>
          )}
          {!collapsed && lanes
            ? lanes.map((lane) => (
                <Fragment key={lane.key}>
                  <div className="lane-head" title={laneBy === "release" ? "release" : "priority"}>
                    <span className="lane-name">{lane.key}</span>
                    <span className="lane-count">{lane.ids.length}</span>
                  </div>
                  {lane.ids.map((id) => byId[id] && (
                    <SortableCard key={id} t={byId[id]} onStatus={onStatus} onOpen={onOpen} />
                  ))}
                </Fragment>
              ))
            : !collapsed && orderedIds.map((id) => byId[id] && (
                <Fragment key={id}>
                  {isDone && id in headerBefore && (
                    <div className="done-group">{periodLabel(headerBefore[id], "month")}</div>
                  )}
                  <SortableCard t={byId[id]} onStatus={onStatus} onOpen={onOpen} />
                </Fragment>
              ))}
        </div>
      </SortableContext>
    </div>
  );
}

function SortableCard({ t, onStatus, onOpen }) {
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({ id: t.id });
  const style = { transform: CSS.Transform.toString(transform), transition, opacity: isDragging ? 0.4 : 1 };
  return (
    <div ref={setNodeRef} style={style} {...attributes} {...listeners}
      className={`card ${t.stage === "done" ? "done" : ""}`}
      onClick={() => onOpen(t.id)}>
      <CardInner t={t} onStatus={onStatus} />
    </div>
  );
}

function CardInner({ t, onStatus }) {
  const risk = riskBadge(t);
  // Tags, releases and the other gates move to the title attribute and the
  // drawer. Nothing becomes unreachable; it stops competing with the title.
  const hover = [
    t.releases?.length ? `ships in ${t.releases.join(", ")}` : "",
    t.tags?.length ? `tags: ${t.tags.join(", ")}` : "",
    liveGates(t).map(({ label, gate }) => `${label}: ${gate.state}`).join(" · "),
    t.priority ? `priority: ${t.priority}` : "priority: not set",
  ].filter(Boolean).join("\n");

  return (
    <>
      <div className="card-top" title={hover}>
        <span className="card-id">#{t.id}</span>
        {onStatus ? <StatusSelect value={t.status} onChange={(s) => onStatus(t, s)} /> : <Badge status={t.status} />}
        {/* ONE risk signal, in words, by precedence (lib/board riskBadge).
            Six competing badges made the risk one the least readable thing on
            the card; a word survives greyscale and a colour-blind reader. */}
        {risk && <span className={`risk-badge rb-${risk.key}`} title={risk.title}>{risk.label}</span>}
      </div>
      <div className="card-title">{t.title}</div>
      {t.stage === "done" && t.completed && (
        <div className="card-done-date">✓ {t.completed}</div>
      )}
      {/* Kept on hover, not in the layout: see `hover` above. */}
    </>
  );
}

export { Board, CardInner, useBoardOrder };
