package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gin-gonic/gin"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/cryptutil"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
	"golang.org/x/oauth2"
)

const (
	oidcCallbackPath = "/api/v1/public/auth/oidc/callback"
	oidcLoginPath    = "/api/v1/public/auth/oidc/login"
	oidcCookiePath   = "/api/v1/public/auth/oidc"
	oidcStateCookie  = "ob_oidc_state"
	// oidcPendingTTL bounds how long a user may spend at the provider.
	oidcPendingTTL = 10 * time.Minute
	// oidcMaxPending caps outstanding logins, so unauthenticated hits on the
	// login route cannot grow the map without bound.
	oidcMaxPending = 10000
	// oidcProviderTimeout bounds discovery and token exchange.
	oidcProviderTimeout = 10 * time.Second
	// oidcProviderRetry spaces discovery retries after a failure.
	oidcProviderRetry = 30 * time.Second
)

// Reasons a console sign-in through the provider failed, passed to the
// login page as ?sso_error=. They say what to fix without echoing anything
// the provider or the caller sent.
const (
	ssoErrUnavailable = "provider_unavailable"
	ssoErrDenied      = "denied_by_provider"
	ssoErrExpired     = "expired"
	ssoErrInvalid     = "invalid_response"
	ssoErrNoAccount   = "no_account"
	ssoErrMFA         = "mfa_required"
	ssoErrBusy        = "busy"
	ssoErrIdentity    = "identity_mismatch"
)

type oidcPending struct {
	nonce     string
	verifier  string
	expiresAt time.Time
}

// oidcLogin holds the provider client and the logins in flight. Pending
// state is in memory, like the bootstrap codes it hands off to: a login must
// finish on the replica it started on.
type oidcLogin struct {
	cfg    common.OIDCConfig
	secure bool

	// tokens seals stored refresh tokens; nil when polling is off.
	tokens *cryptutil.Envelope

	mu         sync.Mutex
	provider   *oidc.Provider
	verifier   *oidc.IDTokenVerifier
	oauth      *oauth2.Config
	lastFailed time.Time
	pending    map[string]oidcPending

	// httpClient reaches the provider; nil uses http.DefaultClient.
	httpClient *http.Client
}

// newOIDCLogin checks cfg and returns a login handler, or nil when OIDC is
// off. The provider is contacted on first use, not here, so a provider
// outage does not stop the server starting.
func newOIDCLogin(cfg common.OIDCConfig) (*oidcLogin, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	cfg.Issuer = strings.TrimSpace(cfg.Issuer)
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.RedirectURL = strings.TrimSpace(cfg.RedirectURL)
	if cfg.ClientID == "" {
		return nil, errors.New("auth.oidc.client_id is required")
	}
	issuer, err := url.Parse(cfg.Issuer)
	if err != nil || issuer.Host == "" || !secureOrLoopback(issuer) {
		return nil, errors.New("auth.oidc.issuer must be an https URL (http only for localhost)")
	}
	redirect, err := url.Parse(cfg.RedirectURL)
	if err != nil || redirect.Host == "" || !secureOrLoopback(redirect) || redirect.Path != oidcCallbackPath {
		return nil, fmt.Errorf("auth.oidc.redirect_url must be this server's https URL ending in %s", oidcCallbackPath)
	}
	if cfg.UsernameClaim = strings.TrimSpace(cfg.UsernameClaim); cfg.UsernameClaim == "" {
		cfg.UsernameClaim = "preferred_username"
	}
	if cfg.DisplayName = strings.TrimSpace(cfg.DisplayName); cfg.DisplayName == "" {
		cfg.DisplayName = "SSO"
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"profile", "email"}
	}
	if cfg.GroupsClaim = strings.TrimSpace(cfg.GroupsClaim); cfg.GroupsClaim == "" {
		cfg.GroupsClaim = "groups"
	}
	if err := normalizeProvision(&cfg.Provision); err != nil {
		return nil, err
	}
	var tokens *cryptutil.Envelope
	if cfg.PollInterval != 0 {
		if cfg.PollInterval < minIdPPollInterval {
			return nil, fmt.Errorf("auth.oidc.poll_interval must be at least %s", minIdPPollInterval)
		}
		if strings.TrimSpace(cfg.RefreshTokenKey) == "" {
			return nil, errors.New("auth.oidc.refresh_token_key is required with poll_interval")
		}
		var err error
		if tokens, err = cryptutil.NewEnvelope(cfg.RefreshTokenKey); err != nil {
			return nil, fmt.Errorf("auth.oidc.refresh_token_key: %w", err)
		}
		if !slices.Contains(cfg.Scopes, oidc.ScopeOfflineAccess) {
			cfg.Scopes = append(slices.Clone(cfg.Scopes), oidc.ScopeOfflineAccess)
		}
	}
	return &oidcLogin{
		cfg:     cfg,
		secure:  redirect.Scheme == "https",
		tokens:  tokens,
		pending: make(map[string]oidcPending),
	}, nil
}

