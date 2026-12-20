package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gin-gonic/gin"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"golang.org/x/oauth2"
)

// minIdPPollInterval keeps the poll from hammering the provider.
const minIdPPollInterval = time.Minute

const idpPollTrigger = "idp.poll"

// IdPPollInterval is how often PollIdPGroups should run; 0 when polling is
// off.
func (s *APIServer) IdPPollInterval() time.Duration {
	if s.oidc == nil || s.oidc.tokens == nil {
		return 0
	}
	return s.oidc.cfg.PollInterval
}

// keepRefreshToken stores the refresh token from a sign-in, sealed, for the
// group poll. A sign-in without one is still let in: the poll then skips
// the user until a sign-in brings a token.
func (s *APIServer) keepRefreshToken(c *gin.Context, user *common.User, idToken *oidc.IDToken, token *oauth2.Token) {
	if s.oidc.tokens == nil {
		return
	}
	if token.RefreshToken == "" {
		s.logger.Warn("OIDC sign-in for %s returned no refresh token; their groups are read again only at their next sign-in", user.Username)
		return
	}
	sealed, err := s.oidc.tokens.Encrypt([]byte(token.RefreshToken))
	if err == nil {
		err = s.store.PutIdPRefreshToken(c.Request.Context(), &common.IdPRefreshToken{
			UserID: user.ID, Issuer: idToken.Issuer, Subject: idToken.Subject, Sealed: sealed,
		})
	}
	if err != nil {
		s.logger.Error("Storing the refresh token for %s failed: %v", user.Username, err)
	}
}

// IdPPollResult counts what one poll round did.
type IdPPollResult struct {
	Polled  int
	Revoked int
	Skipped int
	Failed  int
}

// PollIdPGroups reads the groups of every user with a stored refresh token
// from the provider and applies the group mappings, as a sign-in would. A
// user whose token the provider refuses loses all access the mappings gave
// and must sign in again to get it back. One replica runs a round at a time;
// ran is false when another held it.
func (s *APIServer) PollIdPGroups(ctx context.Context) (res IdPPollResult, ran bool, err error) {
	if s.IdPPollInterval() == 0 {
		return res, false, nil
	}
	ran, err = s.store.WithIdPPollLock(ctx, func(ctx context.Context) error {
		var err error
		res, err = s.pollIdPRound(ctx)
		return err
	})
	return res, ran, err
}

func (s *APIServer) pollIdPRound(ctx context.Context) (IdPPollResult, error) {
	var res IdPPollResult
	tokens, err := s.store.ListIdPRefreshTokens(ctx)
	if err != nil || len(tokens) == 0 {
		return res, err
	}
	_, oauth, err := s.oidc.client(ctx)
	if err != nil {
		return res, fmt.Errorf("provider unavailable: %w", err)
	}
	mappings, err := s.store.ListIdPGroupMappings(ctx)
	if err != nil {
		return res, err
	}
	var errs []error
	for _, t := range tokens {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		outcome, err := s.pollIdPUser(ctx, oauth, mappings, t)
		switch outcome {
		case pollSynced:
			res.Polled++
		case pollRevoked:
			res.Revoked++
		case pollSkipped:
			res.Skipped++
		default:
			res.Failed++
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("user %s: %w", t.UserID, err))
		}
	}
	return res, errors.Join(errs...)
}

type pollOutcome int

const (
	pollFailed pollOutcome = iota
	pollSynced
	pollRevoked
	pollSkipped
)

