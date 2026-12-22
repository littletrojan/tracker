import { test } from "node:test";
import assert from "node:assert/strict";
import {
  attachmentUrl, isImage, hasThumb, isText, sizeLabel, dimsLabel,
  nextShotName, imageFilesFrom,
} from "./attachments.js";

const img = { name: "shot-1.png", kind: "image", mime: "image/png", thumb: true, width: 800, height: 400, size: 154000 };
const webp = { name: "shot-9.webp", kind: "image", mime: "image/webp", size: 2048 };
const md = { name: "review-01-abc.md", size: 9000 };
const svgNamedJpg = { name: "shot-2.jpg", size: 400 };   // no kind: the server refused it

test("the three URL modes", () => {
  assert.equal(attachmentUrl("demo", "01", "shot-1.png"),
    "/api/features/demo/tickets/01/attachments/shot-1.png");
  assert.equal(attachmentUrl("demo", "01", "shot-1.png", "inline"),
    "/api/features/demo/tickets/01/attachments/shot-1.png?inline=1");
  assert.equal(attachmentUrl("demo", "01", "shot-1.png", "thumb"),
    "/api/features/demo/tickets/01/attachments/shot-1.png?thumb=1");
});

test("a name with a space or a hash is encoded, not pasted into the path", () => {
  assert.equal(attachmentUrl("demo", "01", "my shot #2.png", "inline"),
    "/api/features/demo/tickets/01/attachments/my%20shot%20%232.png?inline=1");
});

test("whether it is an image is the server's answer, never the extension", () => {
  assert.equal(isImage(img), true);
  assert.equal(isImage(webp), true);
  // Named .jpg, but the server did not label it — so the browser must not render it.
  assert.equal(isImage(svgNamedJpg), false);
  assert.equal(isImage(md), false);
  assert.equal(isImage(null), false);
});

test("an image can be renderable and still have no tile", () => {
  assert.equal(hasThumb(img), true);
  assert.equal(hasThumb(webp), false, "absent thumb means no, not unknown");
  assert.equal(hasThumb(svgNamedJpg), false);
});

test("text attachments still expand as text", () => {
  assert.equal(isText(md), true);
  assert.equal(isText({ name: "notes.TXT" }), true);
  assert.equal(isText(img), false);
});

test("sizes read in one unit", () => {
  assert.equal(sizeLabel(154000), "150 kB");
  assert.equal(sizeLabel(3), "1 kB", "a tiny file is not 0 kB");
  assert.equal(sizeLabel(5 * 1024 * 1024), "5.0 MB");
  assert.equal(sizeLabel(undefined), "1 kB");
});

test("dimensions are shown only when known", () => {
  assert.equal(dimsLabel(img), "800×400");
  assert.equal(dimsLabel(webp), "", "no size reported is not 0x0");
});

test("a pasted image is named past the highest shot already there", () => {
  assert.equal(nextShotName([], "image/png"), "shot-1.png");
  assert.equal(nextShotName([img], "image/png"), "shot-2.png");
  assert.equal(nextShotName([{ name: "shot-7.jpg" }, { name: "shot-2.png" }], "image/jpeg"), "shot-8.jpg");
  // Never reuses a name: the store replaces a file of the same name by design,
  // so a second paste must not land on the first.
  assert.notEqual(nextShotName([{ name: "shot-1.png" }], "image/png"), "shot-1.png");
});

test("a paste of an unknown type still gets a plausible name", () => {
  assert.equal(nextShotName([], ""), "shot-1.png");
  assert.equal(nextShotName([], "image/avif"), "shot-1.png");
  assert.equal(nextShotName([], "IMAGE/JPEG"), "shot-1.jpg");
});

test("other files on the ticket do not shift the numbering", () => {
  assert.equal(nextShotName([md, { name: "evidence-2026-11-26.py" }], "image/png"), "shot-1.png");
});

test("only image files are taken off a clipboard", () => {
  const files = [{ type: "image/png" }, { type: "text/plain" }, { type: "image/jpeg" }];
  assert.equal(imageFilesFrom({ files }).length, 2);
  // A text paste must come back empty, which is what leaves the event alone.
  assert.deepEqual(imageFilesFrom({ files: [{ type: "text/html" }] }), []);
  assert.deepEqual(imageFilesFrom({}), []);
  assert.deepEqual(imageFilesFrom(null), []);
});

// F26-04: never replace what is on the ticket.
import { uploadFresh, ExistsError, nameForUpload } from "./attachments.js";

const pasted = (type = "image/png") => ({ name: "image.png", type });

test("a pasted image whose name was taken in another tab is retried under the next free name", async () => {
  const onServer = [{ name: "shot-1.png" }, { name: "shot-2.png" }]; // shot-2 added by another tab
  const tried = [];
  const upload = async (name) => {
    tried.push(name);
    if (onServer.some((a) => a.name === name)) throw new ExistsError(name);
    return { name };
  };
  const r = await uploadFresh({ file: pasted(), known: [{ name: "shot-1.png" }], upload, reread: async () => onServer });
  assert.deepEqual(tried, ["shot-2.png", "shot-3.png"]);
  assert.equal(r.attachment.name, "shot-3.png");
});

test("a file the person picked is never renamed: they are told, and nothing is replaced", async () => {
  let rereads = 0;
  const upload = async (name) => { throw new ExistsError(name); };
  await assert.rejects(
    uploadFresh({ file: { name: "logs.zip", type: "application/zip" }, upload, reread: async () => { rereads++; return []; } }),
    (e) => e instanceof ExistsError && /already on this ticket/.test(e.message) && /logs\.zip/.test(e.message));
  assert.equal(rereads, 0);
});

test("retrying gives up after a bounded number of tries", async () => {
  const upload = async (name) => { throw new ExistsError(name); };
  await assert.rejects(uploadFresh({ file: pasted(), upload, reread: async () => [], tries: 3 }), /after 3 tries/);
});

test("any other upload error is passed through untouched", async () => {
  const upload = async () => { throw new Error("413 too large"); };
  await assert.rejects(uploadFresh({ file: pasted(), upload, reread: async () => [] }), /413 too large/);
});

test("a picked file keeps its name; the browser's placeholder becomes shot-N", () => {
  assert.equal(nameForUpload({ name: "report.pdf" }, []), "report.pdf");
  assert.equal(nameForUpload({ name: "image.png", type: "image/png" }, [{ name: "shot-4.png" }]), "shot-5.png");
  assert.equal(nameForUpload({ name: "", type: "image/jpeg" }, []), "shot-1.jpg");
});
