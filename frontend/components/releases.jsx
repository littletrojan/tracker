// The Product lines page (URL /releases): a changelog keyed by product line +
// version. Each row is one
// release (its PK = product + version); expand it to see the tickets it carries,
// grouped by feature. Data comes from GET /api/releases (releases joined with
// their member tickets). Creating and editing a release happens in the dialogs
// below; product lines are workspace configuration and are edited on the
// settings page (LinesEditor, exported from here).
import { createContext, useContext, useEffect, useState } from "react";
import { Markdown, PlusIcon, CloseIcon, PriorityChip } from "../lib/ui";
import { lineRollup, lastChange, matrixActivity, KIND_CASES, missedSince, symptomOf, originOf } from "../lib/lines";
import { api } from "../lib/api";

const STAGE_META = {
  done:      { cls: "s-done",    label: "done" },
  review:    { cls: "s-review",  label: "review" },
  doing:     { cls: "s-doing",   label: "in progress" },
  todo:      { cls: "s-todo",    label: "to do" },
  migrate4x: { cls: "s-migrate", label: "migrate-4.x" },
};
const stageMeta = (s) => STAGE_META[s] || { cls: "s-todo", label: s };

// Fallback badge colors for product lines that didn't set one.
const PALETTE = ["#0284c7", "#7c3aed", "#16a34a", "#db2777", "#d97706", "#0891b2", "#c026d3"];

