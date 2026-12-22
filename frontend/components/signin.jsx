// Sign-in (added 2026-12-22) — only on a board started with -users.
//
// The server decides everything here: who is signed in, whether a password
// must be changed, what a viewer may do. These components only show the forms
// and the server's answers. A board without sign-in never renders any of them.
import { useState } from "react";
import { api } from "../lib/api";

// SignInPage replaces the whole board until the server accepts a name and
// password. It is a page, not a dialog over the board, because nothing behind
// it can load: every data request answers 401 until then.
export function SignInPage({ onSignedIn, notice }) {
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState(null);
  const submit = async (e) => {
    e.preventDefault();
    if (!name.trim() || !password) return;
    setBusy(true);
    setErr(null);
    try {
      const res = await api.signin(name.trim(), password);
      onSignedIn(res.user);
    } catch (ex) {
      setErr(ex.message);
      setPassword("");
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="signin-page">
      <form className="dialog signin-card" onSubmit={submit}>
        <h2>Sign in</h2>
        {notice && <p className="dialog-hint">{notice}</p>}
        <div className="field">
          <label htmlFor="si-name">Name</label>
          <input id="si-name" autoFocus autoComplete="username" value={name}
            onChange={(e) => setName(e.target.value)} />
        </div>
        <div className="field">
          <label htmlFor="si-pw">Password</label>
          <input id="si-pw" type="password" autoComplete="current-password" value={password}
            onChange={(e) => setPassword(e.target.value)} />
        </div>
        {err && <p className="signin-err" role="alert">{err}</p>}
        <div className="dialog-actions">
          <button className="btn btn-primary" type="submit" disabled={busy || !name.trim() || !password}>
            {busy ? "Signing in…" : "Sign in"}
          </button>
        </div>
        <p className="dialog-hint signin-foot">
          No account, or forgot the password? Ask whoever runs this board: accounts are
          managed on the server with <code>tracker users</code>.
        </p>
      </form>
    </div>
  );
}

// PasswordForm changes the signed-in account's password. `forced` is the
// first sign-in with a one-time password: the board stays closed until a new
// one is chosen, and the form says why.
export function PasswordForm({ forced, user, onDone, onCancel }) {
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [again, setAgain] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState(null);
  const mismatch = again !== "" && next !== again;
  const submit = async (e) => {
    e.preventDefault();
    if (!current || !next || next !== again) return;
    setBusy(true);
    setErr(null);
    try {
      const res = await api.changePassword(current, next);
      onDone(res.user);
    } catch (ex) {
      setErr(ex.message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <form className="dialog signin-card" onSubmit={submit} onClick={(e) => e.stopPropagation()}>
      <h2>{forced ? "Choose your password" : "Change password"}</h2>
      <p className="dialog-hint">
        {forced
          ? `Signed in as ${user?.display || user?.name} with a one-time password. Choose your own to open the board.`
          : "This signs you out on every other browser."}
        {" "}At least 10 characters.
      </p>
      <input type="text" autoComplete="username" value={user?.name || ""} readOnly hidden />
      <div className="field">
        <label htmlFor="pw-cur">{forced ? "One-time password" : "Current password"}</label>
        <input id="pw-cur" type="password" autoFocus autoComplete="current-password" value={current}
          onChange={(e) => setCurrent(e.target.value)} />
      </div>
      <div className="field">
        <label htmlFor="pw-new">New password</label>
        <input id="pw-new" type="password" autoComplete="new-password" value={next}
          onChange={(e) => setNext(e.target.value)} />
      </div>
      <div className="field">
        <label htmlFor="pw-again">New password again</label>
        <input id="pw-again" type="password" autoComplete="new-password" value={again}
          onChange={(e) => setAgain(e.target.value)} />
      </div>
      {mismatch && <p className="signin-err">The two new passwords differ.</p>}
      {err && <p className="signin-err" role="alert">{err}</p>}
      <div className="dialog-actions">
        {onCancel && <button className="btn btn-ghost" type="button" onClick={onCancel}>Cancel</button>}
        <button className="btn btn-primary" type="submit" disabled={busy || !current || !next || next !== again}>
          {busy ? "Saving…" : "Save password"}
        </button>
      </div>
    </form>
  );
}

// AccountMenu is the header button for the signed-in account: who you are,
// change password, sign out.
export function AccountMenu({ user, onSignedOut, onUser }) {
  const [open, setOpen] = useState(false);
  const [changing, setChanging] = useState(false);
  const signout = async () => {
    try { await api.signout(); } catch { /* signed out either way */ }
    onSignedOut();
  };
  return (
    <div className="acct">
      <button className={`btn btn-ghost ${open ? "on" : ""}`} onClick={() => setOpen((o) => !o)}
        aria-haspopup="menu" aria-expanded={open}
        title={`Signed in as ${user.name}${user.role === "viewer" ? " (can read, not change)" : ""}`}>
        <span className="acct-name">{user.display || user.name}</span>
        {user.role === "viewer" && <span className="acct-role">viewer</span>}
      </button>
      {open && (
        <div className="acct-menu" role="menu">
          <div className="acct-who">{user.name} · {user.role}</div>
          <button role="menuitem" className="btn btn-ghost" onClick={() => { setOpen(false); setChanging(true); }}>
            Change password
          </button>
          <button role="menuitem" className="btn btn-ghost" onClick={signout}>Sign out</button>
        </div>
      )}
      {changing && (
        <div className="modal" onClick={() => setChanging(false)}>
          <PasswordForm user={user} onCancel={() => setChanging(false)}
            onDone={(u) => { setChanging(false); onUser(u); }} />
        </div>
      )}
    </div>
  );
}
