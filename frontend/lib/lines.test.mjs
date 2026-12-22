import test from "node:test";
import assert from "node:assert/strict";
import { fileDay, lastChange, matrixSummary, matrixActivity, lineRollup, KIND_CASES, shipState, missedSince, symptomOf, originOf, ORDER_BY_SHIP_DATE } from "./lines.js";

const matrix = (rows, extra = {}) => ({ recorded: true, rows, ...extra });
const row = (dimension, state) => ({ dimension, state });

// A real-board shape: agent-3.x's matrix sits on a RELEASED version, while
// sensor-3.x's sits on a PLANNED one. Everything below turns on that gap.
function board() {
  return {
    products: [
      { id: "agent-3.x", label: "agent 3.x" },
      { id: "sensor-3.x", label: "sensor 3.x" },
      { id: "rules", label: "TH rules" },
    ],
    releases: [
      // newest first, plans above shipped — the order the API sends
      { product: "agent-3.x", version: "3.3.0.7", status: "planned", date: "" },
      { product: "sensor-3.x", version: "3.3.0.5", status: "planned", date: "" },
      {
        product: "sensor-3.x", version: "3.3.0.3", status: "planned", date: "",
        support: matrix([row("kernel", "verified"), row("kernel-config", "verified")],
          { updated: "2026-11-17" }),
      },
      { product: "rules", version: "2026.11", status: "closed", date: "2026-11-16" },
      {
        product: "agent-3.x", version: "3.3.0.6", status: "released", date: "2026-11-12",
        updated: "2026-11-18",
        support: matrix([row("kernel", "verified"), row("kernel-config", "claimed")],
          { updated: "2026-11-18" }),
      },
      { product: "sensor-3.x", version: "3.3.0.2", status: "released", date: "2026-10-30" },
      {
        product: "agent-3.x", version: "3.3.0.5", status: "released", date: "2026-10-22",
        support: matrix([row("kernel", "verified")], { updated: "2026-11-11" }),
      },
    ],
  };
}

test("fileDay reads a UnixNano mtime as a local calendar day", () => {
  const ts = new Date(2026, 10, 17, 21, 30).getTime() * 1e6; // 2026-11-17 21:30 local
  assert.equal(fileDay(ts), "2026-11-17");
});

test("fileDay never turns a missing mtime into a date", () => {
  // A page that cannot tell "no file date" from a real one is back where it
  // started, so every one of these has to come back null rather than 1970.
  for (const bad of [0, -1, undefined, null, NaN, Infinity, "", "2026-11-17", {}]) {
    assert.equal(fileDay(bad), null, `fileDay(${JSON.stringify(bad)})`);
  }
});

test("lastChange prefers the recorded date and says which fact it used", () => {
  assert.deepEqual(
    lastChange({ updated: "2026-11-18", mtime: new Date(2020, 0, 1).getTime() * 1e6 }),
    { date: "2026-11-18", source: "recorded" },
  );
  // No recorded date: the file's own timestamp, FLAGGED as such. The component
  // reads `source` to render it differently, so losing the flag here is how a
  // file fact would quietly start reading as a record.
  const got = lastChange({ mtime: new Date(2026, 10, 17, 9, 0).getTime() * 1e6 });
  assert.deepEqual(got, { date: "2026-11-17", source: "file" });
});

test("lastChange reports nothing rather than guessing", () => {
  assert.equal(lastChange(null), null);
  assert.equal(lastChange({}), null);
  assert.equal(lastChange({ updated: "", mtime: 0 }), null);
});

test("matrixSummary is worst-wins, and absence is not an empty matrix", () => {
  assert.equal(matrixSummary(null), null);
  assert.equal(matrixSummary({ recorded: false, rows: [] }), null,
    "a release with no matrix must not report a state");
  assert.equal(matrixSummary(matrix([row("a", "verified"), row("b", "broken")])).state, "broken");
  assert.equal(matrixSummary(matrix([row("a", "verified"), row("b", "carried")])).state, "carried");
  assert.equal(matrixSummary(matrix([row("a", "verified"), row("b", "claimed")])).state, "claimed");
  assert.equal(matrixSummary(matrix([row("a", "verified")])).state, "verified");
});