export function ReleasesPage({ workspace, products, releases, onOpenTicket,
  onCreateRelease, onPatchRelease, onDeleteRelease, onManageLines, flash, readOnly = false,
  openRelease = null, onOpenRelease = null, line = "all", onLine = null }) {
  // The line filter is LIFTED, so the address bar can carry it. It used to be
  // local state here, which is why clicking a line chip changed the page and
  // nothing else — this is the page named "Product lines", and it was the last
  // one whose view could not be sent to anyone.
  const setLine = onLine || (() => {});
  // A release opened from a URL starts expanded, and expanding one here tells the
  // page so the address bar matches what is on screen.
  const [open, setOpen] = useState(() => (openRelease ? { [openRelease]: true } : {}));
  useEffect(() => { if (openRelease) setOpen((o) => ({ ...o, [openRelease]: true })); }, [openRelease]);
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState(null);

  const colorFor = {};
  products.forEach((p, i) => { colorFor[p.id] = p.color || PALETTE[i % PALETTE.length]; });
  const labelFor = Object.fromEntries(products.map((p) => [p.id, p.label]));
  // Which lines ship NOTHING (store.KindCases): Customer Support Cases records
  // client reports, so its versions are periods, not builds. Absence means
  // software — see store.Product.Kind for why that direction is the safe one.
  const casesLine = {};
  products.forEach((p) => { if (p && p.kind === KIND_CASES) casesLine[p.id] = true; });

  const counts = {};
  releases.forEach((r) => { counts[r.product] = (counts[r.product] || 0) + 1; });

  // The feature pills group a release's tickets by feature — genuinely useful when a release spans
  // several features. But in a single-feature workspace every row shows the same pill, which is pure
  // noise: a column constant across all rows costs scanning attention and teaches people to ignore
  // that region. So only show the pills when more than one distinct feature actually appears.
  const distinctFeatures = new Set();
  releases.forEach((r) => (r.features || []).forEach((f) => distinctFeatures.add(f.slug)));
  const featurePillsAreInformative = distinctFeatures.size > 1;
  const shown = releases.filter((r) => line === "all" || r.product === line);

  // Which detail sections are open is a page-wide, per-viewer preference.
  const sectionPrefs = useSectionPrefs();

  const toggle = (key) => setOpen((o) => {
    const next = { ...o, [key]: !o[key] };
    if (onOpenRelease) onOpenRelease(next[key] ? key : null);
    return next;
  });

  return (
    <SectionPrefs.Provider value={sectionPrefs}>
    <div className="releases">
      <div className="rel-toolbar">
        <div className="filter">
          <button className="chip-line" aria-pressed={line === "all"} onClick={() => setLine("all")}>
            All lines <span className="n">{releases.length}</span>
          </button>
          {products.map((p) => (
            <button key={p.id} className="chip-line" aria-pressed={line === p.id} onClick={() => setLine(p.id)}>
              <span className="swatch" style={{ background: colorFor[p.id] }} />{p.label}
              <span className="n">{counts[p.id] || 0}</span>
            </button>
          ))}
        </div>
        <div className="spacer" />
        {!readOnly && <button className="btn btn-ghost btn-sm" onClick={onManageLines}>Manage lines</button>}
        {!readOnly && (
          <button className="btn btn-primary btn-sm" disabled={products.length === 0}
            onClick={() => setCreating(true)}><PlusIcon /> New release</button>
        )}
      </div>

      {products.length === 0 ? (
        <div className="rel-empty">
          No product lines yet.{!readOnly && <> <button className="linkbtn" onClick={onManageLines}>Add a product line</button> to start tracking releases.</>}
        </div>
      ) : shown.length === 0 ? (
        <div className="rel-empty">No releases for this line yet — create one with <b>New release</b>.</div>
      ) : (
        <div className="table-scroll">
          {/* One line selected = one answer to "what does this line support?".
              Under "All lines" there is no single answer, so the panel is absent
              rather than showing an arbitrary one — the roll-up answers the
              cross-line question instead, one row per line. */}
          {line === "all" ? (
            <LineRollup releases={releases} products={products} colorFor={colorFor}
              onPick={setLine} />
          ) : casesLine[line] ? null : (
            <>
              {/* A cases line claims nothing for clients, so the question this
                  panel answers does not exist for it. */}
              <LineSupport releases={shown} label={labelFor[line] || line} />
              {/* And neither does "what is a customer on an old version
                  missing" — a support month is not something anyone runs. */}
              <MissedSince releases={releases} product={line} label={labelFor[line] || line} />
            </>
          )}
          <div className="rel-table">
            <div className="rel-grid rel-thead">
              <div></div><div>Date</div><div>Release</div><div>Status</div><div>Features</div><div className="num">Tickets</div>
            </div>
            {shown.map((r) => {
              const key = `${r.product}@${r.version}`;
              const isOpen = !!open[key];
              const isCases = !!casesLine[r.product];
              const pct = r.total ? Math.round((r.done / r.total) * 100) : 0;
              const nRes = resolvedN(r);
              const pctRes = r.total ? Math.round((nRes / r.total) * 100) : 0;
              return (
                <div className={`rel-item ${isOpen ? "open" : ""}`} key={key}>
                  <button className="rel-row rel-grid" aria-expanded={isOpen} onClick={() => toggle(key)}>
                    <div className="disc-mark" aria-hidden="true" />
                    {/* The column was "—" on every planned release, which is
                        most of them. A date is a date whether or not the thing
                        has shipped; only a release with NO date recorded says
                        so, and it says it in a word. */}
                    <div className="date" title={r.date ? (r.status === "released" ? "released" : r.status === "retired" ? "retired on" : r.status === "closed" ? "closed on" : "planned for") : "no date recorded"}>
                      {r.date || <span className="rv-dim">no date</span>}
                    </div>
                    <div className="release-id">
                      <span className="line-badge" style={{ "--line": colorFor[r.product] || "#64748b" }}>
                        {labelFor[r.product] || r.product}
                      </span>
                      {/* `plain` keeps the version its own colour — it sits
                          beside a coloured line badge and would fight it —
                          and takes only the dotted underline. */}
                      <span className="version disc-label plain">{r.version}</span>
                    </div>
                    <div className="rel-status">
                      {r.status === "released" ? (
                        <span className="status released"><span className="ico" />released</span>
                      ) : r.status === "retired" ? (
                        <span className="status retired" title="Version number retired: reserved, never shipped, will not be reused"><span className="ico" />retired</span>
                      ) : r.status === "closed" ? (
                        <span className="status closed" title={isCases
                          ? "Period closed: every case in it is finished — handled, or dismissed by a decision. Nothing ships under a cases line"
                          : "Closed without delivery: every ticket was resolved by a decision (e.g. risk accepted), nothing was changed"}><span className="ico" />closed</span>
                      ) : (
                        <span className="status planned"><span className="ico" />planned</span>
                      )}
                      {/* Exception-only badges: the row stays quiet when a release is healthy, so a
                          warning actually means something. `pushed` is tri-state — only an EXPLICIT
                          false is a problem; null/undefined means nobody recorded it, which is a data
                          gap, not a failed push, and must not render as a warning. */}
                      {r.status === "released" && r.pushed === false && (
                        <span className="git-warn" title="Marked released but explicitly recorded as NOT pushed to the product repo">⚠ unpushed</span>
                      )}
                      {r.status === "released" && (r.pushed === null || r.pushed === undefined) && (
                        <span className="git-unknown" title="No push status recorded for this release — unverified, not necessarily a problem">— push unverified</span>
                      )}
                      {/* The tag is normally identical to the version, so showing it on every row is
                          noise. Surface only the anomalies: a released version nobody tagged, or a tag
                          that departs from the version (e.g. "v3.2.0.12"). */}
                      {r.status === "released" && !r.tag && (
                        <span className="git-warn" title="Marked released but no tag recorded in the product repo">⚠ untagged</span>
                      )}
                      {r.tag && r.tag !== r.version && (
                        <span className="git-warn" title={`Tag "${r.tag}" does not match version "${r.version}"`}>⚠ tag ≠ version</span>
                      )}
                    </div>
                    <div className="feat-summary">
                      {/* A release with a plan says where it is IN the plan without
                          being opened: "P1 correctness 0/5". It lives HERE, in the
                          column about what is in the release, and not in the 96px
                          Tickets column where it used to sit: capped at 190px in a
                          96px cell it hung past the last column and gave the whole
                          page a horizontal scrollbar — 1593px in a 1536px window.
                          Clipping it to 96px was not the answer either; at that
                          width "P1 correctness 0/5" reads "P1 c…" and says nothing.
                          A phase name is prose, so it needs the flexible column. (F17) */}
                      {r.phases?.length > 0 && (() => {
                        const cur = r.phases.find((ph) => !ph.unphased && ph.done + resolvedN(ph) < ph.total) || null;
                        return cur
                          ? <span className="phase-hint" title={`current phase: ${cur.name}`}>{cur.name} {cur.done}/{cur.total}</span>
                          : resolvedN(r) > 0
                            ? <span className="phase-hint" title="no ticket open; some or all were closed by decision, not delivered">plan resolved · {r.done} delivered</span>
                            : <span className="phase-hint ok" title="every phase complete">plan complete</span>;
                      })()}
                      {/* "no tickets assigned yet" is always worth saying — that IS information.
                          The pills themselves are only rendered when they distinguish rows. */}
                      {r.features.length === 0
                        ? <span className="feat-none">no tickets assigned yet</span>
                        : featurePillsAreInformative
                          ? r.features.map((f) => <span key={f.slug} className="feat-pill" title={f.name}>{f.name}</span>)
                          : null}
                    </div>
                    <div className="tcount">
                      {/* Done counts DELIVERED work only. Tickets closed by a
                          decision (a resolution column: risk accepted) are shown
                          beside it, never inside it — "7/7" for a release that
                          changed nothing read as shipped. */}
                      <span className="bar" title={nRes ? `${r.done} delivered · ${resolvedText(r)} · ${r.total - r.done - nRes} open, of ${r.total}` : undefined}>
                        <span className="frac">{r.done}/{r.total}</span>
                        {nRes > 0 && <span className="frac-res">{resolvedText(r)}</span>}
                        <span className="track">
                          <span className="fill" style={{ width: `${pct}%` }} />
                          {nRes > 0 && <span className="fill-res" style={{ width: `${pctRes}%` }} />}
                        </span>
                      </span>
                    </div>
                  </button>
                  {isOpen && (
                    <div className="rel-detail">
                      {/* WHAT BLOCKS DONE, at the top, before anything else.
                          It was a click per release and then a read per ticket;
                          the numbers are already on the rows, so this is the
                          same answer where the question is asked. */}
                      {r.features.length > 0 && (() => {
                        const b = blockers(r);
                        const clear = b.notDone.length === 0 && b.gated.length === 0 && b.blocking === 0
                          && b.outOfScope.length === 0 && b.unknown.length === 0;
                        return (
                          <div className={`rel-blockers ${clear ? "clear" : ""}`}>
                            {clear ? (b.resolved.length > 0
                              ? <span>nothing open — {r.done === 0 ? "nothing delivered: " : `${r.done} delivered, `}{resolvedText(r)} (closed by decision, not delivered)</span>
                              : <span>nothing blocks Done — every ticket is finished and no gate is in play</span>) : (
                              <>
                                <b>Blocks Done:</b>
                                {b.notDone.length > 0 && (
                                  <span title={b.notDone.map((t) => `#${t.id}`).join(", ")}>
                                    {b.notDone.length} ticket{b.notDone.length === 1 ? "" : "s"} not done
                                  </span>
                                )}
                                {b.gated.length > 0 && (
                                  <span className="bad" title={b.gated.map((t) => `#${t.id}`).join(", ")}>
                                    {b.gated.length} with a gate in play
                                  </span>
                                )}
                                {b.blocking > 0 && (
                                  <span className="bad">{b.blocking} open blocking finding{b.blocking === 1 ? "" : "s"}</span>
                                )}
                                {b.outOfScope.length > 0 && (
                                  <span className="bad">{b.outOfScope.length} phase reference{b.outOfScope.length === 1 ? "" : "s"} outside the scope</span>
                                )}
                                {b.unknown.length > 0 && (
                                  <span className="bad" title={b.unknown.map((t) => `#${t.id}`).join(", ")}>
                                    {b.unknown.length} ticket{b.unknown.length === 1 ? "" : "s"} whose findings could not be read
                                  </span>
                                )}
                              </>
                            )}
                          </div>
                        );
                      })()}
                      {r.features.length === 0 && (
                        <div className="detail-empty">Assign tickets to <code>{key}</code> from a ticket's Releases field.</div>
                      )}
                      {/* Every block in here is a Section: one heading style, one
                          rule, one rhythm. They were five different ad-hoc labels
                          in 10px grey, which is unreadable as a set — you cannot
                          tell where one block ends and the next begins. */}
                      {r.features.length > 0 && (
                        <Section title="Tickets" hint={ticketsHint(r)}>
                          {/* The release's own PLAN wins when it records one.
                              Grouping by feature answers "where does this work
                              live"; a plan answers "what do we do first", which
                              is the question someone opening a planned release
                              actually has. Without a plan, nothing changes. */}
                          {r.phases?.length > 0
                            ? r.phases.map((ph, i) => (
                                /* Keyed by position, not name: the store rejects
                                   duplicate names, but the file is hand-edited
                                   and read without that check, and two groups
                                   with one React key drop a phase silently. */
                                <PhaseGroup key={`${i}-${ph.name}`} phase={ph} onOpenTicket={onOpenTicket} />
                              ))
                            : r.features.map((f) => (
                                <div className="feat-group" key={f.slug}>
                                  <div className="feat-head">
                                    <span className="name">{f.name}</span>
                                    <span className="k">feature</span>
                                  </div>
                                  <div className="rel-tickets">
                                    {f.tickets.map((t) => (
                                      <TicketRow key={t.id} t={t} onOpenTicket={onOpenTicket} />
                                    ))}
                                  </div>
                                </div>
                              ))}
                        </Section>
                      )}
                      {/* A cases line ships nothing, so all three of these ask
                          questions it cannot answer: there is no product-repo
                          commit, no component versions and no support matrix for
                          a month of client reports.

                          They are OMITTED, not rendered empty. "not recorded"
                          invites someone to fill it in, and "Support matrix" is
                          deliberately start-open (SECTION_DEFAULTS) precisely so
                          that a gap reads as a prompt — which on this line is a
                          prompt for work nobody can ever do. A field that does
                          not APPLY is a different statement from one nobody has
                          filled in yet.

                          Tickets and Notes stay: a case bucket has both. */}
                      {!isCases && (
                        <>
                        <Section title="Git">
                          <div className="chip-row">
                            {r.tag && <span className="git-chip">tag {r.tag}</span>}
                            {r.commit && <span className="git-chip mono">{r.commit.slice(0, 12)}</span>}
                            {r.mergedTo && <span className="git-chip">merged → {r.mergedTo}</span>}
                            {r.pushed === true && <span className="git-chip ok">pushed ✓</span>}
                            {r.pushed === false && <span className="git-chip warn">not pushed</span>}
                            {(r.pushed === null || r.pushed === undefined) && <span className="git-chip">push unverified</span>}
                            {!r.tag && !r.commit && !r.mergedTo && (r.pushed === null || r.pushed === undefined) && <span className="feat-none">no git info recorded</span>}
                          </div>
                        </Section>
                        {/* Which git version of each repo shipped. The Git block above names only the
                            PRODUCT repo; a release is assembled from several whose tags are
                            independent — 3.3.0.1 exists in both the agent and the sensor repo at
                            different commits. The commit is recorded next to the version because a
                            tag can be moved while a hash cannot. */}
                        <Section title="Components" hint={Array.isArray(r.components) && r.components.length
                            ? { text: String(r.components.length) } : null}>
                          <div className="chip-row">
                            {Array.isArray(r.components) && r.components.length > 0
                              ? r.components.map((c) => (
                                  <span key={c.name} className="git-chip"
                                        title={`${c.name}${c.version ? " " + c.version : ""}${c.commit ? " @ " + c.commit : ""}`}>
                                    {c.name}{c.version ? ` ${c.version}` : ""}
                                    {c.commit && <span className="c-sha">{c.commit}</span>}
                                  </span>
                                ))
                              : <span className="feat-none">no component versions recorded</span>}
                          </div>
                        </Section>
                        {/* What this release CLAIMS to support, and what was actually
                            verified. A claim nobody tested must not look like one
                            that was tested — see SupportMatrixView. */}
                        <Section title="Support matrix" hint={supportHint(r.support)}>
                          <SupportMatrixView support={r.support} version={r.version} />
                        </Section>
                        </>
                      )}
                      {/* Release notes are a DOCUMENT — headings, tables, scope
                          lists — so they render as block markdown. They used to
                          use the inline variant, which is for one-line comments:
                          it sets display:inline on the body and its paragraphs,
                          so every section ran together into one grey wall. */}
                      {r.notes && (
                        <Section title="Notes">
                          <div className="rel-notes"><Markdown>{r.notes}</Markdown></div>
                        </Section>
                      )}
                      {/* WHEN THIS RECORD WAS LAST CHANGED (F20), for EVERY kind
                          of line. It lived inside the Git section until F21-01
                          hid that section on a cases line and took this with it —
                          but it was never a git fact. A support month is edited
                          by hand like any other record, and "when did someone
                          last touch this" is exactly the question F20 exists to
                          answer, so it must not depend on the line shipping
                          software.

                          Outside every Section on purpose: sections collapse,
                          and this is one line that should not be behind a caret.
                          It is here rather than in the collapsed row because
                          that row's grid is fixed-width — F17-01 exists because
                          a cell that grows scrolls the whole page sideways. */}
                      <div className="chip-row rel-changed">
                        <ChangedOn change={lastChange(r)} verb="record updated"
                          absent={<span className="feat-none">no record of when this was last changed</span>} />
                      </div>
                      <div className="rel-detail-actions">
                        {!readOnly && <button className="btn btn-ghost btn-sm" onClick={() => setEditing(r)}>Edit release</button>}
                      </div>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}

      {creating && (
        <NewReleaseDialog products={products} onClose={() => setCreating(false)}
          onCreate={async (payload) => { const ok = await onCreateRelease(payload); if (ok) setCreating(false); }} />
      )}
      {editing && (
        <EditReleaseDialog release={editing} onClose={() => setEditing(null)}
          onPatch={async (patch) => { const ok = await onPatchRelease(editing.product, editing.version, patch); if (ok) setEditing(null); }}
          onDelete={async () => { const ok = await onDeleteRelease(editing.product, editing.version); if (ok) setEditing(null); }} />
      )}
    </div>
    </SectionPrefs.Provider>
  );
}

// ticketsHint keeps the shape of the release legible while the block is shut.
// A phased release says how many phases, because that is the thing worth
// knowing before opening it.
// resolvedN sums a release's (or phase's) tickets closed by a resolution
// column. They are in total and NOT in done; absent = none.
function resolvedN(x) {
  return Object.values(x?.resolved || {}).reduce((a, b) => a + b, 0);
}

function resolvedText(x) {
  return Object.entries(x?.resolved || {})
    .map(([k, n]) => `${n} ${k.replace(/-/g, " ")}`)
    .join(" · ");
}

function ticketsHint(r) {
  const n = r.phases?.length || 0;
  if (!n) return { text: String(r.total) };
  const un = r.phases.filter((p) => p.unphased).length;
  const planned = n - un;
  return {
    text: `${planned} phase${planned === 1 ? "" : "s"} · ${r.done}/${r.total}`,
    tone: un ? "warn" : "",
  };
}

// PhaseGroup is one step of the plan: its name, its progress, and its tickets
// IN THE ORDER THE PLAN GIVES THEM — deliberately not re-sorted by severity,
// which would discard the only thing the field records. #170 is `high` and
// sits last on purpose.
function PhaseGroup({ phase, onOpenTicket }) {
  const stray = phase.tickets.filter((t) => t.scope).length;
  return (
    <div className={`feat-group ${phase.unphased ? "unphased" : ""}`}>
      <div className="feat-head">
        <span className="name">{phase.name}</span>
        {/* "unphased" is NOT a phase anybody wrote. It is how an in-scope
            ticket the plan forgot stays visible — the moment a release gains a
            plan, anything missing from it must get MORE visible, not vanish. */}
        <span className="k">{phase.unphased ? "not in the plan" : "phase"}</span>
        <span className={`ph-count ${phase.done === phase.total ? "ok" : ""}`}>
          {phase.done}/{phase.total}
        </span>
        {resolvedN(phase) > 0 && (
          <span className="ph-count res" title="Closed by a decision, not delivered">{resolvedText(phase)}</span>
        )}
        {stray > 0 && (
          <span className="ph-count bad" title="Listed by the plan but not in this release's scope">
            {stray} not in scope
          </span>
        )}
      </div>
      <div className="rel-tickets">
        {phase.tickets.map((t) => (
          <TicketRow key={t.id} t={t} onOpenTicket={onOpenTicket} />
        ))}
      </div>
    </div>
  );
}

// OriginChip renders nothing at all when a ticket records no origin. A
// placeholder would be worse than silence here: every product ticket on the
// board lacks one legitimately, and on a support case an empty slot is a real
// gap somebody has to close, not a value.
function OriginChip({ origin }) {
  if (!origin) return null;
  const cls = origin.others.length ? "o-conflict" : `o-${origin.key}`;
  return (
    <span className={`origin ${cls}`} title={origin.title}>
      {origin.label}
      {origin.others.length > 0 && <span className="o-more"> +{origin.others.length}</span>}
    </span>
  );
}

// TicketRow is one ticket line, shared by both groupings so priority cannot
// appear in one and not the other.
function TicketRow({ t, onOpenTicket }) {
  // A phase names a bare id, and a bare id is ambiguous across a workspace
  // (five features here each hold a #01), so the server resolves one only
  // against the release's own scope. A flagged row therefore has no feature to
  // open and no title to show — saying so is the honest answer; guessing which
  // #01 was meant is the one thing worse.
  if (t.scope) {
    const ambiguous = t.scope === "ambiguous";
    return (
      <div className="rel-ticket out-of-scope">
        <span className="tid">#{t.id}</span>
        <span className="ttitle warn">
          {ambiguous
            ? <>more than one ticket in this release answers to <code>#{t.id}</code> — name the feature, or renumber</>
            : <>listed by the plan, but <code>releases:</code> on #{t.id} does not include this release</>}
        </span>
        <span className="stage s-warn">{ambiguous ? "ambiguous" : "not in scope"}</span>
      </div>
    );
  }
  return (
    <div className="rel-ticket">
      <button className="tid linkbtn" onClick={() => onOpenTicket(t.feature, t.id)}>#{t.id}</button>
      {/* WHERE IT CAME FROM, next to the id rather than out at the right edge
          with the state chips. Origin is a property of the ticket, not of its
          progress, and keeping it in a fixed column immediately after the id
          lets a month of cases be scanned down rather than read across.
          Outline, not fill: this board's palette already spends warm on
          severity and cool on whose-move, so a third filled hue here would
          make a coloured thing mean a third thing. The WORD carries it. */}
      <OriginChip origin={originOf(t.tags)} />
      <span className="ttitle">{t.title}</span>
      {t.also?.map((a) => <span key={a} className="xref" title="Same ticket in another line">↩ {a}</span>)}
      <PriorityChip value={t.priority} />
      {/* What stands between this ticket and done, where the question is
          asked: the gate, and the findings nobody has dealt with. */}
      {(t.gates || []).filter((g) => g.state === "fail" || g.state === "pending").map((g) => (
        <span key={g.name} className={`rel-gate g-${g.state}`} title={`${g.name}: ${g.state}`}>
          {g.name} {g.state}
        </span>
      ))}
      {!t.findingsUnknown && t.blockingOpen > 0 && (
        <span className="rel-find bad" title="open findings that can fail the code-review gate">
          {t.blockingOpen} blocking
        </span>
      )}
      {t.findingsUnknown && (
        <span className="rel-find bad" title="this ticket's findings file could not be read — the counts are unknown, not zero">
          findings unreadable
        </span>
      )}
      {!t.findingsUnknown && t.blockingOpen === 0 && t.openFindings > 0 && (
        <span className="rel-find" title="open review findings, none of them blocking">
          {t.openFindings} open
        </span>
      )}
      <span className={`stage ${stageMeta(t.stage).cls}`}>{stageMeta(t.stage).label}</span>
    </div>
  );
}

// What stands between a release and Done, counted once from its own rows.
// "Is this release ready" was a click per release and then a read per ticket;
// this is the same answer at the top of the page.
function blockers(r) {
  const rows = (r.features || []).flatMap((f) => f.tickets || []);
  // A ticket closed by a decision (risk accepted) is not open work, and not done
  // either: it is listed apart, never as "not done" and never as finished.
  const notDone = rows.filter((t) => !t.scope && !t.resolution && t.stage !== "done" && !/^(released|shipped)$/.test(t.stage));
  const resolved = rows.filter((t) => !t.scope && t.resolution);
  const gated = rows.filter((t) => (t.gates || []).some((g) => g.state === "fail" || g.state === "pending"));
  const blocking = rows.reduce((n, t) => n + (t.blockingOpen || 0), 0);
  const outOfScope = rows.filter((t) => t.scope);
  // A ticket whose findings could not be read is not a ticket with none.
  const unknown = rows.filter((t) => t.findingsUnknown);
  return { notDone, gated, blocking, outOfScope, unknown, resolved };
}

// Section is the one heading style inside a release's detail — an uppercase
// label and a rule that runs to the edge. Everything in there is a Section, so
// the blocks read as a list of named parts rather than five differently-styled
// grey captions you have to hunt for, and collapsing is one change here rather
// than five.
//
// WHICH SECTIONS START OPEN. Git and Components are usually a single line of
// chips, and the notes are by far the longest thing on the page, so they start
// collapsed. Support matrix does NOT: a gap in the record only works as a
// warning if someone sees it without asking for it, and behind a caret "not
// verified" is not quiet, it is invisible.
const SECTION_DEFAULTS = {
  Tickets: true,
  Git: false,
  Components: false,
  "Support matrix": true,
  Notes: false,
};
const SECTION_KEY = "tracker-rel-sections";

// Which sections you keep open is a per-VIEWER display choice, not board data —
// the same reasoning that puts the theme in localStorage. It is shared across
// every release on the page on purpose: collapsing Notes once should mean
// "I don't want to read notes right now", not "…on this one release".
const SectionPrefs = createContext(null);

function readSectionPrefs() {
  if (typeof window === "undefined") return {};
  try {
    const raw = JSON.parse(localStorage.getItem(SECTION_KEY));
    if (!raw || typeof raw !== "object") return {};
    // Only known names, only booleans: a hand-edited or stale entry must not be
    // able to hide a section that no longer exists, or crash the page.
    return Object.fromEntries(Object.entries(raw)
      .filter(([k, v]) => k in SECTION_DEFAULTS && typeof v === "boolean"));
  } catch {
    return {}; // private window, or nothing stored yet
  }
}

function useSectionPrefs() {
  const [open, setOpen] = useState(SECTION_DEFAULTS);
  // Read AFTER mount, not in the initializer: this page is statically
  // prerendered, so an initializer touching localStorage runs where there is no
  // window and would mismatch the server-rendered markup.
  useEffect(() => { setOpen((o) => ({ ...o, ...readSectionPrefs() })); }, []);
  const toggle = (title) => setOpen((o) => {
    const next = { ...o, [title]: !o[title] };
    try { localStorage.setItem(SECTION_KEY, JSON.stringify(next)); } catch { /* ignore */ }
    return next;
  });
  return { open, toggle };
}

function Section({ title, hint = null, children }) {
  const prefs = useContext(SectionPrefs);
  const open = prefs ? prefs.open[title] !== false : true;
  return (
    <section className={`rel-section ${open ? "open" : "shut"}`}>
      <button className="rel-section-head disc" aria-expanded={open}
              onClick={() => prefs && prefs.toggle(title)}>
        {/* No glyph in the markup: the marker's direction is derived from
            aria-expanded in CSS, so there is no second copy of "is it open"
            to fall out of step with this one. */}
        <span className="disc-mark" aria-hidden="true" />
        <span className="t disc-label">{title}</span>
        {/* The hint is what makes collapsing safe to offer: a shut section still
            says how much is in it, and the support matrix still says how much of
            it nobody verified. */}
        {hint && <span className={`hint ${hint.tone || ""}`}>{hint.text}</span>}
      </button>
      {open && children}
    </section>
  );
}

// supportHint keeps the warning at heading level when the matrix is collapsed.
// Counting only the states that are NOT verified: "5 rows" tells you nothing you
// need, "2 not verified" is the whole point of the block.
function supportHint(support) {
  if (!support || !support.recorded) return { text: "none recorded" };
  const n = (st) => support.rows.filter((r) => r.state === st).length;
  const broken = n("broken"), carried = n("carried"), claimed = n("claimed");
  if (broken) return { text: `${broken} broken`, tone: "bad" };
  if (carried) return { text: `${carried} carried over`, tone: "warn" };
  if (claimed) return { text: `${claimed} not verified`, tone: "dim" };
  return { text: `${support.rows.length} verified`, tone: "ok" };
}

// ---------------------------------------------------------------- support matrix

// The four states a claim can be in. THE WHOLE POINT is that these do not look
// alike: a claim nobody tested must be visibly different from one that was
// tested, and "carried over" — verified only on an OLDER version — has to read
// as a warning rather than as a pass. The state itself is computed by the
// server; this map only decides how it looks.
const SUPPORT_STATE = {
  verified: { cls: "sv-verified", label: "verified", hint: "Checked on this release" },
  carried:  { cls: "sv-carried",  label: "carried over", hint: "Checked only on an earlier release — re-run to confirm it still holds" },
  claimed:  { cls: "sv-claimed",  label: "not verified", hint: "Claimed, but nobody has tested it" },
  broken:   { cls: "sv-broken",   label: "known broken", hint: "A check found this claim does not hold" },
};
const supportState = (s) => SUPPORT_STATE[s] || SUPPORT_STATE.claimed;

// In the server's dimension order. An unlabelled dimension still renders, as
// its raw key — a row nobody taught this map about must not vanish from a page
// ops read.
const DIM_LABEL = {
  arch: "CPU architecture", cpu: "CPU instruction set",
  kernel: "Kernel", "kernel-config": "Kernel build options", systemd: "systemd", glibc: "glibc / GLIBCXX",
  toolchain: "Build toolchain", distro: "Distributions",
};

// SupportMatrixView renders one release's matrix: what it claims, and per claim
// what was actually verified.
//
// Nothing here computes a state. The server sends it, because the read-only
// mirror serves the same JSON and two implementations of "is this stale" would
// drift apart.
function SupportMatrixView({ support, version }) {
  if (!support || !support.recorded) {
    return (
      <div className="support-empty">
        {/* A gap in the record is NOT a claim about the product. Same reasoning as
            the unrecorded push status: unknown must never be styled as bad. */}
        <span className="feat-none">no support matrix recorded</span>
        {support?.problem && <span className="support-problem">{support.problem}</span>}
      </div>
    );
  }
  return (
    <div className="support-rows">
      {support.problem && <div className="support-problem">{support.problem}</div>}
      {support.rows.map((row, i) => {
        const st = supportState(row.state);
        return (
          <div className={`support-row ${st.cls}`} key={`${row.dimension}-${i}`}>
            <div className="support-head">
              <span className="dim">{DIM_LABEL[row.dimension] || row.dimension}</span>
              <span className={`sv ${st.cls}`} title={st.hint}>{st.label}</span>
              {row.state === "carried" && row.carriedFrom?.length > 0 && (
                <span className="sv-from" title="The evidence below was produced against this version, not this one">
                  from {row.carriedFrom.join(", ")}
                </span>
              )}
            </div>
            <div className="support-claim">{row.claim}</div>
            {row.note && <div className="support-note">{row.note}</div>}
            {row.verified?.length > 0 ? (
              <ul className="support-checks">
                {row.verified.map((v, j) => (
                  <li key={j} className={v.result === "broken" ? "broken" : ""}>
                    <span className="d">{v.date}</span>
                    {v.path && v.path !== "n/a" && <span className="p">{v.path}</span>}
                    {v.target && <span className="t">{v.target}</span>}
                    {v.result === "broken" && <span className="b">broken</span>}
                    {v.fromVersion && v.fromVersion !== version && (
                      <span className="f" title="Run against this version, carried forward">on {v.fromVersion}</span>
                    )}
                    {/* Evidence is rendered as plain text on purpose: it is a
                        ticket number or a results path, and inventing a link
                        from it would send people somewhere that may not exist. */}
                    {(v.evidence || v.ticket) && (
                      <span className="e">{[v.ticket, v.evidence].filter(Boolean).join(" · ")}</span>
                    )}
                  </li>
                ))}
              </ul>
            ) : (
              <div className="support-unchecked">no verification recorded</div>
            )}
          </div>
        );
      })}
    </div>
  );
}

// ChangedOn renders "when was this last worked on" from the two facts the API
// sends, and never lets them look alike.
//
// A RECORDED date was written into the file by whoever changed it: durable,
// diffable, it survives a restore. An MTIME is a property of the file — a hand
// `cp -r` restore resets every one of them to the restore date. The second is
// worth showing, because 28 live release records predate the `updated:` field
// and would otherwise be blank exactly where the answer is needed; it is not
// worth showing as though someone had recorded it.
//
// So the recorded date reads plainly and the file date says `file changed`, in
// muted type, with the caveat in its tooltip.
function ChangedOn({ change, verb = "updated", absent = null }) {
  if (!change) return absent;
  if (change.source === "recorded") {
    return <span className="chg" title="Recorded in the file when it was last written">{verb} {change.date}</span>;
  }
  return (
    <span className="chg chg-file"
      title="No date is recorded in this file, so this is the file's own timestamp — a restore or a copy would reset it">
      file changed {change.date}
    </span>
  );
}

// LineRollup answers "which product line have I not revisited yet" without a
// click per line, which is what the per-line panel below requires.
//
// It keeps two things apart, because on the real board they disagree: what a
// line SUPPORTS is its latest released version's matrix, while what was last
// TOUCHED may be a plan. sensor-3.x is the live example — nothing is claimed on
// its released 3.3.0.2, and the matrix being worked on sits on 3.3.0.3, planned.
// Reporting only the first would call that line untouched the day after it was
// edited. The version and its status always travel with the date, so naming a
// plan can never read as a shipment.
//
// No verdict is rendered. Whether a date is too old depends on the limitation
// being chased, which the board does not know.
function LineRollup({ releases, products, colorFor, onPick }) {
  const rows = lineRollup(releases, products);
  if (rows.length === 0) return null;
  return (
    <div className="line-rollup">
      <div className="lr-head">
        <h4 className="rel-section-head">Summary by line</h4>
        <span className="lr-hint">what each line claims for clients, and when its matrix was last written</span>
      </div>
      <div className="lr-grid lr-thead">
        <div>Line</div><div>Latest released</div><div>Support</div><div>Matrix last written</div>
      </div>
      {rows.map((row) => {
        // A cases line gets a row that STATES its non-applicability across the
        // three data columns. Dropping the row would make a line that exists in
        // products.json vanish from the summary of every line, where it
        // could not be told from one that was deleted — absence reading as a
        // value, which is the exact failure this feature exists to remove.
        if (row.kind === KIND_CASES) {
          return (
            <button key={row.id} className="lr-grid lr-row" onClick={() => onPick(row.id)}
              title={`Show ${row.label}`}>
              <div className="lr-line">
                <span className="line-badge" style={{ "--line": colorFor[row.id] || "#64748b" }}>{row.label}</span>
              </div>
              <div className="lr-na feat-none">ships nothing — client cases, no support matrix</div>
            </button>
          );
        }
        // "empty" is a recorded file that claims nothing — not a verdict, so it
        // never gets a state chip. Rendering it through supportState would fall
        // back to "not verified", which reads as a claim nobody tested rather
        // than as no claims at all.
        const st = row.support && row.support.state !== "empty"
          ? supportState(row.support.state) : null;
        return (
          <button key={row.id} className="lr-grid lr-row" onClick={() => onPick(row.id)}
            title={`Show ${row.label}`}>
            <div className="lr-line">
              <span className="line-badge" style={{ "--line": colorFor[row.id] || "#64748b" }}>{row.label}</span>
            </div>
            <div className="lr-ver">
              {row.released ? (
                <>
                  <span className="v">{row.released.version}</span>
                  {row.released.date && <span className="rv-dim"> {row.released.date}</span>}
                </>
              ) : (
                /* Absence, stated. A line with only plans claims nothing for
                   clients yet, which is different from claiming nothing. */
                <span className="feat-none">{row.versions ? "nothing released yet" : "no releases"}</span>
              )}
            </div>
            <div className="lr-sup">
              {st
                ? <span className={`sv ${st.cls}`} title={st.hint}>{st.label}</span>
                : <span className="feat-none">
                    {row.support ? "recorded, no claims" : "none recorded"}
                  </span>}
            </div>
            <div className="lr-chg">
              <ChangedOn change={row.activity}
                absent={<span className="feat-none">no matrix on any version</span>} />
              {/* The version the date belongs to, and what that version IS.
                  Without the status, "2026-11-17 on 3.3.0.3" would read as
                  work on something that shipped. */}
              {row.activity && (
                <span className="lr-on">
                  on {row.activity.version}
                  {row.activity.status !== "released" && <span className="rv-dim"> ({row.activity.status})</span>}
                </span>
              )}
            </div>
          </button>
        );
      })}
    </div>
  );
}

// LineSupport answers "what does this product line support?" with the matrix of
// its latest RELEASED version, and says which version that is.
//
// Released, never planned: a plan's matrix is aspirational, and presenting it as
// the line's support is precisely the lie this feature exists to stop. The
// releases list arrives newest-first with plans above shipped versions, so the
// first released entry is the latest one.
function LineSupport({ releases, label }) {
  const latest = releases.find((r) => r.status === "released");
  // Work done on a version that has NOT shipped. It is not this line's support
  // and is never presented as such — but without it the panel reads "matrix
  // never written" for a line whose matrix was edited yesterday, which is the
  // false signal this whole feature exists to remove. Named with its version
  // and status so it cannot be mistaken for a claim about clients.
  const activity = matrixActivity(releases);
  const elsewhere = activity && (!latest || activity.version !== latest.version) ? activity : null;
  // Said the same way in both branches, so a line with no released version
  // still shows that work has happened on it.
  const elsewhereNote = elsewhere && (
    <div className="ls-elsewhere">
      <ChangedOn change={elsewhere} verb="a matrix was updated" />
      <span className="ls-on"> on {elsewhere.version} ({elsewhere.status}) — not what this line claims for clients</span>
    </div>
  );
  if (!latest) {
    return (
      <div className="line-support">
        <div className="ls-head"><h4 className="rel-section-head">Support</h4>
          <span className="ls-none">{label} has no released version yet — nothing is claimed for clients</span></div>
        {elsewhereNote}
      </div>
    );
  }
  return (
    <div className="line-support">
      <div className="ls-head">
        <h4 className="rel-section-head">Support</h4>
        <span className="ls-ver">as of <b>{latest.version}</b></span>
        <span className="ls-date">released {latest.date || "date unrecorded"}</span>
        {/* When the MATRIX was last written, which is not when the version
            shipped. A matrix revisited months after release is the normal case
            — that is what this panel is read for. */}
        <span className="ls-date">
          <ChangedOn change={lastChange(latest.support)} verb="matrix updated"
            absent={<span className="feat-none">matrix never written</span>} />
        </span>
      </div>
      {elsewhereNote}
      <SupportMatrixView support={latest.support} version={latest.version} />
    </div>
  );
}

function NewReleaseDialog({ products, onClose, onCreate }) {
  const [product, setProduct] = useState(products[0]?.id || "");
  const [version, setVersion] = useState("");
  const [status, setStatus] = useState("planned");
  const [date, setDate] = useState("");
  const [notes, setNotes] = useState("");
  const [commit, setCommit] = useState("");
  const [tag, setTag] = useState("");
  const [mergedTo, setMergedTo] = useState("");
  const [pushed, setPushed] = useState(false);
  const submit = () => {
    if (version.trim()) onCreate({ product, version: version.trim(), status, date, notes, commit, tag, mergedTo, pushed });
  };
  return (
    <div className="modal" onClick={onClose}>
      <div className="dialog" onClick={(e) => e.stopPropagation()}>
        <h2>New release</h2>
        <p className="dialog-hint">A release is keyed by <b>product line + version</b> — that pair must be unique.</p>
        <div className="field-row">
          <div className="field">
            <label>Product line</label>
            <select value={product} onChange={(e) => setProduct(e.target.value)}>
              {products.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
            </select>
          </div>
          <div className="field">
            <label>Version</label>
            <input autoFocus value={version} placeholder="e.g. 3.2.0.5"
              onChange={(e) => setVersion(e.target.value)}
              onKeyDown={(e) => { if (e.key === "Enter") submit(); }} />
          </div>
        </div>
        <div className="field-row">
          <div className="field">
            <label>Status</label>
            <select value={status} onChange={(e) => setStatus(e.target.value)}>
              <option value="planned">planned</option>
              <option value="released">released</option>
              <option value="retired">retired</option>
            </select>
          </div>
          <div className="field">
            <label>{status === "released" ? "Ship date" : "Target date"}</label>
            <input type="date" value={date} onChange={(e) => setDate(e.target.value)} />
          </div>
        </div>
        <div className="field">
          <label>Notes</label>
          <textarea className="body-edit" style={{ minHeight: 70 }} value={notes}
            onChange={(e) => setNotes(e.target.value)} placeholder="What this version delivers…" />
        </div>
        <GitFields commit={commit} setCommit={setCommit} tag={tag} setTag={setTag}
          mergedTo={mergedTo} setMergedTo={setMergedTo} pushed={pushed} setPushed={setPushed} />
        <div className="dialog-actions">
          <button className="btn btn-ghost" onClick={onClose}>Cancel</button>
          <button className="btn btn-primary" disabled={!product || !version.trim()} onClick={submit}>Create release</button>
        </div>
      </div>
    </div>
  );
}

function EditReleaseDialog({ release, onClose, onPatch, onDelete }) {
  const [status, setStatus] = useState(release.status);
  const [date, setDate] = useState(release.date || "");
  const [notes, setNotes] = useState(release.notes || "");
  const [commit, setCommit] = useState(release.commit || "");
  const [tag, setTag] = useState(release.tag || "");
  const [mergedTo, setMergedTo] = useState(release.mergedTo || "");
  const [pushed, setPushed] = useState(!!release.pushed);
  const [confirmDel, setConfirmDel] = useState(false);
  const save = () => onPatch({
    statusPatch: status, datePatch: date, notesPatch: notes,
    commitPatch: commit, tagPatch: tag, mergedToPatch: mergedTo, pushedPatch: pushed,
  });
  return (
    <div className="modal" onClick={onClose}>
      <div className="dialog" onClick={(e) => e.stopPropagation()}>
        <h2>Edit release</h2>
        <p className="dialog-hint"><b>{release.product} {release.version}</b> — the product line and version (the key) are fixed.</p>
        <div className="field-row">
          <div className="field">
            <label>Status</label>
            <select value={status} onChange={(e) => setStatus(e.target.value)}>
              <option value="planned">planned</option>
              <option value="released">released</option>
              <option value="retired">retired</option>
              <option value="closed" title="Every ticket resolved by a decision, none delivered (the server checks)">closed (nothing delivered)</option>
            </select>
          </div>
          <div className="field">
            <label>{status === "released" ? "Ship date" : "Target date"}</label>
            <input type="date" value={date} onChange={(e) => setDate(e.target.value)} />
          </div>
        </div>
        <div className="field">
          <label>Notes</label>
          <textarea className="body-edit" style={{ minHeight: 70 }} value={notes} onChange={(e) => setNotes(e.target.value)} />
        </div>
        <GitFields commit={commit} setCommit={setCommit} tag={tag} setTag={setTag}
          mergedTo={mergedTo} setMergedTo={setMergedTo} pushed={pushed} setPushed={setPushed} />
        <div className="dialog-actions" style={{ justifyContent: "space-between" }}>
          {confirmDel ? (
            <button className="btn btn-danger" onClick={onDelete}>Really delete?</button>
          ) : (
            <button className="btn btn-ghost" onClick={() => setConfirmDel(true)}>Delete release</button>
          )}
          <div style={{ display: "flex", gap: 10 }}>
            <button className="btn btn-ghost" onClick={onClose}>Cancel</button>
            <button className="btn btn-primary" onClick={save}>Save</button>
          </div>
        </div>
      </div>
    </div>
  );
}

// GitFields is the manual git record shared by the new/edit release dialogs — it
// describes where this version lives in the PRODUCT's own repo, not the tracker's.
function GitFields({ commit, setCommit, tag, setTag, mergedTo, setMergedTo, pushed, setPushed }) {
  return (
    <fieldset className="git-fields">
      <legend>Git (product repo — optional)</legend>
      <div className="field-row">
        <div className="field">
          <label>Tag</label>
          <input value={tag} placeholder="e.g. 3.2.0.5" onChange={(e) => setTag(e.target.value)} />
        </div>
        <div className="field">
          <label>Commit</label>
          <input value={commit} placeholder="short hash" onChange={(e) => setCommit(e.target.value)} />
        </div>
      </div>
      <div className="field-row">
        <div className="field">
          <label>Merged to</label>
          <input value={mergedTo} placeholder="e.g. release / main" onChange={(e) => setMergedTo(e.target.value)} />
        </div>
        <div className="field git-pushed">
          <label>Pushed to remote</label>
          <label className="switch"><input type="checkbox" checked={pushed} onChange={(e) => setPushed(e.target.checked)} /> pushed</label>
        </div>
      </div>
    </fieldset>
  );
}

function slugifyLine(label, taken) {
  let base = (label || "").toLowerCase().replace(/[^a-z0-9._-]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 40);
  if (!base) base = "line";
  if (!/^[a-z0-9]/.test(base)) base = "x" + base;
  let id = base, n = 2;
  while (taken.has(id)) id = `${base}-${n++}`;
  return id;
}

// LinesEditor is a settings PANEL, not a dialog: product lines are workspace
// configuration and are edited on the settings page alongside columns and tags.
// It keeps its own draft and only pushes on Save, so a half-typed line never
// reaches the server; the draft re-seeds whenever the saved list changes.
export function LinesEditor({ products, onSave }) {
  const seed = () => products.map((p, i) => ({ ...p, color: p.color || PALETTE[i % PALETTE.length] }));
  const baseline = JSON.stringify(seed());
  const [rows, setRows] = useState(seed);
  const [err, setErr] = useState("");
  useEffect(() => { setRows(seed()); setErr(""); }, [baseline]);
  const dirty = JSON.stringify(rows) !== baseline;

  const setField = (i, k, v) => setRows((rs) => rs.map((r, j) => (j === i ? { ...r, [k]: v } : r)));
  const remove = (i) => setRows((rs) => rs.filter((_, j) => j !== i));
  const add = () => setRows((rs) => [...rs, { id: "", label: "", color: PALETTE[rs.length % PALETTE.length] }]);
  const save = () => {
    if (rows.some((r) => !r.label.trim())) { setErr("Every product line needs a name."); return; }
    const taken = new Set(rows.filter((r) => r.id).map((r) => r.id));
    // PRESERVE THE REST OF THE ROW. This panel edits a line's name and colour,
    // but SetProducts replaces the WHOLE list, so any field not echoed back is
    // deleted from products.json. Rebuilding each row from scratch silently
    // erased `tags` — which ticketInLine (lib/ui.jsx) uses to decide which
    // tickets belong to a line — and would erase `kind` the same way, quietly
    // turning a cases line back into a software one.
    const out = rows.map((r) => ({
      ...r,
      id: r.id || slugifyLine(r.label, taken),
      label: r.label.trim(),
      color: r.color,
    }));
    setErr("");
    onSave(out);
  };

  return (
    <div className="cfg">
      <div className="col-editor">
        {rows.map((r, i) => (
          <div className="col-row" key={r.id || `new-${i}`}>
            <input type="color" className="color-dot" value={r.color || "#64748b"}
              onChange={(e) => setField(i, "color", e.target.value)} aria-label="Line color" />
            <input value={r.label} placeholder="Product line name" onChange={(e) => setField(i, "label", e.target.value)} />
            <button className="btn btn-ghost btn-sm" onClick={() => remove(i)} aria-label="Remove line">✕</button>
          </div>
        ))}
        {rows.length === 0 && <div className="empty">no product lines yet</div>}
      </div>
      <div className="cfg-add">
        <button className="btn btn-sm" onClick={add}><PlusIcon /> Add product line</button>
      </div>
      {err && <div className="error-bar">{err}</div>}
      <div className="cfg-actions">
        {dirty && <span className="cfg-dirty">unsaved changes</span>}
        <button className="btn btn-ghost" onClick={() => setRows(seed())} disabled={!dirty}>Revert</button>
        <button className="btn btn-primary" onClick={save} disabled={!dirty}>Save lines</button>
      </div>
    </div>
  );
}

// MissedSince answers the question a customer's version raises in a meeting:
// what have they not got, and what will their agent therefore do wrong.
//
// The delta itself is missedSince() in lib/lines.js, where it is tested. This
// component only renders it — and fetches ticket BODIES, because the symptom
// lives in the body (`> **Originally filed as:**`) and the releases endpoint
// serves titles only. One request per feature, lazily, when a version is
// picked: on the example board that is a single call, because every ticket
// lives in backlog.
function MissedSince({ releases, product, label }) {
  const [version, setVersion] = useState("");
  const [bodies, setBodies] = useState({});
  const [loading, setLoading] = useState(false);

  const shipped = releases
    .filter((r) => r.product === product && r.status === "released" && r.date)
    .sort((a, b) => (a.date < b.date ? 1 : -1));
  const report = version ? missedSince(releases, product, version) : null;

  useEffect(() => {
    if (!report || report.problem) return;
    const slugs = [...new Set(report.missed.flatMap((m) => m.tickets.map((t) => t.feature)))]
      .filter((f) => f && !(f in bodies));
    if (slugs.length === 0) return;
    let alive = true;
    setLoading(true);
    Promise.all(slugs.map((f) => api.tickets(f).then((ts) => [f, ts]).catch(() => [f, []])))
      .then((pairs) => {
        if (!alive) return;
        const next = {};
        for (const [f, ts] of pairs) { next[f] = true; for (const t of ts) next[t.id] = t.body || ""; }
        setBodies((b) => ({ ...b, ...next }));
      })
      .finally(() => { if (alive) setLoading(false); });
    return () => { alive = false; };
  }, [version]); // eslint-disable-line react-hooks/exhaustive-deps

  if (shipped.length === 0) return null;

  return (
    <div className="missed">
      <div className="ms-head">
        <h4 className="rel-section-head">What is a customer missing?</h4>
        <label className="ms-pick">
          on {label}
          <select value={version} onChange={(e) => setVersion(e.target.value)}>
            <option value="">pick their version…</option>
            {shipped.map((r) => <option key={r.version} value={r.version}>{r.version} · {r.date}</option>)}
          </select>
        </label>
      </div>

      {report && report.problem === "no-such-released-version" && (
        <div className="feat-none">That version is not a released version of this line — nothing can be worked out from it.</div>
      )}
      {report && report.problem === "baseline-has-no-ship-date" && (
        <div className="feat-none">That release records no ship date, so nothing can be placed before or after it.</div>
      )}

      {report && !report.problem && report.missed.length === 0 && (
        <div className="ms-ok">Up to date — nothing has shipped on this line since {report.from.date}.</div>
      )}

      {report && !report.problem && report.missed.length > 0 && (
        <>
          <div className="ms-sum">
            <b>{report.fixes}</b> shipped fix{report.fixes === 1 ? "" : "es"} they do not have,
            across <b>{report.missed.length}</b> release{report.missed.length === 1 ? "" : "s"} since{" "}
            {report.from.version} ({report.from.date}).
            {/* WHICH ORDERING, stated. A date-ordered answer and a
                version-ordered one disagree for a hotfix cut from an older
                branch, and a reader must be able to tell which they are given. */}
            <span className="ms-rule"> ordered by ship date</span>
          </div>
          {report.unplaceable.length > 0 && (
            <div className="ms-warn">⚠ {report.unplaceable.join(", ")} {report.unplaceable.length === 1 ? "is" : "are"} marked released with no ship date, so {report.unplaceable.length === 1 ? "it" : "they"} could not be placed — check {report.unplaceable.length === 1 ? "it" : "them"} by hand.</div>
          )}
          {report.sameDay.length > 0 && (
            <div className="ms-warn">⚠ {report.sameDay.join(", ")} shipped the same day as {report.from.version}; their order is not recorded.</div>
          )}
          {loading && <div className="feat-none">loading what each one does…</div>}
          {report.missed.map((m) => (
            <div key={m.version} className="ms-rel">
              <div className="ms-rel-head"><b>{m.version}</b> <span className="rv-dim">{m.date}</span>
                <span className="rv-dim"> · {m.tickets.length} fix{m.tickets.length === 1 ? "" : "es"}</span></div>
              {m.tickets.map((t) => {
                const sym = symptomOf(bodies[t.id]);
                return (
                  <div key={t.id} className="ms-fix">
                    <span className="tid">#{t.id}</span>
                    <div className="ms-txt">
                      <div className="ms-title">{t.title}</div>
                      {/* NEVER fall back to the title here. The title says what
                          SHIPPED; presenting it as the customer's symptom would
                          describe the fix as though it were the fault. */}
                      <div className={sym ? "ms-sym" : "ms-sym none"}>
                        {sym || "symptom not recorded on this ticket"}
                      </div>
                    </div>
                    {t.priority && <PriorityChip value={t.priority} />}
                  </div>
                );
              })}
            </div>
          ))}
        </>
      )}
    </div>
  );
}
