// Shared UI vocabulary for both boards: the triage-status axis, the icon set,
// the markdown renderer, and the body/comment helpers. Tickets and features
// carry the same five-role `status`, so the badge and the inline select are
// shared verbatim.
import { useEffect, useState } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import rehypeSanitize from "rehype-sanitize";

export const STATUSES = ["needs-triage", "needs-info", "ready-for-agent", "ready-for-human", "wontfix"];
export const PRIORITIES = ["low", "medium", "high"];

// Priority is SEVERITY — how bad it is if nobody fixes it. It is NOT the order
// the work will be done in; that lives in a release's `phases:`. Three fields
// were doing one job badly, and this is the one that gets misread, because it
// is the only one with a colour.
//
// "critical" is ranked but not offered in the dropdown: the example board
// writes it in prose for defects `high` under-states, so a value that arrives
// from a file must sort ahead of high rather than fall through to "unknown".
// Created with a null prototype on purpose: a priority is read from
// hand-edited frontmatter, and with a normal object literal a ticket written
// `priority: toString` would answer `in` and hand back a FUNCTION — the sort
// comparison then yields NaN and the whole column's order goes inconsistent.
export const PRIORITY_RANK = Object.assign(Object.create(null),
  { critical: 0, high: 1, medium: 2, low: 3 });

// priorityRank sorts worst first. UNSET sorts last and is deliberately NOT
// "medium": the board defaults a new ticket to medium, so an empty field means
// the file carries no judgement at all, and ranking it as medium would invent
// one. An unrecognised value still ranks ahead of unset — it IS a value.
export function priorityRank(p) {
  const k = (p || "").trim().toLowerCase();
  if (!k) return 5;
  return k in PRIORITY_RANK ? PRIORITY_RANK[k] : 4;
}

// PriorityChip renders priority as TEXT. On the board it has always been a bare
// colour dot, which is unreadable at a glance and carries nothing at all for a
// colour-blind reader — the colour stays, as a tone on a chip that also says
// the word.
export function PriorityChip({ value }) {
  const v = (value || "").trim().toLowerCase();
  const known = v in PRIORITY_RANK;
  return (
    <span className={`prio-chip ${known ? `pc-${v}` : "pc-none"}`}
      title={v ? `priority: ${v}` : "priority: not set"}>
      {/* An unset priority shows an em dash, visibly not "medium": a ticket
          nobody triaged must not read as one somebody judged middling. */}
      {v || "\u2014"}
    </span>
  );
}

// What each status MEANS. STATUS_META has carried the labels since day one and
// nothing has ever carried the meanings — so "needs-info" vs "needs-triage" was
// a guess for anyone who had not been told. Status is a BATON (whose move is it
// now); the board column is PROGRESS (how far along). The two are independent:
// two tickets can both be in "In progress" with different people holding them.
export const STATUS_HELP = {
  "needs-triage": "Nobody owns it yet \u2014 it has not been read and sized.",
  "needs-info": "Blocked on an answer. Say in the body WHO owes WHAT.",
  "ready-for-agent": "Claude's move: specified well enough to be worked without you.",
  "ready-for-human": "Your move: needs a decision, a review, or access Claude does not have.",
  wontfix: "Decided no. Kept so the reasoning survives the decision.",
};

export const STATUS_META = {
  "ready-for-agent": { label: "→ Claude", cls: "agent" },
  "ready-for-human": { label: "→ You", cls: "human" },
  "needs-info": { label: "Needs info", cls: "info" },
  "needs-triage": { label: "Triage", cls: "triage" },
  wontfix: { label: "Won't fix", cls: "wontfix" },
};

