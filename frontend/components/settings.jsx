// Settings: board columns, the tag vocabulary, product lines, and the
// read-only view of the code reviewer running on this machine.
//
// Extracted from pages/index.jsx with F14-12.
import { Fragment, useEffect, useMemo, useState } from "react";
import { api } from "../lib/api";
import {
  BackIcon, ColumnsIcon, GearIcon, LayersIcon, ShieldIcon, TagIcon, PlusIcon, Markdown,
} from "../lib/ui";
import { LinesEditor } from "./releases";

const SETTINGS_SECTIONS = [
  { id: "columns", label: "Board columns", icon: <ColumnsIcon />,
    blurb: "The stages a ticket moves through on this workspace's board. Done is fixed; removing a column moves its tickets to the column on its left." },
  { id: "tags", label: "Tag vocabulary", icon: <TagIcon />,
    blurb: "The set a ticket's tags may be drawn from. Tags started as free text and drifted: ci-cd and cicd both ended up in use, and a filter for one silently misses the other." },
  { id: "lines", label: "Product lines", icon: <LayersIcon />,
    blurb: "The independently-versioned products you ship. Each is half of a release's key, and the board's line filter reads from this list." },
  { id: "review", label: "Code review", icon: <ShieldIcon />, machine: true,
    blurb: "The automated commit reviewer that fills the code-review gate. Read-only here: this board has no authentication and listens on every interface, so a pause button or an editable timeout would let anyone on the network switch code review off. Change it with commit-review-ctl on the machine itself." },
];


// ReviewPanel shows the commit-review pipeline. READ-ONLY on purpose — see the
// section blurb. It renders whatever the worker last published; a status file
// older than ~20s is itself the signal that the worker has stopped, so there is
// no separate liveness channel to drift out of sync.

