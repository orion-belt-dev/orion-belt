package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// The poll loop runs rounds on its interval and leaves access alone when the
// provider cannot be reached.
func TestGateway_IdPPollLoop(t *testing.T) {
	var discovery atomic.Int32
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		discovery.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(idp.Close)

	h := startHarnessWith(t, func(cfg *common.Config) {
		cfg.Auth.OIDC = common.OIDCConfig{
			Enabled: true, Issuer: idp.URL, ClientID: "orion",
			RedirectURL:     "http://127.0.0.1:8080/api/v1/public/auth/oidc/callback",
			PollInterval:    time.Minute,
			RefreshTokenKey: "poll tests only",
		}
	}, nil)
	if got := h.srv.apiServer.IdPPollInterval(); got != time.Minute {
		t.Fatalf("poll interval = %s", got)
	}
	ctx := context.Background()
	if err := h.srv.store.PutIdPRefreshToken(ctx, &common.IdPRefreshToken{
		UserID: h.alice.ID, Issuer: idp.URL, Subject: "sub", Sealed: []byte("sealed"),
	}); err != nil {
		t.Fatal(err)
	}

	// Each round may take up to the interval, so give it time to reach
	// the provider.
	go h.srv.runIdPPollLoop(500 * time.Millisecond)
	eventually(t, "a poll round to ask the provider", func() bool { return discovery.Load() > 0 })
	if l, err := h.srv.store.ListIdPRefreshTokens(ctx); err != nil || len(l) != 1 {
		t.Fatalf("tokens after an unreachable provider = %v, %v", l, err)
	}
}
