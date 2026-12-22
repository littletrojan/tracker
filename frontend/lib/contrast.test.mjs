// Colour contrast, asserted against the stylesheet's own tokens.
//
// This exists because --accent shipped at #16a34a in the light theme, which
// measures 3.30:1 on white — below WCAG AA for the 13-15px text it paints, and
// that is every ticket link, every "released" chip and every "done" stage on
// the board. Nobody noticed for the life of the light theme, because a colour
// looks fine to whoever picked it.
//
// A ratio is arithmetic, so it is exactly the kind of thing a test should own
// rather than an eye. The tokens are read from globals.css, so changing a
// palette value here fails this file rather than quietly dropping a role below
// the line.
//
// THE NON-OBVIOUS CONSTRAINT is the last column. Status and gate chips paint
// accent text ON a tint of the same accent — `color: var(--accent)` over
// `color-mix(in srgb, var(--accent) 15%, transparent)`. That blend lifts the
// background toward the text and costs roughly a point of ratio, so a hue can
// clear plain white and still fail where it is actually used. Green-700
// #15803d does exactly that: 5.02 on white, 4.09 on the tint.

import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const AA = 4.5;          // WCAG 2.1 AA, normal-size text
const AA_LARGE = 3.0;    // and non-text UI components
// Keep in step with --accent-tint in globals.css. Asserted below, so moving
// one without the other fails rather than drifts.
const CHIP_TINT = 0.10;