test("the roll-up keeps 'what clients get' separate from 'what I last touched'", () => {
  const { releases, products } = board();
  const rows = lineRollup(releases, products);
  const by = Object.fromEntries(rows.map((r) => [r.id, r]));

  // agent-3.x: both answers land on the same version.
  assert.equal(by["agent-3.x"].released.version, "3.3.0.6");
  assert.equal(by["agent-3.x"].support.state, "claimed");
  assert.equal(by["agent-3.x"].activity.version, "3.3.0.6");
  assert.equal(by["agent-3.x"].activity.date, "2026-11-18");

  // sensor-3.x is the case that forced the two apart. Its latest RELEASED
  // version has no matrix, so the line claims nothing for clients...
  assert.equal(by["sensor-3.x"].released.version, "3.3.0.2");
  assert.equal(by["sensor-3.x"].support, null);
  // ...but a matrix was written on a PLANNED version yesterday, and reporting
  // this line as untouched is exactly the false signal the feature removes.
  assert.equal(by["sensor-3.x"].activity.date, "2026-11-17");
  assert.equal(by["sensor-3.x"].activity.version, "3.3.0.3");
  // The status travels with it, so naming a plan can never read as a shipment.
  assert.equal(by["sensor-3.x"].activity.status, "planned");
});

test("the roll-up picks the latest released version, never a newer plan", () => {
  const { releases, products } = board();
  const rows = lineRollup(releases, products);
  const agent = rows.find((r) => r.id === "agent-3.x");
  assert.notEqual(agent.released.version, "3.3.0.7", "a plan spoke for the line");
  assert.equal(agent.released.date, "2026-11-12");
});

test("a line with no matrix anywhere reports nothing, not a zero", () => {
  const { releases, products } = board();
  const th = lineRollup(releases, products).find((r) => r.id === "rules");
  assert.equal(th.activity, null, "no matrix on any version must read as absent");
  assert.equal(th.support, null);
  assert.equal(th.released, null, "a closed release is not a released one");
});

test("a line with no releases at all still appears", () => {
  const rows = lineRollup([], [{ id: "agent-4.x", label: "agent 4.x" }]);
  assert.equal(rows.length, 1);
  assert.deepEqual(
    { released: rows[0].released, support: rows[0].support, activity: rows[0].activity, versions: rows[0].versions },
    { released: null, support: null, activity: null, versions: 0 },
  );
});

test("a release whose product line is not configured is shown, not dropped", () => {
  // Data that vanishes because of a missing products.json entry is worse than
  // data that looks odd: the first cannot be noticed.
  const rows = lineRollup(
    [{ product: "ghost-1.x", version: "1.0", status: "released", date: "2026-01-01" }],
    [{ id: "agent-3.x", label: "agent 3.x" }],
  );
  assert.deepEqual(rows.map((r) => r.id), ["agent-3.x", "ghost-1.x"]);
  assert.equal(rows[1].label, "ghost-1.x");
});

test("the newest matrix write wins, and a recorded date beats a file date on the same day", () => {
  const sameDay = new Date(2026, 10, 17, 23, 0).getTime() * 1e6;
  const rows = lineRollup([
    {
      product: "p", version: "2.0", status: "planned",
      support: matrix([row("kernel", "verified")], { mtime: sameDay }),
    },
    {
      product: "p", version: "1.0", status: "released", date: "2026-01-01",
      support: matrix([row("kernel", "verified")], { updated: "2026-11-17" }),
    },
  ], [{ id: "p", label: "p" }]);
  assert.deepEqual(
    { date: rows[0].activity.date, source: rows[0].activity.source, version: rows[0].activity.version },
    { date: "2026-11-17", source: "recorded", version: "1.0" },
  );
});

