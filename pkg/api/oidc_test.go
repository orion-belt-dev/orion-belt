package api

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// fakeIdP is a minimal OpenID provider: discovery, JWKS, an authorize step
// the test drives by hand, and a token endpoint that checks PKCE.
type fakeIdP struct {
	t   *testing.T
	srv *httptest.Server
	key *rsa.PrivateKey

	mu sync.Mutex
	// codes maps an authorization code to what was asked for with it.
	codes map[string]fakeGrant
	// claims are added to (or override) the ID token's claims.
	claims map[string]any
	// tamper, when set, rewrites the ID token's claims after defaults.
	tamper func(map[string]any)

	// refresh holds the refresh tokens the provider accepts. One is issued
	// when the authorize request asked for offline_access.
	refresh map[string]bool
	issued  int
	// rotate issues a new refresh token on each refresh and retires the old.
	rotate bool
	// noRefreshIDToken leaves the ID token out of refresh responses, so
	// claims come from the userinfo endpoint.
	noRefreshIDToken bool
	// refreshes counts refresh_token grants.
	refreshes int
}

type fakeGrant struct {
	nonce, challenge string
	offline          bool
}

// newRefreshToken issues a refresh token; f.mu must be held.
func (f *fakeIdP) newRefreshToken() string {
	f.issued++
	rt := fmt.Sprintf("rt-%d", f.issued)
	f.refresh[rt] = true
	return rt
}

// revokeRefreshTokens makes the provider refuse every refresh token issued.
func (f *fakeIdP) revokeRefreshTokens() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refresh = map[string]bool{}
}