func secureOrLoopback(u *url.URL) bool {
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (o *oidcLogin) context(ctx context.Context) context.Context {
	if o.httpClient != nil {
		return oidc.ClientContext(ctx, o.httpClient)
	}
	return ctx
}

// client returns the verifier and OAuth config, discovering the provider
// on first use. A failed discovery is retried at most every 30 seconds.
func (o *oidcLogin) client(ctx context.Context) (*oidc.IDTokenVerifier, *oauth2.Config, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.verifier != nil {
		return o.verifier, o.oauth, nil
	}
	if !o.lastFailed.IsZero() && time.Since(o.lastFailed) < oidcProviderRetry {
		return nil, nil, errors.New("provider discovery failed recently")
	}
	ctx, cancel := context.WithTimeout(o.context(ctx), oidcProviderTimeout)
	defer cancel()
	provider, err := oidc.NewProvider(ctx, o.cfg.Issuer)
	if err != nil {
		o.lastFailed = time.Now()
		return nil, nil, err
	}
	o.provider = provider
	o.verifier = provider.Verifier(&oidc.Config{ClientID: o.cfg.ClientID})
	o.oauth = &oauth2.Config{
		ClientID:     o.cfg.ClientID,
		ClientSecret: o.cfg.ClientSecret,
		RedirectURL:  o.cfg.RedirectURL,
		Endpoint:     provider.Endpoint(),
		Scopes:       append([]string{oidc.ScopeOpenID}, o.cfg.Scopes...),
	}
	return o.verifier, o.oauth, nil
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// begin records a new login and returns its state.
func (o *oidcLogin) begin(nonce, verifier string) (string, error) {
	state, err := randomToken()
	if err != nil {
		return "", err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now()
	if len(o.pending) >= oidcMaxPending {
		for k, p := range o.pending {
			if now.After(p.expiresAt) {
				delete(o.pending, k)
			}
		}
		if len(o.pending) >= oidcMaxPending {
			return "", errOIDCBusy
		}
	}
	o.pending[state] = oidcPending{nonce: nonce, verifier: verifier, expiresAt: now.Add(oidcPendingTTL)}
	return state, nil
}

var errOIDCBusy = errors.New("too many sign-ins in progress")

// finish consumes a login's state; it is single-use whatever the outcome.
func (o *oidcLogin) finish(state string) (oidcPending, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	p, ok := o.pending[state]
	if !ok {
		return oidcPending{}, false
	}
	delete(o.pending, state)
	return p, time.Now().Before(p.expiresAt)
}

func (o *oidcLogin) setStateCookie(c *gin.Context, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     oidcStateCookie,
		Value:    value,
		Path:     oidcCookiePath,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   o.secure,
		// Lax, not Strict: the provider's redirect back is a cross-site
		// top-level GET, which must carry the cookie.
		SameSite: http.SameSiteLaxMode,
	})
}

func ssoRedirect(c *gin.Context, reason string) {
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusFound, "/ui/login?sso_error="+url.QueryEscape(reason))
}