// The reviewer's principles, published so anyone whose work a gate can block can
// read what the reviewer was told to look for. READ-ONLY: the prompt IS the
// policy, so an edit box here would be a bigger hole than a pause button — this
// board has no authentication. Edit the files and restart the worker.
// Timestamps from commit-review are UTC with a trailing Z. Rendering them by slicing
// the ISO string showed UTC with no label — eight hours off the wall clock here,
// and with no date, so "11:28:27" could have been today or last week.
//
// Parse and render in the viewer's own zone, with the date, and keep the exact
// UTC value in the title.
function fmtTs(iso, { withSeconds = true, full = false } = {}) {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso);
  const p = (n) => String(n).padStart(2, "0");
  const date = full
    ? `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
    : `${p(d.getMonth() + 1)}-${p(d.getDate())}`;
  const time = `${p(d.getHours())}:${p(d.getMinutes())}` + (withSeconds ? `:${p(d.getSeconds())}` : "");
  return `${date} ${time}`;
}

const tsTitle = (iso) => (iso ? `${iso} (UTC)` : "");

function ReviewPrompts({ prompts, layers, typeLayers, tagLayers }) {
  const [open, setOpen] = useState(null);
  if (!prompts?.length) return null;

  const agent = prompts.filter((p) => p.kind === "agent");
  const general = prompts.filter((p) => p.layer === "general");
  const perRepo = prompts.filter((p) => p.kind === "rubric" && p.layer !== "general");
  // A layer is pulled in by one of three things. Showing which makes the policy
  // readable instead of folklore.
  const triggersFor = (layer) => {
    const out = [];
    const repos = Object.entries(layers || {}).filter(([, ls]) => (ls || []).includes(layer)).map(([r]) => r);
    if (repos.length) out.push(`repo: ${repos.join(", ")}`);
    const types = Object.entries(typeLayers || {}).filter(([, ls]) => (ls || []).includes(layer)).map(([t]) => `${t}(`);
    if (types.length) out.push(`commit type: ${types.join(" ")}`);
    const tags = Object.entries(tagLayers || {}).filter(([, ls]) => (ls || []).includes(layer)).map(([t]) => t);
    if (tags.length) out.push(`ticket tag: ${tags.join(", ")}`);
    return out.join("  ·  ");
  };

  const Doc = ({ p, note }) => {
    const isOpen = open === p.name;
    return (
      <div className="att" key={p.name}>
        <div className="att-row">
          <button className="disc" aria-expanded={isOpen} onClick={() => setOpen(isOpen ? null : p.name)}>
            <span className="disc-mark" aria-hidden="true" />
            <span className="disc-label">{p.name}</span>
          </button>
          {note && <span className="rv-dim">{note}</span>}
          <span className="att-size">{Math.max(1, Math.round(p.bytes / 100) / 10)} kB</span>
        </div>
        {isOpen && <div className="att-body markdown-body"><Markdown>{p.text}</Markdown></div>}
      </div>
    );
  };

  return (
    <div className="rv-prompts">
      <h3 className="rv-h">What the reviewer is told to look for</h3>
      <p className="rv-dim rv-foot">
        The prompt is two kinds of file: one defines how the reviewer behaves and how it
        weighs a finding, the rest are rubric layers — a general one applied to every commit,
        plus one chosen by repository. Shown here so anyone whose work a gate can block can
        read the rules. Editing is deliberately not possible from this page.
      </p>

      <h4 className="rv-h4">Behaviour</h4>
      {agent.map((p) => <Doc key={p.name} p={p} note="how findings are weighed, and the output contract" />)}

      <h4 className="rv-h4">Applied to every commit</h4>
      {general.map((p) => <Doc key={p.name} p={p} note="correctness · errors · security · concurrency · leaks · edge cases" />)}

      <h4 className="rv-h4">Loaded conditionally</h4>
      <p className="rv-dim rv-foot">
        A layer is pulled in by the repository, by the commit's conventional-commit type, or by
        a tag on the referenced ticket. Type and tag reach different work: in the agent repo
        every <code>perf</code> commit names a ticket and none of its 41 <code>refactor</code>
        commits do, so a tag alone could never see a refactor.
      </p>
      {perRepo.map((p) => (
        <Doc key={p.name} p={p} note={triggersFor(p.layer) || "nothing triggers this layer"} />
      ))}
    </div>
  );
}

function ReviewPanel({ workspace }) {
  const [st, setSt] = useState(null);
  const [err, setErr] = useState(null);

  useEffect(() => {
    let alive = true;
    const load = () => api.reviewStatus()
      .then((d) => { if (alive) { setSt(d); setErr(null); } })
      .catch((e) => { if (alive) setErr(e.message); });
    load();
    const iv = setInterval(load, 5000);
    return () => { alive = false; clearInterval(iv); };
  }, []);

  // A review is only linkable when it belongs to the board being viewed. The
  // path is relative on purpose: commit-review's configured api ("127.0.0.1:8787")
  // is right for the worker and dead in a browser on the host, where only 8888
  // is forwarded. Rather than render a link that 404s, a review on the other
  // board says so.
  const linkFor = (r) =>
    r.ticket_path && (!r.ticket_workspace || r.ticket_workspace === workspace) ? r.ticket_path : null;

  const tkLabel = (r) => {
    if (!r.ticket) return <span className="rv-dim">—</span>;
    const href = linkFor(r);
    if (href) return <a className="rv-link" href={href} title="open this ticket">#{r.ticket}</a>;
    return (
      <span className="rv-dim" title={r.ticket_workspace
        ? `on the ${r.ticket_workspace} board — open that board to see it`
        : "no feature could be resolved for this id"}>
        #{r.ticket}{r.ticket_workspace && r.ticket_workspace !== workspace ? " ↗" : ""}
      </span>
    );
  };

  const gateChip = (r) => {
    const chip = <span className={`rv-gate g-${r.gate || "none"}`}>{r.gate || "—"}</span>;
    const href = linkFor(r);
    return href
      ? <a className="rv-link" href={href} title={`gate ${r.gate} — open the ticket`}>{chip}</a>
      : chip;
  };

  if (err) return <div className="empty">could not read the reviewer status — {err}</div>;
  if (!st) return <div className="empty">loading…</div>;
  if (!st.installed) {
    return (
      <div className="empty">
        No reviewer on this machine. commit-review has never run here, so there is nothing to show.
        {st.path && <div className="rv-dim">expected at <code>{st.path}</code></div>}
      </div>
    );
  }

  const ageMs = st.updated_at ? Date.now() - Date.parse(st.updated_at) : null;
  const stale = ageMs === null || ageMs > 20000;
  const state = stale ? "stale" : st.paused ? "paused" : "running";
  const q = st.queue || { depth: 0, cap: 0 };
  const atCap = q.cap > 0 && q.depth >= q.cap;
  const b = st.bounds || {};

  return (
    <div className="rv">
      <div className="rv-row">
        <span className={`rv-dot st-${state}`} />
        <b>{state === "running" ? "Worker running" : state === "paused" ? "Paused" : "Worker not reporting"}</b>
        <span className="rv-dim">
          {stale ? "no update for over 20s — it is probably stopped"
                 : `updated ${Math.round(ageMs / 1000)}s ago · pid ${st.worker?.pid}`}
          {st.worker?.started_at && (
            <span title={tsTitle(st.worker.started_at)}> · up since {fmtTs(st.worker.started_at, { full: true })}</span>
          )}
        </span>
      </div>

      <dl className="rv-grid">
        <dt>Queue</dt>
        <dd className={atCap ? "rv-bad" : ""}>
          {q.depth} / {q.cap}{atCap && " — at cap, the hook has stopped enqueuing"}
        </dd>
        <dt>Bounds</dt>
        <dd>
          model <code>{b.model}</code> · timeout <code>{b.timeout_seconds}s</code> ·
          diff <code>{Math.round((b.max_diff_bytes || 0) / 1000)}kB</code> ·
          queue <code>{b.max_queue_depth}</code>
        </dd>
        <dt>Posting to this board</dt>
        <dd className={st.posting?.enabled ? "" : "rv-dim"}>
          {st.posting?.enabled ? "enabled" : "disabled"}
          {!st.posting?.enabled && st.posting?.note && <div className="rv-dim">{st.posting.note}</div>}
        </dd>
        <dt>Failures (24h)</dt>
        <dd className={st.failures_24h ? "rv-bad" : ""}>{st.failures_24h ?? 0}</dd>
        <dt>Repositories</dt>
        <dd>{(st.repos || []).map((r) => <span key={r} className="tag">{r}</span>)}</dd>
      </dl>

      {st.current && (
        <div className="rv-row rv-current">
          <b>Reviewing now</b>
          <code>{st.current.sha}</code> {st.current.repo}
          {st.current.ticket ? ` #${st.current.ticket}` : ""}
          <span className="rv-dim" title={tsTitle(st.current.started_at)}>since {fmtTs(st.current.started_at)}</span>
        </div>
      )}

      <h3 className="rv-h">Recent reviews</h3>
      <p className="rv-dim rv-foot">
        Times are local ({Intl.DateTimeFormat().resolvedOptions().timeZone}); hover for the
        UTC value the reviewer recorded.
      </p>
      {(st.recent || []).length === 0 ? (
        <div className="empty">nothing reviewed yet</div>
      ) : (
        <table className="rv-table">
          <thead><tr><th>time</th><th>commit</th><th>repo</th><th>ticket</th><th>verdict</th><th>gate</th><th>took</th><th>posted</th></tr></thead>
          <tbody>
            {st.recent.map((r, i) => {
              const postBad = ["unreach", "http_", "ambiguous", "no_"].some((x) => String(r.post || "").startsWith(x));
              const bad = !["reviewed", "skipped", "duplicate"].includes(r.outcome) || postBad;
              // Why something failed belongs HERE, next to the row, not only in
              // a log file someone has to know to open.
              const why = r.error || r.note || r.reason
                || (postBad ? `the verdict was computed but not posted (${r.post})` : null);
              return (
                <Fragment key={`${r.sha}-${i}`}>
                  <tr className={bad ? "rv-r-bad" : ""}>
                    <td className="rv-dim" title={tsTitle(r.ts)}>{fmtTs(r.ts)}</td>
                    <td><code>{String(r.sha).slice(0, 8)}</code></td>
                    <td>{r.repo}</td>
                    <td>{tkLabel(r)}</td>
                    <td className={bad ? "rv-bad" : ""}>{r.verdict || r.outcome}</td>
                    <td>{gateChip(r)}</td>
                    <td className="rv-dim">{r.duration_s ?? "—"}s</td>
                    <td className={postBad ? "rv-bad" : "rv-dim"}>{r.post || "—"}</td>
                  </tr>
                  {bad && why && (
                    <tr className="rv-r-why">
                      <td />
                      <td colSpan={7}>
                        <span className="rv-bad">↳ {why}</span>
                        {" "}<span className="rv-dim">
                          gate unchanged · full record in <code>var/reviews/{String(r.sha).slice(0, 12)}….json</code>
                        </span>
                      </td>
                    </tr>
                  )}
                </Fragment>
              );
            })}
          </tbody>
        </table>
      )}

      <ReviewPrompts prompts={st.prompts} layers={st.layers}
        typeLayers={st.type_layers} tagLayers={st.tag_layers} />

      <p className="rv-foot">
        To change a bound, edit the rubric, pause, or re-run a review, use
        {" "}<code>commit-review-ctl</code> and the files under <code>commit-review/prompts/</code> on the
        machine. Deliberately not here: this board has no authentication.
      </p>
    </div>
  );
}

