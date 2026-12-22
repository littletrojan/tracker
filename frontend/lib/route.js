// URL <-> board state.
//
// WHY. Everything used to live at one URL, so there was no way to send someone
// "this ticket" or "this filtered view" — you had to describe it in prose and
// hope they reproduced it. That got worse once the board was published to a
// mirror other people read.
//
// WHAT RESOLVES AN ITEM. A feature's REF (F18), never its slug: the ref is
// assigned once and never reused, while the slug is the directory name and
// changes if the feature is renamed — which would silently break every link
// anyone had shared. Anything after the ref is decoration:
//
//     /feature/F18-portal-controlled-downgrade-policy   ==  /feature/F18
//
// A ticket needs BOTH parts. Ticket ids are allocated per feature, so "#91" is
// ambiguous on its own — F18 had its own #01-#06 until they were renumbered into
// the backlog. The qualified form is what the drawer already shows: F01-91.
//
// NO SERVER WORK. The Go handler already falls back to index.html for unknown
// paths and Next emits absolute asset URLs, so nested paths just work. This
// reads location directly rather than involving Next's router, which does not
// do dynamic routes under `output: export`.

// A VIEW ID IS A URL, SO IT OUTLIVES ITS LABEL. The releases view is labelled
// "Product lines" in the nav (renamed 2026-12-16: a cases line's month is a
// bucket of customer cases, not a release). The path stays /releases, because
// links to it are already in tickets, docs and the read-only mirror, and a
// cosmetic rename is no reason to break them.
const VIEWS = ["queue", "features", "board", "releases", "fleet", "fields", "performance", "minutes", "review", "settings"];

/** Split "F01-91" into its parts. Case-insensitive on the ref. */
export function parseTicketRef(s) {
  const m = /^([Ff]\d+)-(\d+)$/.exec(String(s || "").trim());
  if (!m) return null;
  return { ref: m[1].toUpperCase(), id: m[2] };
}

/** "F18-anything-after" -> "F18". Returns null if it is not a ref at all. */
export function parseFeatureRef(s) {
  const m = /^([Ff]\d+)(?:-.*)?$/.exec(String(s || "").trim());
  return m ? m[1].toUpperCase() : null;
}

/**
 * parseRoute(pathname, search) -> route
 *
 * Tolerant on input, canonical on output: `/ticket/f01-91` and a slug in place
 * of a ref both resolve, and the caller replaceState()s to the canonical form so
 * a shared link tidies itself up in the address bar.
 */