const css = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), "..", "styles", "globals.css"), "utf8")
  .replace(/\/\*[\s\S]*?\*\//g, "");

function tokens(selector) {
  const m = new RegExp(`${selector}\\s*\\{([\\s\\S]*?)\\n\\}`).exec(css);
  assert.ok(m, `${selector} block must exist`);
  return Object.fromEntries([...m[1].matchAll(/(--[\w-]+):\s*(#[0-9a-f]{6})/gi)]
    .map(([, k, v]) => [k, v.toLowerCase()]));
}
const dark = tokens(":root");
// The light theme overrides a subset; anything it does not name it inherits,
// which is itself a trap — a token tuned for #0f172a lands on #ffffff untouched.
const light = { ...dark, ...tokens(':root\\[data-theme="light"\\]') };

const channel = (v) => (v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
const luminance = (hex) => {
  const [r, g, b] = [1, 3, 5].map((i) => channel(parseInt(hex.slice(i, i + 2), 16) / 255));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
const ratio = (a, b) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return Math.round(((hi + 0.05) / (lo + 0.05)) * 100) / 100;
};
// `color-mix(in srgb, fg N%, transparent)` composited over bg.
const tintOver = (fg, bg, alpha) => "#" + [1, 3, 5].map((i) => {
  const f = parseInt(fg.slice(i, i + 2), 16);
  const b = parseInt(bg.slice(i, i + 2), 16);
  return Math.round(f * alpha + b * (1 - alpha)).toString(16).padStart(2, "0");
}).join("");

const SURFACES = ["--surface", "--bg", "--surface-2"];

// Every hue that is painted as chip or badge text. All of these failed before
// 2026-11-16: in the dark theme --st-migrate measured 2.09 and --st-triage
// 2.41, and the light theme had no value for seven of them at all.
const SEMANTIC = [
  "--st-agent", "--st-human", "--st-info", "--st-doing", "--st-migrate",
  "--st-warn", "--pri-high", "--pri-medium", "--neutral", "--danger",
];

// CIE76 deltaE. Contrast ratio cannot answer "are these two chips telling
// apart", because two hues at the same lightness have a ratio near 1.0
// whether they are both blue or one is blue and one is red.
const toLab = (hex) => {
  const lin = (v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
  const [r, g, b] = [1, 3, 5].map((i) => lin(parseInt(hex.slice(i, i + 2), 16) / 255));
  const X = (0.4124 * r + 0.3576 * g + 0.1805 * b) / 0.95047;
  const Y = 0.2126 * r + 0.7152 * g + 0.0722 * b;
  const Z = (0.0193 * r + 0.1192 * g + 0.9505 * b) / 1.08883;
  const f = (t) => (t > 0.008856 ? Math.cbrt(t) : 7.787 * t + 16 / 116);
  const [fx, fy, fz] = [f(X), f(Y), f(Z)];
  return [116 * fy - 16, 500 * (fx - fy), 200 * (fy - fz)];
};
const deltaE = (a, b) => Math.hypot(...toLab(a).map((v, i) => v - toLab(b)[i]));

for (const [themeName, t] of [["dark", dark], ["light", light]]) {
  test(`${themeName} theme contrast`, async (sub) => {
    // The roles that are set as bare text at 13-15px. --text-muted and
    // --danger are deliberately NOT in this list: both sit just under AA on
    // --surface-2 today (light: 4.34 and 4.41), and raising them is a palette
    // decision for alice rather than something to slip in under a test.
    for (const role of ["--accent", "--accent-hover", "--disclose", "--text"]) {
      await sub.test(`${role} is readable on every surface`, () => {
        for (const surface of SURFACES) {
          const got = ratio(t[role], t[surface]);
          assert.ok(got >= AA,
            `${themeName}: ${role} ${t[role]} on ${surface} ${t[surface]} is ${got}, needs ${AA}`);
        }
      });
    }

    // OVER EVERY SURFACE, not just --surface. The reviewer caught this version
    // compositing the tint over --surface alone: in the dark theme the accent
    // is lighter than the surfaces, so the LIGHTEST surface is the worst case,
    // and --surface-2 measured 4.31 at the 15% this used to be. A chip failing
    // on one surface while passing on another is exactly what a single-surface
    // check cannot see.
    await sub.test("accent text stays readable on its own chip tint, anywhere", () => {
      for (const surface of SURFACES) {
        const bg = tintOver(t["--accent"], t[surface], CHIP_TINT);
        const got = ratio(t["--accent"], bg);
        assert.ok(got >= AA,
          `${themeName}: --accent ${t["--accent"]} on its ${CHIP_TINT * 100}% tint over ${surface} (${bg}) is ${got}, needs ${AA}`);
      }
    });

    // A fill is the same ratio read the other way round, so darkening helps
    // both the text-on-surface and the label-on-fill cases at once. Asserted
    // separately because a future palette change could move one and not the
    // other — for instance by flipping --accent-contrast.
    await sub.test("a primary button's label is readable on its fill", () => {
      const got = ratio(t["--accent-contrast"], t["--accent"]);
      assert.ok(got >= AA,
        `${themeName}: --accent-contrast ${t["--accent-contrast"]} on --accent ${t["--accent"]} is ${got}, needs ${AA}`);
    });

    await sub.test("a hovered link does not get harder to read than an idle one", () => {
      // The dark theme had hover going DARKER than --accent on a dark surface,
      // so pointing at a link dimmed it from 6.42 to 4.44 and, on --surface-2,
      // under the line entirely. Hover must move away from the background.
      for (const surface of SURFACES) {
        const idle = ratio(t["--accent"], t[surface]);
        const hover = ratio(t["--accent-hover"], t[surface]);
        assert.ok(hover >= idle,
          `${themeName}: hovering drops ${surface} from ${idle} to ${hover}`);
      }
    });

    await sub.test("the stylesheet's chip tint matches the one asserted here", () => {
      const m = /--accent-tint:\s*color-mix\(in srgb,\s*var\(--accent\)\s*(\d+)%/.exec(css);
      assert.ok(m, "--accent-tint must be defined as a percentage of --accent");
      assert.equal(Number(m[1]) / 100, CHIP_TINT,
        "CHIP_TINT here and --accent-tint in globals.css have drifted apart");
    });

    await sub.test("every status and severity hue is readable as chip text", () => {
      for (const role of SEMANTIC) {
        assert.ok(t[role], `${themeName}: ${role} has no value`);
        for (const surface of SURFACES) {
          const plain = ratio(t[role], t[surface]);
          assert.ok(plain >= AA,
            `${themeName}: ${role} ${t[role]} on ${surface} ${t[surface]} is ${plain}, needs ${AA}`);
          const tinted = ratio(t[role], tintOver(t[role], t[surface], CHIP_TINT));
          assert.ok(tinted >= AA,
            `${themeName}: ${role} ${t[role]} on its own tint over ${surface} is ${tinted}, needs ${AA}`);
        }
      }
    });

    // EVERY FILL AGAINST ITS OWN LABEL. A hue that is used as a background owes
    // two ratios, not one, and the earlier version of this file checked only
    // the first. Lightening --pri-high so it was readable AS TEXT made it
    // worse as a FILL: the badge label on it fell from 3.76 to 2.36, and
    // nothing here noticed. Add a pair whenever a hue starts filling anything.
    const FILLS = [
      ["--accent", "--accent-contrast"],
      ["--pri-high", "--pri-high-contrast"],
      ["--danger", "--danger-contrast"],
      ["--danger-solid", "--danger-solid-contrast"],
      ["--danger-solid-hover", "--danger-solid-contrast"],
    ];
    await sub.test("every solid fill is readable under its own label", () => {
      for (const [fill, label] of FILLS) {
        assert.ok(t[fill] && t[label], `${themeName}: ${fill}/${label} missing`);
        const got = ratio(t[label], t[fill]);
        assert.ok(got >= AA,
          `${themeName}: ${label} ${t[label]} on ${fill} ${t[fill]} is ${got}, needs ${AA}`);
      }
    });

    // Cool hues only. The warm pairs are MEANT to look alike — "high severity"
    // and "error" are both the red that says stop, and "medium" and "warn" are
    // both the amber that says look. Asserting a gap there would be asserting a
    // distinction the design does not want.
    await sub.test("the cool hues stay tellable apart", () => {
      const cool = ["--st-agent", "--st-human", "--st-info", "--st-doing", "--st-migrate"];
      for (let i = 0; i < cool.length; i++) {
        for (let j = i + 1; j < cool.length; j++) {
          const d = deltaE(t[cool[i]], t[cool[j]]);
          assert.ok(d >= 12,
            `${themeName}: ${cool[i]} ${t[cool[i]]} and ${cool[j]} ${t[cool[j]]} differ by only deltaE ${d.toFixed(1)}`);
        }
      }
    });

    await sub.test("the disclosure hue holds up as a non-text marker too", () => {
      // The marker's border is a UI boundary rather than text, so it answers
      // to 3:1 rather than 4.5:1 — but it does answer. Keep this in step with
      // the mix percentage in .disc-mark.
      const border = tintOver(t["--disclose"], t["--surface"], 0.80);
      const got = ratio(border, t["--surface"]);
      assert.ok(got >= AA_LARGE,
        `${themeName}: the marker border ${border} on ${t["--surface"]} is ${got}, needs ${AA_LARGE}`);
    });
  });
}

// THE ROOT CAUSE, guarded directly.
//
// Seven of the eight semantic tokens had no light-theme value. That is not a
// sensible default — a hue is chosen against a background, so inheriting one
// picked for #0f172a onto #ffffff is simply the wrong colour, and it stayed
// wrong for the life of the light theme because nothing said otherwise.
// --st-info was overridden; the rest were missed, and nobody could see which.
test("the light theme names every semantic hue itself", () => {
  const own = tokens(':root\\[data-theme="light"\\]');
  for (const role of [...SEMANTIC, "--accent", "--disclose", "--neutral"]) {
    assert.ok(role in own,
      `${role} has no light-theme value, so it inherits one chosen for a dark background`);
  }
});

// A literal hex outside :root cannot differ between themes, so it is a value
// that is wrong in one of them by construction. #d97706 was in 19 places,
// #6b7280 in 7; both were below AA in the light theme and unfixable there.
test("no semantic colour is hardcoded outside the token blocks", () => {
  const afterTokens = css.slice(css.indexOf(':root[data-theme="light"]'));
  const body = afterTokens.slice(afterTokens.indexOf("}") + 1);
  const found = [...new Set((body.match(/#[0-9a-f]{6}/gi) || []).map((h) => h.toLowerCase()))]
    // Neutral black/white used for shadows, swatch chrome and fixed-contrast
    // button labels are not semantic and do not change between themes.
    // #ffffff and #000000 only: true neutrals used for shadows and swatch
    // chrome, which mean the same thing on any background. Nothing else is
    // exempt — "#fff" used to be listed here and could never match, because
    // this regex only sees 6-digit hexes, so it silently excused nothing while
    // looking like it excused something. #dc2626 and #b91c1c were listed with
    // no explanation; they were the destructive button's fill and are now
    // --danger-solid / --danger-solid-hover.
    .filter((h) => !["#ffffff", "#000000"].includes(h));
  assert.deepEqual(found, [],
    `hardcoded hues cannot be themed: ${found.join(", ")}`);
});

// A LABEL ON A SEMANTIC FILL MUST BE A TOKEN, never a literal.
//
// This is the hole the fill/label pair check alone leaves open, and it is
// exactly how the bug arrived: `.pc-critical { color: #fff; background:
// var(--pri-high) }`. The pair test proves --pri-high-contrast is readable on
// --pri-high, but says nothing about a rule that ignores the token and writes
// white directly — which then cannot follow the hue when a theme changes it.
test("no rule labels a semantic fill with a literal colour", () => {
  const SEMANTIC_FILL = /background(-color)?:\s*var\((--(?:accent|danger|pri-|st-)[\w-]*)\)/;
  const offenders = [];
  for (const m of css.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    const [, sel, body] = m;
    const fill = SEMANTIC_FILL.exec(body);
    if (!fill) continue;
    const colour = /(?:^|;)\s*color:\s*([^;]+)/.exec(body);
    if (!colour) continue;                      // inherits; not this rule's call
    if (/var\(/.test(colour[1])) continue;      // a token: what we want
    offenders.push(`${sel.trim().split("\n").pop()} -> color: ${colour[1].trim()}`);
  }
  assert.deepEqual(offenders, [],
    `a literal label cannot follow its fill when a theme changes the hue:\n  ${offenders.join("\n  ")}`);
});
