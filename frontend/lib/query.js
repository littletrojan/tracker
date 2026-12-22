// A small KQL-ish query language for the board's search box.
//
// WHY A LANGUAGE AT ALL. The old box ANDed space-separated words against one
// flattened haystack, so "4.x" matched a tag, a title and a release key alike
// and there was no way to say which you meant. The questions people actually ask
// are field-shaped — "what is on me, on 3.x, that is not yet verified" — and a
// haystack cannot express them.
//
// DESIGN RULES
//   - Plain words keep working exactly as before. `linux 4.x` still ANDs two
//     terms, `#72` still finds ticket 72. Nobody has to learn syntax to keep
//     using what they already use.
//   - A malformed query NEVER silently returns nothing. parseQuery reports an
//     error and the caller shows it; an empty board is indistinguishable from a
//     board that lost its data, which this project has already been bitten by.
//   - Free text searches the HIGH-SIGNAL fields (id, title, tags). The body is
//     opt-in via `body:` — a tracker body is long and prose-heavy, so folding it
//     into every bare word would make most searches match most tickets.
//
// GRAMMAR
//   expr    := or
//   or      := and ( ("OR"|"or"|"|") and )*
//   and     := unary ( ("AND"|"and"|"&")? unary )*      -- juxtaposition is AND
//   unary   := ("NOT"|"not"|"-") unary | primary
//   primary := "(" expr ")" | clause
//   clause  := [field (":"|">="|"<="|">"|"<")] value
//   value   := bare | "quoted phrase"
//
// Examples
//   status:ready-for-human tag:3.x            on me, on the 3.x line
//   tag:verified:*                             anything with a verification tag
//   stage:review -tag:4.x                      in review, not 4.x
//   release:agent-3.x@3.3.0.2                  what shipped in that version
//   body:"glibc floor" OR title:glibc          phrase in the body, or word in the title
//   completed>=2026-10-01                      done this month
//   is:blocked                                 has a blocked_by entry

/** Fields a clause may name. Each maps a ticket to the string(s) it searches. */
export const FIELDS = {
  id:        (t) => [String(t.id)],
  title:     (t) => [t.title || ""],
  body:      (t) => [t.body || ""],
  status:    (t) => [t.status || ""],
  stage:     (t) => [t.stage || ""],
  priority:  (t) => [t.priority || ""],
  tag:       (t) => t.tags || [],
  tags:      (t) => t.tags || [],
  release:   (t) => t.releases || [],
  releases:  (t) => t.releases || [],
  feature:   (t) => [t.feature || ""],
  blocked:   (t) => (t.blocked_by || []).map(String),
  created:   (t) => [t.created || ""],
  updated:   (t) => [t.updated || ""],
  completed: (t) => [t.completed || ""],
  // A gate flattens to "name:state", so the existing containment match gives
  // `gate:code-review:fail` (exact), `gate:code-review` (any state of it),
  // `gate:fail` (any failing gate) and `gate:*-check:pass` (wildcards) without
  // any special-casing in the parser. The tokenizer already splits on the FIRST
  // colon only, so the two-colon form needed no change.
  gate:      (t) => (t.gates || []).map((g) => `${g.name}:${g.state}`),
  gates:     (t) => (t.gates || []).map((g) => `${g.name}:${g.state}`),
};

/** `is:` takes a state name rather than a value to match. */
export const IS_VALUES = {
  blocked:  (t) => (t.blocked_by || []).length > 0,
  done:     (t) => t.stage === "done",
  released: (t) => (t.releases || []).length > 0,
  tagged:   (t) => (t.tags || []).length > 0,
  untagged: (t) => (t.tags || []).length === 0,
  unreleased: (t) => (t.releases || []).length === 0,
  gated:    (t) => (t.gates || []).length > 0,
  ungated:  (t) => (t.gates || []).length === 0,
};

/** Everything a bare word searches: the high-signal fields, not the body. */
const FREE_TEXT = ["id", "title", "tag", "status", "priority"];

const COMPARATORS = [">=", "<=", ">", "<"];

// ---------------------------------------------------------------- tokenizer

