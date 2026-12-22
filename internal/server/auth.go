package server

// Sign-in (added 2026-12-22).
//
// DECIDED 2026-12-22 by the owner: the board is deployed as an intranet server
// used by more than one person, so it signs people in. Before that it had no
// login on purpose, and every author it wrote was one hard-coded name.
//
// Sign-in is ON only when the server is started with -users <file>. Without it
// nothing in this file runs and the board behaves exactly as before.
//
// What it does, and the reason for each part:
//
//   - Every /api request except health, config, sign-in and sign-out needs an
//     identity: a session cookie (people) or a bearer token (scripts, agents).
//     The static page itself is served to anyone; it holds no data, and the page
//     has to load before it can show a sign-in form.
//   - The identity, never the request body, is the author of what the request
//     writes. A body field saying who you are is a claim, and on a shared board
//     a claim is how comments get signed by someone who was not there.
//   - A viewer may read and may change its own password; every other write is
//     refused. Enforced here, on the server, like the read-only mirror.
//   - Sessions live in memory. A restart signs everybody out, which on an
//     intranet board that restarts on deploys is cheaper than a second file of
//     live credentials on disk.
//   - Repeated failed sign-ins lock the name and the address for a while,
//     doubling up to 16 minutes, so the password hash is not the only thing
//     standing between a script and a guess.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"time"

	"tracker/internal/store"
)

// AuthOptions turns sign-in on.
type AuthOptions struct {
	Accounts *store.AccountFile
	// SessionTTL is how long a sign-in lasts. Zero means seven days.
	SessionTTL time.Duration
}

// Identity is who a request is from.
type Identity struct {
	Name       string `json:"name"`
	Display    string `json:"display"`
	Role       string `json:"role"`
	MustChange bool   `json:"mustChange,omitempty"`
	// Via is "session" or "token".
	Via string `json:"via"`
}

type session struct {
	user    string
	issued  time.Time
	expires time.Time
}

type authState struct {
	accounts *store.AccountFile
	ttl      time.Duration
	limiter  *signinLimiter
	now      func() time.Time

	mu       sync.Mutex
	sessions map[string]session // keyed by the SHA-256 of the cookie value
}

const sessionCookie = "tracker_session"

// WithAuth turns sign-in on and returns the handler, for chaining.
func (h *Handler) WithAuth(o AuthOptions) *Handler {
	ttl := o.SessionTTL
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	h.auth = &authState{
		accounts: o.Accounts,
		ttl:      ttl,
		limiter:  newSigninLimiter(time.Now),
		now:      time.Now,
		sessions: map[string]session{},
	}
	return h
}

// WithActivityLog records sign-ins and every write request. It works with or
// without sign-in; without it, the author recorded is the operator.
func (h *Handler) WithActivityLog(l *store.ActivityLog) *Handler {
	h.activity = l
	return h
}

// WithOperator names the person running a board WITHOUT sign-in. It is the
// author of anything written by a request that does not say who it is from.
func (h *Handler) WithOperator(name string) *Handler {
	h.operator = strings.TrimSpace(name)
	return h
}

// DefaultOperator is the account the server process runs as, which on a board
// without sign-in is the person using it. Windows reports DOMAIN\user; the
// domain is dropped. Empty when nothing can be found — the store then refuses an
// unsigned write instead of signing it with a name nobody has.
func DefaultOperator() string {
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	if name == "" {
		name = os.Getenv("USER")
	}
	if name == "" {
		name = os.Getenv("USERNAME")
	}
	if i := strings.LastIndexAny(name, `\/`); i >= 0 {
		name = name[i+1:]
	}
	return strings.Map(func(c rune) rune {
		if c == ':' || c == '\r' || c == '\n' {
			return -1
		}
		return c
	}, strings.TrimSpace(name))
}

type identityKey struct{}

func identityOf(r *http.Request) *Identity {
	id, _ := r.Context().Value(identityKey{}).(*Identity)
	return id
}