func newFakeIdP(t *testing.T) *fakeIdP {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIdP{t: t, key: key, codes: map[string]fakeGrant{}, claims: map[string]any{}, refresh: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.srv.URL,
			"authorization_endpoint":                f.srv.URL + "/authorize",
			"token_endpoint":                        f.srv.URL + "/token",
			"userinfo_endpoint":                     f.srv.URL + "/userinfo",
			"jwks_uri":                              f.srv.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
			"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		claims := map[string]any{"sub": "idp-sub-1"}
		for k, v := range f.claims {
			claims[k] = v
		}
		if f.tamper != nil {
			f.tamper(claims)
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(claims)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("grant_type") == "refresh_token" {
			f.mu.Lock()
			f.refreshes++
			rt := r.PostForm.Get("refresh_token")
			if !f.refresh[rt] {
				f.mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
			resp := map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 300}
			if f.rotate {
				delete(f.refresh, rt)
				resp["refresh_token"] = f.newRefreshToken()
			}
			noID := f.noRefreshIDToken
			f.mu.Unlock()
			if !noID {
				resp["id_token"] = f.idToken("")
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		f.mu.Lock()
		grant, ok := f.codes[r.PostForm.Get("code")]
		delete(f.codes, r.PostForm.Get("code"))
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != grant.challenge {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		resp := map[string]any{
			"access_token": "at", "token_type": "Bearer", "expires_in": 300,
			"id_token": f.idToken(grant.nonce),
		}
		if grant.offline {
			f.mu.Lock()
			resp["refresh_token"] = f.newRefreshToken()
			f.mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIdP) idToken(nonce string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	claims := map[string]any{
		"iss": f.srv.URL, "aud": "orion", "sub": "idp-sub-1", "nonce": nonce,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
	for k, v := range f.claims {
		claims[k] = v
	}
	if f.tamper != nil {
		f.tamper(claims)
	}
	enc := func(v any) string {
		raw, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	signing := enc(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"}) + "." + enc(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
	if err != nil {
		f.t.Fatal(err)
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// authorize plays the provider's login page: it reads the authorize URL the
// gateway sent the browser to and returns the callback URL with a code.
func (f *fakeIdP) authorize(t *testing.T, location string) string {
	t.Helper()
	u, err := url.Parse(location)
	if err != nil || !strings.HasPrefix(location, f.srv.URL+"/authorize") {
		t.Fatalf("not sent to the provider: %q", location)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("nonce") == "" ||
		q.Get("client_id") != "orion" || !strings.Contains(q.Get("scope"), "openid") {
		t.Fatalf("authorize request lacks PKCE, nonce or scope: %v", q)
	}
	code := "code-" + q.Get("state")[:8]
	f.mu.Lock()
	f.codes[code] = fakeGrant{
		nonce: q.Get("nonce"), challenge: q.Get("code_challenge"),
		offline: slices.Contains(strings.Fields(q.Get("scope")), "offline_access"),
	}
	f.mu.Unlock()
	return oidcCallbackPath + "?" + url.Values{"state": {q.Get("state")}, "code": {code}}.Encode()
}

func oidcEnv(t *testing.T, idp *fakeIdP, mutate func(*common.OIDCConfig)) *env {
	cfg := common.OIDCConfig{
		Enabled:     true,
		Issuer:      idp.srv.URL,
		ClientID:    "orion",
		RedirectURL: "http://127.0.0.1:8080" + oidcCallbackPath,
		DisplayName: "Example SSO",
	}
	if mutate != nil {
		mutate(&cfg)
	}
	e := newEnv(t, func(o *Options) { o.OIDC = cfg })
	if e.srv.oidc == nil {
		t.Fatal("OIDC not enabled")
	}
	e.srv.oidc.httpClient = idp.srv.Client()
	return e
}

// startLogin begins a login and returns the provider URL and state cookie.
func startLogin(t *testing.T, e *env) (string, string) {
	t.Helper()
	r := e.do(http.MethodGet, oidcLoginPath, "", nil)
	if r.code != http.StatusFound {
		t.Fatalf("login start = %d %s", r.code, r.body)
	}
	cookie := r.hdr.Get("Set-Cookie")
	if !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Lax") {
		t.Fatalf("state cookie = %q", cookie)
	}
	return r.hdr.Get("Location"), strings.SplitN(cookie, ";", 2)[0]
}

func ssoError(t *testing.T, r resp) string {
	t.Helper()
	if r.code != http.StatusFound {
		t.Fatalf("callback = %d %s", r.code, r.body)
	}
	u, _ := url.Parse(r.hdr.Get("Location"))
	return u.Query().Get("sso_error")
}

func TestOIDC_LoginSignsInExistingUser(t *testing.T) {
	idp := newFakeIdP(t)
	idp.claims["preferred_username"] = "alice"
	e := oidcEnv(t, idp, nil)

	info := e.do(http.MethodGet, "/api/v1/public/auth/oidc", "", nil).obj(t)
	if info["enabled"] != true || info["display_name"] != "Example SSO" || info["login_url"] != oidcLoginPath {
		t.Fatalf("info = %v", info)
	}

	location, cookie := startLogin(t, e)
	cb := e.do(http.MethodGet, idp.authorize(t, location), "", nil, "Cookie", cookie)
	if cb.code != http.StatusFound || !strings.HasPrefix(cb.hdr.Get("Location"), "/ui/login?code=") {
		t.Fatalf("callback = %d %q %s", cb.code, cb.hdr.Get("Location"), cb.body)
	}
	if !strings.Contains(cb.hdr.Get("Set-Cookie"), "Max-Age=0") {
		t.Fatal("state cookie not cleared")
	}
	u, _ := url.Parse(cb.hdr.Get("Location"))
	redeemed := e.do(http.MethodPost, "/api/v1/public/auth/browser-bootstrap/redeem", "", map[string]string{"code": u.Query().Get("code")})
	e.expect(redeemed, http.StatusOK)
	var login struct {
		SessionToken string `json:"session_token"`
		User         struct {
			Username        string `json:"username"`
			MustSetPassword bool   `json:"must_set_password"`
		} `json:"user"`
	}
	redeemed.json(t, &login)
	if login.User.Username != "alice" || login.SessionToken == "" || login.User.MustSetPassword {
		t.Fatalf("redeemed = %+v", login)
	}
	logs := e.auditLogsFor("auth.login.oidc")
	if len(logs) != 1 || logs[0].UserID != e.alice.ID || logs[0].Metadata["subject"] != "idp-sub-1" {
		t.Fatalf("audit = %+v", logs)
	}

	// The state is single-use: replaying the callback fails.
	if got := ssoError(t, e.do(http.MethodGet, idp.authorize(t, location), "", nil, "Cookie", cookie)); got != ssoErrExpired {
		t.Fatalf("replayed state: sso_error=%q", got)
	}
}

func TestOIDC_CallbackRefusals(t *testing.T) {
	idp := newFakeIdP(t)
	e := oidcEnv(t, idp, func(c *common.OIDCConfig) { c.RequireAMR = []string{"mfa"} })

	run := func(setup func(), mangle func(cb, cookie string) (string, string)) string {
		t.Helper()
		idp.mu.Lock()
		idp.claims = map[string]any{"preferred_username": "alice", "amr": []string{"pwd", "mfa"}}
		idp.tamper = nil
		idp.mu.Unlock()
		if setup != nil {
			setup()
		}
		location, cookie := startLogin(t, e)
		cb := idp.authorize(t, location)
		if mangle != nil {
			cb, cookie = mangle(cb, cookie)
		}
		return ssoError(t, e.do(http.MethodGet, cb, "", nil, "Cookie", cookie))
	}

	if got := run(nil, nil); got != "" {
		t.Fatalf("baseline login refused: %q", got)
	}
	cases := []struct {
		name   string
		setup  func()
		mangle func(cb, cookie string) (string, string)
		want   string
	}{
		{"no cookie", nil, func(cb, _ string) (string, string) { return cb, "" }, ssoErrExpired},
		{"other browser's cookie", nil, func(cb, _ string) (string, string) { return cb, oidcStateCookie + "=forged" }, ssoErrExpired},
		{"provider error", nil, func(cb, c string) (string, string) { return cb + "&error=access_denied", c }, ssoErrDenied},
		{"no code", nil, func(cb, c string) (string, string) {
			u, _ := url.Parse(cb)
			q := u.Query()
			q.Del("code")
			return u.Path + "?" + q.Encode(), c
		}, ssoErrInvalid},
		{"wrong code", nil, func(cb, c string) (string, string) { return strings.Replace(cb, "code=code-", "code=nope-", 1), c }, ssoErrInvalid},
		{"wrong nonce", func() { idp.tamper = func(m map[string]any) { m["nonce"] = "other" } }, nil, ssoErrInvalid},
		{"wrong audience", func() { idp.tamper = func(m map[string]any) { m["aud"] = "someone-else" } }, nil, ssoErrInvalid},
		{"expired token", func() { idp.tamper = func(m map[string]any) { m["exp"] = time.Now().Add(-time.Hour).Unix() } }, nil, ssoErrInvalid},
		{"no second factor", func() { idp.claims["amr"] = []string{"pwd"} }, nil, ssoErrMFA},
		{"no username claim", func() { delete(idp.claims, "preferred_username") }, nil, ssoErrNoAccount},
		{"unknown user", func() { idp.claims["preferred_username"], idp.claims["sub"] = "mallory", "sub-mallory" }, nil, ssoErrNoAccount},
	}
	for _, tc := range cases {
		if got := run(tc.setup, tc.mangle); got != tc.want {
			t.Errorf("%s: sso_error=%q, want %q", tc.name, got, tc.want)
		}
	}
	if n := len(e.auditLogsFor("auth.login.oidc.denied")); n != 3 {
		t.Fatalf("denied logins audited %d times, want 3", n)
	}
}

func TestOIDC_EmailClaimNeedsVerification(t *testing.T) {
	claims := map[string]any{"email": "alice"}
	if _, ok := oidcUsername(claims, "email"); ok {
		t.Fatal("unverified email accepted")
	}
	claims["email_verified"] = true
	if v, ok := oidcUsername(claims, "email"); !ok || v != "alice" {
		t.Fatal("verified email refused")
	}
	if _, ok := oidcUsername(map[string]any{"preferred_username": "  "}, "preferred_username"); ok {
		t.Fatal("blank claim accepted")
	}
}

func TestOIDC_ConfigAndAvailability(t *testing.T) {
	if l, err := newOIDCLogin(common.OIDCConfig{}); l != nil || err != nil {
		t.Fatal("disabled config should give no login")
	}
	good := common.OIDCConfig{
		Enabled: true, Issuer: "https://idp.example.com", ClientID: "orion",
		RedirectURL: "https://gw.example.com" + oidcCallbackPath,
	}
	l, err := newOIDCLogin(good)
	if err != nil || !l.secure || l.cfg.UsernameClaim != "preferred_username" || l.cfg.DisplayName != "SSO" || len(l.cfg.Scopes) != 2 {
		t.Fatalf("defaults: %+v %v", l, err)
	}
	for name, mutate := range map[string]func(*common.OIDCConfig){
		"no client":         func(c *common.OIDCConfig) { c.ClientID = " " },
		"http issuer":       func(c *common.OIDCConfig) { c.Issuer = "http://idp.example.com" },
		"bad issuer":        func(c *common.OIDCConfig) { c.Issuer = "::" },
		"http redirect":     func(c *common.OIDCConfig) { c.RedirectURL = "http://gw.example.com" + oidcCallbackPath },
		"wrong path":        func(c *common.OIDCConfig) { c.RedirectURL = "https://gw.example.com/callback" },
		"other scheme":      func(c *common.OIDCConfig) { c.Issuer = "ftp://idp.example.com" },
		"loopback redirect": nil,
	} {
		c := good
		if mutate == nil {
			c.RedirectURL = "http://localhost:8080" + oidcCallbackPath
			if _, err := newOIDCLogin(c); err != nil {
				t.Errorf("%s refused: %v", name, err)
			}
			continue
		}
		mutate(&c)
		if _, err := newOIDCLogin(c); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	// Without OIDC the routes say so, and users without a password must set one.
	e := newEnv(t, nil)
	if info := e.do(http.MethodGet, "/api/v1/public/auth/oidc", "", nil).obj(t); info["enabled"] != false {
		t.Fatalf("info = %v", info)
	}
	e.expect(e.do(http.MethodGet, oidcLoginPath, "", nil), http.StatusNotFound)
	e.expect(e.do(http.MethodGet, oidcCallbackPath, "", nil), http.StatusNotFound)
	if me := e.do(http.MethodGet, "/api/v1/auth/me", e.aliceKey, nil).obj(t); me["must_set_password"] != true {
		t.Fatalf("me = %v", me)
	}

	// A provider that is down sends the browser back with a reason, and
	// discovery is not retried on every click.
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	e = newEnv(t, func(o *Options) {
		o.OIDC = common.OIDCConfig{Enabled: true, Issuer: down.URL, ClientID: "orion", RedirectURL: "http://127.0.0.1" + oidcCallbackPath}
	})
	if got := ssoError(t, e.do(http.MethodGet, oidcLoginPath, "", nil)); got != ssoErrUnavailable {
		t.Fatalf("sso_error=%q", got)
	}
	if e.srv.oidc.lastFailed.IsZero() {
		t.Fatal("failure not remembered")
	}
	if got := ssoError(t, e.do(http.MethodGet, oidcLoginPath, "", nil)); got != ssoErrUnavailable {
		t.Fatalf("sso_error=%q", got)
	}
	if me := e.do(http.MethodGet, "/api/v1/auth/me", e.aliceKey, nil).obj(t); me["must_set_password"] != false {
		t.Fatalf("with SSO configured, me = %v", me)
	}
}

func TestOIDC_PendingIsBounded(t *testing.T) {
	l, err := newOIDCLogin(common.OIDCConfig{
		Enabled: true, Issuer: "https://idp.example.com", ClientID: "orion",
		RedirectURL: "https://gw.example.com" + oidcCallbackPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	for range oidcMaxPending {
		if _, err := l.begin("n", "v"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.begin("n", "v"); err != errOIDCBusy {
		t.Fatalf("over the cap: %v", err)
	}
	// Expired entries make room again.
	for k, p := range l.pending {
		p.expiresAt = time.Now().Add(-time.Second)
		l.pending[k] = p
		break
	}
	state, err := l.begin("n", "v")
	if err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if _, ok := l.finish(state); !ok {
		t.Fatal("fresh state not accepted")
	}
	if _, ok := l.finish(state); ok {
		t.Fatal("state accepted twice")
	}
}