function SettingsPage({ tab, onTab, workspace, onBack, columns, counts, onSaveColumns,
  registry, tickets, onSaveTags, products, onSaveProducts }) {
  const current = SETTINGS_SECTIONS.find((x) => x.id === tab) || SETTINGS_SECTIONS[0];
  return (
    <div className="settings">
      <nav className="settings-nav" aria-label="Settings sections">
        <button className="btn btn-ghost btn-sm settings-back" onClick={onBack}><BackIcon /> Back</button>
        {current.machine ? (
          <div className="settings-ws" title="This section is per-machine, not per-workspace">
            <span>scope</span>this machine
          </div>
        ) : (
          <div className="settings-ws" title="These settings apply to this workspace only">
            <span>workspace</span>{workspace || "—"}
          </div>
        )}
        {SETTINGS_SECTIONS.map((x) => (
          <button key={x.id} className={`settings-tab ${x.id === current.id ? "on" : ""}`}
            aria-current={x.id === current.id ? "page" : undefined} onClick={() => onTab(x.id)}>
            {x.icon}<span>{x.label}</span>
          </button>
        ))}
      </nav>
      <section className="settings-panel">
        <header className="settings-head">
          <h2>{current.label}</h2>
          <p>{current.blurb}</p>
        </header>
        {current.id === "columns" && (
          <ColumnsPanel key={`columns:${workspace}`} columns={columns} counts={counts}
            products={products} onSave={onSaveColumns} />
        )}
        {current.id === "tags" && (
          <TagsPanel key={`tags:${workspace}`} registry={registry} tickets={tickets} onSave={onSaveTags} />
        )}
        {current.id === "lines" && (
          <LinesEditor key={`lines:${workspace}`} products={products} onSave={onSaveProducts} />
        )}
        {current.id === "review" && <ReviewPanel workspace={workspace} />}
      </section>
    </div>
  );
}