export function parseRoute(pathname = "/", search = "") {
  const segs = String(pathname).split("/").filter(Boolean).map(decodeURIComponent);
  const params = new URLSearchParams(search || "");
  const route = {
    view: "queue",
    featureRef: null,     // F01 — which board
    featureSlug: null,    // only when the URL used a slug instead of a ref
    openFeature: null,    // F18 — open this feature's spec drawer
    ticketId: null,       // 91
    release: null,        // { product, version }
    settingsTab: null,
    reviewTab: null,       // live | findings | ticket
    reviewTicket: null,    // { ref, id } — which ticket's reviews to show
    releasesLine: null,    // agent-3.x — which line the Product lines page filters to
    minuteId: null,        // 2026-12-16-tech-meeting — which set of minutes is open
    fieldsLine: null,      // linux-ebpf — which product line's field reference
    perfLine: null,        // agent-3.x — which product line's performance
    query: params.get("q") || "",
    line: params.get("line") || "all",
    statuses: (params.get("status") || "").split(",").map((s) => s.trim()).filter(Boolean),
    notFound: null,       // set by the caller when a target does not resolve
  };

  const head = (segs[0] || "").toLowerCase();

  switch (head) {
    // "/" is the task queue: the question people open the tracker with. Features is
    // the intake list, which is a different question and keeps its own path.
    case "":
    case "queue":
      route.view = "queue";
      break;

    case "features":
      route.view = "features";
      break;

    case "feature": {
      route.view = "features";
      const raw = segs[1] || "";
      const ref = parseFeatureRef(raw);
      if (ref) route.openFeature = ref;
      else if (raw) route.featureSlug = raw;   // tolerated: a slug
      break;
    }

    case "board": {
      route.view = "board";
      // `?feature=` is TOLERATED, never emitted: links to it exist in notes and
      // chat histories, and a URL that is silently ignored (which is what this
      // was) is worse than one that is refused. formatRoute always writes the
      // path form, so the address bar tidies itself on arrival.
      const raw = segs[1] || params.get("feature") || "";
      if (raw) {
        const ref = parseFeatureRef(raw);
        if (ref) route.featureRef = ref;
        else route.featureSlug = raw;
      }
      break;
    }

    case "ticket": {
      route.view = "board";
      const t = parseTicketRef(segs[1] || "");
      if (t) { route.featureRef = t.ref; route.ticketId = t.id; }
      else route.notFound = { kind: "ticket", what: segs[1] || "" };
      break;
    }

    // The line FILTER on the Product lines page. A path segment, like /fields and
    // /performance, and NOT `?line=` — that parameter is the BOARD's line filter
    // (it feeds boardview), so sharing it here would mean picking a line on one
    // page silently re-filtered the other. A comment in this file used to call
    // `?line=` "the Releases page's line filter"; it never was, and that mistake
    // is why this page was the last one whose state could not be shared.
    //
    // "all" is the absence of a filter and gets no segment, so the plain
    // /releases that is already linked from tickets, docs and the mirror keeps
    // meaning exactly what it means today.
    case "releases":
      route.view = "releases";
      if (segs[1]) route.releasesLine = segs[1];
      break;

    case "fleet":
      route.view = "fleet";
      break;

    // Meeting minutes. /minutes is the history, /minutes/<id> is one record,
    // where the id is <YYYY-MM-DD>-<slug> — the record's filename stem.
    //
    // A path segment rather than `?minute=`, for the same reason as everywhere
    // else on this board: the query string already carries the ticket drawer
    // and the board's own line filter, and a record is a thing you navigate TO
    // rather than an overlay on something else.
    //
    // Not lowercased: ids the board generates already are, and the caller
    // resolves an unknown one against the real list and tidies the address bar.
    case "minutes":
      route.view = "minutes";
      if (segs[1]) route.minuteId = segs[1];
      break;

    // The product line is a path segment, not `?line=`, because that parameter
    // already means the BOARD's line filter and the two would collide in a shared
    // link. (This comment used to say "the Releases page's"; it was wrong — that
    // page kept its filter in local state and put nothing in the URL at all.)
    // `/fields` alone lets the page pick its own default.
    case "fields":
      route.view = "fields";
      if (segs[1]) route.fieldsLine = segs[1].toLowerCase();
      break;

    // Same shape and the same reason as /fields: a PATH segment, not `?line=`,
    // because that parameter already means the Product lines page's filter and
    // the two would collide in a shared link. `/performance` alone lets the page
    // pick its own default, so every link that exists today keeps working.
    //
    // NOT lowercased here. Ids the UI generates are lowercase (slugifyLine), but
    // one written into products.json by hand need not be, and lowercasing a
    // segment that happens to carry a capital would turn a valid line into a
    // 404. The caller resolves it against the real ids, case-insensitively, and
    // formatRoute then writes the canonical id back — tolerant on input,
    // canonical on output, as everything else in this file is.
    case "performance":
      route.view = "performance";
      if (segs[1]) route.perfLine = segs[1];
      break;

    case "release": {
      route.view = "releases";
      // product and version are separate segments: `@` is legal in a path but
      // chat clients percent-encode it inconsistently when autolinking, and a
      // pasted %40 reads as broken.
      if (segs[1] && segs[2]) {
        route.release = { product: segs[1], version: segs[2] };
        // A release key is `<line>@<version>`, so the product segment IS the
        // line id — the filter a deep link arrives under is already in the
        // path and needs no second segment. Without this the chips read "All
        // lines" on a cold load of /release/<product>/<version>, which says
        // the list is unfiltered when it is about to be filtered.
        //
        // NOT lowercased, for the same reason as /performance: the caller
        // resolves it against the real ids case-insensitively and formatRoute
        // writes the canonical id back.
        //
        // The trade-off, stated because it is a real one: opening a release
        // while "All lines" is selected writes /release/<product>/<version>,
        // so RELOADING or sharing that link lands on the line rather than on
        // everything. That is the more useful of the two — the chips then say
        // why the list is short — and nothing changes inside the session,
        // because a route is only parsed on load and on popstate.
        route.releasesLine = segs[1];
      } else if (segs[1]) route.notFound = { kind: "release", what: segs[1] };
      break;
    }

    case "review": {
      // /review (live) · /review/findings · /review/F11-01 (one ticket's reviews)
      route.view = "review";
      const raw = segs[1] || "";
      if (!raw || raw.toLowerCase() === "live") {
        route.reviewTab = "live";
      } else if (raw.toLowerCase() === "findings") {
        route.reviewTab = "findings";
      } else {
        const t = parseTicketRef(raw);
        if (t) { route.reviewTab = "ticket"; route.reviewTicket = t; }
        else route.notFound = { kind: "ticket", what: raw };
      }
      break;
    }

    case "settings":
      route.view = "settings";
      route.settingsTab = (segs[1] || "").toLowerCase() || null;
      break;

    default:
      route.notFound = { kind: "page", what: head };
      break;
  }

  // The open drawer on the Releases page, as `?ticket=F01-204`.
  //
  // WHY A PARAM, when the board's ticket is a PATH. The path names what the URL
  // RESOLVES TO, and on this page that is the RELEASE — the drawer is an overlay
  // on top of it, which is the whole point of opening a ticket here (you are
  // walking a release's scope, not leaving for the board). Collapsing the
  // release must not change which ticket is open, and a param also covers
  // `/releases` itself, which a path form would need a second branch for.
  //
  // QUALIFIED (`F01-204`), never a bare id, for the same reason as `/ticket`:
  // ids are allocated per feature, so `204` alone resolves against whichever
  // feature happens to be loaded.
  if (route.view === "releases") {
    const raw = params.get("ticket");
    if (raw) {
      const t = parseTicketRef(raw);
      if (t) { route.featureRef = t.ref; route.ticketId = t.id; }
      // Never overwrite a notFound the path already reported — the release is
      // the primary target, and its failure is the more useful message.
      else if (!route.notFound) route.notFound = { kind: "ticket", what: raw };
    }
  }
  return route;
}