// actor is the author of whatever r writes. With sign-in it is the signed-in
// account and nothing else — `claimed` (a request's own "who" or "by") is
// ignored. Without sign-in the board trusts the caller as it always has, and
// falls back to the operator.
func (h *Handler) actor(r *http.Request, claimed string) string {
	if id := identityOf(r); id != nil {
		return id.Name
	}
	if h.auth != nil {
		// Unreachable through ServeHTTP, which refuses an anonymous write. A
		// handler called some other way must not fall back to a claim.
		return ""
	}
	if c := strings.TrimSpace(claimed); c != "" {
		return c
	}
	return h.operator
}

// gate runs before routing when sign-in is on. It reports whether the request
// may continue, and returns it carrying its identity.
func (h *Handler) gate(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		return r, true
	}
	id, err := h.auth.authenticate(r)
	if err != nil {
		// The account file is missing or broken. Fail closed, and say why.
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("sign-in is unavailable: %v", err))
		return r, false
	}
	if id != nil {
		r = r.WithContext(context.WithValue(r.Context(), identityKey{}, id))
	}
	if publicAPI(r) {
		return r, true
	}
	if id == nil {
		writeErr(w, http.StatusUnauthorized, errors.New("sign in to use this board"))
		return r, false
	}
	if id.MustChange && !isPasswordChange(r) {
		writeErr(w, http.StatusForbidden, errors.New("choose a new password before using the board"))
		return r, false
	}
	if isWrite(r.Method) && id.Role != store.RoleEditor && !isPasswordChange(r) {
		writeErr(w, http.StatusForbidden, errors.New("your account can read this board but not change it"))
		return r, false
	}
	return r, true
}

func publicAPI(r *http.Request) bool {
	switch r.URL.Path {
	case "/api/health", "/api/config":
		return r.Method == http.MethodGet || r.Method == http.MethodHead
	case "/api/signin", "/api/signout":
		return r.Method == http.MethodPost
	}
	return false
}

func isPasswordChange(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/account/password"
}

// authenticate returns the caller's identity, nil for an anonymous caller, or
// an error when the account file cannot be read.
func (a *authState) authenticate(r *http.Request) (*Identity, error) {
	if hdr := r.Header.Get("Authorization"); hdr != "" {
		raw, ok := strings.CutPrefix(hdr, "Bearer ")
		if !ok || strings.TrimSpace(raw) == "" {
			return nil, nil
		}
		acct, found, err := a.accounts.FindToken(strings.TrimSpace(raw))
		if err != nil {
			return nil, err
		}
		if !found || acct.Disabled {
			return nil, nil
		}
		return identityFor(acct, "token"), nil
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, nil
	}
	key := sessionKey(c.Value)
	a.mu.Lock()
	s, ok := a.sessions[key]
	a.mu.Unlock()
	if !ok {
		return nil, nil
	}
	if a.now().After(s.expires) {
		a.drop(key)
		return nil, nil
	}
	acct, found, err := a.accounts.Find(s.user)
	if err != nil {
		return nil, err
	}
	// The file is re-read when it changes, so `tracker users reset`, `disable`
	// and `remove` take effect on the next request, not at the next restart.
	if !found || acct.Disabled || acct.IssuedBefore(s.issued) {
		a.drop(key)
		return nil, nil
	}
	id := identityFor(acct, "session")
	id.MustChange = acct.MustChange
	return id, nil
}

func identityFor(a store.Account, via string) *Identity {
	return &Identity{Name: a.Name, Display: a.DisplayName(), Role: a.Role, Via: via}
}

