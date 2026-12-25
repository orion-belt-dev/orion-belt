package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// A browser cannot send headers on a WebSocket; the session cookie is enough,
// so the token stays out of the URL.
func TestTerminalWS_CookieAuthenticates(t *testing.T) {
	e := newEnv(t, nil)
	e.withAgentBridge(func(string, []byte) (string, uint32) { return "", 0 })
	e.grant(e.alice, "root")
	_, token, err := e.srv.authService.CreateSession(context.Background(), e.alice.ID, "1.1.1.1", "ua", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := e.dialWS("/api/v1/terminal/ws?machine="+e.machine.Name+"&user=root", ""); err == nil {
		t.Fatal("terminal opened without credentials")
	}
	srv := httptest.NewServer(e.srv.Router())
	defer srv.Close()
	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/v1/terminal/ws?machine="+e.machine.Name+"&user=root",
		http.Header{"Cookie": {"session_token=" + token}})
	if err != nil {
		t.Fatalf("terminal with the session cookie: %v (%v)", err, resp)
	}
	conn.Close()
}