/**
 * formatRoute(state) -> "/path?query"
 * The inverse. Only things worth sharing go in; drawer scroll, the Done month
 * filter and the view/edit toggle are per-viewer state and stay out.
 */
export function formatRoute({
  view = "features", featureRef = null, ticketId = null, openFeature = null,
  release = null, settingsTab = null, query = "", line = "all", statuses = [],
  reviewTab = null, reviewTicket = null, fieldsLine = null, perfLine = null,
  releasesLine = null,
  minuteId = null,
} = {}) {
  let path = "/";
  if (view === "queue") {
    path = "/";
  } else if (view === "features") {
    path = openFeature ? `/feature/${openFeature}` : "/features";
  } else if (view === "board") {
    if (featureRef && ticketId) path = `/ticket/${featureRef}-${ticketId}`;
    else if (featureRef) path = `/board/${featureRef}`;
    else path = "/board";
  } else if (view === "fleet") {
    path = "/fleet";
  } else if (view === "fields") {
    path = fieldsLine ? `/fields/${fieldsLine}` : "/fields";
  } else if (view === "performance") {
    path = perfLine ? `/performance/${encodeURIComponent(perfLine)}` : "/performance";
  } else if (view === "releases") {
    // An OPEN RELEASE wins the path: it is the more specific thing the URL
    // resolves to, and the line filter is how you got there rather than what you
    // are looking at. Same reasoning as the ticket drawer being a param here.
    path = release ? `/release/${release.product}/${release.version}`
      : releasesLine && releasesLine !== "all" ? `/releases/${encodeURIComponent(releasesLine)}`
      : "/releases";
  } else if (view === "minutes") {
    path = minuteId ? `/minutes/${encodeURIComponent(minuteId)}` : "/minutes";
  } else if (view === "review") {
    path = reviewTab === "ticket" && reviewTicket
      ? `/review/${reviewTicket.ref}-${reviewTicket.id}`
      : reviewTab === "findings" ? "/review/findings" : "/review";
  } else if (view === "settings") {
    path = settingsTab ? `/settings/${settingsTab}` : "/settings";
  }

  const params = new URLSearchParams();
  // Written FIRST so the interesting part of a shared link is the part people
  // read, before the filters they do not care about.
  if (view === "releases" && featureRef && ticketId) params.set("ticket", `${featureRef}-${ticketId}`);
  if (query && query.trim()) params.set("q", query.trim());
  if (line && line !== "all") params.set("line", line);
  if (statuses && statuses.length) params.set("status", statuses.join(","));
  const qs = params.toString();
  return qs ? `${path}?${qs}` : path;
}

/** True when the two URLs differ in anything we track. */
export function routeChanged(a, b) { return a !== b; }

export const ROUTE_VIEWS = VIEWS;
