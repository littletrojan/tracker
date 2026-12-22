// The Fleet page: what our customers actually run.
//
// REORDERED 2026-12-21 (alice: "it somehow become a mess"). The page opened
// with `distribution` -- 136 rows, 4,166px, seven and a half screens of one
// table -- so the reader met the entire OS inventory before learning the
// fleet's size, and Windows was not on the page at all though it is 58,064 of
// the 60,401 customer endpoints. It now answers three questions in order
// (what customers run, what changed, how far each release has spread) and the
// breakdowns sit below as detail. 9,968px and 295 rows became 2,924 and 36.
//
// WHY IT IS A PAGE. A release's support matrix records what we CLAIM and what was
// VERIFIED. Nothing recorded what is INSTALLED. They are two halves of one question
// and only together do they answer it — "probe requires glibc >= 2.34" means nothing
// until you know 208 endpoints run Ubuntu 20.04, which ships 2.31. Before this page
// that join was done by hand, once, by whoever was already worried.
//
// IT READS A FILE, NOT THE PORTAL. The tracker binds 0.0.0.0, has no authentication
// and is published to a read-only mirror, so portal credentials must not live here.
// A dated snapshot is written by example-project/scripts/fleet-snapshot.py and this
// page renders it. That also makes the page work identically on the mirror.
//
// THE AGE IS PART OF THE DATA. Nothing schedules a capture, so the page must carry
// its own staleness rather than present month-old counts in this morning's voice.
// The rule is in lib/fleet.js so the badge, the muting and the prompt cannot disagree.
import { createContext, useContext, useEffect, useMemo, useState } from "react";
import {
  staleness, stalenessNote, ageWords, share, summarise, sectionHint, FITS_ROWS,
  fmt, signed, PLATFORMS, platformChange, movers, series, spark, topN, captureOf,
} from "../lib/fleet";

// The breakdowns, in the order a reader asks for them: what OS, on what CPU, running
// which of our three components. `hint` says what the row means where the field name
// does not; a column of bare version strings is a database, not an answer.
const SECTIONS = [
  { key: "distribution", title: "Distribution", hint: "what the endpoint reports as its OS and version" },
  { key: "architecture", title: "CPU architecture", hint: "the instruction-set family the binaries must match" },
  { key: "sensorKind", title: "Sensor in use", hint: "probe is the eBPF sensor; collector is the fallback" },
  { key: "sensorVersion", title: "Sensor version", hint: "the sensor actually running, per its heartbeat" },
  { key: "agentVersion", title: "Agent version", hint: "the control-plane agent that manages the sensor" },
  { key: "shipperVersion", title: "Shipper version", hint: "what ships the events off the box" },
  { key: "sensorConfig", title: "Sensor config", hint: "the config file version the endpoint last applied" },
  { key: "state", title: "Portal state", hint: "what the portal last recorded for the endpoint" },
];

/** Every collapsible section's id, so a stored preference can be validated
    against the set that actually exists. Module-level, and therefore stable
    across renders — an array rebuilt each render would re-run the effect that
    reads localStorage on every keystroke elsewhere on the page. */
const SECTION_IDS = [...SECTIONS.map((s) => s.key), "byOrg"];

/* ------------------------------------------------------------ the summary --
 *
 * Everything above the detail sections, in the order the questions are asked:
 * what our customers run, what changed, how far each release has spread.
 *
 * Before this the page opened with `distribution` — 136 rows, 4,166px, seven
 * and a half screens of one table — and the reader met the whole OS inventory
 * before learning the fleet's size. Windows was not on the page at all, though
 * it is 58,064 of the 60,401 customer endpoints.
 */

