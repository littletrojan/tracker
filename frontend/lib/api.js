import { ExistsError } from "./attachments.js";
// API client for the Go backend. In production the SPA is served same-origin by
// the Go binary (base = ""); in dev, set NEXT_PUBLIC_API_BASE to the Go server.
const BASE = process.env.NEXT_PUBLIC_API_BASE || "";

export class ConflictError extends Error {
  constructor(current) {
    super("conflict");
    this.name = "ConflictError";
    this.current = current; // the fresh server-side ticket
  }
}

// The signed-in account, when the board has sign-in (null otherwise). Set by the
// sign-in gate in pages/index.jsx; read by forms that would otherwise ask "who",
// because with sign-in the server signs a write with the account and ignores
// any name a form sends.
let session = null;
export const setSession = (user) => { session = user || null; };
export const currentUser = () => session;

// A 401 means the session ended (expired, signed out elsewhere, password
// reset). Every request funnels through here, so this is the one place that
// tells the page to show the sign-in form again.
export const SIGNED_OUT_EVENT = "tracker:signed-out";
function noteStatus(res) {
  if (res.status === 401 && typeof window !== "undefined") {
    window.dispatchEvent(new CustomEvent(SIGNED_OUT_EVENT));
  }
}

async function req(method, path, body) {
  const res = await fetch(BASE + path, {
    method,
    headers: body ? { "Content-Type": "application/json" } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  noteStatus(res);
  if (res.status === 409) {
    const data = await res.json().catch(() => ({}));
    throw new ConflictError(data.current);
  }
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    const err = new Error(data.error || `${res.status} ${res.statusText}`);
    // The HTTP status, so a caller can tell "this thing does not exist" from
    // "this request failed". Both arrive here as a thrown Error, and a page
    // that cannot separate them either reports a server fault as a missing
    // record or says nothing at all when the server is broken.
    err.status = res.status;
    throw err;
  }
  if (res.status === 204) return null;
  return res.json();
}

export const api = {
  config: () => req("GET", "/api/config"),
  // Sign-in (only on a board started with -users).
  signin: (name, password) => req("POST", "/api/signin", { name, password }),
  signout: () => req("POST", "/api/signout"),
  changePassword: (current, next) => req("POST", "/api/account/password", { current, next }),
  workspaces: () => req("GET", "/api/workspaces"),
  columns: (ws) => req("GET", `/api/columns?workspace=${encodeURIComponent(ws)}`),
  setColumns: (ws, columns) => req("PUT", `/api/columns?workspace=${encodeURIComponent(ws)}`, { columns }),
  products: (ws) => req("GET", `/api/products?workspace=${encodeURIComponent(ws)}`),
  setProducts: (ws, products) => req("PUT", `/api/products?workspace=${encodeURIComponent(ws)}`, { products }),
  releases: (ws) => req("GET", `/api/releases?workspace=${encodeURIComponent(ws)}`),
  createRelease: (ws, r) => req("POST", `/api/releases?workspace=${encodeURIComponent(ws)}`, r),
  patchRelease: (ws, product, version, patch) =>
    req("PATCH", `/api/releases?workspace=${encodeURIComponent(ws)}`, { product, version, ...patch }),
  deleteRelease: (ws, product, version) =>
    req("DELETE", `/api/releases?workspace=${encodeURIComponent(ws)}&product=${encodeURIComponent(product)}&version=${encodeURIComponent(version)}`),
  // One product line's whole performance series (F28-02). A single request
  // rather than one per release: the page needs the line to say anything at all,
  // and the server already orders the versions correctly.
  perfSeries: (ws, product) =>
    req("GET", `/api/perf?workspace=${encodeURIComponent(ws)}&product=${encodeURIComponent(product)}`),
  perf: (ws, product, version) =>
    req("GET", `/api/releases/perf?workspace=${encodeURIComponent(ws)}&product=${encodeURIComponent(product)}&version=${encodeURIComponent(version)}`),
  setPerf: (ws, product, version, records) =>
    req("PUT", `/api/releases/perf?workspace=${encodeURIComponent(ws)}&product=${encodeURIComponent(product)}&version=${encodeURIComponent(version)}`, { records }),
  tags: (ws) => req("GET", `/api/tags?workspace=${encodeURIComponent(ws)}`),
  setTags: (ws, tags) => req("PUT", `/api/tags?workspace=${encodeURIComponent(ws)}`, { tags }),
  attachments: (f, id) => req("GET", `/api/features/${f}/tickets/${id}/attachments`),
  // Not through req(): the body is raw bytes, not JSON. The name travels in the
  // query because the raw-body upload path has nothing else to infer it from —
  // and a clipboard image has no name of its own.
  //
  // `file` goes up unmodified. Nothing here inspects or re-encodes it: the
  // server sniffs the stored bytes, and a browser-side opinion about what this
  // image is would only be a second answer that could disagree.
  uploadAttachment: async (f, id, name, file) => {
    const url = `${BASE}/api/features/${encodeURIComponent(f)}/tickets/${encodeURIComponent(id)}`
      + `/attachments?name=${encodeURIComponent(name)}`;
    const res = await fetch(url, {
      method: "POST",
      // Explicitly NOT multipart: the server branches on this header, and the
      // raw path is the one that takes the name from the query.
      headers: { "Content-Type": "application/octet-stream" },
      body: file,
    });
    noteStatus(res);
    if (!res.ok) {
      const data = await res.json().catch(() => ({}));
      // 409: the name is taken and nothing was written (F26-04). A typed error,
      // because the drawer retries a paste and reports a picked file.
      if (res.status === 409) throw new ExistsError(name, data.error);
      throw new Error(data.error || `${res.status} ${res.statusText}`);
    }
    return res.json();
  },
  reviewStatus: () => req("GET", "/api/review-status"),
  // The fleet inventory snapshot. Workspace-scoped; an absent snapshot answers
  // 200 with {present:false}, which is a state the page renders, not an error.
  fleet: (ws) => req("GET", `/api/fleet?workspace=${encodeURIComponent(ws)}`),

  // What each version costs on the endpoints in the field (F28-04). A SEPARATE
  // file and schema from the snapshot above, and never joined to the reference
  // series: one is a run we made on a known host, the other is thousands of
  // machines we do not control. Absence answers 200 with {present:false}.
  fleetPerf: (ws) => req("GET", `/api/fleet/perf?workspace=${encodeURIComponent(ws)}`),
  // The TREND: the same aggregates per capture date, for both platforms. The
  // snapshot is Linux-only and single-dated, so it cannot answer "what changed"
  // or "how far has this release spread".
  fleetHistory: (ws) => req("GET", `/api/fleet/history?workspace=${encodeURIComponent(ws)}`),

  // The field reference. Without a line: which lines have a record. With one:
  // that line's fields, the hand-written notes, and — only where the local-only
  // file exists — which rules read each field. Absence answers 200 with
  // {present:false}, so the page distinguishes "none recorded" from a failure.
  fields: (ws, line) => req("GET", `/api/fields?workspace=${encodeURIComponent(ws)}`
    + (line ? `&line=${encodeURIComponent(line)}` : "")),
  // Meeting minutes. The list carries metadata only; one record carries its text.
  //
  // setMinuteVisibility is deliberately a separate call from patchMinute, and
  // not a field on it: moving a record to "shared" is what puts a meeting in
  // front of colleagues at the next mirror push. The server refuses a patch
  // that names visibility at all, so there is no quiet path to it from here.
  minutes: (ws) => req("GET", `/api/meetings?workspace=${encodeURIComponent(ws)}`),
  minute: (ws, id) => req("GET", `/api/meetings/${encodeURIComponent(id)}?workspace=${encodeURIComponent(ws)}`),
  patchMinute: (ws, id, patch) =>
    req("PATCH", `/api/meetings/${encodeURIComponent(id)}?workspace=${encodeURIComponent(ws)}`, patch),
  setMinuteVisibility: (ws, id, visibility) =>
    req("PUT", `/api/meetings/${encodeURIComponent(id)}/visibility?workspace=${encodeURIComponent(ws)}`, { visibility }),
  deleteMinute: (ws, id) =>
    req("DELETE", `/api/meetings/${encodeURIComponent(id)}?workspace=${encodeURIComponent(ws)}`),
  // Code review findings. The board-wide list is workspace-scoped; the per-ticket
  // one carries both gates so the page can show a disagreement instead of hiding it.
  findings: (ws) => req("GET", `/api/review-findings?workspace=${encodeURIComponent(ws)}`),
  ticketFindings: (f, id) => req("GET", `/api/features/${f}/tickets/${id}/findings`),
  setFindingState: (f, id, fid, decision) =>
    req("POST", `/api/features/${f}/tickets/${id}/findings/${encodeURIComponent(fid)}/state`, decision),
  changes: (since = 0) => req("GET", `/api/changes?since=${since}`),
  features: () => req("GET", "/api/features"),
  feature: (f) => req("GET", `/api/features/${f}`),
  patchFeature: (f, patch) => req("PATCH", `/api/features/${f}`, patch),
  createFeature: (payload) => req("POST", "/api/features", payload),
  featureComment: (f, c) => req("POST", `/api/features/${f}/comments`, c),
  reorder: (f, columns) => req("POST", `/api/features/${f}/reorder`, { columns }),
  tickets: (f) => req("GET", `/api/features/${f}/tickets`),
  ticket: (f, id) => req("GET", `/api/features/${f}/tickets/${id}`),
  versions: (f) => req("GET", `/api/features/${f}/versions`),
  patch: (f, id, patch) => req("PATCH", `/api/features/${f}/tickets/${id}`, patch),
  create: (f, t) => req("POST", `/api/features/${f}/tickets`, t),
  comment: (f, id, c) => req("POST", `/api/features/${f}/tickets/${id}/comments`, c),
};