test("an older recorded date does not outrank a newer file date", () => {
  const newer = new Date(2026, 10, 18, 8, 0).getTime() * 1e6;
  const rows = lineRollup([
    {
      product: "p", version: "2.0", status: "planned",
      support: matrix([row("kernel", "verified")], { mtime: newer }),
    },
    {
      product: "p", version: "1.0", status: "released", date: "2026-01-01",
      support: matrix([row("kernel", "verified")], { updated: "2026-11-17" }),
    },
  ], [{ id: "p", label: "p" }]);
  assert.equal(rows[0].activity.date, "2026-11-18");
  assert.equal(rows[0].activity.source, "file");
});

test("lineRollup survives a missing or malformed payload", () => {
  // The page renders this before the first fetch resolves, and the read-only
  // mirror can serve an older shape.
  assert.deepEqual(lineRollup(undefined, undefined), []);
  assert.deepEqual(lineRollup(null, null), []);
  const rows = lineRollup([null, { product: "p" }, {}], [null, { label: "no id" }, { id: "p" }]);
  assert.deepEqual(rows.map((r) => r.id), ["p"]);
  assert.equal(rows[0].activity, null);
});

test("matrixActivity is shared by the roll-up and the per-line panel", () => {
  // One definition, because the two views must not disagree about which
  // version speaks for a line. This is the sensor-3.x shape: nothing on the
  // released version, the real work on a plan.
  const { releases } = board();
  const sensor = releases.filter((r) => r.product === "sensor-3.x");
  const a = matrixActivity(sensor);
  assert.deepEqual(a, { date: "2026-11-17", source: "recorded", version: "3.3.0.3", status: "planned" });
  // And lineRollup reports the identical object for the same line.
  const row = lineRollup(releases, [{ id: "sensor-3.x", label: "sensor 3.x" }])[0];
  assert.deepEqual(row.activity, a);
});

test("matrixActivity reports nothing when no version carries a matrix", () => {
  assert.equal(matrixActivity([{ version: "1.0", status: "released" }]), null);
  assert.equal(matrixActivity([{ version: "1.0", support: { recorded: false, rows: [] } }]), null);
  assert.equal(matrixActivity([]), null);
  assert.equal(matrixActivity(undefined), null);
});

test("a recorded matrix with no rows is not a verified one", () => {
  // The normal write path cannot produce this — an empty row list deletes the
  // sidecar — but a hand-edited `"rows": []` reads back as recorded with
  // nothing in it, and a worst-wins chain over all-zero counts falls through
  // to "verified". A file asserting nothing must never show a positive claim.
  const empty = matrixSummary({ recorded: true, rows: [] });
  assert.equal(empty.state, "empty");
  assert.equal(empty.total, 0);
  // And it stays distinct from "no file at all".
  assert.equal(matrixSummary({ recorded: false, rows: [] }), null);
});

test("an empty matrix on the latest released version reports 'empty', not a verdict", () => {
  const rows = lineRollup(
    [{ product: "p", version: "1.0", status: "released", date: "2026-01-01",
       support: { recorded: true, rows: [], updated: "2026-11-18" } }],
    [{ id: "p", label: "p" }],
  );
  assert.equal(rows[0].support.state, "empty");
});

// ---------------------------------------------------------------- product kind
//
// A cases line (Customer Support Cases) ships nothing. The roll-up still has to
// list it — a configured line missing from the summary of every line is
// absence reading as a value — but the page must be able to tell it apart, so
// the kind travels on the row.

test("every row on a board with no kind reads as software", () => {
  // The no-change guarantee: not one of the 8 live product entries carries a
  // kind, and they must all keep behaving exactly as they did.
  const { releases, products } = board();
  const rows = lineRollup(releases, products);
  assert.ok(rows.length > 0);
  for (const r of rows) {
    assert.equal(r.kind, "software", `${r.id} should read as software`);
  }
});

test("a cases line is listed, and says which kind it is", () => {
  const rows = lineRollup(
    [
      { product: "support", version: "2026.11", status: "planned", date: "2026-11-17" },
      { product: "support", version: "2026.09", status: "closed", date: "2026-09-30" },
      { product: "agent-3.x", version: "3.3.0.6", status: "released", date: "2026-11-12" },
    ],
    [
      { id: "support", label: "Customer Support Cases", kind: "cases" },
      { id: "agent-3.x", label: "agent 3.x" },
    ],
  );
  assert.deepEqual(rows.map((r) => r.id), ["support", "agent-3.x"], "the cases line must not be dropped");
  assert.equal(rows[0].kind, KIND_CASES);
  assert.equal(rows[0].label, "Customer Support Cases");
  assert.equal(rows[0].versions, 2, "the row still counts its periods");
  assert.equal(rows[1].kind, "software");
});

