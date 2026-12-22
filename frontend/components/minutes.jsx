import { useState } from "react";
import { Markdown } from "../lib/ui.jsx";
import {
  SHARED, PRIVATE, visibilityLabel, visibilityHint, onMirror, confirmed,
  groupByMonth, counts, attendeeLabel, sourceLabel, recordingLabel,
} from "../lib/minutes.js";

// The Minutes page: the history of recorded meetings, and one record open.
//
// Judgements live in lib/minutes.js, which has tests. This file renders what
// those return and decides nothing on its own.
//
// Two things here are load-bearing rather than cosmetic:
//
//   - The body is rendered WITHOUT onToggleCheckbox. Omitting it is what keeps
//     an action item inert: with it, every "- [ ]" in the minutes becomes a
//     clickable control, and a record of what people agreed would turn into a
//     queue someone works through. These are notes about a meeting, not tasks.
//
//   - Publishing is two clicks and says what it will do. It is the one action
//     on this page that puts a meeting in front of colleagues, and it is
//     alice's to take — no agent reaches it.

const MONTHS = ["January", "February", "March", "April", "May", "June",
  "July", "August", "September", "October", "November", "December"];

function monthLabel(month, fallback) {
  if (!/^\d{4}-\d{2}$/.test(month)) return fallback;
  const [y, m] = month.split("-");
  return `${MONTHS[Number(m) - 1]} ${y}`;
}

// Badge is the pair every row and the open record carry: where it can be read,
// and whether anyone has reviewed it.
//
// Both are always shown. An unreviewed record with nothing said about it reads
// as reviewed, which is the one misreading this page exists to prevent.
function Badges({ m }) {
  const shared = onMirror(m);
  const ok = confirmed(m);
  return (
    <span className="mi-badges">
      <span className={`mi-vis ${shared ? "mi-vis-shared" : "mi-vis-private"}`} title={visibilityHint(m.visibility)}>
        {visibilityLabel(m.visibility)}
      </span>
      <span className={`mi-conf ${ok ? "mi-conf-ok" : "mi-conf-no"}`}
        title={ok ? "Someone has read this and confirmed it reflects the meeting."
          : "Nobody has checked this against the meeting yet. It is an AI summary."}>
        {ok ? "Reviewed" : "Not reviewed"}
      </span>
    </span>
  );
}

function Meta({ m }) {
  const who = attendeeLabel(m);
  return (
    <dl className="mi-meta">
      <div><dt>Date</dt><dd>{m.date || <span className="feat-none">not recorded</span>}</dd></div>
      <div>
        <dt>Attendees</dt>
        {/* "not recorded" and "nobody attended" are different facts and the
            record format keeps them apart; so must the page. */}
        <dd>{who || <span className="feat-none">not recorded</span>}</dd>
      </div>
      <div>
        <dt>Recording</dt>
        <dd>
          {/* Labelled by the URL's own host. It used to be labelled by
              `source`, which says who WROTE the minutes -- a different fact. */}
          {m.sourceUrl
            ? <a className="mi-src" href={m.sourceUrl} target="_blank" rel="noreferrer noopener">{recordingLabel(m)}</a>
            : <span className="feat-none">no link recorded</span>}
        </dd>
      </div>
      <div>
        <dt>Minutes written by</dt>
        <dd>{sourceLabel(m) || <span className="feat-none">not recorded</span>}</dd>
      </div>
      <div>
        <dt>Received</dt>
        <dd>{m.received ? m.received.replace("T", " ").replace("Z", " UTC")
          : <span className="feat-none">not recorded</span>}</dd>
      </div>
    </dl>
  );
}

// Publish is deliberately a two-step control with the consequence written out.
//
// Not a confirm() dialog: this board runs inside a browser automation session
// often enough that a modal is a way to wedge it, and an inline step is
// readable besides.
function VisibilityAction({ m, busy, onSet }) {
  const [arming, setArming] = useState(false);
  const shared = onMirror(m);

  if (shared) {
    return (
      <button className="btn" disabled={busy} onClick={() => onSet(PRIVATE)}
        title="Move it back to this workstation. It leaves the mirror at the next push.">
        Make private again
      </button>
    );
  }
  if (!arming) {
    return <button className="btn" disabled={busy} onClick={() => setArming(true)}>Publish to the mirror…</button>;
  }
  return (
    <span className="mi-arm">
      <span className="mi-arm-text">
        Colleagues will be able to read these minutes on the intranet mirror after the next push.
        {!confirmed(m) && <strong> Nobody has reviewed this record yet.</strong>}
      </span>
      <button className="btn btn-danger" disabled={busy}
        onClick={() => { setArming(false); onSet(SHARED); }}>Publish</button>
      <button className="btn" disabled={busy} onClick={() => setArming(false)}>Cancel</button>
    </span>
  );
}

