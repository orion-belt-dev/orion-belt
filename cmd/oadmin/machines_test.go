package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
)

// --state, and the older --enable and --disable, all set the admin state.
func TestMachinesUpdateState(t *testing.T) {
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			sent = nil
			_ = json.NewDecoder(r.Body).Decode(&sent)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/public/auth/challenge":
			_, _ = io.WriteString(w, `{"challenge":"c"}`)
			return
		case "/api/v1/public/login/key", "/api/v1/public/login":
			_, _ = io.WriteString(w, `{"session_token":"s","api_key":"k"}`)
			return
		case "/api/v1/machines":
			_, _ = io.WriteString(w, `[{"id":"m1","name":"web-01","admin_state":"paused"}]`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"m1","name":"web-01","admin_state":"paused"}`)
	}))
	defer srv.Close()

	dir := t.TempDir()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatal(err)
	}
	keyFile, config := filepath.Join(dir, "key"), filepath.Join(dir, "client.yaml")
	for path, data := range map[string][]byte{keyFile: pem.EncodeToMemory(block), config: []byte("auth:\n  key_file: " + keyFile + "\n")} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	prev := flags
	defer func() { flags = prev }()
	flags.ConfigFile, flags.APIEndpoint, flags.User = config, srv.URL, "admin"

	run := func(args ...string) error {
		cmd := newMachinesCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(args)
		return cmd.Execute()
	}
	for flag, want := range map[string]string{"--enable": "active", "--disable": "paused", "--state=revoked": "revoked"} {
		if err := run("update", "web-01", flag); err != nil || sent["admin_state"] != want || len(sent) != 1 {
			t.Errorf("%s sent %v, %v; want admin_state %s", flag, sent, err, want)
		}
	}
	sent = nil
	if err := run("update", "web-01", "--enable", "--state=paused"); err == nil || sent != nil {
		t.Errorf("conflicting flags = %v, sent %v", err, sent)
	}
	for _, args := range [][]string{{"list"}, {"get", "web-01"}} {
		if err := run(args...); err != nil {
			t.Errorf("%v = %v", args, err)
		}
	}
}