func sessionKey(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (a *authState) drop(key string) {
	a.mu.Lock()
	delete(a.sessions, key)
	a.mu.Unlock()
}

func (a *authState) dropUser(name string) {
	a.mu.Lock()
	for k, s := range a.sessions {
		if s.user == name {
			delete(a.sessions, k)
		}
	}
	a.mu.Unlock()
}

// issue starts a session for name and sets its cookie.
func (a *authState) issue(w http.ResponseWriter, r *http.Request, name string) error {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return err
	}
	raw := base64.RawURLEncoding.EncodeToString(buf)
	now := a.now()
	a.mu.Lock()
	for k, s := range a.sessions { // prune, so the map cannot grow without bound
		if now.After(s.expires) {
			delete(a.sessions, k)
		}
	}
	a.sessions[sessionKey(raw)] = session{user: name, issued: now, expires: now.Add(a.ttl)}
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    raw,
		Path:     "/",
		MaxAge:   int(a.ttl / time.Second),
		HttpOnly: true,
		// Secure whenever the board is served over TLS. main.go refuses to
		// serve sign-in over plain HTTP on a network address without an
		// explicit -allow-plain-http.
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func clearCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode,
	})
}

// ---------------------------------------------------------------- handlers

type signinReq struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

// dummyHash is checked when the name is unknown, so a wrong name takes as long
// to refuse as a wrong password and the response does not say which it was.
var (
	dummyOnce sync.Once
	dummyHash string
)

func (h *Handler) signin(w http.ResponseWriter, r *http.Request) {
	if h.auth == nil {
		writeErr(w, http.StatusNotFound, errors.New("sign-in is not enabled on this board"))
		return
	}
	var req signinReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	a := h.auth
	name := strings.ToLower(strings.TrimSpace(req.Name))
	ip := remoteIP(r)
	keys := []string{"name:" + name, "ip:" + ip}
	if wait := a.limiter.blocked(keys...); wait > 0 {
		secs := int(wait.Round(time.Second) / time.Second)
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		h.record(r, store.Activity{Event: "signin-refused", User: name, Detail: "locked"})
		writeErr(w, http.StatusTooManyRequests,
			fmt.Errorf("too many failed sign-ins: try again in %d seconds", secs))
		return
	}
	acct, found, err := a.accounts.Find(name)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("sign-in is unavailable: %v", err))
		return
	}
	ok := false
	if found && acct.Password != "" {
		ok = store.CheckPassword(acct.Password, req.Password)
	} else {
		dummyOnce.Do(func() { dummyHash, _ = store.HashPassword("not a password anyone has") })
		store.CheckPassword(dummyHash, req.Password)
	}
	if !ok || acct.Disabled {
		a.limiter.fail(keys...)
		h.record(r, store.Activity{Event: "signin-refused", User: name})
		writeErr(w, http.StatusUnauthorized, errors.New("wrong name or password"))
		return
	}
	a.limiter.succeed(keys...)
	if err := a.issue(w, r, acct.Name); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	h.record(r, store.Activity{Event: "signin", User: acct.Name})
	id := identityFor(acct, "session")
	id.MustChange = acct.MustChange
	writeJSON(w, http.StatusOK, map[string]any{"user": id})
}

func (h *Handler) signout(w http.ResponseWriter, r *http.Request) {
	if h.auth == nil {
		writeErr(w, http.StatusNotFound, errors.New("sign-in is not enabled on this board"))
		return
	}
	who := ""
	if id := identityOf(r); id != nil {
		who = id.Name
	}
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		h.auth.drop(sessionKey(c.Value))
	}
	clearCookie(w, r)
	if who != "" {
		h.record(r, store.Activity{Event: "signout", User: who})
	}
	w.WriteHeader(http.StatusNoContent)
}

type passwordReq struct {
	Current string `json:"current"`
	Next    string `json:"next"`
}