function Record({ m, busy, readOnly, onConfirm, onSetVisibility, onClose }) {
  return (
    <section className="mi-record" aria-label={m.title}>
      <header className="mi-record-head">
        <div>
          <h3>{m.title || m.id}</h3>
          <Badges m={m} />
        </div>
        <button className="btn" onClick={onClose} aria-label="Close these minutes">Close</button>
      </header>

      <Meta m={m} />

      {!readOnly && (
        <div className="mi-actions">
          <button className="btn" disabled={busy || confirmed(m)}
            onClick={() => onConfirm(true)}
            title="Say that you have read this and it reflects the meeting.">
            {confirmed(m) ? "Reviewed" : "Mark as reviewed"}
          </button>
          {confirmed(m) && (
            <button className="btn" disabled={busy} onClick={() => onConfirm(false)}>Unmark</button>
          )}
          <VisibilityAction m={m} busy={busy} onSet={onSetVisibility} />
        </div>
      )}

      {/* No onToggleCheckbox: see the note at the top of this file. */}
      {m.notes
        ? <Markdown className="mi-body">{m.notes}</Markdown>
        : <p className="feat-none">No text recorded for this meeting.</p>}
    </section>
  );
}

export default function MinutesPage({
  workspace, minutes, open, loading, error, busy, readOnly,
  onOpen, onConfirm, onSetVisibility, onRefresh,
}) {
  const list = Array.isArray(minutes) ? minutes : [];
  const c = counts(list);
  const groups = groupByMonth(list);

  return (
    <div className="minutes">
      <header className="mi-head">
        <div>
          <h2>Meeting minutes</h2>
          <p className="mi-sub">
            What was decided, in the words of the meeting. The board is the single record, so an
            agent that needs the source can reach it here instead of asking.
          </p>
        </div>
        <button className="btn" onClick={onRefresh} disabled={loading}>Refresh</button>
      </header>

      {/* Stated as a count, not a reassurance: the number of meetings colleagues
          can read is what someone should check before assuming this board is
          private to them. */}
      <p className="mi-counts">
        <strong>{c.total}</strong> recorded · <strong>{c.private}</strong> on this workstation only
        {" · "}<strong>{c.shared}</strong> on the intranet mirror
        {c.unconfirmed > 0 && <> · <strong>{c.unconfirmed}</strong> not reviewed</>}
        {c.sharedUnconfirmed > 0 && (
          <span className="mi-warn"> — {c.sharedUnconfirmed} of those on the mirror and not reviewed</span>
        )}
      </p>

      {readOnly && (
        <p className="mi-ro">
          This is the read-only mirror. It carries only the minutes that were published to it;
          the rest stay on alice&apos;s workstation.
        </p>
      )}

      {error && <p className="err">{error}</p>}

      {open && (
        <Record m={open} busy={busy} readOnly={readOnly}
          onConfirm={onConfirm} onSetVisibility={onSetVisibility}
          onClose={() => onOpen(null)} />
      )}

      {loading && !list.length && <p className="feat-none">Loading…</p>}

      {!loading && !list.length && (
        <p className="feat-none">
          No minutes recorded for <code>{workspace}</code> yet. Nothing is wrong — it means nobody
          has filed any, which is not the same as there having been no meetings.
        </p>
      )}

      {groups.map((g) => (
        <section key={g.month || "undated"} className="mi-group">
          <h3 className="mi-month">{monthLabel(g.month, g.label)}</h3>
          <ul className="mi-list">
            {g.items.map((m) => (
              <li key={m.id} className={open?.id === m.id ? "on" : ""}>
                <button className="mi-row" onClick={() => onOpen(m.id)} aria-expanded={open?.id === m.id}>
                  <span className="mi-date">{m.date}</span>
                  <span className="mi-title">{m.title || m.id}</span>
                  {/* Who was in it, for scanning. Silent when unrecorded: a row
                      that stays quiet claims nothing, and the open record is
                      where absence is stated as "not recorded". */}
                  {attendeeLabel(m) && <span className="mi-who">{attendeeLabel(m)}</span>}
                  <Badges m={m} />
                </button>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}