// getOIDCInfo is GET /public/auth/oidc: whether the console offers SSO,
// and how to start it.
func (s *APIServer) getOIDCInfo(c *gin.Context) {
	if s.oidc == nil {
		c.JSON(http.StatusOK, gin.H{"enabled": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"enabled":      true,
		"display_name": s.oidc.cfg.DisplayName,
		"login_url":    oidcLoginPath,
	})
}

// startOIDCLogin is GET /public/auth/oidc/login. It sends the browser to
// the provider with a fresh state (bound to this browser by a cookie), a
// nonce, and a PKCE challenge.
func (s *APIServer) startOIDCLogin(c *gin.Context) {
	if s.oidc == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "single sign-on is not configured"})
		return
	}
	_, oauth, err := s.oidc.client(c.Request.Context())
	if err != nil {
		s.logger.Warn("OIDC provider unavailable: %v", err)
		ssoRedirect(c, ssoErrUnavailable)
		return
	}
	nonce, err := randomToken()
	if err != nil {
		s.fail(c, err)
		return
	}
	verifier := oauth2.GenerateVerifier()
	state, err := s.oidc.begin(nonce, verifier)
	if errors.Is(err, errOIDCBusy) {
		ssoRedirect(c, ssoErrBusy)
		return
	}
	if err != nil {
		s.fail(c, err)
		return
	}
	s.oidc.setStateCookie(c, state, int(oidcPendingTTL.Seconds()))
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusFound, oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)))
}

// oidcCallback is GET /public/auth/oidc/callback. It checks the state
// against the browser's cookie, redeems the code with the PKCE verifier,
// verifies the ID token and its nonce, maps it to an existing local user,
// and hands the browser a single-use bootstrap code for the login page to
// redeem, as `osh login` does.
func (s *APIServer) oidcCallback(c *gin.Context) {
	if s.oidc == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "single sign-on is not configured"})
		return
	}
	cookie, _ := c.Cookie(oidcStateCookie)
	s.oidc.setStateCookie(c, "", -1)
	state := c.Query("state")
	if state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(cookie)) != 1 {
		ssoRedirect(c, ssoErrExpired)
		return
	}
	pending, ok := s.oidc.finish(state)
	if !ok {
		ssoRedirect(c, ssoErrExpired)
		return
	}
	if c.Query("error") != "" {
		ssoRedirect(c, ssoErrDenied)
		return
	}
	code := c.Query("code")
	if code == "" {
		ssoRedirect(c, ssoErrInvalid)
		return
	}
	verifier, oauth, err := s.oidc.client(c.Request.Context())
	if err != nil {
		s.logger.Warn("OIDC provider unavailable: %v", err)
		ssoRedirect(c, ssoErrUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(s.oidc.context(c.Request.Context()), oidcProviderTimeout)
	defer cancel()
	token, err := oauth.Exchange(ctx, code, oauth2.VerifierOption(pending.verifier))
	if err != nil {
		s.logger.Warn("OIDC code exchange failed: %v", err)
		ssoRedirect(c, ssoErrInvalid)
		return
	}
	rawID, _ := token.Extra("id_token").(string)
	if rawID == "" {
		s.logger.Warn("OIDC token response has no id_token")
		ssoRedirect(c, ssoErrInvalid)
		return
	}
	idToken, err := verifier.Verify(ctx, rawID)
	if err != nil {
		s.logger.Warn("OIDC ID token rejected: %v", err)
		ssoRedirect(c, ssoErrInvalid)
		return
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(pending.nonce)) != 1 {
		s.logger.Warn("OIDC ID token nonce mismatch")
		ssoRedirect(c, ssoErrInvalid)
		return
	}
	var claims map[string]any
	if err := idToken.Claims(&claims); err != nil {
		ssoRedirect(c, ssoErrInvalid)
		return
	}
	meta := map[string]interface{}{"issuer": idToken.Issuer, "subject": idToken.Subject}

	if len(s.oidc.cfg.RequireAMR) > 0 && !amrSatisfies(claims["amr"], s.oidc.cfg.RequireAMR) {
		meta["reason"] = "amr"
		s.recordAuditAs(c, "", "auth.login.oidc.denied", "oidc", meta)
		ssoRedirect(c, ssoErrMFA)
		return
	}
	username, ok := oidcUsername(claims, s.oidc.cfg.UsernameClaim)
	if !ok {
		meta["reason"] = "claim"
		s.recordAuditAs(c, "", "auth.login.oidc.denied", "oidc", meta)
		ssoRedirect(c, ssoErrNoAccount)
		return
	}
	meta["username"] = username
	_, hasGroups := claims[s.oidc.cfg.GroupsClaim]
	groups := common.IdPGroupsFromClaim(claims[s.oidc.cfg.GroupsClaim])
	user, refusal, err := s.oidcUser(c, idToken, username, claims, groups, meta)
	if refusal != "" {
		ssoRedirect(c, refusal)
		return
	}
	if err != nil {
		s.logger.Error("OIDC user lookup failed: %v", err)
		ssoRedirect(c, ssoErrUnavailable)
		return
	}
	mappings, err := s.store.ListIdPGroupMappings(c.Request.Context())
	if err == nil {
		if !hasGroups && len(mappings) > 0 {
			s.logger.Warn("OIDC ID token for %s has no %q claim; group mappings treat it as no groups", username, s.oidc.cfg.GroupsClaim)
		}
		err = s.syncIdPUser(c, user.ID, user, groups, mappings, map[string]interface{}{"trigger": "auth.login.oidc"})
	}
	if err != nil {
		// Signing in with access the provider may have taken away is worse
		// than not signing in.
		s.logger.Error("OIDC group sync for %s failed: %v", username, err)
		ssoRedirect(c, ssoErrUnavailable)
		return
	}
	s.keepRefreshToken(c, user, idToken, token)
	bootstrap, _, err := s.bootstrap.Issue(user.ID)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.recordAuditAs(c, user.ID, "auth.login.oidc", "user:"+user.ID, map[string]interface{}{
		"username": user.Username,
		"role":     user.EffectiveRole(),
		"method":   "oidc",
		"issuer":   idToken.Issuer,
		"subject":  idToken.Subject,
	})
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusFound, "/ui/login?code="+url.QueryEscape(bootstrap))
}