function tokenize(input) {
  const out = [];
  let i = 0;
  const isSpace = (c) => c === " " || c === "\t" || c === "\n";

  while (i < input.length) {
    const c = input[i];
    if (isSpace(c)) { i++; continue; }
    if (c === "(" || c === ")") { out.push({ t: c }); i++; continue; }

    // Read one term: bare run, or a quoted phrase, keeping ':' and comparators
    // so the parser can split field from value.
    let raw = "";
    let quoted = false;
    // Where the quoted section starts within `raw`. A field prefix sits BEFORE
    // it (title:"glibc floor"), and must not be swallowed by the quoting — an
    // earlier version marked the whole token quoted, so the field was lost and
    // the clause silently degraded to a free-text search that matched nothing.
    let prefixLen = -1;
    while (i < input.length && !isSpace(input[i]) && input[i] !== "(" && input[i] !== ")") {
      if (input[i] === '"') {
        if (prefixLen < 0) prefixLen = raw.length;
        quoted = true;
        i++;
        while (i < input.length && input[i] !== '"') { raw += input[i]; i++; }
        i++; // closing quote (tolerated if missing — see parse())
        continue;
      }
      raw += input[i];
      i++;
    }
    if (raw !== "" || quoted) out.push({ t: "term", raw, quoted, prefixLen });
  }
  return out;
}

// ------------------------------------------------------------------ parser

const KEYWORD = { and: "AND", "&": "AND", or: "OR", "|": "OR", not: "NOT" };

function keywordOf(tok) {
  if (!tok || tok.t !== "term" || tok.quoted) return null;
  return KEYWORD[tok.raw.toLowerCase()] || null;
}

/**
 * parseQuery(input) -> { node, error, isEmpty }
 * `node` is null when the query is empty or invalid; `error` is a human string.
 */
export function parseQuery(input) {
  const toks = tokenize(String(input || ""));
  if (toks.length === 0) return { node: null, error: null, isEmpty: true };

  let pos = 0;
  const peek = () => toks[pos];
  const next = () => toks[pos++];

  function parseExpr() { return parseOr(); }

  function parseOr() {
    let left = parseAnd();
    while (keywordOf(peek()) === "OR") {
      next();
      const right = parseAnd();
      if (!right) throw new Error("nothing after OR");
      left = { op: "or", left, right };
    }
    return left;
  }

  function parseAnd() {
    let left = parseUnary();
    if (!left) throw new Error("empty expression");
    for (;;) {
      const k = keywordOf(peek());
      if (k === "OR" || !peek() || peek().t === ")") break;
      if (k === "AND") next();              // explicit AND
      const right = parseUnary();           // or juxtaposition
      if (!right) throw new Error("nothing after AND");
      left = { op: "and", left, right };
    }
    return left;
  }

  function parseUnary() {
    const tok = peek();
    if (!tok) return null;
    if (keywordOf(tok) === "NOT") {
      next();
      const inner = parseUnary();
      if (!inner) throw new Error("nothing after NOT");
      return { op: "not", node: inner };
    }
    if (tok.t === "term" && !tok.quoted && tok.raw.startsWith("-") && tok.raw.length > 1) {
      // `-tag:4.x` — negation without a keyword. CONSUME it: an earlier version
      // built the node from peek() without advancing, so parseAnd looped forever
      // on the same token and ran the heap out.
      next();
      return { op: "not", node: clauseFrom({ ...tok, raw: tok.raw.slice(1) }) };
    }
    return parsePrimary();
  }

  function parsePrimary() {
    const tok = peek();
    if (!tok) return null;
    if (tok.t === "(") {
      next();
      const inner = parseExpr();
      if (!peek() || peek().t !== ")") throw new Error("unclosed (");
      next();
      return inner;
    }
    if (tok.t === ")") throw new Error("unexpected )");
    next();
    return clauseFrom(tok);
  }

  try {
    const node = parseExpr();
    if (pos < toks.length) throw new Error("unexpected " + (toks[pos].raw || toks[pos].t));
    return { node, error: null, isEmpty: false };
  } catch (e) {
    return { node: null, error: e.message, isEmpty: false };
  }
}