test("a kind that is not exactly 'cases' reads as software", () => {
  // The server refuses these at the API; this module must not be the thing that
  // quietly promotes a typo into hiding a line's support matrix.
  for (const kind of ["case", "Cases", "CASES", "", undefined, null, "software"]) {
    const rows = lineRollup([], [{ id: "p", label: "p", kind }]);
    assert.equal(rows[0].kind, "software", `kind ${JSON.stringify(kind)} should read as software`);
  }
});

test("an unconfigured line reads as software, not as cases", () => {
  // Guessing "cases" would hide its matrix column on no evidence at all.
  const rows = lineRollup(
    [{ product: "ghost-1.x", version: "1.0", status: "released", date: "2026-01-01" }],
    [],
  );
  assert.equal(rows[0].kind, "software");
});

test("the software answers are still computed for a cases line", () => {
  // Deliberate: the page decides what to SHOW. If someone has recorded a matrix
  // on a case line by mistake, this module must not be what hides it.
  const rows = lineRollup(
    [{ product: "support", version: "2026.09", status: "released", date: "2026-09-30",
       support: { recorded: true, rows: [{ dimension: "kernel", state: "verified" }],
                  updated: "2026-11-19" } }],
    [{ id: "support", label: "Customer Support Cases", kind: "cases" }],
  );
  assert.equal(rows[0].kind, KIND_CASES);
  assert.equal(rows[0].support.state, "verified", "data is projected, not blanked");
  assert.equal(rows[0].activity.date, "2026-11-19");
});

// ------------------------------------------------------- planned, or shipped?
//
// A customer support case carries the release that fixes it. The reader's only
// question is whether the fix is coming or already out, and the version number
// alone cannot answer it.

const opts = [
  { key: "agent-3.x@3.3.0.7", product: "agent-3.x", version: "3.3.0.7", status: "planned", date: "2026-11-25" },
  { key: "agent-3.x@3.3.0.6", product: "agent-3.x", version: "3.3.0.6", status: "released", date: "2026-11-12" },
  { key: "sensor-3.x@3.3.0.4", product: "sensor-3.x", version: "3.3.0.4", status: "retired", date: "2026-11-14" },
  { key: "support@2026.09", product: "support", version: "2026.09", status: "closed", date: "2026-09-30" },
  { key: "agent-4.x@4.1.0.3", product: "agent-4.x", version: "4.1.0.3", status: "planned", date: "" },
];

test("a shipped fix says so, and when", () => {
  const s = shipState("agent-3.x@3.3.0.6", opts);
  assert.equal(s.state, "released");
  assert.equal(s.label, "shipped 2026-11-12");
  assert.equal(s.bad, false);
});

test("a planned fix is never mistaken for a delivered one", () => {
  const s = shipState("agent-3.x@3.3.0.7", opts);
  assert.equal(s.state, "planned");
  assert.equal(s.label, "planned for 2026-11-25");
  assert.ok(!/shipped/.test(s.label));
});

test("a plan with no date says the date is missing, not that it shipped", () => {
  assert.equal(shipState("agent-4.x@4.1.0.3", opts).label, "planned, no date set");
});

test("a retired version is flagged — it points at nothing deliverable", () => {
  const s = shipState("sensor-3.x@3.3.0.4", opts);
  assert.equal(s.state, "retired");
  assert.equal(s.bad, true, "a reader must not skim past this");
});

test("a key naming no release record is its own state, never 'planned'", () => {
  // Reading a deleted release as a plan would invent a fix nobody scheduled.
  const s = shipState("agent-3.x@9.9.9.9", opts);
  assert.equal(s.state, "missing");
  assert.equal(s.bad, true);
  for (const bad of ["planned", "shipped"]) {
    assert.ok(!s.label.includes(bad), `"${bad}" must not appear in ${JSON.stringify(s.label)}`);
  }
});

