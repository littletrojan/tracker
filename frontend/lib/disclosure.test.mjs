// The disclosure vocabulary, guarded.
//
// These are not unit tests of a function — the rules they protect live in CSS
// and JSX, which `node --test` cannot render. They are source invariants, and
// each one exists because its violation ALREADY SHIPPED and nobody noticed:
//
//   `.rel-item.open .caret { transform: rotate(90deg) }` was a descendant
//   selector, so expanding a release rotated every caret inside it — including
//   all five of its section heads. A shut section drew ▸ turned 90°, which
//   reads as ▾ ("open"); an open one drew ▾ turned 90°, which reads as ◂. The
//   only affordance cue on the page was not faint, it was INVERTED, and it
//   stayed that way because the state lived in two places: a JS ternary that
//   picked the glyph and a CSS rule that rotated it.
//
// The fix was to delete one of the two copies — the marker now derives its
// direction from aria-expanded, the same attribute a screen reader reads. What
// follows keeps it deleted.

import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
// Comments are stripped first. These assertions are about what the stylesheet
// DOES, and the block explaining the inverted-caret bug necessarily quotes the
// selector that caused it — matching that prose would be the test failing on
// its own documentation.
const css = readFileSync(join(root, "styles", "globals.css"), "utf8")
  .replace(/\/\*[\s\S]*?\*\//g, "");
const componentDir = join(root, "components");
const components = readdirSync(componentDir)
  .filter((f) => f.endsWith(".jsx"))
  .map((f) => ({ name: f, src: readFileSync(join(componentDir, f), "utf8") }));

test("the disclosure hue is defined for both themes", async (t) => {
  await t.test("dark (the :root default)", () => {
    assert.match(css, /:root\s*\{[^}]*--disclose:\s*#[0-9a-f]{6}/is);
  });

  // A token defined only on :root silently inherits into the light theme, where
  // a hue picked for a #0f172a background can land below AA on white. That is
  // not hypothetical here: the dark value measures 2.77:1 on white.
  await t.test("light, with its own value", () => {
    const light = /:root\[data-theme="light"\]\s*\{([^}]*)\}/is.exec(css);
    assert.ok(light, "the light theme block must exist");
    assert.match(light[1], /--disclose:\s*#[0-9a-f]{6}/i);
  });

  await t.test("the two values differ", () => {
    const dark = /:root\s*\{[^}]*--disclose:\s*(#[0-9a-f]{6})/is.exec(css)[1];
    const light = /:root\[data-theme="light"\]\s*\{[^}]*--disclose:\s*(#[0-9a-f]{6})/is.exec(css)[1];
    assert.notEqual(dark.toLowerCase(), light.toLowerCase());
  });
});

test("the marker's direction has exactly one source", async (t) => {
  // If anything else rotates a marker, there are two answers to "is this open"
  // again, and they will disagree — which is precisely how the inverted caret
  // survived in production.
  await t.test("only aria-expanded rotates a .disc-mark", () => {
    const rotations = [...css.matchAll(/([^{}]+)\{[^}]*transform:\s*rotate\(90deg\)[^}]*\}/gi)]
      .map((m) => m[1].trim())
      .filter((sel) => sel.includes("disc-mark"));
    assert.ok(rotations.length > 0, "the marker must rotate when open");
    for (const sel of rotations) {
      assert.match(sel, /\[aria-expanded="true"\]/,
        `"${sel}" rotates a marker without keying off aria-expanded`);
      // Bound to the control and its OWN child. A bare `[aria-expanded="true"]
      // .disc-mark` reaches through any ancestor that carries the attribute,
      // which is the same over-reach that inverted the carets in the first
      // place — just one level further out.
      for (const part of sel.split(",").map((s) => s.trim()).filter(Boolean)) {
        assert.match(part, /\.[\w-]+\[aria-expanded="true"\]\s*>\s*\.disc-mark/,
          `"${part}" is not scoped to the control and its direct child`);
      }
    }
  });

  // The exact selector that shipped broken. Named explicitly so that bringing
  // it back fails loudly rather than quietly inverting five headings.
  await t.test("the release row no longer rotates its descendants", () => {
    assert.doesNotMatch(css, /\.rel-item\.open\s+\.caret/,
      "a descendant rotation here reaches every section head inside the release");
  });

  await t.test("no component picks the glyph in JS", () => {
    for (const { name, src } of components) {
      assert.doesNotMatch(src, /[?]\s*"[▾▸▶▼]"|"[▾▸▶▼]"\s*:/u,
        `${name} still chooses a disclosure glyph in a ternary — CSS owns that now`);
    }
  });
});

test("every marker is wired to a state", async (t) => {
  // A .disc-mark whose control has no aria-expanded can never rotate: it is
  // frozen at "shut" however the section behaves, and a screen reader is told
  // nothing at all. Buttons cannot nest, so the span from one <button to the
  // next is exactly one control.
  await t.test("each button rendering a marker declares aria-expanded", () => {
    for (const { name, src } of components) {
      for (const chunk of src.split("<button").slice(1)) {
        const control = chunk.split(/<button|<\/button>/)[0];
        if (!control.includes("disc-mark")) continue;
        assert.match(control, /aria-expanded=/,
          `a control in ${name} renders a disclosure marker without aria-expanded`);
      }
    }
  });
});

test("expand and navigate stay told apart", async (t) => {
  // The whole point of the second hue. If a disclosure is painted --accent it
  // becomes indistinguishable from the 152 green ticket links on the Releases
  // page, and "green takes you somewhere, blue opens in place" stops holding.
  await t.test("the disclosure label is not painted with the link colour", () => {
    const rule = /\.disc-label\s*\{([^}]*)\}/is.exec(css);
    assert.ok(rule, ".disc-label must exist");
    assert.match(rule[1], /color:\s*var\(--disclose\)/);
    assert.doesNotMatch(rule[1], /var\(--accent\)/);
  });

  // Dotted versus solid is the part that survives greyscale, a projector and
  // colour blindness, so it carries the distinction when the hue cannot.
  await t.test("expand is dotted; the link style stays solid", () => {
    assert.match(/\.disc-label\s*\{([^}]*)\}/is.exec(css)[1], /text-decoration:\s*underline\s+dotted/);
    const link = /\n\.linkbtn\s*\{([^}]*)\}/is.exec(css);
    assert.ok(link, ".linkbtn must exist");
    assert.doesNotMatch(link[1], /dotted/);
  });

  // Status, severity and product-line hues are only ever enclosed in a pill;
  // bare underlined text is the free channel the disclosure hue lives in. If
  // --disclose ever appears on a chip, that separation is gone.
  await t.test("the disclosure hue never fills a chip", () => {
    for (const m of css.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
      const [, sel, body] = m;
      if (!/--disclose/.test(body)) continue;
      assert.doesNotMatch(sel, /\.(chip|status|stage|sev|line-badge|hint)\b/,
        `"${sel.trim()}" puts the disclosure hue on a verdict pill`);
    }
  });
});