/* ---------- icons ---------- */
export const Icon = ({ d, ...p }) => <svg className="icon" viewBox="0 0 24 24" {...p}>{d}</svg>;
export const PlusIcon = () => <Icon d={<><path d="M12 5v14" /><path d="M5 12h14" /></>} />;
export const CloseIcon = () => <Icon d={<><path d="M18 6 6 18" /><path d="M6 6l12 12" /></>} />;
export const RefreshIcon = () => <Icon d={<><path d="M3 12a9 9 0 0 1 15-6.7L21 8" /><path d="M21 3v5h-5" /><path d="M21 12a9 9 0 0 1-15 6.7L3 16" /><path d="M3 21v-5h5" /></>} />;
export const LockIcon = () => <Icon d={<><rect x="5" y="11" width="14" height="10" rx="2" /><path d="M8 11V7a4 4 0 0 1 8 0v4" /></>} style={{ width: 12, height: 12 }} />;
export const ExpandIcon = () => <Icon d={<><path d="M15 3h6v6" /><path d="M9 21H3v-6" /><path d="M21 3l-7 7" /><path d="M3 21l7-7" /></>} />;
export const TagIcon = (p) => (
  <Icon {...p} d={<><path d="M20.6 13.4 12 4.8A2 2 0 0 0 10.6 4H5a1 1 0 0 0-1 1v5.6a2 2 0 0 0 .6 1.4l8.6 8.6a2 2 0 0 0 2.8 0l4.6-4.6a2 2 0 0 0 0-2.6Z"
    fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" /><circle cx="8.5" cy="8.5" r="1.4" fill="currentColor" /></>} />
);
export const GearIcon = () => (
  <Icon d={<><circle cx="12" cy="12" r="3.2" /><path d="M19.4 14.5a1.6 1.6 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.6 1.6 0 0 0-1.8-.3 1.6 1.6 0 0 0-1 1.5V21a2 2 0 0 1-4 0v-.2a1.6 1.6 0 0 0-1-1.5 1.6 1.6 0 0 0-1.8.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.6 1.6 0 0 0 .3-1.8 1.6 1.6 0 0 0-1.5-1H3a2 2 0 0 1 0-4h.2a1.6 1.6 0 0 0 1.5-1 1.6 1.6 0 0 0-.3-1.8l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.6 1.6 0 0 0 1.8.3H9a1.6 1.6 0 0 0 1-1.5V3a2 2 0 0 1 4 0v.2a1.6 1.6 0 0 0 1 1.5 1.6 1.6 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.6 1.6 0 0 0-.3 1.8V9a1.6 1.6 0 0 0 1.5 1H21a2 2 0 0 1 0 4h-.2a1.6 1.6 0 0 0-1.4 1Z" /></>} />
);
export const LinkIcon = () => <Icon d={<><path d="M10 13a5 5 0 0 0 7.1 0l2.4-2.4a5 5 0 0 0-7.1-7.1L11 4.9" /><path d="M14 11a5 5 0 0 0-7.1 0l-2.4 2.4a5 5 0 0 0 7.1 7.1L13 19.1" /></>} />;

/** Copy a shareable absolute link, with a short confirmation. */
export function CopyLink({ path, title = "Copy link", label = null }) {
  const [done, setDone] = useState(false);
  const copy = async () => {
    const url = (typeof window !== "undefined" ? window.location.origin : "") + path;
    try { await navigator.clipboard.writeText(url); }
    catch {
      // Clipboard access can be refused (insecure origin, permissions). Falling
      // back keeps the button useful instead of silently doing nothing.
      const ta = document.createElement("textarea");
      ta.value = url; document.body.appendChild(ta); ta.select();
      try { document.execCommand("copy"); } catch { /* give up quietly */ }
      document.body.removeChild(ta);
    }
    setDone(true);
    setTimeout(() => setDone(false), 1400);
  };
  return (
    <button className={`btn btn-ghost ${done ? "copied" : ""}`} onClick={copy}
      aria-label={title} title={`${title} — ${path}`}>
      <LinkIcon />{label && <span className="btn-label">{done ? "Copied" : label}</span>}
    </button>
  );
}

export const SearchIcon = () => <Icon d={<><circle cx="11" cy="11" r="7" /><path d="m20 20-3.5-3.5" /></>} />;
export const SunIcon = () => <Icon d={<><circle cx="12" cy="12" r="4" /><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" /></>} />;
export const MoonIcon = () => <Icon d={<path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8Z" />} />;
export const LayersIcon = () => <Icon d={<><path d="m12 3 9 5-9 5-9-5 9-5Z" /><path d="m3 13 9 5 9-5" /></>} />;
export const BackIcon = () => <Icon d={<><path d="M19 12H5" /><path d="m12 19-7-7 7-7" /></>} />;
export const ColumnsIcon = () => <Icon d={<><rect x="3" y="4" width="5" height="16" rx="1" /><rect x="10" y="4" width="5" height="16" rx="1" /><rect x="17" y="4" width="4" height="16" rx="1" /></>} />;

export function Badge({ status }) {
  const m = STATUS_META[status] || { label: status, cls: "triage" };
  return <span className={`badge ${m.cls}`}>{m.label}</span>;
}

// StatusSelect is the inline, first-layer status control on a card: a native
// select styled as the status pill. stopPropagation keeps using it from starting
// a drag or opening the drawer.
export function StatusSelect({ value, onChange }) {
  const cls = STATUS_META[value]?.cls || "triage";
  const stop = (e) => e.stopPropagation();
  return (
    <select
      className={`status-select ${cls}`}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      onClick={stop}
      onPointerDown={stop}
      onKeyDown={stop}
      aria-label="Status"
      title="Set status"
    >
      {STATUSES.map((s) => (
        <option key={s} value={s}>{STATUS_META[s]?.label || s}</option>
      ))}
    </select>
  );
}

/* ---------- markdown ---------- */

// Links in a ticket body point outward (specs, dashboards, advisories); open
// them in a new tab so a click never navigates away from unsaved drawer edits.
const MD_COMPONENTS = {
  a: ({ node, ...props }) => <a {...props} target="_blank" rel="noopener noreferrer" />,
};

/* ---------- interactive review checkboxes ---------- */

// A ticket/spec body carries two kinds of checkbox the GFM renderer leaves
// inert: `- [ ]` task-list items (react-markdown renders them as DISABLED
// inputs) and raw `[ ]`/`[x]` tokens inside Scope-matrix TABLE cells (remark-gfm
// treats those as plain text, not checkboxes at all). To review a ticket you
// need to actually tick both. scanCheckboxes finds every checkbox token so the
// renderer can make it clickable — skipping any inside code (fenced blocks or
// inline spans), where a literal `[ ]` is an example, not a control.
//
// The scan is the SINGLE source of truth for a checkbox's ordinal: the injected
// placeholder and flipCheckbox both re-derive the list from the same text, so
// the Nth rendered checkbox always maps to the Nth token on disk.
const BOX_RE = /\[[ xX]\]/g;
const BOX_TOKEN = /^⟦box:(\d+):([01])⟧$/; // ⟦box:idx:state⟧

// codeRanges returns [start,end) spans that are markdown code (fenced blocks +
// inline spans), so checkbox scanning can skip literal `[ ]` inside examples.
function codeRanges(md) {
  const ranges = [];
  const fence = /^([ \t]*)(`{3,}|~{3,}).*$/gm;
  let m, open = null;
  while ((m = fence.exec(md))) {
    if (!open) open = { start: m.index, marker: m[2][0] };
    else if (m[2][0] === open.marker) { ranges.push([open.start, m.index + m[0].length]); open = null; }
  }
  if (open) ranges.push([open.start, md.length]); // unterminated fence → treat rest as code
  const inFence = (i) => ranges.some(([s, e]) => i >= s && i < e);
  const inline = /`+[^`\n]*`+/g;
  while ((m = inline.exec(md))) { if (!inFence(m.index)) ranges.push([m.index, m.index + m[0].length]); }
  return ranges;
}

// scanCheckboxes lists every live checkbox token in body order: {start,end,checked}.
export function scanCheckboxes(md) {
  const text = md || "";
  const skip = codeRanges(text);
  const inSkip = (i) => skip.some(([s, e]) => i >= s && i < e);
  const boxes = [];
  let m;
  BOX_RE.lastIndex = 0;
  while ((m = BOX_RE.exec(text))) {
    if (inSkip(m.index)) continue;
    boxes.push({ start: m.index, end: m.index + m[0].length, checked: m[0][1] !== " " });
  }
  return boxes;
}

// flipCheckbox toggles the Nth checkbox token and returns the new body (or the
// unchanged body if the index is stale — e.g. the file moved under us).
export function flipCheckbox(md, idx) {
  const b = scanCheckboxes(md)[idx];
  if (!b) return md;
  return md.slice(0, b.start) + (b.checked ? "[ ]" : "[x]") + md.slice(b.end);
}

// injectBoxTokens replaces each scanned checkbox with an inline-code placeholder
// the `code` override turns back into a real <input>. Inline code survives
// markdown parsing verbatim and renders identically in a list item or a table
// cell — one mechanism for both checkbox flavors.
function injectBoxTokens(md, boxes) {
  let out = "", last = 0;
  boxes.forEach((b, i) => {
    out += md.slice(last, b.start) + "`⟦box:" + i + ":" + (b.checked ? 1 : 0) + "⟧`";
    last = b.end;
  });
  return out + md.slice(last);
}

// makeBoxCode renders the injected placeholder as an interactive checkbox and
// leaves all other inline/fenced code untouched. It returns an <input> at React
// render time, after rehype-sanitize has run, so the input is never subject to
// (and never defeats) the sanitizer.
const makeBoxCode = (onToggle) => function CodeOrBox({ node, className, children, ...props }) {
  const text = Array.isArray(children) ? children.join("") : (children ?? "");
  const m = BOX_TOKEN.exec(String(text));
  if (!m) return <code className={className} {...props}>{children}</code>;
  const idx = Number(m[1]);
  const checked = m[2] === "1";
  return (
    <input type="checkbox" className="md-checkbox" checked={checked}
      onChange={() => onToggle(idx, !checked)} aria-label={`review checkbox ${idx + 1}`} />
  );
};

// Markdown renders a ticket/spec body as sanitized GFM.
//
// Two independent guards, deliberately: react-markdown does not parse raw HTML
// at all unless rehype-raw is added (it never is here), and rehype-sanitize
// strips anything dangerous that does get through. Because this returns React
// elements rather than an HTML string, there is no dangerouslySetInnerHTML in
// the codebase to forget to sanitize later.
//
// `inline` drops the block wrapper's margins for one-line contexts (comments).
// `onToggleCheckbox(idx, nextChecked)` opts the body into interactive review
// checkboxes: every `- [ ]` task item and every `[ ]`/`[x]` Scope-matrix cell
// becomes clickable, calling back with the token's ordinal. Omit it (comments,
// read-only contexts) and the body renders exactly as before.
export function Markdown({ children, inline = false, className = "", onToggleCheckbox }) {
  const cls = ["markdown-body", inline ? "md-inline" : "", className].filter(Boolean).join(" ");
  const raw = children || "";
  const boxes = onToggleCheckbox ? scanCheckboxes(raw) : [];
  const src = boxes.length ? injectBoxTokens(raw, boxes) : raw;
  const components = boxes.length ? { ...MD_COMPONENTS, code: makeBoxCode(onToggleCheckbox) } : MD_COMPONENTS;
  return (
    <div className={cls}>
      <ReactMarkdown remarkPlugins={[remarkGfm]} rehypePlugins={[rehypeSanitize]}
        components={components}>
        {src}
      </ReactMarkdown>
    </div>
  );
}

// ViewEditToggle is the small segmented control that swaps a rendered body for
// its raw textarea. Shared by the ticket drawer and the feature spec drawer.
export function ViewEditToggle({ mode, onMode }) {
  return (
    <div className="seg" role="tablist" aria-label="Body view mode">
      {["view", "edit"].map((m) => (
        <button key={m} role="tab" aria-selected={mode === m}
          className={mode === m ? "on" : ""} onClick={() => onMode(m)}>
          {m === "view" ? "View" : "Edit"}
        </button>
      ))}
    </div>
  );
}

// A comment line follows the contract in docs/agents/issue-tracker.md:
// `<YYYY-MM-DD> <who>: <text>`. Split it so the date/author stay a fixed,
// scannable prefix instead of being swallowed into the rendered paragraph.
const COMMENT_LINE = /^(\d{4}-\d{2}-\d{2})\s+([^:]+):\s*([\s\S]*)$/;

export function splitComment(raw) {
  const m = COMMENT_LINE.exec((raw || "").trim());
  if (!m) return { date: "", who: "", text: raw || "" };
  return { date: m[1], who: m[2].trim(), text: m[3] };
}

// Comment renders one dated line: a monospace meta prefix, then the note itself
// as markdown, so inline code and links in a handoff note read properly.
export function Comment({ raw }) {
  const { date, who, text } = splitComment(raw);
  return (
    <div className="comment">
      {date && (
        <span className="comment-meta">
          <span className="comment-date">{date}</span>
          <span className="comment-who">{who}</span>
        </span>
      )}
      <Markdown inline>{text}</Markdown>
    </div>
  );
}

// ReadingView is the enlarge/expand surface: the whole issue (or spec) in a
// near-full-screen sheet, read-optimized. Shared by the ticket and feature drawers.
//
// It deliberately does NOT register its own Escape handler. Both this and the
// drawer beneath it would be listening on `window`, so two handlers would race
// and a single Escape could close both. The owning drawer holds the one
// listener and decides: close the sheet if open, otherwise close the drawer.
export function ReadingView({ title, meta, body, comments = [], onClose, label, onToggleCheckbox }) {
  // Lock the page behind the sheet. Compensating for the scrollbar width keeps
  // the board from shifting sideways as it disappears.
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
    <div className="modal reading-modal" onClick={onClose}>
      <div className="reading-sheet" role="dialog" aria-modal="true" aria-label={label}
        onClick={(e) => e.stopPropagation()}>
        <div className="reading-head">
          {meta}
          <div className="spacer" />
          <button className="btn btn-ghost" onClick={onClose} aria-label="Close reading view">
            <CloseIcon />
          </button>
        </div>
        <div className="reading-body">
          <h1 className="reading-title">{title}</h1>
          {body?.trim() ? <Markdown onToggleCheckbox={onToggleCheckbox}>{body}</Markdown> : <div className="empty">no description yet</div>}
          {comments.length > 0 && (
            <div className="reading-comments">
              <div className="section-title">Comments</div>
              <div className="comments">
                {comments.map((c, i) => <Comment key={i} raw={c} />)}
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

/* ---------- body/comment helpers ---------- */
export function parseComments(body) {
  const m = (body || "").split(/^##\s+Comments\s*$/m);
  if (m.length < 2) return [];
  return m[1].split("\n").map((l) => l.trim()).filter((l) => l.startsWith("- ")).map((l) => l.slice(2));
}

export function bodyWithoutComments(body) {
  return (body || "").split(/^##\s+Comments\s*$/m)[0].replace(/\n+$/, "") + "\n";
}

export function joinBody(bodyText, comments) {
  let out = bodyText.replace(/\n+$/, "");
  if (comments.length) out += "\n\n## Comments\n" + comments.map((c) => "- " + c).join("\n") + "\n";
  else out += "\n";
  return out;
}

/* ---------- product-line membership ----------
   A ticket's product line is not stored on the ticket. Two signals exist, and
   they disagree in coverage: only 19 of 87 tickets carry a release key, while
   108 carry a line tag. So both are consulted, release first because a release
   key is a recorded fact ("this shipped in agent-3.x@3.3.0.1") whereas a tag is
   a label someone typed.

   Tickets matching NO line are not hidden — the board offers an explicit
   "No line" option for them. Silently dropping 19 tickets from every filtered
   view is exactly the kind of invisible loss this board exists to prevent. */

export function ticketInLine(ticket, product) {
  if (!product) return true;
  const releases = ticket.releases || [];
  if (releases.some((r) => String(r).split("@")[0] === product.id)) return true;
  const tags = (ticket.tags || []).map((t) => String(t).toLowerCase());
  const aliases = [product.id, ...(product.tags || [])].map((a) => String(a).toLowerCase());
  return aliases.some((a) => tags.includes(a));
}

/** True when a ticket belongs to no configured product line at all. */
export function ticketHasNoLine(ticket, products) {
  return !(products || []).some((p) => ticketInLine(ticket, p));
}

/** Counts per line id, plus "all" and "none", for the selector labels. */
export function lineCounts(tickets, products) {
  const out = { all: tickets.length, none: 0 };
  for (const p of products || []) out[p.id] = 0;
  for (const t of tickets) {
    let matched = false;
    for (const p of products || []) {
      if (ticketInLine(t, p)) { out[p.id] += 1; matched = true; }
    }
    if (!matched) out.none += 1;
  }
  return out;
}

/** The board's display filter, in ONE place.
 *
 * It lived inline in Column, which meant only Column could answer "how many
 * tickets are you hiding right now?" — and a board that quietly hides most of
 * its contents is indistinguishable from a board that lost them. Sharing the
 * predicate lets the toolbar say so out loud.
 *
 * Display-only, always: the reorder handler must keep seeing every ticket, or
 * dragging while filtered would drop the hidden ones from a column's saved order.
 */
export function ticketMatches(t, { queryTest = null, line = "all", products = [], statuses = [] } = {}) {
  if (!t) return false;

  if (line && line !== "all") {
    const product = (products || []).find((p) => p.id === line);
    const ok = line === "none" ? ticketHasNoLine(t, products) : ticketInLine(t, product);
    if (!ok) return false;
  }

  if (statuses && statuses.length && !statuses.includes(t.status)) return false;

  // queryTest is compiled once per keystroke by lib/query, not per ticket.
  if (queryTest && !queryTest(t)) return false;
  return true;
}

/** True when any display filter is narrowing the board. */
export function isFiltering({ queryActive = false, line = "all", statuses = [] } = {}) {
  return Boolean(queryActive) || (line && line !== "all") || (statuses && statuses.length > 0);
}

/* ---------- secure-SDLC gates ---------- */

// The canonical gate set, mirroring gateOrder() in internal/store/gates.go. Kept
// in the same order so the drawer and the card read the same way round.
export const GATES = [
  { id: "sec-requirements", label: "Security requirements", short: "REQ" },
  { id: "threat-model", label: "Threat model", short: "TM" },
  { id: "code-review", label: "Code review", short: "CR" },
  { id: "security-test", label: "Security test", short: "TEST" },
  { id: "dependency-check", label: "Dependency check", short: "DEP" },
];

export const GATE_STATES = ["n/a", "pending", "pass", "fail"];

// A GLYPH per state, not colour alone. A failing gate has to stay legible to a
// colour-blind reader and in a screenshot pasted into a chat — both are ordinary
// ways this board gets read.
export const GATE_GLYPH = { "n/a": "–", pending: "◻", pass: "✓", fail: "✕" };

// gateOf returns the stored gate for a ticket, or null when it rests at n/a —
// absence IS n/a, exactly as the store writes it.
export function gateOf(ticket, id) {
  return (ticket?.gates || []).find((g) => g.name === id) || null;
}

// gateStateOf collapses that to a state string the UI can switch on.
export function gateStateOf(ticket, id) {
  return gateOf(ticket, id)?.state || "n/a";
}

// liveGates are the gates actually in play, in canonical order — what the card
// shows. A ticket nobody has gated yields an empty list and renders nothing.
export function liveGates(ticket) {
  return GATES.map((g) => ({ ...g, gate: gateOf(ticket, g.id) })).filter((g) => g.gate);
}

// gateBlockers mirrors store.GateBlockers: what stands between this ticket and
// Done. Only a gate someone put in play can block.
export function gateBlockers(ticket) {
  return liveGates(ticket).filter((g) => g.gate.state === "pending" || g.gate.state === "fail");
}

// A shield: the Settings tab for the code-review pipeline.
export function ShieldIcon() {
  return (
    <svg viewBox="0 0 16 16" width="15" height="15" fill="none" stroke="currentColor"
      strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M8 1.6 13 3.4v4.2c0 3.1-2 5.5-5 6.8-3-1.3-5-3.7-5-6.8V3.4z" />
      <path d="M5.9 7.9 7.4 9.4l2.9-3" />
    </svg>
  );
}