test("an unrecognised status does not fall through to 'planned'", () => {
  // A default branch landing on "planned" would turn any future status into a
  // promise to the customer.
  const s = shipState("x@1", [{ key: "x@1", status: "half-shipped" }]);
  assert.equal(s.state, "unknown");
  assert.equal(s.bad, true);
  assert.ok(!s.label.includes("planned"));
});

test("shipState survives junk input", () => {
  for (const o of [null, undefined, [], [null]]) {
    assert.equal(shipState("a@1", o).state, "missing");
  }
});

test("closed means two different things, and the label says which", () => {
  const o = [{ key: "rules@2026.11", status: "closed", date: "2026-11-16" },
             { key: "support@2026.09", status: "closed", date: "2026-09-30" }];
  // Software: resolved by decision, nothing shipped. A case pointing here will
  // never get a fix, so it must not read as neutral.
  const sw = shipState("rules@2026.11", o);
  assert.equal(sw.label, "closed, nothing delivered");
  assert.equal(sw.bad, true);
  // Cases: the period finished. The normal, good end state — flagging it would
  // cry wolf on every closed month.
  const cs = shipState("support@2026.09", o, KIND_CASES);
  assert.equal(cs.label, "period closed");
  assert.equal(cs.bad, false);
});

test("a planned month is an open period, not a delivery date", () => {
  const o = [{ key: "support@2026.11", status: "planned", date: "2026-11-17" }];
  assert.equal(shipState("support@2026.11", o, KIND_CASES).label, "period open");
  // The same record on a software line still reads as a dated plan.
  assert.equal(shipState("support@2026.11", o).label, "planned for 2026-11-17");
});

// ------------------------------------------- what is this customer missing?

const tix = (...ids) => [{ tickets: ids.map((id) => ({ id: String(id), title: `t${id}`, priority: "high" })) }];
function line() {
  return [
    { product: "agent-3.x", version: "3.3.0.7", status: "planned",  date: "",           features: tix(900) },
    { product: "agent-3.x", version: "3.3.0.6", status: "released", date: "2026-11-12", features: tix(101, 142) },
    { product: "agent-3.x", version: "3.3.0.4", status: "retired",  date: "2026-10-21", features: tix(901) },
    { product: "agent-3.x", version: "3.3.0.2", status: "released", date: "2026-10-06", features: tix(69, 70) },
    { product: "agent-3.x", version: "3.2.0.9", status: "released", date: "2026-09-15", features: tix(57) },
    { product: "sensor-3.x", version: "9.9.9",  status: "released", date: "2026-11-30", features: tix(999) },
  ];
}

test("missedSince lists only what shipped after, on that line", () => {
  const r = missedSince(line(), "agent-3.x", "3.2.0.9");
  assert.equal(r.problem, null);
  assert.deepEqual(r.missed.map((m) => m.version), ["3.3.0.2", "3.3.0.6"], "oldest first");
  assert.equal(r.fixes, 4);
  assert.equal(r.from.date, "2026-09-15");
});

test("a planned version is not something anyone is missing, and a retired one never shipped", () => {
  const r = missedSince(line(), "agent-3.x", "3.2.0.9");
  const vs = r.missed.map((m) => m.version);
  assert.ok(!vs.includes("3.3.0.7"), "planned must not appear");
  assert.ok(!vs.includes("3.3.0.4"), "retired must not appear");
});

test("another product line's releases are never counted", () => {
  const r = missedSince(line(), "agent-3.x", "3.2.0.9");
  assert.ok(!JSON.stringify(r.missed).includes("999"));
});

test("the result says which ordering produced it", () => {
  assert.equal(missedSince(line(), "agent-3.x", "3.2.0.9").order, ORDER_BY_SHIP_DATE);
});

test("being on the newest release reports nothing missing, not a problem", () => {
  const r = missedSince(line(), "agent-3.x", "3.3.0.6");
  assert.equal(r.problem, null);
  assert.deepEqual(r.missed, []);
  assert.equal(r.fixes, 0);
});