// TagsPanel curates the workspace's tag vocabulary: the set a ticket's tags may
// be drawn from.
//
// Two row kinds, and the difference is not cosmetic:
//   exact   a curated tag someone chose ("verified:poc")
//   prefix  a family written by tooling, with unbounded values ("portal:85")
// the external sync mints one tag per issue and per customer org, so those can never
// be enumerated; without prefix rows, enforcement would break the sync.
//
// The description is where the convention lives. A tag cannot carry a date or an
// environment, so "verified:poc" says to record distro / glibc / kernel / date in
// the ticket body — written next to the tag so the rule travels with it.
function TagsPanel({ registry, tickets, onSave }) {
  const seed = () => (registry || []).map((t) => ({ ...t }));
  const baseline = JSON.stringify(seed());
  const [rows, setRows] = useState(seed);
  const [err, setErr] = useState("");
  useEffect(() => { setRows(seed()); setErr(""); }, [baseline]);
  const dirty = JSON.stringify(rows) !== baseline;

  const isPrefixRow = (r) => r.prefix !== undefined && r.name === undefined;

  // How many tickets actually use each entry — so you can see what you would
  // orphan before removing it, rather than after.
  const usage = useMemo(() => {
    const counts = {};
    for (const t of tickets || []) {
      for (const tag of t.tags || []) {
        for (const r of rows) {
          const key = r.prefix ? r.prefix + "*" : r.name;
          if (r.prefix ? tag.startsWith(r.prefix) && tag.length > r.prefix.length : tag === r.name) {
            counts[key] = (counts[key] || 0) + 1;
          }
        }
      }
    }
    return counts;
  }, [rows, tickets]);

  const unregistered = useMemo(() => {
    const out = new Set();
    for (const t of tickets || []) {
      for (const tag of t.tags || []) {
        const ok = rows.some((r) => (r.prefix
          ? tag.startsWith(r.prefix) && tag.length > r.prefix.length
          : tag === r.name));
        if (!ok) out.add(tag);
      }
    }
    return [...out].sort();
  }, [rows, tickets]);

  const set = (i, patch) => setRows((rs) => rs.map((r, k) => (k === i ? { ...r, ...patch } : r)));
  const remove = (i) => setRows((rs) => rs.filter((_, k) => k !== i));
  const addExact = () => setRows((rs) => [{ name: "", description: "" }, ...rs]);
  const addPrefix = () => setRows((rs) => [{ prefix: "", description: "", managed: true }, ...rs]);
  // One click to bless a tag that is already in use — the alternative is retyping
  // it, and a typo there is exactly the drift this registry exists to stop.
  const adopt = (tag) => setRows((rs) => [{ name: tag, description: "" }, ...rs]);

  const save = () => {
    const cleaned = rows
      .map((r) => (isPrefixRow(r)
        ? { prefix: (r.prefix || "").trim(), description: (r.description || "").trim(), managed: !!r.managed }
        : { name: (r.name || "").trim(), description: (r.description || "").trim(), color: r.color || undefined }))
      .filter((r) => (r.prefix || r.name));
    if (!cleaned.length) { setErr("An empty vocabulary forbids every tag. Remove the file instead to disable enforcement."); return; }
    const keys = cleaned.map((r) => (r.prefix ? r.prefix + "*" : r.name));
    const dupe = keys.find((k, i) => keys.indexOf(k) !== i);
    if (dupe) { setErr(`Duplicate entry: ${dupe}`); return; }
    setErr("");
    onSave(cleaned);
  };

  return (
    <div className="cfg">
      <p className="hint">
        A <b>prefix</b> row accepts a whole family (<code>portal:</code> matches <code>portal:85</code>)
        — needed for the tags the external sync writes. Put dates, builds and environments in the ticket
        body; a tag cannot hold them, so say in the description what to record.
      </p>
      {unregistered.length > 0 && (
        <div className="cfg-warn">
          <b>{unregistered.length} tag(s) in use are not covered</b> and would be rejected on the next
          edit of those tickets. Click one to adopt it:
          <div className="adopt-row">
            {unregistered.map((t) => (
              <button key={t} className="tag adopt" onClick={() => adopt(t)} title="Add to the vocabulary">+ {t}</button>
            ))}
          </div>
        </div>
      )}
      <div className="tag-rows">
        <div className="tag-row tag-head">
          <span>Tag / prefix</span><span>What it means, and what to record in the body</span>
          <span className="tag-use">used</span><span />
        </div>
        {rows.map((r, i) => (
          <div className="tag-row" key={i}>
            <input className="tag-key" value={isPrefixRow(r) ? r.prefix : r.name}
              placeholder={isPrefixRow(r) ? "prefix:" : "tag-name"}
              onChange={(e) => set(i, isPrefixRow(r) ? { prefix: e.target.value } : { name: e.target.value })} />
            <input className="tag-desc" value={r.description || ""}
              placeholder={isPrefixRow(r) ? "who writes this family, and what the suffix means" : "what it means, and what to record in the body"}
              onChange={(e) => set(i, { description: e.target.value })} />
            <span className="tag-use" title="tickets using this">{usage[isPrefixRow(r) ? (r.prefix || "") + "*" : r.name] || 0}</span>
            <button className="btn btn-ghost btn-sm" onClick={() => remove(i)} title="Remove" aria-label="Remove tag">✕</button>
          </div>
        ))}
        {rows.length === 0 && <div className="empty">no registry — every tag is currently allowed</div>}
      </div>
      <div className="cfg-add">
        <button className="btn btn-sm" onClick={addExact}><PlusIcon /> Tag</button>
        <button className="btn btn-sm" onClick={addPrefix}><PlusIcon /> Prefix family</button>
      </div>
      {err && <div className="error-bar">{err}</div>}
      <div className="cfg-actions">
        {dirty && <span className="cfg-dirty">unsaved changes</span>}
        <button className="btn btn-ghost" onClick={() => { setRows(seed()); setErr(""); }} disabled={!dirty}>Revert</button>
        <button className="btn btn-primary" onClick={save} disabled={!dirty}>Save vocabulary</button>
      </div>
    </div>
  );
}

