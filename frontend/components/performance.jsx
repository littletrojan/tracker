// The Performance page: what each release of a line COSTS, measured (F28-02).
//
// WHY IT IS A PAGE AND NOT A SECTION ON A RELEASE. A single release's cost is
// almost meaningless on its own — 21.57 % of one core is only a number. The
// question people actually ask is comparative: "is this release heavier than the
// one before?", and "is this client's machine slow, or did we get heavier?".
// Both need the whole line at once, which no single release record can show.
//
// WHAT THIS PAGE REFUSES TO DO:
//
//   - It never shows a blank where a measurement is missing. A release nobody
//     measured says so, in the same voice the rest of the board uses for absence.
//   - It never silently drops a release from the trend. The gaps ARE the data:
//     a two-point trend across thirty releases invites a conclusion it cannot
//     carry, so the count of unmeasured releases leads the page.
//   - It never shows a headline number without the limits of the run that
//     produced it. The seed run reports a clean CPU figure for a run that
//     recorded 7 file events out of ~60,000; the number alone would be read as
//     a complete measurement.
//   - It never mixes a client-host measurement into the reference series, and
//     it never hides one either.
//
// Every judgement above is made in lib/perf.js, where it is under test. This
// file arranges them.
import { useMemo, useState } from "react";
import {
  referenceRecord, fieldRecords, offReferenceRecords, buildNote, comparabilityNote,
  staleNote, isStale, headlineMetrics, missingMetrics, deltaLabel, numberLabel,
  metricLabel, summary, trend, gaps, compare, metricKeyId, sameMetric,
} from "../lib/perf";
import {
  metricState, lineAxis, fieldRows, metricNames, rowMetric, metricUnit, coverage,
  unmatched, fieldTrend, numberLabel as fieldNumber, pct, METRIC_VALUE,
  chartRows, largestGroup, lineEndpoints, shortUnit, benchmark,
} from "../lib/fleetperf";
import { staleness, ageWords } from "../lib/fleet";

function Note({ children }) {
  if (!children) return null;
  return <div className="pf-note">{children}</div>;
}

// Delta, with a direction class. Up is NOT coloured as bad: for CPU and memory
// higher is worse, for throughput it is better, and this page cannot know which.
// So direction is shown and judgement is left to the reader — the same reason
// the record format carries no pass/fail.
function Delta({ value }) {
  const label = deltaLabel(value);
  if (!label) return null;
  const dir = Number(value) > 0 ? "up" : Number(value) < 0 ? "down" : "flat";
  return <span className={`pf-delta ${dir}`}>{label}</span>;
}

function ReferenceBanner({ series }) {
  const ref = series?.reference;
  if (!ref) {
    return (
      <div className="pf-ref pf-ref-none">
        <b>No reference declared for this line.</b> Records are shown, but nothing
        can be called comparable or not: set a reference host and method on the
        product line so a series means something.
      </div>
    );
  }
  return (
    <div className="pf-ref">
      <div><b>Reference host.</b> {ref.host || <span className="pf-dim">not recorded</span>}</div>
      {ref.method && <div><b>Method.</b> {ref.method}</div>}
      {ref.headline?.length ? (
        <div><b>Headline metrics.</b> {ref.headline.join(", ")}</div>
      ) : (
        <div className="pf-dim">No headline metrics declared, so a release's one-line
          summary shows the date and baseline only — the page will not pick metrics for you.</div>
      )}
    </div>
  );
}

// The gaps line. It leads the page on purpose: how much of a line has never
// been measured changes what the trend below is worth.
function Gaps({ g }) {
  return (
    <p className="pf-gaps">
      <b>{g.inSeries} of {g.total} releases</b> have a measurement on the reference series.
      {g.unmeasured > 0 && <> {g.unmeasured} {g.unmeasured === 1 ? "has" : "have"} never been measured.</>}
      {g.stale > 0 && <> {g.stale} {g.stale === 1 ? "is" : "are"} carried from an earlier release and not re-run.</>}
      {g.problems > 0 && <> {g.problems} {g.problems === 1 ? "record" : "records"} could not be read.</>}
    </p>
  );
}

