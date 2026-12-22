// What the symbols mean — because every one of them is obvious only to
// someone who already knows.
//
// It lists the real elements, not pictures of them: the chips below are the
// same components and classes the board renders, so a legend cannot drift
// from the thing it explains without the drift being visible here.
import { Badge, GATE_GLYPH, PriorityChip, STATUS_HELP, STATUSES } from "../lib/ui";

const GATE_MEANING = {
  pass: "checked, and it passed",
  fail: "checked, and it failed — this blocks Done",
  pending: "someone put it in play and has not answered it — this blocks Done",
  "n/a": "not in play: an absent gate, which is not the same as a passing one",
};

const RISKS = [
  ["review-failed", "review failed", "the code-review gate is failing — open the findings"],
  ["critical", "critical", "priority: critical"],
  ["blocked", "blocked by #N", "blocked_by names a ticket that is not done"],
  ["gate-pending", "gate pending", "a gate is in play and unanswered"],
  ["high", "high", "priority: high"],
];

export default function Legend({ onClose }) {
  return (
    <div className="modal" onMouseDown={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      <div className="dialog legend" role="dialog" aria-label="What the symbols mean">
        <h3>What the symbols mean</h3>

        <h4 className="rv-h4">Whose move (status)</h4>
        <div className="lg-row">
          {STATUSES.map((s) => (
            <span key={s} className="lg-item">
              <Badge status={s} />
              <span className="rv-dim">{STATUS_HELP[s] || s}</span>
            </span>
          ))}
        </div>

        <h4 className="rv-h4">Gates</h4>
        <div className="lg-row">
          {Object.entries(GATE_MEANING).map(([state, meaning]) => (
            <span key={state} className="lg-item">
              <span className={`gate-chip st-${state.replace("/", "")}`}>{GATE_GLYPH[state]} {state}</span>
              <span className="rv-dim">{meaning}</span>
            </span>
          ))}
          <span className="lg-item">
            <span className="gate-chip derived">✓ pass <span className="gate-derived-tag">derived</span></span>
            <span className="rv-dim">computed from the review findings — resolve a finding to change it</span>
          </span>
        </div>

        <h4 className="rv-h4">The one risk badge on a card</h4>
        <div className="lg-row">
          {RISKS.map(([key, label, meaning]) => (
            <span key={key} className="lg-item">
              <span className={`risk-badge rb-${key}`}>{label}</span>
              <span className="rv-dim">{meaning}</span>
            </span>
          ))}
          <span className="lg-item">
            <span className="rv-dim">no badge</span>
            <span className="rv-dim">nothing is wrong and nothing is waiting — most cards</span>
          </span>
        </div>

        <h4 className="rv-h4">Severity</h4>
        <div className="lg-row">
          {["critical", "high", "medium", "low", ""].map((p) => (
            <span key={p || "none"} className="lg-item">
              <PriorityChip value={p} />
              <span className="rv-dim">{p ? `priority: ${p}` : "nobody has triaged it — NOT the same as medium"}</span>
            </span>
          ))}
        </div>

        <h4 className="rv-h4">Code review findings</h4>
        <div className="lg-row">
          <span className="lg-item"><span className="cr-blocks">blocks</span>
            <span className="rv-dim">critical or high severity AND confidence ≥ 0.8: this one can fail the gate</span></span>
          <span className="lg-item"><span className="fs-chip fs-open">open</span>
            <span className="rv-dim">nobody has dealt with it</span></span>
          <span className="lg-item"><span className="fs-chip fs-fixed">fixed</span>
            <span className="rv-dim">resolved, with the commit that fixed it</span></span>
          <span className="lg-item"><span className="fs-chip fs-accepted">accepted</span>
            <span className="rv-dim">a known limit, with a reason and a name</span></span>
          <span className="lg-item"><span className="cr-shipped">shipped</span>
            <span className="rv-dim">this ticket's code is already out — an open finding here may be a fix nobody recorded</span></span>
        </div>

        <p className="rv-foot">
          Absence is never a verdict on this board: no priority renders “—”, no gates means none are
          in play, no phases means no plan recorded, and no findings means none were recorded — not
          that a review came back clean.
        </p>
        <div className="dialog-actions"><button className="btn" onClick={onClose}>Close</button></div>
      </div>
    </div>
  );
}