test("an unanswerable question is a problem, never an empty list", () => {
  // "you are up to date" and "I could not tell" must not look alike.
  const r = missedSince(line(), "agent-3.x", "2.0.0.0");
  assert.equal(r.problem, "no-such-released-version");
  assert.deepEqual(r.missed, []);
});

test("a released version with no ship date is reported, not silently sorted to one end", () => {
  const rs = line().concat([{ product: "agent-3.x", version: "3.3.0.9", status: "released",
    date: "", features: tix(777) }]);
  const r = missedSince(rs, "agent-3.x", "3.2.0.9");
  assert.deepEqual(r.unplaceable, ["3.3.0.9"]);
  assert.ok(!r.missed.some((m) => m.version === "3.3.0.9"), "and not counted as missed");
  // Sorting it first hides it from everyone; sorting it last hands it to everyone.
  assert.equal(r.fixes, 4);
});

test("a baseline with no ship date cannot be placed at all", () => {
  const rs = [{ product: "p", version: "1.0", status: "released", date: "", features: [] }];
  assert.equal(missedSince(rs, "p", "1.0").problem, "baseline-has-no-ship-date");
});

test("same-day releases are reported apart, not guessed at", () => {
  const rs = line().concat([{ product: "agent-3.x", version: "3.2.0.9-hf", status: "released",
    date: "2026-09-15", features: tix(888) }]);
  const r = missedSince(rs, "agent-3.x", "3.2.0.9");
  assert.deepEqual(r.sameDay, ["3.2.0.9-hf"]);
  assert.ok(!r.missed.some((m) => m.version === "3.2.0.9-hf"));
});

test("a ticket listed under two feature groups is missed once, not twice", () => {
  const rs = [
    { product: "p", version: "1.0", status: "released", date: "2026-01-01", features: [] },
    { product: "p", version: "2.0", status: "released", date: "2026-02-01",
      features: [{ tickets: [{ id: "5" }] }, { tickets: [{ id: "5" }, { id: "6" }] }] },
  ];
  assert.equal(missedSince(rs, "p", "1.0").fixes, 2);
});

// --------------------------------------------------- what will it do wrong?

const REAL = `# whatever

> **Originally filed as:** *\`example-forwarder.service\` uses \`StandardOutput=append:\` — unsupported before systemd 240, so EL7 logs a parse error on every daemon-reload*  
> Renamed 2026-11-11 when agent 3.3.0.6 shipped (tag \`3.3.0.6\`, commit \`1985255\`).

## TL;DR
something else`;

test("symptomOf recovers the sentence you can say out loud", () => {
  const s = symptomOf(REAL);
  assert.ok(s.startsWith("`example-forwarder.service` uses"), s);
  assert.ok(s.endsWith("parse error on every daemon-reload"), s);
});

test("symptomOf drops the rename bookkeeping, which is not the symptom", () => {
  assert.ok(!symptomOf(REAL).includes("Renamed"));
  assert.ok(!symptomOf(REAL).includes("1985255"));
});

test("symptomOf returns null when the symptom was never recorded", () => {
  // Six of the 24 fixes missed from agent-3.x 3.2.0.9 are in this state. The
  // caller must say "not recorded" — falling back to the title would describe
  // the FIX as though it were the fault.
  assert.equal(symptomOf("# a ticket\n\nno such note here"), null);
  assert.equal(symptomOf(""), null);
  assert.equal(symptomOf(null), null);
});

test("symptomOf joins a wrapped note and strips the markdown hard break", () => {
  const b = "> **Originally filed as:** *the agent does\n> a bad thing on EL7*\n> Renamed later.";
  assert.equal(symptomOf(b), "the agent does a bad thing on EL7");
});

