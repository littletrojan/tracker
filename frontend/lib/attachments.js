// Attachment helpers — URLs, and the two questions the drawer asks about a file.
//
// WHY A LIB MODULE. The rule for what may render is the SERVER'S, decided from
// the bytes (internal/preview). Nothing here re-derives it: these read the
// labels the list already carries. Keeping that distinction in one small tested
// file is the point — a second opinion about what is safe to render, formed in
// the browser from a file extension, is exactly the bug this feature had to
// avoid.

/** The three ways to ask for one stored file. `mode` is "file" | "inline" | "thumb". */
export function attachmentUrl(feature, ticketId, name, mode = "file") {
  const base = `/api/features/${encodeURIComponent(feature)}/tickets/${encodeURIComponent(ticketId)}/attachments/${encodeURIComponent(name)}`;
  if (mode === "inline") return `${base}?inline=1`;
  if (mode === "thumb") return `${base}?thumb=1`;
  return base;
}

/**
 * Is this an image the board will render?
 *
 * Reads `kind`, which the server set from the bytes. Deliberately NOT a check on
 * the file name: `shot-2.jpg` can hold an SVG, and the browser is the last place
 * that should be guessing about that.
 */
export function isImage(a) {
  return !!a && a.kind === "image";
}

/**
 * Can we show a tile for it? Absence means no — a WebP is an image with no
 * thumbnail, because the server has no decoder for it.
 */
export function hasThumb(a) {
  return isImage(a) && a.thumb === true;
}

/** Markdown-ish files the drawer expands inline as text. Unchanged behaviour. */
export function isText(a) {
  return !!a && /\.(md|markdown|txt)$/i.test(a.name || "");
}

/** "154 kB" — one unit, no decimals below a megabyte. */
export function sizeLabel(bytes) {
  const n = Number(bytes) || 0;
  if (n >= 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`;
  return `${Math.max(1, Math.round(n / 1024))} kB`;
}

/** "1280x720", or "" when the server did not report a size. */
export function dimsLabel(a) {
  return a && a.width && a.height ? `${a.width}×${a.height}` : "";
}

const EXT_FOR_TYPE = {
  "image/jpeg": "jpg",
  "image/png": "png",
  "image/gif": "gif",
  "image/webp": "webp",
};

/**
 * A name for a pasted image, which arrives with none.
 *
 * Follows the chat relay's own shape (`shot-1.jpg`, `shot-2.png`) so a screenshot a
 * person pastes and one the bot filed read the same on the ticket, and numbers
 * past the highest `shot-N` already there. The list can be stale (a second tab),
 * so this is a first guess: the server refuses a taken name with 409 (F26-04) and
 * `uploadFresh` re-reads and tries the next one.
 *
 * The extension comes from the clipboard's media type. The server re-sniffs the
 * bytes anyway, so this is a label, never a claim.
 */
export function nextShotName(items = [], mediaType = "") {
  const ext = EXT_FOR_TYPE[String(mediaType).toLowerCase()] || "png";
  let highest = 0;
  for (const a of items) {
    const m = /^shot-(\d+)\./i.exec(a?.name || "");
    if (m) highest = Math.max(highest, parseInt(m[1], 10));
  }
  return `shot-${highest + 1}.${ext}`;
}

/**
 * The image files on a clipboard or drop, or [] — which is the signal to leave
 * the event alone. A paste carrying text must keep pasting text.
 */
export function imageFilesFrom(dataTransfer) {
  const files = dataTransfer && dataTransfer.files ? Array.from(dataTransfer.files) : [];
  return files.filter((f) => f && typeof f.type === "string" && f.type.startsWith("image/"));
}

/**
 * Thrown by the upload when the name is already on the ticket (HTTP 409, F26-04).
 * Nothing was written; the existing file is untouched.
 */
export class ExistsError extends Error {
  constructor(name, message) {
    super(message || `${name} is already on this ticket`);
    this.name = "ExistsError";
    this.fileName = name;
  }
}

/**
 * The name an upload goes up under: a picked file keeps its own; a pasted image
 * (browsers hand over the placeholder "image.png") gets the chat relay's shape,
 * `shot-N.ext`, numbered past what is on the ticket.
 */
export function nameForUpload(file, known = []) {
  const n = (file && file.name) || "";
  if (n && !/^image\.(png|jpe?g|gif|webp)$/i.test(n)) return n;
  return nextShotName(known, file && file.type);
}

/**
 * Upload one file without ever replacing what is there (F26-04).
 *
 * A name the drawer INVENTED (a paste) is retried: the list is re-read and the
 * next free `shot-N` tried, because the 409 only means another tab or a person
 * got there first. A name the PERSON chose is not silently changed — they are
 * told, and decide. Silent renames are also wrong because the chat relay and people cite
 * attachment names in ticket bodies.
 *
 * Returns { attachment, known } with `known` the freshest list seen.
 */
export async function uploadFresh({ file, known = [], upload, reread, tries = 3 }) {
  let list = known;
  for (let i = 0; ; i++) {
    const name = nameForUpload(file, list);
    try {
      const attachment = await upload(name, file);
      return { attachment, known: [...list.filter((x) => x.name !== attachment.name), attachment] };
    } catch (e) {
      if (!(e instanceof ExistsError)) throw e;
      const invented = name !== ((file && file.name) || "");
      if (!invented) {
        throw new ExistsError(name,
          `"${name}" is already on this ticket — nothing was replaced. Rename the file and attach it again.`);
      }
      if (i + 1 >= tries) {
        throw new ExistsError(name, `could not find a free name after ${tries} tries — reload the ticket and paste again`);
      }
      list = await reread();
    }
  }
}