// ColumnsPanel edits a workspace's board columns: add, rename, reorder, remove.
// "Done" (the terminal column) is fixed — never renamed, moved, or deleted.
// Existing columns keep their id when renamed (rename = label only), so tickets
// are never orphaned; removing a column moves its tickets left (server-side).
function ColumnsPanel({ columns, counts, products = [], onSave }) {
  const seed = () => columns.map((c) => ({ ...c }));
  const baseline = JSON.stringify(seed());
  const [rows, setRows] = useState(seed);
  const [err, setErr] = useState("");
  useEffect(() => { setRows(seed()); setErr(""); }, [baseline]);
  const dirty = JSON.stringify(rows) !== baseline;

  const setLabel = (i, label) => setRows((rs) => rs.map((r, k) => (k === i ? { ...r, label } : r)));
  const setDesc = (i, description) => setRows((rs) => rs.map((r, k) => (k === i ? { ...r, description } : r)));
  // A legacy column carries `shipped: true` and no list, meaning every line — so
  // every box shows ticked until someone narrows it, and the first edit replaces
  // the old flag rather than silently keeping both.
  const lineShipped = (r, id) =>
    (r.shippedFor || []).length ? r.shippedFor.includes(id) : !!r.shipped;
  const setShippedFor = (i, id, on) => setRows((rs) => rs.map((r, k) => {
    if (k !== i) return r;
    const cur = (r.shippedFor || []).length
      ? [...r.shippedFor]
      : (r.shipped ? products.map((p) => p.id) : []);
    const next = on ? [...new Set([...cur, id])] : cur.filter((x) => x !== id);
    return { ...r, shippedFor: next, shipped: false };
  }));
  const move = (i, dir) => setRows((rs) => {
    const j = i + dir;
    if (j < 0 || j >= rs.length || rs[i].terminal || rs[j].terminal) return rs;
    const next = [...rs];
    [next[i], next[j]] = [next[j], next[i]];
    return next;
  });
  const remove = (i) => setRows((rs) => rs.filter((_, k) => k !== i));
  const add = () => setRows((rs) => {
    const body = rs.filter((r) => !r.terminal);
    const term = rs.filter((r) => r.terminal);
    return [...body, { id: "", label: "New column" }, ...term];
  });

  const save = () => {
    if (rows.some((r) => !r.label.trim())) { setErr("Every column needs a label."); return; }
    const taken = new Set(rows.filter((r) => r.id).map((r) => r.id));
    const out = rows.map((r) => {
      // `shipped` MUST be carried through. It was being dropped here, so opening
      // this editor and pressing Save silently cleared the flag on a column like
      // "migrate to 4.x" — and every release holding those tickets fell to 0/N
      // with nothing on screen to say why.
      const base = { label: r.label.trim(), description: (r.description || "").trim() };
      // A resolution column (e.g. Risk accepted) must survive Save exactly like
      // `shipped` above: dropping it would silently turn those tickets back into
      // open work on every release page. It is not editable here (yet).
      if (r.resolution) { base.resolution = r.resolution; base.resolutionFor = r.resolutionFor || []; }
      else if ((r.shippedFor || []).length) base.shippedFor = r.shippedFor;
      else if (r.shipped) base.shipped = true;
      if (r.id) return r.terminal ? { ...base, id: r.id, terminal: true } : { ...base, id: r.id };
      const id = slugifyColumn(r.label, taken);
      taken.add(id);
      return { ...base, id };
    });
    setErr("");
    onSave(out);
  };

  return (
    <div className="cfg">
      <div className="col-editor">
        {rows.map((r, i) => (
          <div className={`col-row col-row-2 ${r.terminal ? "locked" : ""}`} key={r.id || `new-${i}`}>
            <div className="col-reorder">
              <button className="btn btn-ghost btn-sm" disabled={r.terminal || i === 0}
                onClick={() => move(i, -1)} aria-label="Move up">↑</button>
              <button className="btn btn-ghost btn-sm" disabled={r.terminal || !!rows[i + 1]?.terminal || i === rows.length - 1}
                onClick={() => move(i, 1)} aria-label="Move down">↓</button>
            </div>
            <div className="col-fields">
              <input value={r.label} disabled={r.terminal}
                placeholder="Column name" title={r.terminal ? "The Done column is fixed" : ""}
                onChange={(e) => setLabel(i, e.target.value)} />
              {/* The description is editable even on the fixed Done column: its
                  NAME is fixed, what it means to this team is not. */}
              <input className="col-desc" value={r.description || ""} maxLength={200}
                placeholder="What this stage means here — shown under the column while it is empty"
                onChange={(e) => setDesc(i, e.target.value)} />
            </div>
            {/* Delivery is per product line. A "migrate to 4.x" column means the
                3.x fix shipped and the 4.x port has not — one checkbox made that
                claim for EVERY line, so a 4.x release read as complete with no
                4.x work done. */}
            {r.resolution && (
              <div className="col-ships" title="Tickets here are CLOSED by a decision, not delivered: release pages count them apart from Done. Entering needs status wontfix and a comment saying so (server-checked).">
                <span className="col-ships-label">closes as {r.resolution.replace(/-/g, " ")} for</span>
                <div className="col-ships-lines">
                  {(r.resolutionFor || []).map((id) => <label key={id} className="on">{(products.find((p) => p.id === id) || {}).label || id}</label>)}
                </div>
              </div>
            )}
            {!r.terminal && !r.resolution && products.length > 0 && (
              <div className="col-ships" title="Tickets here count as DELIVERED for release progress on the lines you tick — even though the column is not Done.">
                <span className="col-ships-label">delivers for</span>
                <div className="col-ships-lines">
                  {products.map((p) => (
                    <label key={p.id} className={lineShipped(r, p.id) ? "on" : ""}>
                      <input type="checkbox" checked={lineShipped(r, p.id)}
                        onChange={(e) => setShippedFor(i, p.id, e.target.checked)} />
                      <span className="swatch" style={{ background: p.color || "#64748b" }} />
                      {p.label}
                    </label>
                  ))}
                </div>
                {r.shipped && !(r.shippedFor || []).length && (
                  <span className="col-ships-legacy" title="Stored before delivery became per-line. Tick the lines it really covers; saving replaces the old all-lines flag.">every line (legacy)</span>
                )}
              </div>
            )}
            <span className="col-count" title="tickets in this column">{counts[r.id] || 0}</span>
            {r.terminal ? (
              <span className="tag">fixed</span>
            ) : (
              <button className="btn btn-ghost btn-sm" onClick={() => remove(i)}
                title={counts[r.id] ? `${counts[r.id]} ticket(s) here will move left` : "Remove column"}
                aria-label="Remove column">✕</button>
            )}
          </div>
        ))}
      </div>
      <div className="cfg-add">
        <button className="btn btn-sm" onClick={add}><PlusIcon /> Add column</button>
      </div>
      {err && <div className="error-bar">{err}</div>}
      <div className="cfg-actions">
        {dirty && <span className="cfg-dirty">unsaved changes</span>}
        <button className="btn btn-ghost" onClick={() => { setRows(seed()); setErr(""); }} disabled={!dirty}>Revert</button>
        <button className="btn btn-primary" onClick={save} disabled={!dirty}>Save columns</button>
      </div>
    </div>
  );
}

function slugifyColumn(label, taken) {
  let base = (label || "").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 32);
  if (!base) base = "col";
  if (!/^[a-z0-9]/.test(base)) base = "c" + base;
  let id = base, n = 2;
  while (taken.has(id)) id = `${base}-${n++}`;
  return id;
}

// The syntax has to be discoverable from the box itself. Nobody reads docs for a
// search field, so the field carries its own reference, with examples that are
// one click away from being run.

// Attachments on a ticket. The backend has had these since the the external sync work
// but nothing ever rendered them, so a review report attached to a ticket was
// invisible on the board.
//
// A markdown report renders INLINE through the same <Markdown> used everywhere
// else: the point of attaching a review is reading it here, not downloading it.

export { SettingsPage, SETTINGS_SECTIONS };