test("symptomOf finds the marker in the variants the real board carries", () => {
  // #154's actual shape: no bold on the marker, and a sentence in front of it.
  // Insisting on the canonical spelling reported a FALSE gap — telling the
  // engineer there was nothing to say when there was.
  const v = "> **Resolved 2026-11-12.** Originally filed as: CI/CD build server runs go1.27.1";
  assert.equal(symptomOf(v), "CI/CD build server runs go1.27.1");
  // and the canonical spelling still works
  assert.equal(symptomOf("> **Originally filed as:** *a thing*"), "a thing");
});

// ---- originOf: where a support case reached us from (F14-16) ----

test("originOf reads the registered vocabulary", () => {
  // The live shape: an origin tag sits among the external sync's machine-written
  // ones, in no particular position.
  const o = originOf(["portal:31", "org-7", "linux-certain", "support", "from-portal"]);
  assert.equal(o.key, "portal");
  assert.equal(o.label, "portal");
  assert.deepEqual(o.others, []);
  assert.match(o.title, /an external issue/);

  assert.equal(originOf(["from-ops"]).label, "ops");
  assert.equal(originOf(["from-sales"]).label, "sales");
  assert.equal(originOf(["from-other"]).label, "other");
  // A multi-word source must survive the suffix split intact: "pre-sales"
  // contains the same hyphen the prefix does.
  assert.equal(originOf(["from-pre-sales"]).label, "pre-sales");
  // An initialism is the one label the tag itself cannot spell.
  assert.equal(originOf(["from-si"]).label, "SI");
});

test("originOf returns null when no origin is recorded", () => {
  // THE CASE THAT MUST NOT GET A DEFAULT. #197 and #203 are real support cases
  // with no origin; a fallback would invent an answer to the one question this
  // chip exists to ask, and the row would stop showing that anything is missing.
  assert.equal(originOf(["support", "org-7", "3.x"]), null);
  assert.equal(originOf([]), null);
  assert.equal(originOf(null), null);
  assert.equal(originOf(undefined), null);
  // Every product ticket on the board is this case, legitimately.
  assert.equal(originOf(["app-linux-agent", "install", "4.x"]), null);
});

test("originOf ignores a bare prefix with nothing after it", () => {
  // `from-` names no source. Rendering an empty capsule would assert that an
  // origin was recorded when the tag says nothing at all.
  assert.equal(originOf(["from-"]), null);
  assert.equal(originOf(["from-", "from-si"]).key, "si");
});

test("originOf renders an origin the registry gained after this code", () => {
  // The label is DERIVED from the tag, not looked up in a fixed map, so a
  // seventh source added to tags.json shows up the day it is registered. A map
  // would drop it silently, and a row that hides an origin it does not
  // recognise is worse than one showing an unfamiliar word.
  const o = originOf(["from-reseller"]);
  assert.equal(o.label, "reseller");
  assert.match(o.title, /reseller/);
});

test("originOf reports two origins as a conflict rather than picking one", () => {
  // A case reached us from ONE place. Two tags is a hand-edit that needs
  // fixing, and silently showing the first would hide it behind a chip that
  // looks exactly like a correct one.
  const o = originOf(["from-portal", "from-sales"]);
  assert.deepEqual(o.others, ["from-sales"]);
  assert.match(o.title, /CONFLICT/);
  assert.match(o.title, /from-portal, from-sales/);
});

test("originOf tolerates the shapes a hand-edited file produces", () => {
  assert.equal(originOf(["  from-ops  "]).key, "ops");
  assert.equal(originOf([null, undefined, 7, "from-si"]).key, "si");
  // Not an origin: the prefix has to start the tag.
  assert.equal(originOf(["not-from-sales"]), null);
});

test("originOf treats a repeated origin as one, not a conflict", () => {
  // A hand-edit that lists the same source twice is redundant, not
  // contradictory. Reporting it as a conflict would cry wolf on the signal
  // that is supposed to mean "this file needs fixing". (commit-review 002073a)
  const o = originOf(["from-ops", "from-ops"]);
  assert.deepEqual(o.others, []);
  assert.equal(o.label, "ops");
  assert.doesNotMatch(o.title, /CONFLICT/);
  // Two DIFFERENT origins are still a conflict.
  assert.deepEqual(originOf(["from-ops", "from-ops", "from-si"]).others, ["from-si"]);
});