// Trend, as an inline line. One series, so no legend; the latest value is
// direct-labelled beside it and every number in it is also in the text. The
// <title> enhances and never gates.
function Trend({ points, label }) {
  const g = spark(points, 110, 22);
  if (!g) return <span className="fl-trend-none" title="a trend needs at least two captures">—</span>;
  return (
    <svg className="fl-trend" viewBox="0 0 110 22" preserveAspectRatio="none"
      role="img" aria-label={`${label}: ${g.points} captures, ${fmt(g.min)} to ${fmt(g.max)}`}>
      <title>{`${label} across ${g.points} captures — low ${fmt(g.min)}, high ${fmt(g.max)}`}</title>
      <path d={g.d} className="fl-trend-line" />
    </svg>
  );
}

// One platform's headline. Absent reads as "not captured", never as zero —
// the rule the whole page is built on.
function PlatformCard({ label, ch, points }) {
  if (!ch.captured) {
    return (
      <div className="fl-pcard fl-pcard-absent">
        <div className="fl-pcard-h">{label}</div>
        <div className="fl-none">not captured in {ch.date || "this capture"}</div>
      </div>
    );
  }
  const d = ch.endpoints.change;
  const dir = d === null ? "flat" : d > 0 ? "up" : d < 0 ? "down" : "flat";
  return (
    <div className="fl-pcard">
      <div className="fl-pcard-h">{label}</div>
      <div className="fl-pcard-n">{fmt(ch.endpoints.now)}</div>
      <div className="fl-pcard-sub">customer endpoints</div>
      <div className="fl-pcard-row">
        <span className={`fl-delta fl-delta-${dir}`}>
          {d === null ? "no earlier capture" : `${signed(d)} since ${ch.since}`}
        </span>
      </div>
      <div className="fl-pcard-row">
        <span className="rv-dim">{fmt(ch.orgs.now)} orgs</span>
        <span className="spacer" />
        <Trend points={points} label={`${label} customer endpoints`} />
      </div>
    </div>
  );
}

// What the machines ARE, in rows a person can hold. `distribution` spends 135
// rows on this question; the family rollup answers it in six.
function Families({ rows, total, label }) {
  const t = topN(rows, 6);
  if (t.shown.length === 0) return null;
  return (
    <div className="fl-fam">
      <div className="fl-fam-h">{label}</div>
      <ul className="fl-fam-list">
        {t.shown.map((r) => {
          const pct = share(r.endpoints, total);
          return (
            <li key={r.value}>
              <span className="fl-fam-name">{r.value}</span>
              <span className="fl-fam-n">{fmt(r.endpoints)}</span>
              <span className="fl-fam-pct">{pct === null ? "—" : `${pct.toFixed(1)}%`}</span>
              <Bar pct={pct} />
            </li>
          );
        })}
      </ul>
      {t.rest > 0 && (
        <div className="rv-dim fl-fam-rest">
          and {t.rest} more, {fmt(t.restEndpoints)} endpoints — full list in Distribution below
        </div>
      )}
    </div>
  );
}

// What moved. A version in only one capture counts from or to zero: that IS
// the fact. A platform the capture never recorded is a different statement and
// is handled by PlatformCard above.
function Movers({ rows, since }) {
  if (rows.length === 0) {
    return <div className="fl-none">no earlier capture to compare with</div>;
  }
  return (
    <div className="fl-tablewrap">
    <table className="fl-table fl-movers">
      <thead>
        <tr><th>agent version</th><th className="num">{since}</th>
          <th className="num">now</th><th className="num">change</th></tr>
      </thead>
      <tbody>
        {rows.map((r) => (
          <tr key={r.value}>
            <td className="fl-val">{r.value}</td>
            <td className="num rv-dim">{fmt(r.then)}</td>
            <td className="num">{fmt(r.now)}</td>
            <td className={`num fl-delta fl-delta-${r.change > 0 ? "up" : "down"}`}>{signed(r.change)}</td>
          </tr>
        ))}
      </tbody>
    </table>
    </div>
  );
}

