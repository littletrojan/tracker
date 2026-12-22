import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  DndContext, DragOverlay, PointerSensor, KeyboardSensor,
  useSensor, useSensors, closestCorners, useDroppable,
} from "@dnd-kit/core";
import {
  SortableContext, useSortable, arrayMove, verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { api, ConflictError, setSession, SIGNED_OUT_EVENT } from "../lib/api";
import {
  Badge, BackIcon, CloseIcon, ColumnsIcon, GearIcon, ShieldIcon, LayersIcon, MoonIcon, SunIcon, TagIcon, Comment, ExpandIcon, LockIcon,
  Markdown, PlusIcon, ReadingView, RefreshIcon, StatusSelect, ViewEditToggle,
  PRIORITIES, STATUSES, STATUS_META, PriorityChip, priorityRank,
  parseComments, bodyWithoutComments, joinBody, flipCheckbox,
} from "../lib/ui";
import { ticketInLine, ticketHasNoLine, lineCounts, ticketMatches, isFiltering, STATUS_HELP, SearchIcon, CopyLink } from "../lib/ui";
import { compileQuery, QUERY_FIELDS, QUERY_IS } from "../lib/query";
import { GATES, GATE_STATES, GATE_GLYPH, gateOf, gateStateOf, liveGates, gateBlockers } from "../lib/ui";
import { parseRoute, formatRoute } from "../lib/route";
import { resolveMinuteId } from "../lib/minutes";
import { Board, CardInner, useBoardOrder } from "../components/boardview";
import { SettingsPage } from "../components/settings";
import { QueryHelp, MirrorBadge, CreateDialog } from "../components/bits";
import { pickLandingFeature, riskBadge, laneGroups, group, resolveTicket } from "../lib/board";
import { FeatureBoard, FeatureDetail, CreateFeatureDialog } from "../components/features";
import { ReleasesPage, LinesEditor } from "../components/releases";
import FleetPage from "../components/fleet";
import FieldsPage from "../components/fields";
import PerformancePage from "../components/performance";
import MinutesPage from "../components/minutes";
import CodeReviewPage from "../components/review";
import Palette from "../components/palette";
import QueuePage from "../components/queue";
import Detail from "../components/drawer";
import Legend from "../components/legend";
import { SignInPage, PasswordForm, AccountMenu } from "../components/signin";

// Board columns (the stage axis) are per-workspace and editable; these are the
// fallback used until the workspace's set loads (and for a workspace that never
// customized them). The terminal "done" column is fixed — see the backend.
const DEFAULT_COLUMNS = [
  { id: "todo", label: "To do" },
  { id: "doing", label: "In progress" },
  { id: "review", label: "Review" },
  { id: "done", label: "Done", terminal: true },
];
const TERMINAL_STAGE = "done";

const MONTHS = ["January","February","March","April","May","June","July","August","September","October","November","December"];
// A compact signature of the feature list, so the poll only re-renders when
// something actually moved.
function featureSig(features) {
  return features.map((f) => `${f.slug}:${f.version}:${f.state}:${f.status}:${f.total}:${f.counts?.done}`).join("|");
}

// The sign-in gate (added 2026-12-22). On a board without sign-in it renders the
// board straight away, exactly as before. With sign-in, the board mounts only
// once the server says who you are, because every data request before that
// answers 401.
export default function App() {
  const [gate, setGate] = useState({ phase: "loading" }); // loading | signin | password | open
  const [notice, setNotice] = useState(null);

  useEffect(() => {
    api.config().then((c) => {
      const auth = (c && c.auth) || { enabled: false };
      if (!auth.enabled) { setSession(null); setGate({ phase: "open", user: null }); return; }
      if (!auth.user) { setSession(null); setGate({ phase: "signin" }); return; }
      setSession(auth.user);
      setGate({ phase: auth.user.mustChange ? "password" : "open", user: auth.user });
    }).catch(() => {
      // As before sign-in existed: a failed config fetch never locks you out of
      // your own board. If the board does need sign-in, the first data request
      // answers 401 and the listener below brings the form up.
      setGate({ phase: "open", user: null });
    });
  }, []);

  // A 401 while the board is open means the session ended: expired, signed out
  // in another tab, or reset on the server.
  const phaseRef = useRef(gate.phase);
  phaseRef.current = gate.phase;
  useEffect(() => {
    const ended = () => {
      setSession(null);
      // A wrong password on the sign-in form is a 401 too; only an OPEN board
      // has a session to lose.
      if (phaseRef.current !== "open") return;
      setNotice("Your session ended. Sign in again.");
      setGate({ phase: "signin" });
    };
    window.addEventListener(SIGNED_OUT_EVENT, ended);
    return () => window.removeEventListener(SIGNED_OUT_EVENT, ended);
  }, []);

  const signedIn = (user) => {
    setNotice(null);
    setSession(user);
    setGate({ phase: user.mustChange ? "password" : "open", user });
  };

  if (gate.phase === "loading") return null;
  if (gate.phase === "signin") return <SignInPage notice={notice} onSignedIn={signedIn} />;
  if (gate.phase === "password") {
    return (
      <div className="signin-page">
        <PasswordForm forced user={gate.user} onDone={signedIn} />
      </div>
    );
  }
  return (
    <Home account={gate.user}
      onSignedOut={() => { setSession(null); setNotice(null); setGate({ phase: "signin" }); }}
      onAccount={signedIn} />
  );
}

function Home({ account = null, onSignedOut, onAccount }) {
  const [workspaces, setWorkspaces] = useState([]);
  const [workspace, setWorkspace] = useState(null);
  const [columns, setColumns] = useState(DEFAULT_COLUMNS);
  // Workspace configuration is a PAGE, not an overlay. Columns and the tag
  // vocabulary used to open a translucent sheet on top of the board, stacking two
  // dense surfaces on the same pixels with the board bleeding through the one
  // being edited. settingsTab picks the section; lastWorkView is where Back goes.
  const [settingsTab, setSettingsTab] = useState("columns");
  // Code review page: which view, and (for the per-ticket view) whose reviews.
  // Live reads the worker's status file, which only exists on the machine that
  // runs the reviewer. On a mirror the tab can only ever explain itself, so the
  // page opens on Findings instead — which reads the board and works there.
  const [reviewTab, setReviewTab] = useState("live");
  const [reviewTicket, setReviewTicket] = useState(null);
  // null = no registry (nothing enforced); [] = registry that forbids everything.
  // The distinction matters, so it is preserved rather than defaulted to [].
  const [tagRegistry, setTagRegistry] = useState(null);
  const [products, setProducts] = useState([]);
  const [releasesView, setReleasesView] = useState([]);
  const [features, setFeatures] = useState([]);
  const [feature, setFeature] = useState(null);
  const [tickets, setTickets] = useState([]);
  const [ticketsFeature, setTicketsFeature] = useState(null);
  // Board filter. Display-only (see Column): it never narrows what the reorder
  // handler sees, so dragging while filtered cannot drop hidden tickets from a
  // column's persisted order.
  const [query, setQuery] = useState("");
  // Product-line filter: "all", a product id, or "none" (tickets with no line).
  const [line, setLine] = useState("all");
  // Status filter: which batons to show. Empty = all. Multi-select on purpose —
  // "what is on me" is usually "→ You" AND "Needs info", not one of them.
  const [statuses, setStatuses] = useState([]);
  const toggleStatus = (st) =>
    setStatuses((cur) => (cur.includes(st) ? cur.filter((x) => x !== st) : [...cur, st]));
  // Counts shown in the selector. Computed over ALL tickets, not the filtered
  // view, so the numbers answer "how much work is on 3.x" rather than "how much
  // of what I am already looking at".
  const lineTally = useMemo(() => lineCounts(tickets, products), [tickets, products]);
  // Status tally is scoped by the line filter, so a chip's count always equals
  // what you get by clicking it. (The line counts are deliberately NOT scoped —
  // they answer "how much work is on 3.x", a question about the whole board.)
  // "Where did my tickets go?" must be answerable from the toolbar. A board that
  // silently hides 65 of its 90 cards looks exactly like a board that lost them —
  // which is how this got reported as data loss.
  // Compiled once per keystroke and handed down, rather than re-parsed for every
  // ticket in every column.
  const compiled = useMemo(() => compileQuery(query), [query]);
  // A query that does not parse narrows nothing, so it must not count as an
  // active filter — otherwise the bar reads "0 tickets hidden by the search"
  // next to an error saying the search did not run.
  const queryActive = !compiled.isEmpty && !compiled.error;
  const queryTest = queryActive ? compiled.test : null;
  const shownCount = useMemo(
    () => tickets.filter((t) => ticketMatches(t, { queryTest, line, products, statuses })).length,
    [tickets, queryTest, line, products, statuses]);
  const filtering = isFiltering({ queryActive, line, statuses });
  const clearFilters = () => { setQuery(""); setLine("all"); setStatuses([]); };

  const statusTally = useMemo(() => {
    const product = products.find((p) => p.id === line);
    const inScope = line === "all" ? tickets
      : tickets.filter((t) => (line === "none" ? ticketHasNoLine(t, products) : ticketInLine(t, product)));
    const out = {};
    for (const t of inScope) out[t.status] = (out[t.status] || 0) + 1;
    return out;
  }, [tickets, products, line]);

  // Known statuses first, then anything else the data actually holds. A status
  // outside the vocabulary is NOT hidden: if a chip set cannot reach every
  // ticket, the counts quietly contradict the board. It also makes the drift
  // visible — these are tickets someone gave a stage value as a status.
  const statusChips = useMemo(() => {
    const extra = Object.keys(statusTally).filter((st) => !STATUSES.includes(st)).sort();
    return [...STATUSES, ...extra].filter((st) => statusTally[st]);
  }, [statusTally]);
  const [selected, setSelected] = useState(null);
  const [selectedFeature, setSelectedFeature] = useState(null);
  // "queue" (what is waiting on me) | "features" (the gate) | "board" (the work)
  // | "releases" (what shipped) | "review" (the reviewer) | "settings"
  const [view, setView] = useState("queue");
  const lastWorkView = useRef("queue");
  const [creating, setCreating] = useState(false);
  const [proposing, setProposing] = useState(false);
  // Mirror mode. The server refuses writes regardless; this exists so the UI stops
  // OFFERING them — a page full of buttons that return 403 reads as broken, not as
  // protected. Defaults to writable, so a failed config fetch never locks you out
  // of your own board.
  // Theme is a per-viewer display choice, not board data, so localStorage is the
  // right home for it. Dark is the default in CSS, which is why nothing has to
  // run before first paint; this only applies an explicit opt-out.
  const [theme, setTheme] = useState("dark");
  // Same reasoning for the board's card order (see useBoardOrder).
  const [boardOrder, setBoardOrder] = useBoardOrder();
  useEffect(() => {
    let saved = null;
    try { saved = localStorage.getItem("tracker-theme"); } catch { /* private window */ }
    if (saved === "light" || saved === "dark") {
      setTheme(saved);
      document.documentElement.setAttribute("data-theme", saved);
    }
  }, []);
  const toggleTheme = () => {
    const next = theme === "dark" ? "light" : "dark";
    setTheme(next);
    document.documentElement.setAttribute("data-theme", next);
    try { localStorage.setItem("tracker-theme", next); } catch { /* ignore */ }
  };

  // "/" focuses search, the convention everywhere from GitHub to Gmail. The box
  // being hard to find is a discoverability problem, and a keyboard route plus a
  // visible hint fixes it more reliably than making the input bigger.
  const searchRef = useRef(null);
  const [helpOpen, setHelpOpen] = useState(false);
  // Ctrl-K / ⌘K: go to something you are NOT looking at. Unlike "/", it fires
  // while typing in a field — it is how you leave the field.
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [legendOpen, setLegendOpen] = useState(false);
  useEffect(() => {
    const onKey = (e) => {
      const typing = /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName) || e.target.isContentEditable;
      if (e.key.toLowerCase() === "k" && (e.metaKey || e.ctrlKey)) {
        e.preventDefault();
        setPaletteOpen(true);
        return;
      }
      if (e.key === "/" && !typing && !e.metaKey && !e.ctrlKey) {
        e.preventDefault();
        searchRef.current?.focus();
        searchRef.current?.select();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  // ---- routing ----------------------------------------------------------
  // The URL is read once on mount and then kept in step with the board, so the
  // address bar is always a shareable description of what is on screen.
  // `pendingRoute` holds what the URL asked for until the features list has
  // loaded and a ref like F01 can be turned into a slug.
  const [pendingRoute, setPendingRoute] = useState(() =>
    (typeof window === "undefined" ? null : parseRoute(window.location.pathname, window.location.search)));
  const [notFound, setNotFound] = useState(null);
  const [openRelease, setOpenRelease] = useState(null);
  const routeReady = useRef(false);

  const [ro, setRo] = useState({ readOnly: false, mirror: {} });
  // A viewer account sees the board the way a mirror is seen: the server
  // refuses its writes, so the page stops offering them. ro.readOnly alone
  // still means "this is a mirror" (the badge).
  const readOnly = ro.readOnly || account?.role === "viewer";
  // applyRoute runs from a popstate listener with a stable identity, so it
  // reads the flag through a ref rather than closing over a stale value.
  const roRef = useRef(false);
  roRef.current = readOnly;
  const [error, setError] = useState(null);
  const [toast, setToast] = useState(null);
  const ticketsRef = useRef([]);
  ticketsRef.current = tickets;
  const featuresRef = useRef([]);
  featuresRef.current = features;

  // A refusal you have to read and act on earns longer on screen than a
  // success confirmation you only have to notice.
  const flash = (msg, warn) => { setToast({ msg, warn }); setTimeout(() => setToast(null), warn ? 6000 : 3200); };

  const reload = useCallback(async (f) => {
    if (!f) return;
    // ticketsFeature records WHICH feature the list in hand belongs to. Ids are
    // per-feature, so without it a selected id can be resolved against another
    // feature's tickets — see resolveTicket in lib/board.js.
    try { setTickets(await api.tickets(f)); setTicketsFeature(f); setError(null); }
    catch (e) { setError(e.message); }
  }, []);

  const reloadFeatures = useCallback(async () => {
    try {
      const fs = await api.features();
      if (featureSig(fs) !== featureSig(featuresRef.current)) setFeatures(fs);
      return fs;
    } catch (e) { setError(e.message); return null; }
  }, []);

  useEffect(() => {
    api.config().then((c) => setRo(c || { readOnly: false, mirror: {} })).catch(() => {});
  }, []);

  // initial load: workspaces + features, then apply whatever the URL asked for
  useEffect(() => {
    Promise.all([api.workspaces(), api.features()])
      .then(([ws, fs]) => {
        setWorkspaces(ws);
        setFeatures(fs);
        const firstWs = ws[0] || (fs[0] && fs[0].workspace) || null;
        setWorkspace(firstWs);
        const landing = pickLandingFeature(fs, firstWs);
        if (landing) setFeature(landing.slug);
        applyRoute(pendingRoute, fs);
        routeReady.current = true;
      })
      .catch((e) => setError(e.message));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // Resolve a parsed URL against the loaded features and set the board to match.
  // A ref that names nothing becomes a visible not-found rather than a blank
  // board — the mirror is pushed by hand, so a colleague's link can legitimately
  // point at a ticket this copy does not have yet.
  const applyRoute = useCallback((r, fs) => {
    if (!r) return;
    const bySlug = (slug) => fs.find((f) => f.slug === slug);
    const byRef = (ref) => fs.find((f) => (f.ref || "").toUpperCase() === ref);

    setQuery(r.query || "");
    setLine(r.line || "all");
    setStatuses(r.statuses || []);
    setNotFound(r.notFound || null);
    setOpenRelease(r.release ? `${r.release.product}@${r.release.version}` : null);
    setOpenMinuteId(r.minuteId || null);
    if (r.fieldsLine) setFieldsLine(r.fieldsLine);
    if (r.perfLine) setPerfProduct(r.perfLine);
    setReleasesLine(r.releasesLine || "all");
    if (r.settingsTab) setSettingsTab(r.settingsTab);
    if (r.view === "review") {
      setReviewTab(r.reviewTab || (roRef.current ? "findings" : "live"));
      setReviewTicket(r.reviewTicket || null);
      // A per-ticket link names a feature ref, which only resolves once the
      // features have loaded — the same reason board links wait for them.
      if (r.reviewTicket && !byRef(r.reviewTicket.ref)) {
        setNotFound({ kind: "ticket", what: `${r.reviewTicket.ref}-${r.reviewTicket.id}` });
      }
      setView("review");
      return;
    }

    const target = r.featureRef ? byRef(r.featureRef)
                 : r.featureSlug ? bySlug(r.featureSlug) : null;

    if (r.view === "board") {
      if ((r.featureRef || r.featureSlug) && !target) {
        setNotFound({ kind: "feature", what: r.featureRef || r.featureSlug });
      } else if (target) {
        setFeature(target.slug);
        setWorkspace(target.workspace);
      }
      // ASSIGNED, not just set-when-present. This used to be `if (r.ticketId)`,
      // which made the URL authoritative for OPENING a ticket and silent about
      // closing one: Back off /ticket/F01-91 restored /board/F01 in the address
      // bar and left the drawer on screen, so the URL you would then copy named
      // a board while showing a ticket. popstate is the only writer here, and it
      // has to be able to say "nothing open".
      //
      // AND only when the feature RESOLVED. Ids are per-feature, so a ref that
      // names nothing (a stale or mistyped link) would otherwise select that id
      // against whatever feature is loaded — showing a different feature's #204
      // while the banner says F99-204 was not found. (commit-review 39d7ffc)
      setSelected(target && r.ticketId ? r.ticketId : null);
      setView("board");
      return;
    }
    if (r.view === "releases") {
      // A release link can carry an open drawer. Resolving it needs the same
      // feature lookup the board does: ids are per-feature, and the drawer reads
      // the tickets loaded for `feature`.
      if (r.ticketId) {
        if (target) { setFeature(target.slug); setWorkspace(target.workspace); }
        else setNotFound({ kind: "ticket", what: `${r.featureRef || ""}-${r.ticketId}` });
      }
      // Same guard as the board branch: an unresolved ref selects nothing, or a
      // shared case link would quietly show the wrong case.
      setSelected(target && r.ticketId ? r.ticketId : null);
      setView("releases");
      return;
    }
    if (r.view === "features") {
      if (r.openFeature || r.featureSlug) {
        const f = r.openFeature ? byRef(r.openFeature) : bySlug(r.featureSlug);
        if (f) setSelectedFeature(f.slug);
        else setNotFound({ kind: "feature", what: r.openFeature || r.featureSlug });
      }
      setView("features");
      return;
    }
    setView(r.view);
  }, []);

  // Back/forward must work, so popstate re-applies the URL rather than being
  // ignored (which would leave the address bar lying about the screen).
  useEffect(() => {
    const onPop = () => applyRoute(parseRoute(window.location.pathname, window.location.search), featuresRef.current);
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, [applyRoute]);

  useEffect(() => { reload(feature); }, [feature, reload]);

  // Column set is per-workspace; (re)load it whenever the workspace changes.
  useEffect(() => {
    if (!workspace) return;
    api.columns(workspace).then(setColumns).catch(() => setColumns(DEFAULT_COLUMNS));
    api.tags(workspace).then(setTagRegistry).catch(() => setTagRegistry(null));
  }, [workspace]);

  // The fleet snapshot (per workspace). Loaded on demand rather than at startup:
  // most boards have none, and the page is the only thing that reads it.
  const [fleet, setFleet] = useState(null);
  // A failed load is NOT an absent snapshot. Absence is a fact about the fleet
  // ("nobody has scanned yet"); a 5xx, a dropped connection, or the server
  // refusing a corrupt file are facts about THIS REQUEST. Collapsing them into
  // {present:false} made every one of them render as "No scan recorded" — the
  // single reading this page exists to prevent. So the error gets its own state
  // and its own panel, and never reaches staleness().
  const [fleetError, setFleetError] = useState(null);
  // Guards a slow response for workspace A landing after the user moved to B,
  // which would print A's counts under B's heading.
  const fleetReq = useRef(0);
  // The trend is loaded BESIDE the snapshot, never instead of it: a board can
  // have a capture and no history (the first one ever taken), and the page has
  // to render the snapshot in that case rather than wait. A failed history is
  // therefore not a page error — the headline counts still come from the
  // snapshot, and the trend sections say they are unavailable.
  const [fleetHistory, setFleetHistory] = useState(null);
  const loadFleet = useCallback(async (ws) => {
    if (!ws) return;
    const seq = ++fleetReq.current;
    setFleet(null); setFleetError(null); setFleetHistory(null);
    try {
      const f = await api.fleet(ws);
      if (seq === fleetReq.current) setFleet(f);
    } catch (e) {
      if (seq === fleetReq.current) setFleetError(e.message || "the request failed");
    }
    try {
      const h = await api.fleetHistory(ws);
      if (seq === fleetReq.current) setFleetHistory(h);
    } catch {
      // Left null: the page says the trend could not be read, and the counts
      // above it are unaffected.
      if (seq === fleetReq.current) setFleetHistory({ present: false, failed: true, captures: [] });
    }
  }, []);
  useEffect(() => { if (view === "fleet") loadFleet(workspace); }, [view, workspace, loadFleet]);

  // Meeting minutes (F31). Two requests, for the same reason the field reference
  // has two: the list carries metadata only, so the history renders without
  // pulling every meeting's text, and one record is fetched when it is opened.
  const [minutes, setMinutes] = useState(null);
  const [openMinuteId, setOpenMinuteId] = useState(null);
  const [openMinute, setOpenMinute] = useState(null);
  // A failed load is not an empty history, exactly as on the Fleet page: "no
  // minutes recorded" is a fact about the board, a 500 is a fact about this
  // request, and rendering the second as the first would quietly say nobody
  // holds a meeting here.
  const [minutesError, setMinutesError] = useState(null);
  const [minutesBusy, setMinutesBusy] = useState(false);
  const minutesReq = useRef(0);
  const minuteReq = useRef(0);

  const loadMinutes = useCallback(async (ws) => {
    if (!ws) return;
    const seq = ++minutesReq.current;
    setMinutesError(null);
    try {
      const list = await api.minutes(ws);
      if (seq === minutesReq.current) setMinutes(Array.isArray(list) ? list : []);
    } catch (e) {
      if (seq === minutesReq.current) { setMinutes(null); setMinutesError(e.message || "the request failed"); }
    }
  }, []);

  const loadMinute = useCallback(async (ws, id) => {
    if (!ws || !id) { setOpenMinute(null); return; }
    const seq = ++minuteReq.current;
    try {
      const m = await api.minute(ws, id);
      if (seq === minuteReq.current) setOpenMinute(m);
    } catch (e) {
      if (seq === minuteReq.current) {
        setOpenMinute(null);
        // A 404 is already stated once, by the not-found banner the resolve
        // effect raises. Saying it again here as a page error reads as two
        // separate problems. Anything else IS a second problem, and shows.
        if (e.status !== 404) setMinutesError(e.message || "the request failed");
      }
    }
  }, []);

  useEffect(() => { if (view === "minutes") loadMinutes(workspace); }, [view, workspace, loadMinutes]);
  useEffect(() => {
    if (view === "minutes" && openMinuteId) loadMinute(workspace, openMinuteId);
    else setOpenMinute(null);
  }, [view, workspace, openMinuteId, loadMinute]);

  // The URL is tolerant on input and canonical on output: an id that differs
  // only in case is rewritten to the real one, and an id that matches nothing
  // SAYS SO rather than silently showing the history. A deep link that quietly
  // does nothing is indistinguishable from a broken board.
  //
  // Guarded on a loaded, non-empty list — resolving against an unloaded one
  // would drop every deep link on first paint.
  useEffect(() => {
    if (view !== "minutes" || !openMinuteId || !minutes || !minutes.length) return;
    const real = resolveMinuteId(minutes, openMinuteId);
    if (real && real !== openMinuteId) setOpenMinuteId(real);
    else if (!real) setNotFound({ kind: "minutes", what: openMinuteId });
  }, [view, openMinuteId, minutes]);

  // Both writes reload the list as well as the record: the badges in the
  // history are derived from the same fields, so refreshing only the open one
  // would leave the row behind it stating the old visibility.
  const patchOpenMinute = useCallback(async (fn) => {
    if (!openMinuteId) return;
    setMinutesBusy(true); setMinutesError(null);
    try {
      await fn();
      await loadMinute(workspace, openMinuteId);
      await loadMinutes(workspace);
    } catch (e) {
      setMinutesError(e.message || "the change was refused");
    } finally { setMinutesBusy(false); }
  }, [openMinuteId, workspace, loadMinute, loadMinutes]);

  // The field reference (F30). Two requests: the index of recorded lines, and one
  // line's fields. They are separate because the three lines together are ~580 KB
  // of rows and a page that opens on one line should not pay for the other two.
  const [fieldsIndex, setFieldsIndex] = useState(null);
  const [fieldsLine, setFieldsLine] = useState(null);
  const [fieldsData, setFieldsData] = useState(null);
  // Same rule as the fleet snapshot: a failed request is a fact about the request,
  // not about whether a reference exists, and must not render as "none recorded".
  const [fieldsError, setFieldsError] = useState(null);
  const fieldsReq = useRef(0);
  const loadFields = useCallback(async (ws, line) => {
    if (!ws) return;
    const seq = ++fieldsReq.current;
    setFieldsError(null);
    try {
      const idx = await api.fields(ws);
      if (seq !== fieldsReq.current) return;
      setFieldsIndex(idx);
      // Default to the line the URL asked for, else the first real product line.
      // `_unattributed` sorts first and is the generator's leftovers bucket — fields
      // it could not attribute to a line — so opening on it would show the one list
      // that is not a product. A leading underscore marks those.
      // Then prefer the line we build. Alphabetical order would open on collector,
      // which is the fallback collector on its way out, and the question people
      // bring to this page is about the sensor we ship. Spec decision 3 says the
      // same: start with Linux eBPF.
      const lines = idx.lines || [];
      const preferred = lines.find((l) => l.line === "linux-ebpf")
        || lines.find((l) => !l.line.startsWith("_"))
        || lines[0];
      const want = line && lines.some((l) => l.line === line) ? line : preferred?.line || null;
      setFieldsLine(want);
      if (!want) { setFieldsData(null); return; }
      setFieldsData(null);
      const rec = await api.fields(ws, want);
      if (seq === fieldsReq.current) setFieldsData(rec);
    } catch (e) {
      if (seq === fieldsReq.current) setFieldsError(e.message || "the request failed");
    }
  }, []);
  useEffect(() => { if (view === "fields") loadFields(workspace, fieldsLine); },
    // fieldsLine is deliberately NOT a dependency: changing the line is handled by
    // selectFieldsLine, and listing it here would reload the index on every switch.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [view, workspace, loadFields]);
  const selectFieldsLine = useCallback(async (ws, line) => {
    const seq = ++fieldsReq.current;
    setFieldsLine(line); setFieldsData(null); setFieldsError(null);
    try {
      const rec = await api.fields(ws, line);
      if (seq === fieldsReq.current) setFieldsData(rec);
    } catch (e) {
      if (seq === fieldsReq.current) setFieldsError(e.message || "the request failed");
    }
  }, []);

  // One product line's performance series (F28-02), loaded on demand: most lines
  // have no record at all, and only this page reads them.
  const [perfProduct, setPerfProduct] = useState("");
  // The Product lines page's filter. Lifted out of that component so the router
  // can carry it; "all" means no filter and writes no segment.
  const [releasesLine, setReleasesLine] = useState("all");
  const [perfSeries, setPerfSeries] = useState(null);
  // A failed load is NOT "nothing recorded", exactly as with the fleet snapshot.
  // Absence is a fact about the LINE ("nobody has measured it"); a 5xx or a
  // dropped connection is a fact about this request, and collapsing the two
  // would render every failure as "never measured" — the one reading this page
  // exists to prevent.
  const [perfError, setPerfError] = useState(null);
  // Guards a slow response for line A landing after the reader picked B.
  const perfReq = useRef(0);
  const loadPerf = useCallback(async (ws, product) => {
    if (!ws || !product) { setPerfSeries(null); return; }
    const seq = ++perfReq.current;
    setPerfSeries(null); setPerfError(null);
    try {
      const d = await api.perfSeries(ws, product);
      if (seq === perfReq.current) setPerfSeries(d);
    } catch (e) {
      if (seq === perfReq.current) setPerfError(e.message || "the request failed");
    }
  }, []);
  // The field capture (F28-04) is per WORKSPACE, not per line: one file holds
  // every version group, and the page filters it per line. So it is loaded on the
  // workspace and not refetched when the reader switches lines.
  const [fleetPerf, setFleetPerf] = useState(null);
  // Its own error, deliberately. A capture that fails to load must not blank the
  // reference series, which is a different record from a different file and is
  // still worth reading — so this is reported inside the Field section alone.
  const [fleetPerfError, setFleetPerfError] = useState(null);
  const loadFleetPerf = useCallback(async (ws) => {
    if (!ws) { setFleetPerf(null); return; }
    setFleetPerfError(null);
    try {
      setFleetPerf(await api.fleetPerf(ws));
    } catch (e) {
      setFleetPerf(null);
      setFleetPerfError(e.message || "the request failed");
    }
  }, []);

  // The line defaults to the first one the workspace has; picking one is sticky
  // until the workspace changes under it.
  useEffect(() => {
    if (view !== "performance") return;
    const ids = (products || []).map((p) => p.id);
    // WAIT FOR THE LINES. Without this, an arrival at /performance/agent-3.x runs
    // this once while products is still empty, finds agent-3.x in a list of
    // nothing, and resets the selection to "" — destroying the line the shared
    // link named before the data it names arrives.
    if (!ids.length) return;
    // Case-insensitive, then canonical: a link whose segment carries a capital
    // still resolves, and the address bar tidies itself to the real id.
    const named = ids.find((id) => id.toLowerCase() === String(perfProduct).toLowerCase());
    const pick = named || ids[0] || "";
    if (pick !== perfProduct) setPerfProduct(pick);
    if (pick) loadPerf(workspace, pick);
  }, [view, workspace, products, perfProduct, loadPerf]);
  useEffect(() => {
    if (view === "performance") loadFleetPerf(workspace);
  }, [view, workspace, loadFleetPerf]);

  // A LINK TO A LINE THAT NO LONGER EXISTS STILL OPENS THE PAGE. Without this,
  // /releases/agent-2.x -- a link anyone could have shared before that line was
  // removed -- renders an empty list reading "No releases for this line yet,
  // create one with New release", which invites a release on a line that is not
  // there. Unknown resolves to "all" and the address bar tidies itself, exactly
  // as an unknown /performance line does.
  //
  // Guarded on products being loaded, for the same reason as the performance
  // selector: run it while the list is still empty and every named line looks
  // unknown, so a good link would be thrown away before its data arrives.
  useEffect(() => {
    if (view !== "releases" || releasesLine === "all") return;
    const ids = (products || []).map((p) => p.id);
    if (!ids.length) return;
    const named = ids.find((id) => id.toLowerCase() === String(releasesLine).toLowerCase());
    if (named !== releasesLine) setReleasesLine(named || "all");
  }, [view, products, releasesLine]);

  // Picking a line closes an open release that is NOT on that line.
  //
  // formatRoute lets an open release win the path, because /release/<product>/
  // <version> is the more specific thing the URL resolves to. The cost is that
  // while one is open the line filter has nowhere to go: clicking a chip on
  // /release/sensor-config/1.8.0.1 changed the list but left the address bar
  // untouched, so the whole feature looked dead on exactly the page a shared
  // link lands you on. The release is not in the filtered list anyway once
  // another line is chosen, so closing it is what the click already meant.
  //
  // "all" is the exception and stays open: widening the filter keeps the
  // release in the list, its path is still the right one, and "all" has no
  // segment of its own to write.
  const pickReleasesLine = useCallback((id) => {
    setReleasesLine(id);
    setOpenRelease((cur) => (cur && id !== "all" && cur.split("@")[0] !== id ? null : cur));
  }, []);

  // Product lines + the joined releases view (per workspace).
  const loadReleases = useCallback(async (ws) => {
    if (!ws) return;
    try {
      const [ps, rv] = await Promise.all([api.products(ws), api.releases(ws)]);
      setProducts(ps); setReleasesView(rv);
    } catch (e) { setError(e.message); }
  }, []);
  useEffect(() => { loadReleases(workspace); }, [workspace, loadReleases]);
  // Refresh when opening the Releases page so ticket-assignment changes show up.
  useEffect(() => { if (view === "releases") loadReleases(workspace); }, [view, workspace, loadReleases]);

  const onCreateRelease = async (payload) => {
    try { await api.createRelease(workspace, payload); await loadReleases(workspace); flash("Release created"); return true; }
    catch (e) { flash(e.message, true); return false; }
  };
  const onPatchRelease = async (product, version, patch) => {
    try { await api.patchRelease(workspace, product, version, patch); await loadReleases(workspace); flash("Release updated"); return true; }
    catch (e) { flash(e.message, true); return false; }
  };
  const onDeleteRelease = async (product, version) => {
    try { await api.deleteRelease(workspace, product, version); await loadReleases(workspace); reload(feature); flash("Release deleted"); return true; }
    catch (e) { flash(e.message, true); return false; }
  };
  const onSaveProducts = async (list) => {
    try { const ps = await api.setProducts(workspace, list); setProducts(ps); await loadReleases(workspace); flash("Product lines saved"); return true; }
    catch (e) { flash(e.message, true); return false; }
  };
  // STAY ON THE RELEASES PAGE. Walking a release's scope one ticket at a time is
  // what this page is for — Phase 3 reconciles plan against actual, Phase 4
  // checks the production build against the record — and switching the view
  // underneath charged a round trip back for every ticket.
  //
  // The drawer never needed the board: it renders on `selectedTicket` (not on
  // the view), and the feature's tickets load from an effect keyed on `feature`
  // (not on the view). So setting the feature is all it ever required.
  //
  // The URL names BOTH: `/release/support/2026.10?ticket=F01-204` is the release
  // you are working through AND the ticket you have open on top of it.
  //
  // This replaces an earlier decision to leave the drawer out of the URL, which
  // was wrong: it is not a cosmetic address-bar question. A support case is the
  // one thing on this board people send to someone else — "check the progress
  // on this" — and the release page is where support cases are read. Leaving it
  // out meant the only shareable link was the release, and the recipient had to
  // be told which row to click.
  const openTicketFromRelease = (featureSlug, id) => {
    setFeature(featureSlug); setSelected(id);
  };
  const releaseOptions = useMemo(
    // `status` and `date` travel so a release key on a TICKET can say whether
    // the work is planned or shipped — see shipState in lib/lines.js.
    () => releasesView.map((r) => ({ key: `${r.product}@${r.version}`, product: r.product,
      version: r.version, status: r.status, date: r.date })),
    [releasesView]);

  const stageLabel = useMemo(
    () => Object.fromEntries(columns.map((c) => [c.id, c.label])), [columns]);
  const ticketCounts = useMemo(() => {
    const m = {};
    for (const t of tickets) m[t.stage] = (m[t.stage] || 0) + 1;
    return m;
  }, [tickets]);

  const saveColumns = async (cols) => {
    try {
      const saved = await api.setColumns(workspace, cols);
      setColumns(saved);
      reload(feature);       // reassignment may have moved tickets
      reloadFeatures();
      flash("Columns saved");
    } catch (e) { flash(e.message, true); }
  };

  const saveTags = async (tags) => {
    try {
      const saved = await api.setTags(workspace, tags);
      setTagRegistry(saved);
      flash("Tag vocabulary saved");
    } catch (e) { flash(e.message, true); }
  };

  // Settings is a destination, so entering it remembers where you came from and
  // the Back button returns there — leaving the board exactly as you left it.
  const openSettings = (tab) => {
    if (view !== "settings") lastWorkView.current = view;
    if (tab) setSettingsTab(tab);
    setSelected(null); setSelectedFeature(null);
    setView("settings");
  };

  // poll for out-of-band edits — tickets on the board, features always (a
  // feature's spec.md is edited from the terminal just like a ticket is)
  useEffect(() => {
    let alive = true;
    const check = async () => {
      if (!alive) return;
      reloadFeatures();
      if (!feature || view !== "board") return;
      try {
        const m = await api.versions(feature);
        const cur = ticketsRef.current;
        const changed = Object.keys(m).length !== cur.length || cur.some((t) => m[t.id] !== t.version);
        if (alive && changed) reload(feature);
      } catch { /* ignore */ }
    };
    const iv = setInterval(check, 2500);
    const onFocus = () => check();
    window.addEventListener("focus", onFocus);
    return () => { alive = false; clearInterval(iv); window.removeEventListener("focus", onFocus); };
  }, [feature, view, reload, reloadFeatures]);

  const featuresInWs = features.filter((f) => f.workspace === workspace);

  const changeWorkspace = (ws) => {
    setWorkspace(ws);
    setSelected(null);
    setSelectedFeature(null);
    const landing = pickLandingFeature(features, ws, columns);
    setFeature(landing ? landing.slug : null);
  };

  const applyPatch = async (id, patch) => {
    try {
      const updated = await api.patch(feature, id, patch);
      setTickets((ts) => ts.map((t) => (t.id === id ? updated : t)));
      return updated;
    } catch (e) {
      if (e instanceof ConflictError) {
        if (e.current) setTickets((ts) => ts.map((t) => (t.id === id ? e.current : t)));
        flash("Ticket changed on disk — reloaded. Reapply your change.", true);
        return null;
      }
      flash(e.message, true);
      throw e;
    }
  };

  const persistReorder = async (columns) => {
    try { setTickets(await api.reorder(feature, columns)); }
    catch (e) { flash(e.message, true); reload(feature); }
  };

  const setStatus = (t, status) => applyPatch(t.id, { version: t.version, status });

  /* ---------- feature-level actions ---------- */

  const applyFeaturePatch = async (slug, patch) => {
    try {
      const updated = await api.patchFeature(slug, patch);
      setFeatures((fs) => fs.map((f) => (f.slug === slug ? { ...updated, body: "" } : f)));
      return updated;
    } catch (e) {
      if (e instanceof ConflictError) {
        await reloadFeatures();
        flash("Spec changed on disk — reloaded. Reapply your change.", true);
        return null;
      }
      flash(e.message, true);
      await reloadFeatures();
      return null;
    }
  };

  const moveFeature = async (f, state) => {
    const updated = await applyFeaturePatch(f.slug, { version: f.version, state });
    if (updated) flash(`${updated.title} → ${state}`);
  };

  const setFeatureStatus = (f, status) => applyFeaturePatch(f.slug, { version: f.version, status });

  // The one-becomes-many step: an accepted feature is opened on the ticket board
  // with the create dialog already up.
  const splitIntoTickets = (f) => {
    setSelectedFeature(null);
    setFeature(f.slug);
    setView("board");
    setCreating(true);
  };

  const openBoard = (slug) => {
    setSelectedFeature(null);
    setFeature(slug);
    setView("board");
  };

  const selectedTicket = resolveTicket(tickets, ticketsFeature, feature, selected);
  const currentFeature = features.find((f) => f.slug === feature) || null;

  // ---- keep the URL in step -------------------------------------------------
  // PUSH for navigation (opening a ticket, switching view) so Back closes what
  // you opened. REPLACE for filters, or Back would walk backwards through every
  // keystroke in the search box instead of leaving the page.
  const selectedFeatureObj = features.find((f) => f.slug === selectedFeature) || null;
  const url = formatRoute({
    view,
    // The Releases page carries an open ticket too (as `?ticket=F01-204`), so a
    // link to a case you are working through is shareable — which is the whole
    // reason the URL is kept in step at all. See the note on
    // openTicketFromRelease.
    featureRef: view === "board" || view === "releases" ? (currentFeature?.ref || null) : null,
    ticketId: (view === "board" || view === "releases") && selected ? selected : null,
    openFeature: view === "features" ? (selectedFeatureObj?.ref || null) : null,
    release: view === "releases" && openRelease
      ? { product: openRelease.split("@")[0], version: openRelease.split("@")[1] } : null,
    settingsTab: view === "settings" ? settingsTab : null,
    reviewTab: view === "review" ? reviewTab : null,
    reviewTicket: view === "review" ? reviewTicket : null,
    fieldsLine: view === "fields" ? fieldsLine : null,
    perfLine: view === "performance" ? perfProduct : null,
    releasesLine: view === "releases" ? releasesLine : null,
    minuteId: view === "minutes" ? openMinuteId : null,
    query, line, statuses,
  });
  const navKey = `${view}|${currentFeature?.ref || ""}|${selected || ""}|${selectedFeatureObj?.ref || ""}|${openRelease || ""}|${view === "settings" ? settingsTab : ""}|${view === "review" ? `${reviewTab}:${reviewTicket?.ref || ""}-${reviewTicket?.id || ""}` : ""}|${view === "fields" ? fieldsLine || "" : ""}|${view === "performance" ? perfProduct || "" : ""}|${view === "releases" ? releasesLine || "" : ""}|${view === "minutes" ? openMinuteId || "" : ""}`;
  const lastNavKey = useRef(navKey);
  useEffect(() => {
    if (!routeReady.current || typeof window === "undefined") return;
    if (window.location.pathname + window.location.search === url) return;
    const isNav = lastNavKey.current !== navKey;
    lastNavKey.current = navKey;
    window.history[isNav ? "pushState" : "replaceState"]({}, "", url);
  }, [url, navKey]);

  return (
    <>
      {/* App bar: identity, where you are, and the actions that exist in every
          view. Per-view controls moved to the context bar below, so this row no
          longer grows a button every time a view gains a feature. */}
      <header className="appbar">
        <div className="brand">
          <span className="dot" />
          tracker
        </div>

        <div className="viewtoggle" role="tablist" aria-label="View">
          <button role="tab" aria-selected={view === "queue"}
            className={view === "queue" ? "on" : ""}
            onClick={() => { setSelected(null); setSelectedFeature(null); setView("queue"); }}>Task queue</button>
          <button role="tab" aria-selected={view === "features"}
            className={view === "features" ? "on" : ""}
            onClick={() => { setSelected(null); setView("features"); }}>Features</button>
          <button role="tab" aria-selected={view === "board"}
            className={view === "board" ? "on" : ""}
            onClick={() => { setSelectedFeature(null); setView("board"); }}>Board</button>
          <button role="tab" aria-selected={view === "releases"}
            className={view === "releases" ? "on" : ""}
            onClick={() => { setSelected(null); setSelectedFeature(null); setView("releases"); }}>Product lines</button>
          {/* Next to the product lines on purpose: a release says what we CLAIM to support,
              this says what customers actually run. The two are read together. */}
          <button role="tab" aria-selected={view === "fleet"}
            className={view === "fleet" ? "on" : ""}
            onClick={() => { setSelected(null); setSelectedFeature(null); setView("fleet"); }}>Fleet</button>
          <button role="tab" aria-selected={view === "fields"}
            className={view === "fields" ? "on" : ""}
            onClick={() => { setSelected(null); setSelectedFeature(null); setView("fields"); }}>Fields</button>
          {/* Beside Releases and Fleet because it answers the third question of
              the same kind: a release says what we CLAIM, Fleet says what
              customers RUN, this says what it COSTS. */}
          <button role="tab" aria-selected={view === "performance"}
            className={view === "performance" ? "on" : ""}
            onClick={() => { setSelected(null); setSelectedFeature(null); setView("performance"); }}>Performance</button>
          {/* Minutes sits at the end of the "what do we know" run rather than
              beside the board: it is the record a decision came from, which is
              what someone opens when a ticket does not explain itself. */}
          <button role="tab" aria-selected={view === "minutes"}
            className={view === "minutes" ? "on" : ""}
            onClick={() => { setSelected(null); setSelectedFeature(null); setView("minutes"); }}>Minutes</button>
          {/* The reviewer's own page. Next to Releases because that is the other
              view people open to ask "is this fit to ship", rather than under
              Settings, where only the worker's health used to live. */}
          <button role="tab" aria-selected={view === "review"}
            className={view === "review" ? "on" : ""}
            onClick={() => {
              setSelected(null); setSelectedFeature(null);
              if (readOnly && reviewTab === "live") setReviewTab("findings");
              setView("review");
            }}>Code review</button>
        </div>

        <div className="spacer" />
        {workspaces.length > 1 && (
          <select value={workspace || ""} onChange={(e) => changeWorkspace(e.target.value)} aria-label="Workspace" title="Workspace">
            {workspaces.map((w) => <option key={w} value={w}>{w}</option>)}
          </select>
        )}
        <button className="btn btn-ghost"
          onClick={() => (view === "board" ? reload(feature) : view === "releases" ? loadReleases(workspace)
            : view === "fleet" ? loadFleet(workspace)
            : view === "fields" ? loadFields(workspace, fieldsLine)
            : view === "performance" ? (loadPerf(workspace, perfProduct), loadFleetPerf(workspace)) : reloadFeatures())}
          aria-label="Refresh" title="Refresh"><RefreshIcon /></button>
        <button className="btn btn-ghost" onClick={() => setLegendOpen(true)}
          aria-label="What the symbols mean" title="What the symbols mean">?</button>
        <button className="btn btn-ghost" onClick={toggleTheme}
          aria-label={theme === "dark" ? "Switch to light theme" : "Switch to dark theme"}
          title={theme === "dark" ? "Switch to light theme" : "Switch to dark theme"}>
          {theme === "dark" ? <SunIcon /> : <MoonIcon />}
        </button>
        {/* Labelled, not a bare glyph. A gear alone is only legible to someone who
            already knows what is behind it — which is nobody on their first day. */}
        {!readOnly && (
          <button className={`btn btn-ghost ${view === "settings" ? "on" : ""}`}
            onClick={() => openSettings()} aria-label="Workspace settings"
            title="Workspace settings — board columns, tag vocabulary, product lines">
            <GearIcon /><span className="btn-label">Settings</span>
          </button>
        )}
        {!readOnly && view === "features" && (
          <button className="btn btn-primary" onClick={() => setProposing(true)}><PlusIcon /> New feature</button>
        )}
        {!readOnly && view === "board" && (
          <button className="btn btn-primary" disabled={!feature} onClick={() => setCreating(true)}><PlusIcon /> New ticket</button>
        )}
        {ro.readOnly && <MirrorBadge mirror={ro.mirror} />}
        {account && <AccountMenu user={account} onSignedOut={onSignedOut} onUser={onAccount} />}
      </header>

      {/* Context bar: everything that only makes sense for the board — which feature
          you are in, and how the cards are narrowed. It absorbs the old breadcrumb
          strip, so the board gains back a row instead of carrying two. */}
      {view === "board" && (
        <div className="ctxbar">
          <button className="btn btn-ghost btn-sm" onClick={() => { setSelected(null); setView("features"); }}
            title="Back to features"><BackIcon /> Features</button>
          {currentFeature?.ref && (
            <span className="card-id feat-ref" title="Feature handle — tickets below are numbered within it">
              {currentFeature.ref}
            </span>
          )}
          {featuresInWs.length > 0 ? (
            <select className="ctx-feature" value={feature || ""} aria-label="Feature"
              onChange={(e) => { setSelected(null); setFeature(e.target.value); }}>
              {featuresInWs.map((f) => <option key={f.slug} value={f.slug}>{f.title}</option>)}
            </select>
          ) : <span className="crumb">no features in this workspace</span>}
          {currentFeature && (
            <span className={`state-pill state-${currentFeature.state}`}>{currentFeature.state}</span>
          )}
          <div className="spacer" />
          {/* The baton, made visible and clickable. A new person's first question
              is "what is on me?", not "what is a status?" — one click answers it,
              and answering it is how the status axis gets learned at all. */}
          {statusChips.map((st) => {
            const known = STATUSES.includes(st);
            return (
              <button key={st} className={`chip-line chip-status ${known ? "" : "unknown"}`}
                aria-pressed={statuses.includes(st)} onClick={() => toggleStatus(st)}
                title={known ? STATUS_HELP[st] : `"${st}" is not one of the five statuses — these tickets need fixing`}>
                <span className={`swatch st-${STATUS_META[st]?.cls || "triage"}`} />
                {STATUS_META[st]?.label || st}
                <span className="n">{statusTally[st]}</span>
              </button>
            );
          })}
          {statuses.length > 0 && (
            <button className="linkbtn" onClick={() => setStatuses([])}>clear</button>
          )}
          {products.length > 0 && (
            <select className="line-select" value={line} aria-label="Product line"
              onChange={(e) => setLine(e.target.value)}>
              <option value="all">All lines ({lineTally.all})</option>
              {products.map((p) => (
                <option key={p.id} value={p.id}>{p.label} ({lineTally[p.id] || 0})</option>
              ))}
              <option value="none">No line ({lineTally.none})</option>
            </select>
          )}
          <div className={`search-box ${compiled.error ? "bad" : ""}`}>
            <SearchIcon />
            <input ref={searchRef} className="board-filter" type="text" value={query}
              aria-label="Search tickets"
              aria-invalid={compiled.error ? "true" : undefined}
              placeholder="Search — try status:ready-for-human tag:3.x"
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={(e) => { if (e.key === "Escape") { setQuery(""); e.currentTarget.blur(); } }} />
            {query
              ? <button className="search-clear" onClick={() => setQuery("")} aria-label="Clear search">✕</button>
              : <kbd className="search-kbd" title="Press / to search">/</kbd>}
            <button className={`search-help-btn ${helpOpen ? "on" : ""}`} onClick={() => setHelpOpen((v) => !v)}
              aria-label="Query syntax help" title="Query syntax">?</button>
            {helpOpen && <QueryHelp onPick={(q) => { setQuery(q); setHelpOpen(false); searchRef.current?.focus(); }}
              onClose={() => setHelpOpen(false)} />}
          </div>
        </div>
      )}

      {/* A malformed query must say so. Returning zero results silently is the
          same failure as a filtered board looking like a lost one. */}
      {notFound && (
        <div className="notfound-bar" role="alert">
          <b>
            {notFound.kind === "ticket" ? `Ticket ${notFound.what || ""} not found`
              : notFound.kind === "feature" ? `Feature ${notFound.what} not found`
              : notFound.kind === "release" ? `Release ${notFound.what} needs a product and a version`
              : notFound.kind === "minutes" ? `No minutes recorded as "${notFound.what}"`
              : `No page "${notFound.what}"`}
          </b>
          {notFound.kind === "ticket" && !String(notFound.what || "").includes("-") && (
            <span>a ticket link needs its feature too, like <code>/ticket/F01-91</code> — ids are numbered per feature.</span>
          )}
          {ro.readOnly && (
            <span>This is a read-only mirror{ro.mirror?.pushedAt ? `, last pushed ${new Date(ro.mirror.pushedAt).toLocaleString()}` : ""} — it may not have this yet.</span>
          )}
          <button className="btn btn-sm" onClick={() => setNotFound(null)}>Dismiss</button>
        </div>
      )}

      {view === "board" && compiled.error && (
        <div className="query-error" role="alert">
          <b>Query error:</b> {compiled.error}
          <span>— showing everything until it parses. Press <kbd>?</kbd> for the syntax.</span>
        </div>
      )}

      {view === "board" && filtering && (
        <div className="filter-bar" role="status">
          <b>Showing {shownCount} of {tickets.length}</b>
          <span>
            {tickets.length - shownCount} ticket{tickets.length - shownCount === 1 ? "" : "s"} hidden by
            {statuses.length > 0 && " a status filter"}
            {statuses.length > 0 && (line !== "all" || query.trim()) && " +"}
            {line !== "all" && " a product-line filter"}
            {line !== "all" && query.trim() && " +"}
            {query.trim() && " the search box"}
          </span>
          <button className="btn btn-sm" onClick={clearFilters}>Show all {tickets.length}</button>
        </div>
      )}

      {error && <div className="error-bar">Error: {error}</div>}

      {view === "queue" && (
        <QueuePage workspace={workspace} features={features} columns={columns}
          onOpenTicket={(slug, id) => {
            const f = features.find((x) => x.slug === slug);
            if (f) { setWorkspace(f.workspace); setFeature(f.slug); }
            setSelectedFeature(null); setSelected(id); setView("board");
          }} />
      )}

      {view === "features" && (
        <FeatureBoard features={featuresInWs} onMove={readOnly ? null : moveFeature}
          onStatus={readOnly ? null : setFeatureStatus}
          onOpen={setSelectedFeature} onSplit={readOnly ? null : splitIntoTickets} />
      )}

      {view === "releases" && (
        <ReleasesPage workspace={workspace} products={products} releases={releasesView}
          line={releasesLine} onLine={pickReleasesLine}
          onOpenTicket={openTicketFromRelease}
          onCreateRelease={readOnly ? null : onCreateRelease}
          onPatchRelease={readOnly ? null : onPatchRelease}
          onDeleteRelease={readOnly ? null : onDeleteRelease}
          onManageLines={readOnly ? null : () => openSettings("lines")} flash={flash}
          readOnly={readOnly} openRelease={openRelease} onOpenRelease={setOpenRelease} />
      )}

      {view === "fields" && (
        <FieldsPage workspace={workspace} index={fieldsIndex} line={fieldsLine} data={fieldsData}
          error={fieldsError} onLine={(l) => selectFieldsLine(workspace, l)}
          onRefresh={() => loadFields(workspace, fieldsLine)} />
      )}

      {view === "fleet" && (
        <FleetPage workspace={workspace} fleet={fleet} history={fleetHistory} error={fleetError}
          onRefresh={() => loadFleet(workspace)} />
      )}

      {view === "minutes" && (
        <MinutesPage workspace={workspace} minutes={minutes} open={openMinute}
          loading={minutes === null && !minutesError} error={minutesError}
          busy={minutesBusy} readOnly={readOnly}
          onOpen={(id) => { setOpenMinuteId(id); if (!id) setOpenMinute(null); }}
          onConfirm={(next) => patchOpenMinute(() => api.patchMinute(workspace, openMinuteId, { confirmedPatch: next }))}
          onSetVisibility={(v) => patchOpenMinute(() => api.setMinuteVisibility(workspace, openMinuteId, v))}
          onRefresh={() => loadMinutes(workspace)} />
      )}

      {view === "performance" && (
        <PerformancePage products={products} product={perfProduct}
          onProduct={(id) => { setPerfProduct(id); loadPerf(workspace, id); }}
          series={perfSeries} error={perfError}
          fleetPerf={fleetPerf} fleetPerfError={fleetPerfError}
          onRefresh={() => { loadPerf(workspace, perfProduct); loadFleetPerf(workspace); }} />
      )}

      {view === "review" && (
        <CodeReviewPage workspace={workspace} readOnly={readOnly} features={features}
          tab={reviewTab} onTab={setReviewTab} ticket={reviewTicket} flash={flash}
          onOpenTicket={(row) => {
            const f = features.find((x) => x.slug === row.feature);
            if (f) { setWorkspace(f.workspace); setFeature(f.slug); }
            setSelected(row.ticket); setView("board");
          }} />
      )}

      {view === "board" && (
        <Board tickets={tickets} columns={columns} query={query} line={line} products={products}
          statuses={statuses} queryTest={queryTest} queryActive={queryActive}
          order={boardOrder} onOrder={setBoardOrder}
          onReorder={readOnly ? null : persistReorder}
          onStatus={readOnly ? null : setStatus} onOpen={setSelected} />
      )}

      {view === "settings" && (
        <SettingsPage tab={settingsTab} onTab={setSettingsTab} workspace={workspace}
          onBack={() => setView(lastWorkView.current)}
          columns={columns} counts={ticketCounts} onSaveColumns={saveColumns}
          registry={tagRegistry} tickets={tickets} onSaveTags={saveTags}
          products={products} onSaveProducts={onSaveProducts} />
      )}

      {selectedFeature && (
        <FeatureDetail key={selectedFeature} slug={selectedFeature}
          onClose={() => setSelectedFeature(null)} onPatch={readOnly ? null : applyFeaturePatch}
          flash={flash} onOpenBoard={openBoard} readOnly={readOnly} />
      )}

      {selectedTicket && (
        <Detail key={selectedTicket.id} feature={feature} featureRef={currentFeature?.ref} ticket={selectedTicket}
          onOpenReviews={(ref, id) => {
            // In-app, not a plain href: a full page load would drop the
            // drawer's unsaved edits and the board state with it.
            setReviewTicket({ ref, id }); setReviewTab("ticket");
            setSelected(null); setView("review");
          }}
          columns={columns} stageLabel={stageLabel} releaseOptions={releaseOptions} products={products}
          siblings={tickets} onOpenSibling={(id) => setSelected(id)}
          readOnly={readOnly}
          onClose={() => setSelected(null)} onPatch={applyPatch}
          onLocalUpdate={(t) => setTickets((ts) => ts.map((x) => (x.id === t.id ? t : x)))} flash={flash} />
      )}

      {creating && (
        <CreateDialog onClose={() => setCreating(false)} onCreate={async (payload) => {
          try {
            const t = await api.create(feature, payload);
            await reload(feature); await reloadFeatures();
            setCreating(false); setSelected(t.id);
          } catch (e) { flash(e.message, true); }
        }} />
      )}

      {proposing && (
        <CreateFeatureDialog workspace={workspace} onClose={() => setProposing(false)} onCreate={async (payload) => {
          try {
            const f = await api.createFeature(payload);
            await reloadFeatures();
            setProposing(false); setSelectedFeature(f.slug);
            flash(`Proposed "${f.title}"`);
          } catch (e) { flash(e.message, true); }
        }} />
      )}

      {legendOpen && <Legend onClose={() => setLegendOpen(false)} />}

      {paletteOpen && (
        <Palette features={features} releases={releasesView}
          onClose={() => setPaletteOpen(false)}
          onPick={(row) => {
            if (row.kind === "ticket") {
              const f = features.find((x) => x.slug === row.feature);
              if (f) { setWorkspace(f.workspace); setFeature(f.slug); }
              setSelectedFeature(null); setSelected(row.id); setView("board");
            } else if (row.kind === "feature") {
              const f = features.find((x) => x.slug === row.feature);
              if (f) setWorkspace(f.workspace);
              setSelected(null); setSelectedFeature(row.feature); setView("features");
            } else if (row.kind === "release") {
              setSelected(null); setSelectedFeature(null);
              setOpenRelease(`${row.product}@${row.version}`); setView("releases");
            }
          }} />
      )}

      {toast && <div className={`toast ${toast.warn ? "warn" : ""}`}>{toast.msg}</div>}
    </>
  );
}

// Which order the board's columns are in is a per-VIEWER display choice, like
// the theme and the release sections — not board data. "rank" is the stored
// drag order; "priority" is severity-first.