func (s *APIServer) pollIdPUser(ctx context.Context, oauth *oauth2.Config, mappings []*common.IdPGroupMapping, t *common.IdPRefreshToken) (pollOutcome, error) {
	plain, err := s.oidc.tokens.Decrypt(t.Sealed)
	if err != nil {
		// Most likely refresh_token_key changed. The user cannot be checked
		// against the provider, so they keep nothing the provider gave.
		return s.revokeIdPUser(ctx, t, "token_unreadable")
	}
	pctx, cancel := context.WithTimeout(s.oidc.context(ctx), oidcProviderTimeout)
	defer cancel()
	tok, err := oauth.TokenSource(pctx, &oauth2.Token{RefreshToken: string(plain)}).Token()
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.ErrorCode == "invalid_grant" {
			return s.revokeIdPUser(ctx, t, "invalid_grant")
		}
		// The provider is down or slow: try again next round.
		return pollFailed, err
	}
	claims, subject, err := s.refreshedClaims(pctx, tok)
	if err != nil {
		return pollFailed, err
	}
	if subject != t.Subject {
		return s.revokeIdPUser(ctx, t, "subject_changed")
	}

	var sealed []byte
	if tok.RefreshToken != "" && tok.RefreshToken != string(plain) {
		if sealed, err = s.oidc.tokens.Encrypt([]byte(tok.RefreshToken)); err != nil {
			return pollFailed, err
		}
	}
	current, err := s.store.UpdateIdPRefreshToken(ctx, t.UserID, t.Version, sealed, time.Now().UTC())
	if err != nil {
		return pollFailed, err
	}
	if !current {
		// A sign-in stored a newer token and applied its groups meanwhile.
		return pollSkipped, nil
	}
	raw, ok := claims[s.oidc.cfg.GroupsClaim]
	if !ok {
		// Some providers leave groups out of refreshed tokens. Absent is
		// not empty here: change nothing rather than revoke on a guess.
		s.logger.Warn("IdP poll: refreshed token for user %s has no %q claim; groups unchanged", t.UserID, s.oidc.cfg.GroupsClaim)
		return pollSkipped, nil
	}
	user, err := s.store.GetUser(ctx, t.UserID)
	if err != nil {
		return pollFailed, err
	}
	if err := s.syncIdPUserCtx(ctx, user, common.IdPGroupsFromClaim(raw), mappings, map[string]interface{}{"trigger": idpPollTrigger}); err != nil {
		return pollFailed, err
	}
	return pollSynced, nil
}

// refreshedClaims reads the claims of a refreshed sign-in: from the new ID
// token when the provider sent one, otherwise from the userinfo endpoint.
func (s *APIServer) refreshedClaims(ctx context.Context, tok *oauth2.Token) (map[string]any, string, error) {
	verifier, _, err := s.oidc.client(ctx)
	if err != nil {
		return nil, "", err
	}
	var claims map[string]any
	if rawID, _ := tok.Extra("id_token").(string); rawID != "" {
		idToken, err := verifier.Verify(ctx, rawID)
		if err != nil {
			return nil, "", fmt.Errorf("refreshed ID token rejected: %w", err)
		}
		if err := idToken.Claims(&claims); err != nil {
			return nil, "", err
		}
		return claims, idToken.Subject, nil
	}
	s.oidc.mu.Lock()
	provider := s.oidc.provider
	s.oidc.mu.Unlock()
	info, err := provider.UserInfo(ctx, oauth2.StaticTokenSource(tok))
	if err != nil {
		return nil, "", fmt.Errorf("userinfo: %w", err)
	}
	if err := info.Claims(&claims); err != nil {
		return nil, "", err
	}
	return claims, info.Subject, nil
}

// revokeIdPUser takes away everything the group mappings gave a user, as a
// sign-in listing no groups would, and forgets their token. It does nothing
// when a sign-in stored a newer token meanwhile.
func (s *APIServer) revokeIdPUser(ctx context.Context, t *common.IdPRefreshToken, reason string) (pollOutcome, error) {
	deleted, err := s.store.DeleteIdPRefreshToken(ctx, t.UserID, t.Version)
	if err != nil {
		return pollFailed, err
	}
	if !deleted {
		return pollSkipped, nil
	}
	user, err := s.store.GetUser(ctx, t.UserID)
	if err != nil {
		return pollFailed, err
	}
	mappings, err := s.store.ListIdPGroupMappings(ctx)
	if err != nil {
		return pollFailed, err
	}
	trigger := map[string]interface{}{"trigger": idpPollTrigger, "reason": reason}
	err = s.syncIdPUserCtx(ctx, user, nil, mappings, trigger)
	s.recordAuditCtx(ctx, "", "", "idp.poll.revoked", "user:"+user.ID, map[string]interface{}{
		"username": user.Username, "reason": reason, "subject": t.Subject, "issuer": t.Issuer,
	})
	if err != nil {
		return pollFailed, err
	}
	return pollRevoked, nil
}

// syncIdPUserCtx is syncIdPUser for work no request started.
func (s *APIServer) syncIdPUserCtx(ctx context.Context, user *common.User, groups []string, mappings []*common.IdPGroupMapping, trigger map[string]interface{}) error {
	s.idpMu.Lock()
	defer s.idpMu.Unlock()
	sy := &idpSync{s: s, ctx: ctx, trigger: trigger}
	return sy.user(user, groups, mappings)
}