/** Turn one token into a leaf: a field clause, an is: test, or free text. */
function clauseFrom(tok) {
  const raw = tok.raw;

  // A quoted VALUE may still carry a field prefix: title:"glibc floor". Only the
  // text before the opening quote can name a field.
  if (tok.quoted && tok.prefixLen > 0) {
    const prefix = raw.slice(0, tok.prefixLen);
    const value = raw.slice(tok.prefixLen);
    for (const cmp of COMPARATORS) {
      if (prefix.endsWith(cmp)) {
        const field = prefix.slice(0, -cmp.length).toLowerCase();
        if (!FIELDS[field]) throw new Error(`unknown field "${field}"`);
        return { op: "cmp", field, cmp, value };
      }
    }
    if (prefix.endsWith(":")) {
      const field = prefix.slice(0, -1).toLowerCase();
      if (field === "is") {
        const key = value.toLowerCase();
        if (!IS_VALUES[key]) throw new Error(`unknown is:${value}`);
        return { op: "is", key };
      }
      if (FIELDS[field]) return { op: "field", field, value, phrase: true };
    }
    // Unrecognised prefix: search the whole thing as text.
    return { op: "text", value: prefix + value, phrase: true };
  }

  if (!tok.quoted) {
    for (const cmp of COMPARATORS) {
      const at = raw.indexOf(cmp);
      if (at > 0) {
        const field = raw.slice(0, at).toLowerCase();
        const value = raw.slice(at + cmp.length);
        if (!FIELDS[field]) throw new Error(`unknown field "${field}"`);
        if (!value) throw new Error(`nothing after ${cmp}`);
        return { op: "cmp", field, cmp, value };
      }
    }
    const at = raw.indexOf(":");
    if (at > 0) {
      const field = raw.slice(0, at).toLowerCase();
      const value = raw.slice(at + 1);
      if (field === "is") {
        const key = value.toLowerCase();
        if (!IS_VALUES[key]) {
          throw new Error(`unknown is:${value} — try ${Object.keys(IS_VALUES).join(", ")}`);
        }
        return { op: "is", key };
      }
      // A value may itself contain ':' (tag:verified:poc, release:a@1) — only the
      // FIRST colon separates field from value, and only if the field is known.
      if (FIELDS[field]) {
        if (value === "") throw new Error(`nothing after ${field}:`);
        return { op: "field", field, value };
      }
      // Unknown prefix: treat the whole thing as free text rather than failing,
      // so a ticket title containing a colon stays searchable.
    }
  }

  // `#72` is how people write a ticket id; keep it working.
  const text = raw.startsWith("#") ? raw.slice(1) : raw;
  return { op: "text", value: text, phrase: tok.quoted };
}

// --------------------------------------------------------------- evaluation

/** Wildcard-aware, case-insensitive containment. `*` matches any run. */
function valueMatches(haystack, needle) {
  const h = String(haystack).toLowerCase();
  const n = String(needle).toLowerCase();
  if (!n.includes("*")) return h.includes(n);
  const rx = new RegExp(
    "^" + n.split("*").map((s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join(".*") + "$");
  return rx.test(h);
}

function evalNode(node, t) {
  switch (node.op) {
    case "and": return evalNode(node.left, t) && evalNode(node.right, t);
    case "or":  return evalNode(node.left, t) || evalNode(node.right, t);
    case "not": return !evalNode(node.node, t);
    case "is":  return IS_VALUES[node.key](t);
    case "field": {
      const vals = FIELDS[node.field](t);
      return vals.some((v) => valueMatches(v, node.value));
    }
    case "cmp": {
      const vals = FIELDS[node.field](t);
      return vals.some((v) => {
        const a = String(v), b = String(node.value);
        if (!a) return false;
        // Dates and x.x.x.x versions both compare correctly as strings when
        // zero-padded, which is how this store writes them.
        switch (node.cmp) {
          case ">":  return a > b;
          case ">=": return a >= b;
          case "<":  return a < b;
          case "<=": return a <= b;
          default:   return false;
        }
      });
    }
    case "text": {
      return FREE_TEXT.some((f) => FIELDS[f](t).some((v) => valueMatches(v, node.value)));
    }
    default: return true;
  }
}

/** Compile once, run over many tickets. Returns {test, error, isEmpty}. */
export function compileQuery(input) {
  const { node, error, isEmpty } = parseQuery(input);
  if (isEmpty) return { test: () => true, error: null, isEmpty: true };
  if (error) return { test: () => true, error, isEmpty: false };
  return { test: (t) => evalNode(node, t), error: null, isEmpty: false };
}

/** Field names for the help panel and for completion. */
export const QUERY_FIELDS = Object.keys(FIELDS);
export const QUERY_IS = Object.keys(IS_VALUES);