// oidcUser returns the account an ID token signs in to. The provider's subject
// decides once an account is bound to one: people can often change the
// username claim, so it only picks the account for a first sign-in, which
// binds the two. A non-empty refusal is the code to send the browser back with.
func (s *APIServer) oidcUser(c *gin.Context, idToken *oidc.IDToken, username string, claims map[string]any, groups []string, meta map[string]interface{}) (*common.User, string, error) {
	ctx := c.Request.Context()
	user, err := s.store.GetUserByIdPIdentity(ctx, idToken.Issuer, idToken.Subject)
	if err == nil || !errors.Is(err, database.ErrNotFound) {
		return user, "", err
	}
	user, err = s.store.GetUserByUsername(ctx, username)
	if errors.Is(err, database.ErrNotFound) {
		var refusal string
		if user, refusal = s.provisionOIDCUser(c, username, claims, groups, meta); refusal != "" {
			return nil, refusal, nil
		}
		err = nil
	}
	if err != nil {
		return nil, "", err
	}
	bound, err := s.store.BindIdPIdentity(ctx, user.ID, idToken.Issuer, idToken.Subject)
	if errors.Is(err, database.ErrIdentityBound) {
		meta["reason"] = "identity_mismatch"
		s.recordAuditAs(c, "", "auth.login.oidc.denied", "user:"+user.ID, meta)
		return nil, ssoErrIdentity, nil
	}
	if err != nil {
		return nil, "", err
	}
	if bound {
		s.recordAuditAs(c, user.ID, "user.sso.link", "user:"+user.ID, map[string]interface{}{
			"username": user.Username,
			"issuer":   idToken.Issuer,
			"subject":  idToken.Subject,
		})
	}
	return user, "", nil
}

// oidcUsername reads the claim a login is matched on. An email claim counts
// only when the provider says the address is verified.
func oidcUsername(claims map[string]any, claim string) (string, bool) {
	v, _ := claims[claim].(string)
	v = strings.TrimSpace(v)
	if v == "" {
		return "", false
	}
	if claim == "email" {
		if verified, _ := claims["email_verified"].(bool); !verified {
			return "", false
		}
	}
	return v, true
}

func amrSatisfies(raw any, want []string) bool {
	list, _ := raw.([]any)
	for _, m := range list {
		if s, ok := m.(string); ok && slices.Contains(want, s) {
			return true
		}
	}
	return false
}

// mustSetPassword reports whether the console should make user set a local
// password before going on. With single sign-on configured, a user without
// one can always sign in through the provider, so it stays optional.
func (s *APIServer) mustSetPassword(user *common.User) bool {
	return !user.HasPassword() && s.oidc == nil
}