// changePassword lets a signed-in person choose their own password. It signs
// the account out everywhere else and keeps this browser signed in.
func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) {
	if h.auth == nil {
		writeErr(w, http.StatusNotFound, errors.New("sign-in is not enabled on this board"))
		return
	}
	id := identityOf(r)
	if id == nil || id.Via != "session" {
		writeErr(w, http.StatusForbidden, errors.New("sign in with your password to change it"))
		return
	}
	var req passwordReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	a := h.auth
	keys := []string{"name:" + id.Name, "ip:" + remoteIP(r)}
	if wait := a.limiter.blocked(keys...); wait > 0 {
		writeErr(w, http.StatusTooManyRequests, errors.New("too many wrong passwords: try again later"))
		return
	}
	acct, found, err := a.accounts.Find(id.Name)
	if err != nil || !found {
		writeErr(w, http.StatusServiceUnavailable, errors.New("your account could not be read"))
		return
	}
	if !store.CheckPassword(acct.Password, req.Current) {
		a.limiter.fail(keys...)
		writeErr(w, http.StatusForbidden, errors.New("the current password is wrong"))
		return
	}
	if err := store.CheckPasswordRules(req.Next); err != nil {
		writeStoreErr(w, err)
		return
	}
	if req.Next == req.Current {
		writeErr(w, http.StatusBadRequest, errors.New("the new password is the same as the current one"))
		return
	}
	hash, err := store.HashPassword(req.Next)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	stamp := a.now().UTC().Format(time.RFC3339Nano)
	err = a.accounts.Update(func(as []store.Account) ([]store.Account, error) {
		for i := range as {
			if as[i].Name == id.Name {
				as[i].Password, as[i].MustChange, as[i].ValidAfter = hash, false, stamp
				return as, nil
			}
		}
		return nil, store.ErrNoAccount
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	a.limiter.succeed(keys...)
	a.dropUser(id.Name)
	if err := a.issue(w, r, id.Name); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	h.record(r, store.Activity{Event: "password", User: id.Name})
	acct.MustChange = false
	writeJSON(w, http.StatusOK, map[string]any{"user": identityFor(acct, "session")})
}

// ---------------------------------------------------------------- activity

// record appends to the activity log, if there is one. A failure to log is
// reported on the server's own log and does not fail the request: the write it
// describes has already happened.
func (h *Handler) record(r *http.Request, a store.Activity) {
	if h.activity == nil {
		return
	}
	a.Remote = remoteIP(r)
	if err := h.activity.Record(a); err != nil {
		log.Printf("tracker: activity log: %v", err)
	}
}

// statusRecorder captures the status a handler wrote, for the activity log.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// remoteIP is the TCP peer, deliberately not X-Forwarded-For (see isLoopback).
func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ---------------------------------------------------------------- limiter

// signinLimiter counts failed sign-ins per key (a name, an address). The first
// five are free; after that each failure locks the key for 1, 2, 4, 8, then 16
// minutes. A success clears the key.
type signinLimiter struct {
	now func() time.Time
	mu  sync.Mutex
	m   map[string]*failures
}

type failures struct {
	n     int
	last  time.Time
	until time.Time
}

const freeFailures = 5

func newSigninLimiter(now func() time.Time) *signinLimiter {
	return &signinLimiter{now: now, m: map[string]*failures{}}
}

func (l *signinLimiter) blocked(keys ...string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var wait time.Duration
	for _, k := range keys {
		if f := l.m[k]; f != nil && now.Before(f.until) {
			if d := f.until.Sub(now); d > wait {
				wait = d
			}
		}
	}
	return wait
}

func (l *signinLimiter) fail(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for k, f := range l.m { // forget keys quiet for an hour
		if now.Sub(f.last) > time.Hour && now.After(f.until) {
			delete(l.m, k)
		}
	}
	for _, k := range keys {
		f := l.m[k]
		if f == nil {
			f = &failures{}
			l.m[k] = f
		}
		f.n++
		f.last = now
		if f.n >= freeFailures {
			step := f.n - freeFailures
			if step > 4 {
				step = 4
			}
			f.until = now.Add(time.Minute << step)
		}
	}
}

func (l *signinLimiter) succeed(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		delete(l.m, k)
	}
}