function TrendTable({ series, metric }) {
  const rows = useMemo(() => (metric ? trend(series, metric) : []), [series, metric]);
  if (!metric) return null;
  return (
    <table className="pf-table">
      <thead>
        <tr><th>Release</th><th className="pf-num">{metricLabel(metric)}</th><th className="pf-num">vs previous record</th><th>Notes</th></tr>
      </thead>
      <tbody>
        {rows.map((r) => (
          <tr key={r.version} className={r.inSeries ? "" : "pf-row-none"}>
            <td className="pf-ver">{r.version}<span className="pf-dim"> {r.status}</span></td>
            <td className="pf-num">
              {!r.recorded ? <span className="pf-dim">not recorded</span>
                : !r.inSeries ? <span className="pf-dim">not on the reference series</span>
                : r.missing ? <span className="pf-missing">metric not in this record</span>
                : <>{numberLabel(r.value)}{r.unit ? <span className="pf-dim"> {r.unit}</span> : null}</>}
            </td>
            <td className="pf-num"><Delta value={r.delta} /></td>
            <td className="pf-dim">
              {r.stale ? "carried, not re-run" : ""}
              {r.buildState === "release-build-not-recorded" && (r.stale ? "; " : "") + "release records no commit"}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

function Compare({ series }) {
  const withRecords = (series?.releases || []).filter((p) => p.recorded);
  // Held as "what the reader picked", then VALIDATED against the current line
  // below rather than reset by an effect: switching product lines must not leave
  // a selector pointing at a version this line does not have.
  const [pickA, setPickA] = useState("");
  const [pickB, setPickB] = useState("");
  const has = (v) => withRecords.some((p) => p.version === v);
  const a = has(pickA) ? pickA : withRecords[withRecords.length - 2]?.version || "";
  const b = has(pickB) ? pickB : withRecords[withRecords.length - 1]?.version || "";
  if (withRecords.length < 2) {
    return (
      <div className="empty pf-none">
        A side-by-side comparison needs two releases with records. This line has {withRecords.length}.
      </div>
    );
  }
  const c = compare(series, a, b);
  return (
    <>
      <div className="pf-pick">
        <label>Compare
          <select value={a} onChange={(e) => setPickA(e.target.value)}>
            {withRecords.map((p) => <option key={p.version} value={p.version}>{p.version}</option>)}
          </select>
        </label>
        <label>with
          <select value={b} onChange={(e) => setPickB(e.target.value)}>
            {withRecords.map((p) => <option key={p.version} value={p.version}>{p.version}</option>)}
          </select>
        </label>
      </div>
      {(!c.hasA || !c.hasB) && (
        <Note>
          {!c.hasA && `${c.a} has no record on the reference series. `}
          {!c.hasB && `${c.b} has no record on the reference series.`}
        </Note>
      )}
      {(c.staleA || c.staleB) && <Note>One side is a carried record — it was not re-run against its own release.</Note>}
      <table className="pf-table">
        <thead>
          <tr><th>Metric</th><th className="pf-num">{c.a}</th><th className="pf-num">{c.b}</th><th className="pf-num">change</th></tr>
        </thead>
        <tbody>
          {c.rows.map((r) => (
            <tr key={`${r.name}\u0000${r.phase}`}>
              <td>{metricLabel(r)}{r.unit ? <span className="pf-dim"> {r.unit}</span> : null}</td>
              <td className="pf-num">{r.missingA ? <span className="pf-missing">not measured</span> : numberLabel(r.a)}</td>
              <td className="pf-num">{r.missingB ? <span className="pf-missing">not measured</span> : numberLabel(r.b)}</td>
              <td className="pf-num"><Delta value={r.delta} /></td>
            </tr>
          ))}
        </tbody>
      </table>
    </>
  );
}

// One record, in full. Limits sit directly under the numbers, not behind a
// disclosure: that placement is the rule, not a style choice.
function Record({ record, seriesMetrics }) {
  const missing = missingMetrics(seriesMetrics, record);
  const notes = [staleNote(record), buildNote(record), comparabilityNote(record)].filter(Boolean);
  return (
    <div className={`pf-rec${isStale(record) ? " pf-stale" : ""}`}>
      <div className="pf-rec-head">
        <b>{record.measured}</b>
        {record.baseline && <span className="pf-dim"> vs {record.baseline}</span>}
        {isStale(record) && <span className="pf-chip carried">carried</span>}
        {record.comparability === "field" && <span className="pf-chip field">field</span>}
        {record.comparability === "not-comparable" && <span className="pf-chip off">another host</span>}
      </div>
      {notes.map((n) => <Note key={n}>{n}</Note>)}
      <table className="pf-table pf-rec-table">
        <thead><tr><th>Metric</th><th className="pf-num">value</th><th className="pf-num">baseline</th><th className="pf-num">change</th></tr></thead>
        <tbody>
          {(record.metrics || []).map((m) => (
            <tr key={`${m.name}\u0000${m.phase || ""}`}>
              <td>{metricLabel(m)}{m.unit ? <span className="pf-dim"> {m.unit}</span> : null}</td>
              <td className="pf-num">{numberLabel(m.value)}</td>
              <td className="pf-num">{m.baseline == null ? <span className="pf-dim">none</span> : numberLabel(m.baseline)}</td>
              <td className="pf-num"><Delta value={m.delta} /></td>
            </tr>
          ))}
        </tbody>
      </table>
      {record.limits
        ? <div className="pf-limits"><b>What this run did not cover.</b> {record.limits}</div>
        : <div className="pf-limits pf-dim">No limits stated for this run.</div>}
      {missing.length > 0 && (
        <Note>
          This record does not carry {missing.map(metricLabel).join(", ")}, which other
          records on this line do — a renamed metric looks the same as one nobody measured.
        </Note>
      )}
      <dl className="pf-meta">
        <dt>build</dt><dd>{record.build}</dd>
        <dt>host</dt><dd>{record.host}</dd>
        <dt>method</dt><dd>{record.method}</dd>
        <dt>evidence</dt><dd>{record.evidence}</dd>
        {record.by && <><dt>by</dt><dd>{record.by}</dd></>}
      </dl>
    </div>
  );
}

// The per-release list, with the never-measured run collapsed.
//
// The GAPS ARE THE DATA and must stay stated — that rule has not changed. What
// changed is that stating them 17 times, identically, cost two screens and buried
// everything under it. The count is stated in one line and the versions stay one
// click away, so nothing is dropped and nothing is hidden: a release with a record,
// or with a record that could not be read, is still rendered in full above.
function ReleaseList({ series }) {
  const points = series?.releases || [];
  const measured = points.filter((p) => p.recorded || p.problem);
  const never = points.filter((p) => !p.recorded && !p.problem);
  return (
    <>
      {measured.map((p) => <ReleaseBlock key={p.version} point={p} series={series} />)}
      {never.length > 0 && (
        <details className="pf-never">
          <summary>
            <b>{never.length} {never.length === 1 ? "release has" : "releases have"} no
            performance record</b> <span className="pf-dim">— which ones</span>
          </summary>
          <ul>
            {never.map((p) => (
              <li key={p.version}>
                {p.version}<span className="pf-dim"> {p.status}{p.date ? ` · ${p.date}` : ""}</span>
              </li>
            ))}
          </ul>
        </details>
      )}
    </>
  );
}

function ReleaseBlock({ point, series }) {
  const s = summary(point, series?.reference);
  const ref = referenceRecord(point);
  const field = fieldRecords(point);
  const off = offReferenceRecords(point);
  return (
    <section className="pf-rel">
      <h4>
        {point.version}
        <span className="pf-dim"> {point.status}{point.date ? ` · ${point.date}` : ""}</span>
      </h4>
      {point.problem && <Note>{point.problem}</Note>}
      {!point.recorded && !point.problem && <div className="empty pf-none">Performance: not recorded</div>}
      {s.limits && <div className="pf-limits"><b>What this run did not cover.</b> {s.limits}</div>}
      {ref && <Record record={ref} seriesMetrics={series.metrics} />}
      {off.map((r, i) => <Record key={`off${i}`} record={r} seriesMetrics={series.metrics} />)}
      {field.map((r, i) => <Record key={`field${i}`} record={r} seriesMetrics={series.metrics} />)}
    </section>
  );
}


// ------------------------------------------------------------ the field section
//
// What a version costs on the endpoints customers actually run (F28-04).
//
// IT SITS BELOW THE REFERENCE SERIES AND IS NEVER JOINED TO IT. The two answer
// different questions and are not comparable: above is one run we made on one
// machine with a stated method, below is thousands of machines we do not control,
// each reporting a lifetime average since its own process started, under a
// different customer's workload. There is deliberately no combined chart, no
// shared axis and no delta between the two halves of this page — a reader who
// wants to compare them has to do it knowingly.
//
// Every judgement is made in lib/fleetperf.js. This renders them.

// One statistic. A number ONLY when lib says there is one; "" otherwise, because
// p99 is null below 100 non-zero values and `?? 0` there would print a zero
// somebody could quote.
function FieldStat({ metric, stat }) {
  const v = fieldNumber(metric?.[stat]);
  if (v === "") {
    return <span className="fd-pf-none" title="the producer recorded no value at this percentile">—</span>;
  }
  return <>{v}</>;
}

// A metric the version does not report states that ONCE, across the four
// statistic columns, rather than four times down a row. Four repetitions of "not
// reported by this version" is how a reader stops reading the words and starts
// skimming past them — and these are the words that keep a 0 off the page.
function FieldStats({ metric }) {
  const st = metricState(metric);
  if (st.state !== METRIC_VALUE) {
    return (
      <td className="pf-field-says" colSpan={4}>
        <span className="fd-pf-none" title={st.reason}>{st.label}</span>
      </td>
    );
  }
  return (
    <>
      <td className="pf-num"><FieldStat metric={metric} stat="median" /></td>
      <td className="pf-num"><FieldStat metric={metric} stat="p90" /></td>
      <td className="pf-num"><FieldStat metric={metric} stat="p99" /></td>
      <td className="pf-num"><FieldStat metric={metric} stat="max" /></td>
    </>
  );
}


// COST BY VERSION — four small multiples, one per metric, versions as shared rows.
//
// FOUR PANELS AND NOT ONE CHART, because sensor_rss runs to 170 MB and agent_cpu
// to 0.08 %. A single axis would draw every CPU row as a flat zero, and two axes
// on one plot invent a correlation that is not in the data. Four maxima, four
// panels, each labelled with its own unit — the small-multiple answer to what
// would otherwise be a dual axis.
//
// A DOT AND A WHISKER, not a bar. A bar's length from zero invites a reading of
// "twice as much"; these are medians of a distribution across machines we do not
// control, and the distance from the median to the p90 is the thing worth seeing.
// On the real capture it is the whole story: 3.3.0.3's whisker runs the full width
// while its neighbours stop at a quarter.
//
// NO COLOUR CARRIES MEANING. One series, one hue, taken from the board's own
// tokens so both themes stay contrast-checked. The row that stands out is marked
// with a ring and a word, never with red: for CPU higher is worse, for throughput
// better, and this page cannot know which it is looking at — the same reason the
// trend above colours a delta by direction and refuses to judge it.
function MetricPanel({ perf, productId, name, selected, onPick, bench }) {
  const c = chartRows(perf, productId, name, bench);
  const W = 100; // the plot is drawn in a 0-100 user space and stretched by CSS
  return (
    <button type="button"
      className={`pf-panel${selected ? " on" : ""}`}
      aria-pressed={selected}
      onClick={() => onPick(name)}
      title={`Show ${name} in the table below`}>
      {/* TWO LINES, ALWAYS. The four panels share one set of version rows, so a
          head that wraps differently in one panel slides its rows out of step
          with its neighbours — and a reader scanning one version across four
          metrics then reads four different versions. The first build did that,
          because the unit is a sentence and `flex-wrap` obliged it. */}
      <div className="pf-panel-head">
        <div className="pf-panel-name">
          <b>{name}</b> <span className="pf-dim" title={c.unit}>{shortUnit(c.unit)}</span>
        </div>
        <div className="pf-dim pf-panel-max">0 – {fieldNumber(c.max)}</div>
      </div>
      <div className="pf-panel-plot" role="img"
        aria-label={`${name}: median and p90 for ${c.rows.length} version groups, scale 0 to ${fieldNumber(c.max)}`}>
        {[...c.rows, ...(c.bench ? [{ ...c.bench, key: "__bench", benchmark: true }] : [])].map((r) => (
          <div key={r.key} className={`pf-prow${r.benchmark ? " pf-prow-bench" : ""}`}>
            {r.medianAt === null ? (
              <span className="fd-pf-none" title={r.reason}>{r.label}</span>
            ) : (
              <svg viewBox={`0 0 ${W} 10`} preserveAspectRatio="none" className="pf-spark">
                {/* The hover layer ENHANCES; it never gates. Every number in it is
                    also in the table below, which is this chart's table view. */}
                <title>
                  {r.benchmark ? `Benchmark — ` : ``}
                  {`${r.version} with ${r.pairedLabel} ${r.paired} — median ${fieldNumber(r.median)}`}
                  {r.p90 !== null ? `, p90 ${fieldNumber(r.p90)}` : ", no p90 recorded"}
                  {r.p99 !== null ? `, p99 ${fieldNumber(r.p99)}` : ""}
                  {` over ${r.endpoints} endpoints in ${r.orgs} org${r.orgs === 1 ? "" : "s"}`}
                  {r.standsOut ? " — a p90 far above the rest of this line" : ""}
                </title>
                {/* A hairline track, one shade off the surface, so a short mark is
                    still read against the full scale rather than floating. */}
                <line x1="0" y1="5" x2={W} y2="5" className="pf-track" />
                {r.p90At !== null && (
                  <line x1={r.medianAt * W} y1="5" x2={r.p90At * W} y2="5" className="pf-whisk" />
                )}
                {/* The benchmark is a HOLLOW dot — a different shape, with its own
                    label in the version column and its own sentence in the note,
                    so it is never identified by colour alone. */}
                <circle cx={r.medianAt * W} cy="5" r="2.6"
                  className={`pf-dot${r.benchmark ? " bench" : ""}${r.standsOut ? " out" : ""}`} />
              </svg>
            )}
          </div>
        ))}
      </div>
    </button>
  );
}

// The version rows, written once beside the four panels. Endpoints and orgs are
// part of the label, not a separate column: a p90 over 57 endpoints in 3 orgs is
// as likely one busy customer as it is the release, and that has to be legible
// at the moment someone looks at the long whisker.
function VersionRows({ perf, productId, bench }) {
  const rows = fieldRows(perf, productId);
  return (
    <div className="pf-panel pf-panel-labels">
      <div className="pf-panel-head">
        <div className="pf-panel-name"><b>Version</b></div>
        <div className="pf-dim pf-panel-max">endpoints · orgs</div>
      </div>
      <div className="pf-panel-plot">
        {rows.map((r) => (
          <div key={r.key} className="pf-prow pf-prow-label">
            <span className="pf-ver">{r.version}</span>
            <span className="pf-dim"> {r.pairedLabel} {r.paired}</span>
            <span className="pf-dim pf-prow-n">{r.endpoints} · {r.orgs}</span>
          </div>
        ))}
        {bench && (
          <div className="pf-prow pf-prow-label pf-prow-bench">
            <span className="pf-ver">{bench.row.version}</span>
            <span className="pf-dim"> benchmark</span>
            <span className="pf-dim pf-prow-n">{bench.row.endpoints} · {bench.row.orgs}</span>
          </div>
        )}
      </div>
    </div>
  );
}

function CostByVersion({ perf, productId, names, selected, onPick }) {
  const bench = benchmark(perf, productId);
  // ACROSS ALL FOUR PANELS, not just the selected one. The ring is drawn wherever
  // a row stands out, so a note scoped to one metric left two rings on the page
  // explained by nothing — and an unexplained mark is worse than no mark.
  const odd = names.flatMap((n) =>
    chartRows(perf, productId, n).rows
      .filter((r) => r.standsOut)
      .map((r) => ({ ...r, metric: n })));
  return (
    <>
      <div className="pf-panels-scroll">
      <div className="pf-panels">
        <VersionRows perf={perf} productId={productId} bench={bench} />
        {names.map((n) => (
          <MetricPanel key={n} perf={perf} productId={productId} name={n} bench={bench}
            selected={n === selected} onPick={onPick} />
        ))}
      </div>
      </div>
      {bench && (
        <p className="pf-panels-note pf-bench-note">
          <b>The hollow row is the benchmark:</b> {bench.lineLabel}, version{" "}
          {bench.row.version}, on {bench.row.endpoints} endpoints in {bench.row.orgs} orgs
          — the biggest {bench.lineLabel} group in the capture, not a figure pooled
          across all of them, because a median cannot be averaged. It is read from
          the capture, so it does not depend on this board&apos;s product lines. It
          sits on each panel&apos;s own scale, so where this line&apos;s rows look
          short, that distance is the comparison.
          <br />
          {names.map((n) => {
            const c = chartRows(perf, productId, n, bench);
            if (!c.bench || c.bench.median === null) return null;
            const here = c.rows.map((r) => r.median).filter((v) => v !== null);
            if (!here.length) return null;
            const lo = Math.min(...here), hi = Math.max(...here);
            return (
              <span key={n}>
                <b>{n}</b> {fieldNumber(lo)}–{fieldNumber(hi)} here against{" "}
                {fieldNumber(c.bench.median)} on {bench.row.version}.{" "}
              </span>
            );
          })}
        </p>
      )}
      <p className="pf-panels-note">
        Each panel has its own scale, shown beside its name — the four are not
        comparable with each other. The dot is the median across the group&apos;s
        endpoints; the line runs from it to the p90.
        {odd.length > 0 && (
          <> A ringed dot is a p90 far above the rest of this line:{" "}
          {odd.map((r, i) => (
            <span key={`${r.metric}${r.key}`}>
              {i > 0 ? "; " : ""}<b>{r.version}</b> {r.metric} {fieldNumber(r.p90)} over{" "}
              {r.endpoints} endpoints in {r.orgs} org{r.orgs === 1 ? "" : "s"}
            </span>
          ))}. A p90 is one endpoint in its group having a bad day, and every group is
          a different set of customers — which is why the org count sits beside it
          rather than a verdict.</>
        )}
      </p>
    </>
  );
}

function FieldTable({ perf, productId, name }) {
  const rows = fieldRows(perf, productId);
  const unit = metricUnit(perf, productId, name);
  return (
    <table className="pf-table pf-field-table">
      <thead>
        <tr>
          <th>Version</th>
          <th>paired</th>
          <th className="pf-num">endpoints</th>
          <th className="pf-num">orgs</th>
          <th className="pf-num">median</th>
          <th className="pf-num">p90</th>
          <th className="pf-num">p99</th>
          <th className="pf-num">max</th>
        </tr>
      </thead>
      <tbody>
        {rows.map((r) => {
          const m = rowMetric(r, name);
          return (
            <tr key={r.key}>
              <td className="pf-ver">{r.version}</td>
              <td className="pf-dim">{r.pairedLabel} {r.paired}{r.sensorKind ? ` · ${r.sensorKind}` : ""}</td>
              <td className="pf-num">{r.endpoints}</td>
              {/* Orgs sit beside endpoints on purpose: 3.3.0.3's p90 sensor CPU
                  is 31.9 % over 59 endpoints in 4 orgs, which is more likely one
                  busy customer than the release. */}
              <td className="pf-num">{r.orgs}</td>
              <FieldStats metric={m} />
            </tr>
          );
        })}
      </tbody>
      {unit && <caption className="pf-field-unit">{name} in {unit}</caption>}
    </table>
  );
}

// The trend is per version group, never one line for the whole line: a fleet-wide
// average of medians is not a statistic, and a single line would move when the
// rollout moved rather than when the cost did.
function FieldTrend({ perf, productId, name }) {
  const { dates, rows } = fieldTrend(perf, productId, name);
  if (dates.length < 2) {
    return (
      <div className="empty pf-none">
        A trend needs two captures. This board has {dates.length === 1 ? "one" : "none"}
        {dates.length === 1 ? `, from ${dates[0]}` : ""} — run the capture again on
        another day and this fills in.
      </div>
    );
  }
  return (
    <table className="pf-table">
      <thead>
        <tr><th>Version</th>{dates.map((d) => <th key={d} className="pf-num">{d}</th>)}</tr>
      </thead>
      <tbody>
        {rows.map((r) => (
          <tr key={r.key}>
            <td className="pf-ver">{r.version}<span className="pf-dim"> with {r.paired}</span></td>
            {r.points.map((p, i) => (
              <td key={dates[i]} className="pf-num">
                {!p ? <span className="fd-pf-none" title="this version was not in the field on this date">not in the field</span>
                  : p.median === null ? <span className="fd-pf-none">not reported</span>
                  : <>{fieldNumber(p.median)}<span className="pf-dim"> /{p.endpoints}</span></>}
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  );
}


// THE ANSWER, BEFORE THE APPARATUS.
//
// The page used to open with a paragraph of prose, a warning that no reference
// host is declared, and "0 of 17 releases have a measurement" — three statements
// of absence before a single number. alice read the first screen and reported
// the page as unchanged.
//
// So it leads with what is known. Field first, because on every line today it is
// the only half with data; the lab count second, stated plainly whether it is 17
// or 0; the capture's age third, because a number whose date you cannot see is a
// number you cannot weigh.
/**
 * What the two measures mean, stated once at the top of the page.
 *
 * Asked for by alice on 2026-12-16, and it earns its place: the page now puts a
 * 2.x figure beside a 3.x one, and the CPU number is NOT what most readers assume
 * it is. It is an average over the whole life of the process, so a host that
 * rebooted this morning and one running since August are not directly comparable,
 * and anything that makes a process restart often pushes its figure UP without
 * the code being any slower. That caveat has to travel with the number.
 */
function WhatTheseMean() {
  return (
    <dl className="pf-defs">
      <div>
        <dt>CPU %</dt>
        <dd>
          Share of <b>one</b> core, so a 4-core host can read up to 400%. It is the{" "}
          <b>average over the process&apos;s whole life since it started</b>, not a
          reading taken now — long uptime averages the busy moments away, and frequent
          restarts keep paying for startup. Compare two versions with that in mind.
        </dd>
      </div>
      <div>
        <dt>RSS MB</dt>
        <dd>
          Resident set size — the physical RAM the process held when it reported.
          Excludes anything swapped out, and shared pages count in full against every
          process that maps them, so summing RSS across processes overstates the total.
        </dd>
      </div>
    </dl>
  );
}

function TopSummary({ perf, productId, g }) {
  const c = perf?.present ? coverage(perf, productId) : null;
  const big = perf?.present ? largestGroup(perf, productId) : null;
  const age = staleness(perf || { present: false });
  const axis = lineAxis(productId);
  return (
    <div className="pf-top">
      <div className="pf-stat">
        <div className="pf-stat-k">In the field</div>
        {!perf?.present ? (
          <div className="pf-stat-v pf-dim">no capture</div>
        ) : !axis ? (
          <div className="pf-stat-v pf-dim">not this kind of line</div>
        ) : c.endpoints === 0 ? (
          <div className="pf-stat-v pf-dim">no endpoints</div>
        ) : (
          <>
            <div className="pf-stat-v">{c.endpoints}<span className="pf-stat-u"> endpoints</span></div>
            {/* OF THE GROUPED, not "of the fleet": the denominator is the 2,197
                customer endpoints that reached a group, not the 59,301 the portal
                holds. Naming the denominator is the difference between a share and
                a number that merely looks like one. */}
            <div className="pf-stat-sub">{c.groups} version groups · {pct(c.share)} of the {c.grouped} grouped</div>
          </>
        )}
      </div>

      <div className="pf-stat">
        <div className="pf-stat-k">Biggest group</div>
        {!big ? <div className="pf-stat-v pf-dim">—</div> : (
          <>
            <div className="pf-stat-v">{big.version}</div>
            <div className="pf-stat-sub">
              {big.endpoints} endpoints in {big.orgs} org{big.orgs === 1 ? "" : "s"}, with {big.pairedLabel} {big.paired}
            </div>
          </>
        )}
      </div>

      <div className="pf-stat">
        <div className="pf-stat-k">Measured by us</div>
        <div className="pf-stat-v">
          {g ? <>{g.inSeries}<span className="pf-stat-u"> of {g.total} releases</span></> : <span className="pf-dim">—</span>}
        </div>
        <div className="pf-stat-sub">
          {!g ? "" : g.inSeries === 0
            ? "no release on this line has a lab measurement"
            : `${g.unmeasured} never measured${g.stale ? `, ${g.stale} carried` : ""}`}
        </div>
      </div>

      <div className="pf-stat">
        <div className="pf-stat-k">Capture</div>
        <div className="pf-stat-v">
          {perf?.present ? ageWords(age.days) : <span className="pf-dim">none</span>}
        </div>
        <div className="pf-stat-sub">
          {perf?.present
            ? `${perf.capturedAt || "date not recorded"}${perf.historyDates?.length > 1 ? ` · ${perf.historyDates.length} captures kept` : ""}`
            : "run scripts/fleet-snapshot.py perf"}
        </div>
      </div>
    </div>
  );
}

export function FieldSection({ perf, error, productId, products }) {
  const [name, setName] = useState("");
  const names = perf ? metricNames(perf, productId) : [];
  const shown = names.includes(name) ? name : names[0] || "";
  const axis = lineAxis(productId);
  const age = staleness(perf || { present: false });

  if (error) {
    return (
      <>
        <h3 className="pf-h3">Field — production fleet</h3>
        <div className="empty">The field capture could not be loaded: {error}</div>
      </>
    );
  }
  // Absent is NOT "this version costs nothing in the field". Nobody has looked.
  if (!perf || !perf.present) {
    return (
      <>
        <h3 className="pf-h3">Field — production fleet</h3>
        <div className="empty pf-none">
          No field capture on this board. That is not the same as a version costing
          nothing — run <code>scripts/fleet-snapshot.py perf</code> on the example
          side to write <code>.scratch/.fleet/perf.json</code>.
        </div>
      </>
    );
  }
  // A line whose id does not name a version axis gets no groups, and says which
  // ones it would have needed. Silence here would read as "nothing in the field".
  if (!axis) {
    return (
      <>
        <h3 className="pf-h3">Field — production fleet</h3>
        <div className="empty pf-none">
          The capture groups endpoints by agent and sensor version, and this line is
          neither — nothing in it can be attributed here. The capture covers{" "}
          {perf.population?.alive || 0} endpoints; see the agent and sensor lines.
        </div>
      </>
    );
  }

  const c = coverage(perf, productId);
  const u = unmatched(perf, products);

  return (
    <>
      <h3 className="pf-h3">Field — production fleet</h3>

      <p className="pf-why">
        From every agent&apos;s heartbeat. <b>Not comparable with our own runs</b>:
        these are machines we do not control, under a different workload each.
      </p>

      {/* The headline moved to the summary strip at the top of the page. What is
          left here is the arithmetic behind it, which the strip has no room for
          and which a reader needs before trusting a share. */}
      <div className="pf-field-head">
        <div className="pf-dim">
          {c.alive} alive, less {c.ourOrgsExcluded} of our own and {c.inSmallGroups} in
          groups under {perf.population?.groupMinEndpoints || 5}, leaves{" "}
          <b>{c.grouped}</b> grouped — of which {c.endpoints} are on this line
          {c.groups > 0 && <>, in {c.groups} version {c.groups === 1 ? "group" : "groups"} across up to {c.maxOrgs} orgs</>}.
        </div>
        {/* The arithmetic above is checked, not just printed. If the producer ever
            changes what `alive` counts, a share of the wrong denominator would
            still render as a confident percentage. */}
        {c.reconciles === false && (
          <Note>
            Those numbers do not add up: {c.alive} alive less {c.ourOrgsExcluded} and{" "}
            {c.inSmallGroups} is not the {c.grouped} in groups. Read the shares with that
            in mind and check the producer.
          </Note>
        )}
      </div>

      {/* The caveats travel WITH the numbers. They used to sit open above the
          table and cost five lines before a reader reached a figure; the SUMMARY
          is the one that matters and stays visible, with the rest a click away.
          Still beside the numbers, never on another page. */}
      {perf.caveats?.length > 0 && (
        <details className="pf-limits pf-field-caveats">
          <summary>
            <b>These are not lab numbers.</b> CPU is a lifetime average since each
            process started, and each version runs on a different set of customers.
            <span className="pf-dim"> — all {perf.caveats.length} caveats</span>
          </summary>
          <ul>{perf.caveats.map((cv) => <li key={cv}>{cv}</li>)}</ul>
        </details>
      )}

      {names.length === 0 ? (
        <div className="empty pf-none">
          This capture has no version group on this line. {u.groups > 0 && (
            <>The {u.endpoints} endpoints it did capture are on versions no line on this
            board claims ({u.versions.join(", ")}).</>
          )}
        </div>
      ) : (
        <>
          {/* All four metrics at once. The panels replaced a dropdown: a reader
              asking "what does this version cost" wants the four numbers, not one
              of them and three clicks. Picking a panel still chooses which metric
              the table below spells out. */}
          <CostByVersion perf={perf} productId={productId}
            names={names} selected={shown} onPick={setName} />

          <h4 className="pf-h4">{shown} in full</h4>
          <FieldTable perf={perf} productId={productId} name={shown} />

          <h4 className="pf-h4">Across captures</h4>
          <FieldTrend perf={perf} productId={productId} name={shown} />
        </>
      )}

      {/* Agent 2.x is ~1,650 of the 2,317 alive endpoints and has no product line
          — we do not own it. Shown per line and nowhere else, two thirds of the
          fleet would vanish from a page about the fleet. */}
      {u.groups > 0 && (
        <p className="pf-field-rest">
          <b>{u.endpoints} captured endpoints are on no product line here</b> —
          versions {u.versions.join(", ")}, across {u.groups} version{" "}
          {u.groups === 1 ? "group" : "groups"}. They are in the capture and counted
          in the totals above; no line on this board claims them.
        </p>
      )}
    </>
  );
}

export default function PerformancePage({ products, product, onProduct, series, error, fleetPerf, fleetPerfError, onRefresh }) {
  // EVERY hook runs before the first conditional return. An early return above a
  // useState changes the hook order between a good render and a failed one, which
  // React cannot recover from — and the error branch below is exactly that case.
  const [metric, setMetric] = useState("");

  // Order matters: a failed load is reported as a failure, never as "nothing
  // recorded" — the same distinction the Fleet page makes.
  if (error) {
    return (
      <div className="perf">
        <div className="pf-head"><h2>Performance</h2>
          <button className="ghost" onClick={onRefresh}>Retry</button></div>
        <div className="empty">This page could not be loaded: {error}</div>
      </div>
    );
  }
  const lines = products || [];
  const g = series ? gaps(series) : null;
  const seriesMetrics = series?.metrics || [];
  // A declared headline names a METRIC, not a phase, so the first series entry
  // carrying that name leads — and the reader can switch phase in the selector.
  const headline = series?.reference?.headline || [];
  const defaultMetric =
    seriesMetrics.find((k) => headline.some((h) => String(h).toLowerCase() === String(k.name).toLowerCase()))
    || seriesMetrics[0] || null;
  // Held as an id and resolved against the CURRENT line, so switching product
  // lines cannot leave the selector pointing at a metric this line lacks.
  const shown = seriesMetrics.find((k) => metricKeyId(k) === metric) || defaultMetric;
  // Workspace-wide, so it is the same for every line and computed once.
  const fieldCounts = fleetPerf?.present ? lineEndpoints(fleetPerf, products) : new Map();

  return (
    <div className="perf">
      <div className="pf-head">
        <h2>Performance</h2>
        <label className="pf-line">Product line
          <select value={product || ""} onChange={(e) => onProduct(e.target.value)}>
            {/* The count is ADDED where there is one, rather than marking the
                others as lacking: a line that ships nothing is not deficient for
                having no endpoints in the field, and the picker has no business
                saying that it is. */}
            {lines.map((p) => (
              <option key={p.id} value={p.id}>
                {p.label || p.id}{fieldCounts.has(p.id) ? ` — ${fieldCounts.get(p.id)} endpoints` : ""}
              </option>
            ))}
          </select>
        </label>
        <button className="ghost" onClick={onRefresh}>Refresh</button>
      </div>

      <WhatTheseMean />

      {!lines.length && <div className="empty">No product lines in this workspace yet.</div>}

      {lines.length > 0 && <TopSummary perf={fleetPerf} productId={product} g={g} />}

      {/* The lab half COLLAPSES when it holds nothing. It is prose and a warning
          about a record that does not exist, and on every line today it has none
          — which is how the field numbers ended up below two screens of
          apparatus. Collapsed, not removed: "nobody has measured this line" is a
          real answer, and the strip above states it in full either way. */}
      {series && seriesMetrics.length === 0 && (
        <details className="pf-labnone">
          <summary>
            <b>No release on this line has a lab measurement</b>
            <span className="pf-dim"> — {g.total} release{g.total === 1 ? "" : "s"}, and what a record is</span>
          </summary>
          <p className="pf-why">
            What a release costs, measured the same way every time on one reference
            machine — so a number from a client&apos;s host can be read against ours,
            and an optimised release can be read against the one before it. A record
            is a sidecar beside the release; see the Performance section of
            docs/agents/issue-tracker.md.
          </p>
          <ReferenceBanner series={series} />
        </details>
      )}

      {series && seriesMetrics.length > 0 && (
        <>
          <ReferenceBanner series={series} />
          <Gaps g={g} />

          {(
            <>
              <h3 className="pf-h3">Trend</h3>
              <div className="pf-pick">
                <label>Metric
                  <select value={shown ? metricKeyId(shown) : ""} onChange={(e) => setMetric(e.target.value)}>
                    {seriesMetrics.map((m) => (
                      <option key={metricKeyId(m)} value={metricKeyId(m)}>{metricLabel(m)}</option>
                    ))}
                  </select>
                </label>
              </div>
              <TrendTable series={series} metric={shown} />

              <h3 className="pf-h3">Compare two releases</h3>
              <Compare series={series} />
            </>
          )}

        </>
      )}

      {/* AFTER the reference series and before the per-release list.
          It was last on the page until 2026-12-16, and alice reported the page
          as unchanged: the heading sat at y≈2036 of 3043 px, under 17 identical
          "not recorded" entries, with nothing on the first screens hinting
          anything was below them. On every line today the reference series is
          empty and this is the only real content, so last was the wrong place.
          Still outside the `series &&` guard: a line with no record of ours may
          still be running on thousands of endpoints, and that is exactly when
          the field numbers are the only ones there are. Next to each other is
          fine; merged is what must never happen, and they are not merged. */}
      {lines.length > 0 && (
        <FieldSection perf={fleetPerf} error={fleetPerfError}
          productId={product} products={products} />
      )}

      {series && (
        <>
          <h3 className="pf-h3">Every release on this line</h3>
          <ReleaseList series={series} />
        </>
      )}
    </div>
  );
}