// How far each release has reached. The question the support matrix cannot
// answer: a glibc floor matters in proportion to how many endpoints sit under
// it, and that proportion is this table.
function Spread({ rows, total, since, moverIndex }) {
  const t = topN(rows, 8);
  if (t.shown.length === 0) return <div className="fl-none">not recorded in this capture</div>;
  return (
    <>
      <div className="fl-tablewrap">
      <table className="fl-table">
        <thead>
          <tr><th>agent version</th><th className="num">endpoints</th><th className="num">share</th>
            <th className="num">orgs</th><th className="num">since {since || "—"}</th></tr>
        </thead>
        <tbody>
          {t.shown.map((r) => {
            const pct = share(r.endpoints, total);
            const mv = moverIndex.get(r.value);
            return (
              <tr key={r.value}>
                <td className="fl-val">{r.value}</td>
                <td className="num">{fmt(r.endpoints)}</td>
                <td className="num fl-share"><Bar pct={pct} />{pct === null ? "—" : `${pct.toFixed(1)}%`}</td>
                <td className="num rv-dim">{fmt(r.orgs)}</td>
                <td className={`num fl-delta fl-delta-${!mv ? "flat" : mv.change > 0 ? "up" : "down"}`}>
                  {mv ? signed(mv.change) : "0"}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
      </div>
      {t.rest > 0 && (
        <div className="rv-dim fl-fam-rest">
          and {t.rest} more version{t.rest === 1 ? "" : "s"}, {fmt(t.restEndpoints)} endpoints —
          full list in Agent version below
        </div>
      )}
    </>
  );
}

function Bar({ pct }) {
  if (pct === null) return null;
  return <span className="fl-bar" aria-hidden="true"><i style={{ width: `${Math.max(1, pct)}%` }} /></span>;
}

// COLLAPSING IS PER SECTION, NOT PER ROW.
//
// This page used to draw twelve rows of a breakdown and then the sentence
// "122 more values". Showing twelve of 134 is a worse answer than showing none
// and saying 134, because only one of the two admits what it is leaving out —
// and the tail is where the answer usually is. `distribution` holds 134 values
// and `byOrg` 154; the old EL7 and SLES boxes that a glibc floor decides the
// fate of were all past the twelfth row.
//
// So a SECTION opens and shuts, and an open one shows everything it has. The
// heading carries the summary while shut, which is what makes shutting it safe
// to offer: "134 values · linux ubuntu 24.04 leads at 24.1%" answers the common
// question without opening anything.
//
// Which sections you keep open is a per-VIEWER display choice, not board data —
// the same reasoning that puts the theme and the release sections in
// localStorage, and it is shared across the page rather than stored per
// section instance.
const SECTION_KEY = "tracker-fleet-sections";

function readSectionPrefs(known) {
  if (typeof window === "undefined") return {};
  try {
    const raw = JSON.parse(localStorage.getItem(SECTION_KEY));
    if (!raw || typeof raw !== "object") return {};
    // Only known keys, only booleans. A stale entry from a section that no
    // longer exists, or a hand-edited string, must not be able to hide a
    // section or crash the page.
    return Object.fromEntries(Object.entries(raw)
      .filter(([k, v]) => known.includes(k) && typeof v === "boolean"));
  } catch {
    return {}; // private window, or nothing stored yet
  }
}

const SectionPrefs = createContext(null);

function useSectionPrefs(known) {
  const [prefs, setPrefs] = useState({});
  // Read AFTER mount, never in the initializer: this page is statically
  // prerendered, so an initializer touching localStorage runs where there is
  // no window and would mismatch the server-rendered markup.
  useEffect(() => { setPrefs(readSectionPrefs(known)); }, [known]);
  const toggle = (key, nowOpen) => setPrefs((p) => {
    const next = { ...p, [key]: !nowOpen };
    try { localStorage.setItem(SECTION_KEY, JSON.stringify(next)); } catch { /* ignore */ }
    return next;
  });
  return { prefs, toggle };
}

// The DEFAULT is derived from the data, not fixed in a table: a section whose
// values fit is shown in full, and one that does not starts shut. So the page
// loads showing everything it can show completely, and nothing it would have
// to truncate. A viewer's own click overrides it and is remembered.
function Section({ id, title, hint, summary, noun, children }) {
  const prefs = useContext(SectionPrefs);
  const stored = prefs ? prefs.prefs[id] : undefined;
  const open = typeof stored === "boolean" ? stored : summary.fits;
  return (
    <section className={`fl-sec ${open ? "open" : "shut"}`}>
      {/* The heading WRAPS the button rather than sitting beside it, so this is
          still an h3 to anything navigating by heading — an accordion whose
          sections vanish from the outline is worse than one that cannot
          collapse at all. */}
      <h3 className="fl-sec-h">
        <button className="fl-sec-head disc" aria-expanded={open}
          title={open ? `collapse ${title}` : `show all of ${title}`}
          onClick={() => prefs && prefs.toggle(id, open)}>
          {/* No glyph in the markup: the marker's direction is derived from
              aria-expanded in CSS, so there is no second copy of "is it open". */}
          <span className="disc-mark" aria-hidden="true" />
          {/* `plain` — the heading keeps --text and takes the dotted underline
              only. A sky-blue 18px title was the most saturated text on the
              page, which put a level-three heading above the level-one page
              title; the marker is what announces the control. F14-14 provides
              `plain` for exactly this, where the hue would cost more than it
              buys. */}
          <span className="t disc-label plain">{title}</span>
          <span className="spacer" />
          {/* Right-aligned, so the summaries form a column down the page and
              stop reading as part of the title. */}
          <span className="fl-sum">{sectionHint(summary, noun)}</span>
        </button>
      </h3>
      {/* A BODY, not loose siblings. Nine sections with no container meant a
          134-row table ran into the next heading with 22px of air between
          them — the one boundary a reader needs while scrolling was the one
          thing not drawn. */}
      {open && (
        <div className="fl-sec-body">
          {/* What the row MEANS, where the field name does not say it. It sits
              with the table rather than in the heading line: it is read while
              you are looking at the numbers, and the heading has to stay
              scannable. */}
          {hint && <div className="fl-hint">{hint}</div>}
          {children}
        </div>
      )}
    </section>
  );
}

function Breakdown({ rows, total }) {
  if (!rows || rows.length === 0) return <div className="empty fl-none">not recorded in this capture</div>;
  return (
    <table className="fl-table">
      <thead>
        <tr><th>value</th><th className="num">endpoints</th><th className="num">share</th>
          <th className="num">orgs</th><th className="num">alive</th></tr>
      </thead>
      <tbody>
        {rows.map((r, i) => {
          const pct = share(r.endpoints, total);
          return (
            <tr key={`${r.value}-${i}`}>
              <td className="fl-val" title={r.value || undefined}>{r.value || "—"}</td>
              <td className="num">{fmt(r.endpoints)}</td>
              <td className="num fl-share"><Bar pct={pct} />{pct === null ? "—" : `${pct.toFixed(1)}%`}</td>
              <td className="num rv-dim">{fmt(r.orgs)}</td>
              <td className="num rv-dim">{fmt(r.alive)}</td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

// One row per organisation. Largest first — who to call when a floor moves.
function ByOrg({ orgs, total }) {
  if (!orgs || orgs.length === 0) return <div className="empty fl-none">not recorded in this capture</div>;
  return (
    <table className="fl-table">
      <thead>
        <tr><th>org</th><th>name</th><th className="num">endpoints</th>
          <th className="num">share</th><th className="num">alive</th></tr>
      </thead>
      <tbody>
        {orgs.map((o) => {
          const pct = share(o.endpoints, total);
          return (
            <tr key={o.organizationId}>
              <td className="card-id">{o.organizationId}</td>
              <td className="fl-val" title={o.organizationName || undefined}>{o.organizationName || "—"}</td>
              <td className="num">{fmt(o.endpoints)}</td>
              <td className="num fl-share"><Bar pct={pct} />{pct === null ? "—" : `${pct.toFixed(1)}%`}</td>
              <td className="num rv-dim">{fmt(o.alive)}</td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

export default function FleetPage({ workspace, fleet, history, error, onRefresh }) {
  // Computed against the READER'S clock: the mirror may serve a snapshot pushed days
  // after it was captured, and it should still age correctly there.
  const s = useMemo(() => staleness(fleet), [fleet]);
  const note = stalenessNote(s);
  // Before the early returns below: a hook may not be skipped on some renders.
  const prefs = useSectionPrefs(SECTION_IDS);
  const trend = useMemo(() => {
    const h = history && history.present ? history : null;
    const linuxMovers = h ? movers(h, "linux", 6) : [];
    return {
      have: !!h,
      failed: !!(history && history.failed),
      captures: h ? h.captures.length : 0,
      dates: h ? h.dates.length : 0,
      latest: h ? captureOf(h, 0) : null,
      change: Object.fromEntries(PLATFORMS.map((p) => [p.key, platformChange(h || { captures: [] }, p.key)])),
      points: Object.fromEntries(PLATFORMS.map((p) => [p.key, h ? series(h, p.key) : []])),
      movers: linuxMovers,
      moverIndex: new Map(linuxMovers.map((m) => [m.value, m])),
    };
  }, [history]);

  // Order matters: a failure is reported as a failure, never as "still loading"
  // and never as "no scan recorded".
  if (error) {
    return (
      <div className="fleet">
        <div className="fl-head">
          <h2>Fleet</h2>
          <span className="rv-dim">what customers run, in <b>{workspace}</b></span>
        </div>
        <div className="fl-err">
          <b>The fleet snapshot could not be read.</b>
          <div className="rv-dim">{error}</div>
          <div className="rv-dim">
            This is <b>not</b> the same as no snapshot existing — the capture may be
            on disk and unreadable. No counts are shown, because showing none would
            read as an empty fleet.
          </div>
          {onRefresh && <button className="btn" onClick={onRefresh}>Try again</button>}
        </div>
      </div>
    );
  }

  if (!fleet) return <div className="empty">loading…</div>;

  if (s.state === "absent") {
    return (
      <div className="fleet">
        <div className="fl-head">
          <h2>Fleet</h2>
          <span className="rv-dim">what customers run, in <b>{workspace}</b></span>
        </div>
        <div className="empty fl-absent">
          <b>No scan recorded.</b>
          <div className="rv-dim">
            {note} It needs a logged-in portal session, so it cannot run unattended —
            see <code>scripts/fleet-snapshot.README.md</code>.
          </div>
        </div>
      </div>
    );
  }

  const t = fleet.totals || { endpoints: 0, orgs: 0, alive: 0 };
  const notReported = Object.entries(fleet.notReported || {});

  return (
    <div className={`fleet fl-${s.state}`}>
      <div className="fl-head">
        <h2>Fleet</h2>
        <span className="rv-dim">what customers run, in <b>{workspace}</b></span>
        <span className="spacer" />
        <span className={`fl-age fl-age-${s.state}`} title={fleet.capturedAt}>
          {s.days === null ? "age unknown" : `captured ${ageWords(s.days)}`}
        </span>
        {onRefresh && <button className="btn btn-ghost btn-sm" onClick={onRefresh}>Refresh</button>}
      </div>

      {note && <div className={`fl-note fl-note-${s.state}`}>{note}</div>}

      {/* 1. WHAT OUR CUSTOMERS RUN. Both platforms, biggest first. Windows is
             25x the Linux fleet and was not on this page at all. */}
      <h3 className="fl-h">What our customers run</h3>
      {trend.have ? (
        <>
          <div className="fl-pcards">
            {PLATFORMS.map((p) => (
              <PlatformCard key={p.key} label={p.label} ch={trend.change[p.key]} points={trend.points[p.key]} />
            ))}
          </div>
          <div className="fl-fams">
            {PLATFORMS.map((p) => {
              const ch = trend.change[p.key];
              return ch.captured && ch.family.length > 0 ? (
                <Families key={p.key} rows={ch.family} total={ch.endpoints.now} label={p.label} />
              ) : null;
            })}
          </div>
        </>
      ) : (
        <div className="fl-none fl-trend-missing">
          {trend.failed
            ? "The capture history could not be read, so this page can only show the latest Linux snapshot. The counts below are unaffected."
            : "No capture history recorded yet, so there is nothing to compare against. The Linux snapshot below is the whole record."}
        </div>
      )}

      {/* 2. WHAT CHANGED. */}
      {trend.have && (
        <>
          <h3 className="fl-h">
            What changed{trend.change.linux.since ? ` since ${trend.change.linux.since}` : ""}
          </h3>
          <Movers rows={trend.movers} since={trend.change.linux.since} />
          <div className="rv-dim fl-fam-rest">
            Linux agent versions. {trend.captures} capture{trend.captures === 1 ? "" : "s"} parsed
            {trend.dates > trend.captures ? ` of ${trend.dates} on disk` : ""}.
          </div>
        </>
      )}

      {/* 3. HOW FAR EACH RELEASE HAS SPREAD. */}
      <h3 className="fl-h">How far each release has spread</h3>
      <Spread rows={fleet.agentVersion} total={t.endpoints} moverIndex={trend.moverIndex}
        since={trend.change.linux.since} />

      <h3 className="fl-h">The detail</h3>
      <div className="fl-totals">
        <div className="fl-stat"><b>{fmt(t.endpoints)}</b><span>Linux endpoints</span></div>
        <div className="fl-stat"><b>{fmt(t.orgs)}</b><span>organisations</span></div>
        <div className="fl-stat">
          <b>{fmt(t.alive)}</b>
          <span title={fleet.aliveMeans || ""}>
            seen in {fleet.aliveWindowDays || 7} days
          </span>
        </div>
        <span className="spacer" />
        <span className="rv-dim fl-src">
          {fleet.capturedAt}{fleet.source ? ` · ${fleet.source}` : ""}
        </span>
      </div>

      {notReported.length > 0 && (
        <div className="fl-missing">
          <b>Not reported by the agent</b>
          <ul>
            {notReported.map(([k, why]) => (
              <li key={k}><code>{k}</code> — {why}</li>
            ))}
          </ul>
          <span className="rv-dim">
            An empty figure here means the agent does not send it, never &ldquo;unknown, probably
            fine&rdquo;. Tracked as backlog #190.
          </span>
        </div>
      )}

      <SectionPrefs.Provider value={prefs}>
        {SECTIONS.map(({ key, title, hint }) => (
          <Section key={key} id={key} title={title} hint={hint}
            summary={summarise(fleet[key], t.endpoints)}>
            <Breakdown rows={fleet[key]} total={t.endpoints} />
          </Section>
        ))}

        {(fleet.byOrg || []).length > 0 && (
          <Section id="byOrg" title="By organisation" noun="organisations"
            hint="largest first — who to call when a floor moves"
            summary={summarise(fleet.byOrg, t.endpoints)}>
            <ByOrg orgs={fleet.byOrg} total={t.endpoints} />
          </Section>
        )}
      </SectionPrefs.Provider>

      <p className="rv-foot">
        Read from <code>.scratch/.fleet/snapshot.json</code>. The board never calls the portal —
        it has no authentication and is published to the mirror. Retake with
        <code> scripts/fleet-snapshot.py</code>; it needs a logged-in portal session.
      </p>
    </div>
  );
}
