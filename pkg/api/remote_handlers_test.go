package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"

	"github.com/orion-belt-dev/orion-belt/pkg/ca"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// withAgentBridge makes the fake bridge resolve the env's machine and answer
// execs with handle.
func (e *env) withAgentBridge(handle func(cmd string, stdin []byte) (string, uint32)) {
	e.bridge.mu.Lock()
	defer e.bridge.mu.Unlock()
	e.bridge.machines = map[string]*common.Machine{e.machine.Name: e.machine}
	e.bridge.handle = handle
}

func (e *env) grant(user *common.User, remote string) {
	e.t.Helper()
	p := common.NewPermission(user.ID, e.machine.ID, "ssh", []string{remote}, e.admin.ID, nil)
	if err := e.store.CreatePermission(context.Background(), p); err != nil {
		e.t.Fatal(err)
	}
}

// dialWS opens a WebSocket against a live copy of the router.
func (e *env) dialWS(path, key string) (*websocket.Conn, *http.Response, error) {
	e.t.Helper()
	srv := httptest.NewServer(e.srv.Router())
	e.t.Cleanup(srv.Close)
	hdr := http.Header{}
	if key != "" {
		hdr.Set("X-API-Key", key)
	}
	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+path, hdr)
	if err == nil {
		e.t.Cleanup(func() { conn.Close() })
	}
	return conn, resp, err
}

func readUntil(t *testing.T, conn *websocket.Conn, want string) string {
	t.Helper()
	var got strings.Builder
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for !strings.Contains(got.String(), want) {
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("waiting for %q, got %q: %v", want, got.String(), err)
		}
		got.Write(data)
	}
	return got.String()
}

// --- web terminal -----------------------------------------------------------------------

func TestTerminalWS_ShellSessionIsRecordedAndAudited(t *testing.T) {
	e := newEnv(t, nil)
	e.withAgentBridge(nil)
	e.grant(e.alice, "deploy")

	conn, _, err := e.dialWS("/api/v1/terminal/ws?machine=web-01&user=deploy", e.aliceKey)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	readUntil(t, conn, "welcome")
	_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":100,"rows":30}`))
	_ = conn.WriteMessage(websocket.BinaryMessage, []byte("ls"))
	readUntil(t, conn, "echo:ls")
	conn.Close()

	ctx := context.Background()
	deadline := time.Now().Add(5 * time.Second)
	var sessions []*common.Session
	for time.Now().Before(deadline) {
		sessions, _ = e.store.ListUserSessions(ctx, e.alice.ID, 10, 0)
		if len(sessions) == 1 && sessions[0].Status == "completed" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(sessions) != 1 || sessions[0].Source != "web" || sessions[0].Status != "completed" {
		t.Fatalf("web sessions = %+v", sessions)
	}
	if !e.audited("session.web_terminal.start") {
		t.Error("terminal start not audited")
	}
}

// Shutdown must end live web terminals and wait for their recordings;
// http.Server.Shutdown alone ignores hijacked connections.
func TestTerminalWS_ShutdownEndsSessionAndKeepsRecording(t *testing.T) {
	e := newEnv(t, nil)
	e.withAgentBridge(nil)
	e.grant(e.alice, "deploy")

	conn, _, err := e.dialWS("/api/v1/terminal/ws?machine=web-01&user=deploy", e.aliceKey)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	readUntil(t, conn, "welcome")
	ctx := context.Background()
	sessions, _ := e.store.ListUserSessions(ctx, e.alice.ID, 1, 0)
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v", sessions)
	}
	id := sessions[0].ID

	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := e.srv.Shutdown(sctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if sctx.Err() != nil {
		t.Fatal("Shutdown waited for its deadline instead of ending the session")
	}
	// Ended and recorded before Shutdown returned, not after.
	if got, err := e.store.GetSession(ctx, id); err != nil || got.EndTime == nil {
		t.Errorf("session after Shutdown = %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(e.recorder.GetRecordingStoragePath(), id+".cast")); err != nil {
		t.Errorf("recording not written: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			var ce *websocket.CloseError
			if !errors.As(err, &ce) || !strings.Contains(ce.Text, "shutting down") {
				t.Errorf("client saw %v, want a close giving the reason", err)
			}
			break
		}
	}
	e.expect(e.do("GET", "/api/v1/terminal/ws?machine=web-01&user=deploy", e.aliceKey, nil), 503)
}

func TestTerminalWS_Refusals(t *testing.T) {
	e := newEnv(t, nil)
	e.withAgentBridge(nil)
	e.grant(e.alice, "root")

	cases := []struct {
		name, path string
		code       int
	}{
		{"no machine", "/api/v1/terminal/ws", 400},
		{"unknown machine", "/api/v1/terminal/ws?machine=db-99", 404},
		{"no permission for user", "/api/v1/terminal/ws?machine=web-01&user=deploy", 403},
	}
	for _, tc := range cases {
		e.expect(e.do("GET", tc.path, e.aliceKey, nil), tc.code)
	}

	// An upgrade that never happens still closes the session record.
	e.expect(e.do("GET", "/api/v1/terminal/ws?machine=web-01", e.aliceKey, nil), 400)
	if s, _ := e.store.ListUserSessions(context.Background(), e.alice.ID, 10, 0); len(s) != 1 || s[0].Status != "completed" {
		t.Errorf("session after failed upgrade = %+v", s)
	}

	e.bridge.openErr = errors.New("agent not connected")
	conn, _, err := e.dialWS("/api/v1/terminal/ws?machine=web-01", e.aliceKey)
	if err != nil {
		t.Fatal(err)
	}
	if msg := readUntil(t, conn, "error:"); !strings.Contains(msg, "agent not connected") {
		t.Errorf("message = %q", msg)
	}
	// The handler stops the recording after sending that message; let it
	// finish before the recorder is taken away below. Its end entry is
	// written after the recording stops.
	for deadline := time.Now().Add(5 * time.Second); len(e.auditLogsFor("session.web_terminal.end")) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("web terminal session did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}

	e.srv.recorder = nil
	e.expect(e.do("GET", "/api/v1/terminal/ws?machine=web-01", e.aliceKey, nil), 503)
	e.srv.terminalBridge = nil
	e.expect(e.do("GET", "/api/v1/terminal/ws?machine=web-01", e.aliceKey, nil), 503)
}

// --- live session watch -----------------------------------------------------------------

// A viewer leaving a session that prints nothing used to keep its handler,
// connection and subscription until the session's next output.
func TestSessionWatchWS_ViewerLeavingIdleSessionIsReleased(t *testing.T) {
	e := newEnv(t, nil)
	sess := common.NewSession(e.alice.ID, e.machine.ID, "root", "/r")
	_ = e.store.CreateSession(context.Background(), sess)
	if _, err := e.recorder.StartRecording(sess.ID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.recorder.StopRecording(sess.ID) })

	conn, _, err := e.dialWS("/api/v1/sessions/"+sess.ID+"/watch", e.aliceKey)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	hub := e.recorder.Hub()
	waitFor := func(want int) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); hub.Watchers(sess.ID) != want; {
			if time.Now().After(deadline) {
				t.Fatalf("watchers = %d, want %d", hub.Watchers(sess.ID), want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFor(1)
	_ = conn.Close() // no output was ever sent
	waitFor(0)
}

func TestSessionWatchWS(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	sess := common.NewSession(e.alice.ID, e.machine.ID, "root", "/r")
	_ = e.store.CreateSession(ctx, sess)
	done := common.NewSession(e.alice.ID, e.machine.ID, "root", "/r")
	done.Status = "completed"
	_ = e.store.CreateSession(ctx, done)

	path := "/api/v1/sessions/" + sess.ID + "/watch"
	e.expect(e.do("GET", "/api/v1/sessions/missing/watch", e.adminKey, nil), 404)
	e.expect(e.do("GET", "/api/v1/sessions/"+done.ID+"/watch", e.adminKey, nil), 409)
	e.expect(e.do("GET", path, e.bobKey, nil), 404)
	e.expect(e.do("GET", path, e.adminKey, nil), 409) // not being recorded here

	rec, err := e.recorder.StartRecording(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	conn, _, err := e.dialWS(path, e.aliceKey)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	// The subscription is set up after the upgrade; keep writing until it lands.
	got := make(chan string, 1)
	go func() {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, data, _ := conn.ReadMessage()
		got <- string(data)
	}()
	deadline := time.After(5 * time.Second)
	for {
		_ = rec.Write([]byte("live output"))
		select {
		case msg := <-got:
			if msg != "live output" {
				t.Errorf("watched %q", msg)
			}
			_ = e.recorder.StopRecording(sess.ID)
			if !e.audited("session.watch.start") {
				t.Error("watch not audited")
			}
			e.srv.recorder = nil
			e.expect(e.do("GET", path, e.adminKey, nil), 503)
			return
		case <-deadline:
			t.Fatal("no output reached the watcher")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// --- file browser -----------------------------------------------------------------------

func TestFiles_ThroughAgent(t *testing.T) {
	e := newEnv(t, nil)
	e.grant(e.alice, "root")
	var seen []string
	e.withAgentBridge(func(cmd string, _ []byte) (string, uint32) {
		seen = append(seen, cmd)
		switch {
		case strings.HasPrefix(cmd, "python3"):
			return `{"path":"/etc","entries":[{"name":"hosts"}]}`, 0
		case strings.HasPrefix(cmd, "base64 "):
			return base64.StdEncoding.EncodeToString([]byte("127.0.0.1 localhost")), 0
		default:
			return "", 0
		}
	})

	r := e.do("GET", "/api/v1/files/list?machine=web-01&path=/etc", e.aliceKey, nil)
	e.expect(r, 200)
	if !strings.Contains(string(r.body), `"hosts"`) {
		t.Errorf("list = %s", r.body)
	}

	r = e.do("GET", "/api/v1/files/download?machine=web-01&path=/etc/hosts", e.aliceKey, nil)
	e.expect(r, 200)
	if string(r.body) != "127.0.0.1 localhost" || !strings.Contains(r.hdr.Get("Content-Disposition"), "filename=hosts") {
		t.Errorf("download = %q %q", r.body, r.hdr.Get("Content-Disposition"))
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("machine", "web-01")
	_ = mw.WriteField("path", "/tmp/it's.txt")
	fw, _ := mw.CreateFormFile("file", "x.txt")
	_, _ = fw.Write([]byte("payload"))
	_ = mw.Close()
	r = e.do("POST", "/api/v1/files/upload", e.aliceKey, body.String(), "Content-Type", mw.FormDataContentType())
	e.expect(r, 200)
	if r.obj(t)["size"] != float64(7) {
		t.Errorf("upload = %s", r.body)
	}
	e.expect(e.do("POST", "/api/v1/files/upload", e.aliceKey, "", "Content-Type", "multipart/form-data; boundary=x"), 400)

	e.expect(e.do("POST", "/api/v1/files/mkdir", e.aliceKey, `{`), 400)
	e.expect(e.do("POST", "/api/v1/files/mkdir", e.aliceKey, map[string]any{"machine": "web-01", "path": "/tmp/d"}), 200)
	e.expect(e.do("DELETE", "/api/v1/files?machine=web-01&path=/tmp/d", e.aliceKey, nil), 200)

	// Paths reach the agent shell-quoted, so a hostile name cannot break out.
	var upload string
	for _, c := range seen {
		if strings.HasPrefix(c, "cat > ") {
			upload = c
		}
	}
	if !strings.Contains(upload, `'/tmp/it'\''s.txt'`) {
		t.Errorf("upload command = %q, want the quoted path", upload)
	}
}

func TestFiles_Failures(t *testing.T) {
	e := newEnv(t, nil)
	e.grant(e.alice, "root")

	// python3 missing on the target: the listing falls back to ls.
	e.withAgentBridge(func(cmd string, _ []byte) (string, uint32) {
		if strings.HasPrefix(cmd, "python3") {
			return rejectExec, 0
		}
		if strings.HasPrefix(cmd, "base64 ") {
			return "%%% not base64", 0
		}
		return "total 0\n", 0
	})
	r := e.do("GET", "/api/v1/files/list?machine=web-01", e.aliceKey, nil)
	e.expect(r, 200)
	if r.obj(t)["raw"] != "total 0\n" {
		t.Errorf("fallback listing = %s", r.body)
	}
	e.expect(e.do("GET", "/api/v1/files/download?machine=web-01&path=/x", e.aliceKey, nil), 500)

	e.withAgentBridge(func(string, []byte) (string, uint32) { return rejectExec, 0 })
	for _, req := range []struct{ method, path string }{
		{"GET", "/api/v1/files/list?machine=web-01"},
		{"GET", "/api/v1/files/download?machine=web-01&path=/x"},
		{"DELETE", "/api/v1/files?machine=web-01&path=/x"},
		{"GET", "/api/v1/files/list?machine=ghost"},
		{"GET", "/api/v1/files/list?machine=web-01&user=deploy"},
	} {
		e.expect(e.do(req.method, req.path, e.aliceKey, nil), 502)
	}
	e.expect(e.do("POST", "/api/v1/files/mkdir", e.aliceKey, map[string]any{"machine": "web-01", "path": "/x"}), 502)

	e.bridge.openErr = errors.New("agent offline")
	if r := e.do("GET", "/api/v1/files/list?machine=web-01", e.aliceKey, nil); !strings.Contains(string(r.body), "agent offline") {
		t.Errorf("open error = %s", r.body)
	}
	e.srv.terminalBridge = nil
	if r := e.do("DELETE", "/api/v1/files?machine=web-01&path=/x", e.aliceKey, nil); !strings.Contains(string(r.body), "bridge unavailable") {
		t.Errorf("no bridge = %s", r.body)
	}
}

// Uploads stream to the host on stdin. They used to travel as a base64
// command-line argument, which failed above ~96 KB.
func TestFiles_UploadLargeFileOverStdin(t *testing.T) {
	e := newEnv(t, nil)
	e.grant(e.alice, "root")
	var gotCmd string
	var got []byte
	e.withAgentBridge(func(cmd string, stdin []byte) (string, uint32) {
		if stdin != nil {
			gotCmd, got = cmd, stdin
		}
		return "", 0
	})
	payload := bytes.Repeat([]byte("0123456789abcdef\x00\xff"), 3<<16) // ~3.4 MiB, binary
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("machine", "web-01")
	_ = mw.WriteField("path", "/srv/big.bin")
	fw, _ := mw.CreateFormFile("file", "big.bin")
	_, _ = fw.Write(payload)
	_ = mw.Close()

	r := e.do("POST", "/api/v1/files/upload", e.aliceKey, body.String(), "Content-Type", mw.FormDataContentType())
	e.expect(r, 200)
	if r.obj(t)["size"] != float64(len(payload)) {
		t.Errorf("upload response = %s", r.body)
	}
	if gotCmd != "cat > '/srv/big.bin'" || !bytes.Equal(got, payload) {
		t.Errorf("host got %q with %d bytes, want cat to the path with all %d bytes", gotCmd, len(got), len(payload))
	}
	sum := sha256.Sum256(payload)
	if m := e.lastAudit("files.upload").Metadata; m["sha256"] != hex.EncodeToString(sum[:]) || m["size"] != float64(len(payload)) {
		t.Errorf("upload audit = %v", m)
	}
}

// File browser actions run outside a recorded session, so each one, including
// failed and refused attempts, must leave an audit entry with its outcome.
func TestFiles_AuditsEveryAction(t *testing.T) {
	e := newEnv(t, nil)
	e.grant(e.alice, "root")
	content := "127.0.0.1 localhost"
	e.withAgentBridge(func(cmd string, _ []byte) (string, uint32) {
		switch {
		case strings.HasPrefix(cmd, "base64 ") && strings.Contains(cmd, "/missing"):
			return "", 1
		case strings.HasPrefix(cmd, "base64 "):
			return base64.StdEncoding.EncodeToString([]byte(content)), 0
		case strings.HasPrefix(cmd, "rm -rf") && strings.Contains(cmd, "/busy"):
			return "", 1
		default:
			return "", 0
		}
	})
	latest := func(action string) map[string]interface{} {
		t.Helper()
		logs := e.auditLogsFor(action)
		if len(logs) == 0 {
			t.Fatalf("no %s audit entry", action)
		}
		if logs[0].Resource != "machine:"+e.machine.ID {
			t.Errorf("%s resource = %s", action, logs[0].Resource)
		}
		return logs[0].Metadata
	}
	sha := func(s string) string { d := sha256.Sum256([]byte(s)); return hex.EncodeToString(d[:]) }

	e.expect(e.do("GET", "/api/v1/files/download?machine=web-01&path=/etc/hosts", e.aliceKey, nil), 200)
	if m := latest("files.download"); m["outcome"] != "ok" || m["path"] != "/etc/hosts" || m["remote_user"] != "root" ||
		m["sha256"] != sha(content) || m["size"] != float64(len(content)) || m["exit_status"] != float64(0) {
		t.Errorf("download audit = %v", m)
	}
	// A failed read on the host is an error, not an empty file.
	e.expect(e.do("GET", "/api/v1/files/download?machine=web-01&path=/missing", e.aliceKey, nil), 502)
	if m := latest("files.download"); m["outcome"] != "failed" || m["exit_status"] != float64(1) {
		t.Errorf("failed download audit = %v", m)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("machine", "web-01")
	_ = mw.WriteField("path", "/tmp/payload")
	fw, _ := mw.CreateFormFile("file", "payload")
	_, _ = fw.Write([]byte("payload"))
	_ = mw.Close()
	e.expect(e.do("POST", "/api/v1/files/upload", e.aliceKey, body.String(), "Content-Type", mw.FormDataContentType()), 200)
	if m := latest("files.upload"); m["outcome"] != "ok" || m["path"] != "/tmp/payload" || m["sha256"] != sha("payload") || m["size"] != float64(7) {
		t.Errorf("upload audit = %v", m)
	}

	e.expect(e.do("POST", "/api/v1/files/mkdir", e.aliceKey, map[string]any{"machine": "web-01", "path": "/tmp/d"}), 200)
	if m := latest("files.mkdir"); m["outcome"] != "ok" || m["path"] != "/tmp/d" {
		t.Errorf("mkdir audit = %v", m)
	}
	e.expect(e.do("DELETE", "/api/v1/files?machine=web-01&path=/tmp/d", e.aliceKey, nil), 200)
	if m := latest("files.delete"); m["outcome"] != "ok" || m["path"] != "/tmp/d" {
		t.Errorf("delete audit = %v", m)
	}
	// rm failing on the host used to answer "deleted".
	e.expect(e.do("DELETE", "/api/v1/files?machine=web-01&path=/busy", e.aliceKey, nil), 502)
	if m := latest("files.delete"); m["outcome"] != "failed" || m["exit_status"] != float64(1) {
		t.Errorf("failed delete audit = %v", m)
	}

	// Bob holds no grant: refused, and recorded as denied against him.
	e.expect(e.do("DELETE", "/api/v1/files?machine=web-01&path=/etc", e.bobKey, nil), 502)
	logs := e.auditLogsFor("files.delete")
	if logs[0].UserID != e.bob.ID || logs[0].Metadata["outcome"] != "denied" || logs[0].Metadata["path"] != "/etc" {
		t.Errorf("denied delete audit = %+v", logs[0])
	}
}

// --- SSH keys --------------------------------------------------------------------------

func TestSSHKeys_OwnKeys(t *testing.T) {
	e := newEnv(t, nil)
	e.expect(e.do("POST", "/api/v1/ssh-keys", e.aliceKey, `{`), 400)
	e.expect(e.do("POST", "/api/v1/ssh-keys", e.aliceKey, map[string]any{"name": "x", "public_key": "garbage"}), 400)
	r := e.do("POST", "/api/v1/ssh-keys", e.aliceKey, map[string]any{"name": "laptop", "public_key": testPubKey})
	e.expect(r, 201)
	key := r.obj(t)
	if key["key_type"] != ssh.KeyAlgoED25519 {
		t.Errorf("key = %v", key)
	}
	if l := e.do("GET", "/api/v1/ssh-keys", e.aliceKey, nil).list(t); len(l) != 1 {
		t.Errorf("alice keys = %d", len(l))
	}
	if l := e.do("GET", "/api/v1/ssh-keys", e.bobKey, nil).list(t); len(l) != 0 {
		t.Errorf("bob sees %d keys", len(l))
	}
	e.expect(e.do("DELETE", "/api/v1/ssh-keys/"+key["id"].(string), e.aliceKey, nil), 200)
	e.expect(e.do("DELETE", "/api/v1/ssh-keys/"+key["id"].(string), e.aliceKey, nil), 404)

	pk, _, _, _, _ := ssh.ParseAuthorizedKey([]byte(testPubKey))
	for _, action := range []string{"auth.ssh_key.add", "auth.ssh_key.delete"} {
		l := e.lastAudit(action)
		if l.UserID != e.alice.ID || l.Resource != "ssh_key:"+key["id"].(string) || l.Metadata["fingerprint"] != ssh.FingerprintSHA256(pk) || l.Metadata["name"] != "laptop" {
			t.Errorf("%s audit = %+v", action, l)
		}
	}
	if n := len(e.auditLogsFor("auth.ssh_key.delete")); n != 1 {
		t.Errorf("auth.ssh_key.delete entries = %d", n)
	}
}

// --- SSH certificate authority ----------------------------------------------------------

func TestSSHCA_Endpoints(t *testing.T) {
	e := newEnv(t, nil)
	if r := e.do("GET", "/api/v1/ssh-cert/ca", e.aliceKey, nil).obj(t); r["enabled"] != false {
		t.Errorf("without CA = %v", r)
	}
	e.expect(e.do("POST", "/api/v1/ssh-cert", e.aliceKey, map[string]any{"public_key": testPubKey}), 404)
	e.expect(e.do("POST", "/api/v1/admin/ssh-certificates/1/revoke", e.adminKey, nil), 404)
	var empty struct{ Certificates []any }
	e.do("GET", "/api/v1/admin/ssh-certificates", e.adminKey, nil).json(t, &empty)
	if empty.Certificates == nil || len(empty.Certificates) != 0 {
		t.Errorf("certificates without CA = %v", empty.Certificates)
	}

	authority, err := ca.New(common.SSHCAConfig{Enabled: true, MasterKey: "0123456789abcdef0123456789abcdef"}, e.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.srv.ca = authority

	trust := e.do("GET", "/api/v1/ssh-cert/ca", e.aliceKey, nil).obj(t)
	if trust["enabled"] != true || trust["user_ca"] == "" || trust["host_ca"] == "" {
		t.Errorf("trust = %v", trust)
	}
	e.expect(e.do("GET", "/api/v1/admin/ca/export", e.aliceKey, nil), 403)
	e.expect(e.do("GET", "/api/v1/admin/ca/export", e.adminKey, nil), 200)

	e.expect(e.do("POST", "/api/v1/ssh-cert", e.aliceKey, `{`), 400)
	e.expect(e.do("POST", "/api/v1/ssh-cert", e.aliceKey, map[string]any{"public_key": "garbage"}), 400)
	r := e.do("POST", "/api/v1/ssh-cert", e.aliceKey, map[string]any{"public_key": testPubKey, "ttl_hours": 2})
	e.expect(r, 200)
	issued := r.obj(t)
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(issued["certificate"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	if cert := pub.(*ssh.Certificate); cert.KeyId != "alice" || cert.ValidPrincipals[0] != "alice" {
		t.Errorf("cert key id %q principals %v", cert.KeyId, cert.ValidPrincipals)
	}
	if l := e.lastAudit("ssh_cert.issue"); l.UserID != e.alice.ID || l.Resource != "ssh_cert:"+issued["serial"].(string) || l.Metadata["fingerprint"] == nil {
		t.Errorf("ssh_cert.issue audit = %+v", l)
	}
	_ = e.do("POST", "/api/v1/ssh-cert", e.bobKey, map[string]any{"public_key": testPubKey})

	list := func(q string) int {
		var out struct{ Certificates []map[string]any }
		e.do("GET", "/api/v1/admin/ssh-certificates"+q, e.adminKey, nil).json(t, &out)
		return len(out.Certificates)
	}
	if n := list(""); n != 2 {
		t.Errorf("all certs = %d", n)
	}
	if n := list("?subject_id=" + e.alice.ID + "&cert_type=user"); n != 1 {
		t.Errorf("alice's certs = %d", n)
	}
	if n := list("?limit=1&offset=1"); n != 1 {
		t.Errorf("paged certs = %d", n)
	}

	serial := issued["serial"].(string)
	e.expect(e.do("POST", "/api/v1/admin/ssh-certificates/"+serial+"/revoke", e.adminKey, map[string]any{"reason": "lost"}), 200)
	e.expect(e.do("POST", "/api/v1/admin/ssh-certificates/"+serial+"/revoke", e.adminKey, nil), 404)
	if n := list("?active=false"); n != 1 {
		t.Errorf("inactive certs = %d", n)
	}
	if n := list("?active=true"); n != 1 {
		t.Errorf("active certs = %d", n)
	}
	if !e.audited("ssh_cert.revoke") {
		t.Error("revocation not audited")
	}
}

// --- agent install script ---------------------------------------------------------------

func TestAgentInstallScript(t *testing.T) {
	e := newEnv(t, nil)
	path := "/api/v1/admin/agents/install-script"
	body := func(kv ...any) map[string]any {
		m := map[string]any{"name": "app-01", "os": "ubuntu", "gateway_host": "gw.example.com", "package_base_url": "https://pkg.example.com/"}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}

	e.expect(e.do("POST", path, e.adminKey, `{`), 400)
	e.expect(e.do("POST", path, e.adminKey, body("name", "bad name")), 400)
	e.expect(e.do("POST", path, e.adminKey, body("os", "windows")), 400)
	e.expect(e.do("POST", path, e.adminKey, body("package_base_url", "   ")), 400)
	e.expect(e.do("POST", path, e.adminKey, body("gateway_host", "   ")), 400)
	e.expect(e.do("POST", path, e.adminKey, body("name", "web-01")), 409)
	e.expect(e.do("POST", path, e.aliceKey, body()), 403)

	r := e.do("POST", path, e.adminKey, body("tags", map[string]string{"env": "prod"}, "version", "v1.2.3"))
	e.expect(r, 201)
	var resp AgentInstallScriptResponse
	r.json(t, &resp)
	if resp.UserID == "" || !strings.Contains(resp.Script, "1.2.3") || resp.Filename != "orion-belt-install-app-01.sh" {
		t.Errorf("legacy install = %+v", resp)
	}
	m, err := e.store.GetMachineByName(context.Background(), "app-01")
	if err != nil || m.Tags["os"] != "debian" || m.Tags["env"] != "prod" || m.Port != 22 {
		t.Errorf("machine = %+v, %v", m, err)
	}
	if resp.UnsignedBuild || strings.Contains(resp.Script, "ORION_ALLOW_UNSIGNED_BUILD=1") {
		t.Errorf("default script allows unsigned builds")
	}

	// A local snapshot build: allowed only on request, and audited as such.
	r = e.do("POST", path, e.adminKey, body("name", "lab-01", "package_base_url", "http://127.0.0.1:8765", "allow_unsigned_build", true))
	e.expect(r, 201)
	var lab AgentInstallScriptResponse
	r.json(t, &lab)
	if !lab.UnsignedBuild || !strings.Contains(lab.Script, "ORION_ALLOW_UNSIGNED_BUILD=1") || !strings.Contains(lab.Message, "did not sign") {
		t.Errorf("unsigned build install = %+v", lab)
	}
	audits := map[string]bool{}
	for _, l := range e.auditLogsFor("agent.install_script") {
		audits[l.Resource] = l.Metadata["allow_unsigned_build"] == true
		if l.Resource == "machine:"+lab.MachineID && l.Metadata["package_base_url"] != "http://127.0.0.1:8765" {
			t.Errorf("unsigned build audit = %+v", l.Metadata)
		}
	}
	if !audits["machine:"+lab.MachineID] || audits["machine:"+resp.MachineID] {
		t.Errorf("allow_unsigned_build audited as %v", audits)
	}

	authority, err := ca.New(common.SSHCAConfig{Enabled: true, MasterKey: "0123456789abcdef0123456789abcdef"}, e.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.srv.ca = authority
	for _, osName := range []string{"rocky", "opensuse", "generic", "alpine"} {
		r := e.do("POST", path, e.adminKey, body("name", "ca-"+osName, "os", osName, "port", 2200, "gateway_port", 2022, "hostname", "h"))
		e.expect(r, 201)
		var got AgentInstallScriptResponse
		r.json(t, &got)
		if got.UserID != "" || !strings.Contains(got.Script, "cert") {
			t.Errorf("%s CA install = %+v", osName, got.Message)
		}
	}
	if !e.audited("agent.install_script") {
		t.Error("install script not audited")
	}

	// A cluster agent needs neither an OS nor a package site, and gets a
	// manifest instead of a script.
	e.expect(e.do("POST", path, e.adminKey, body("name", "x1", "target", "vm")), 400)
	e.expect(e.do("POST", path, e.adminKey, body("name", "x2", "os", "")), 400)
	e.expect(e.do("POST", path, e.adminKey, body("name", "x3", "tunnels", map[string]string{"rdp": "nope"})), 400)
	e.expect(e.do("POST", path, e.adminKey, map[string]any{"name": "x4", "target": "kubernetes", "gateway_host": "gw", "tunnels": map[string]string{"vnc": "off"}}), 400)
	r = e.do("POST", path, e.adminKey, map[string]any{"name": "prod-eu", "target": "kubernetes", "gateway_host": "gw.example.com", "version": "1.5.1",
		"allow_unsigned_build": true})
	e.expect(r, 201)
	var kube AgentInstallScriptResponse
	r.json(t, &kube)
	if kube.Target != "kubernetes" || kube.Script != "" || kube.UnsignedBuild || kube.Filename != "orion-belt-agent-prod-eu.yaml" ||
		!strings.Contains(kube.Manifest, "agent_key-cert.pub") || !strings.Contains(kube.Manifest, "orion-belt-agent:1.5.1") {
		t.Errorf("kubernetes install = %+v", kube)
	}
	if m, err := e.store.GetMachineByName(context.Background(), "prod-eu"); err != nil || m.Tags["os"] != "kubernetes" {
		t.Errorf("cluster machine = %+v, %v", m, err)
	}

	// Remote desktop relays are written into the host agent's config and audited.
	r = e.do("POST", path, e.adminKey, body("name", "win-gw", "tunnels", map[string]string{"rdp": "10.0.4.20:3389", "vnc": "off"}))
	e.expect(r, 201)
	var win AgentInstallScriptResponse
	r.json(t, &win)
	if win.Target != "host" || !strings.Contains(win.Script, `rdp: "10.0.4.20:3389"`) || !strings.Contains(win.Script, `vnc: "off"`) {
		t.Errorf("tunnel install = %+v", win.Target)
	}
	for _, l := range e.auditLogsFor("agent.install_script") {
		if l.Resource == "machine:"+win.MachineID && l.Metadata["tunnels"] == nil {
			t.Errorf("tunnels not audited: %+v", l.Metadata)
		}
	}
}

// Deleting a key is scoped to its owner: another user gets the same 404 as
// for a missing ID, and the key survives.
func TestSSHKeys_CannotDeleteAnotherUsersKey(t *testing.T) {
	e := newEnv(t, nil)
	key := e.do("POST", "/api/v1/ssh-keys", e.aliceKey, map[string]any{"name": "laptop", "public_key": testPubKey}).obj(t)
	id := key["id"].(string)

	e.expect(e.do("DELETE", "/api/v1/ssh-keys/"+id, e.bobKey, nil), 404)
	e.expect(e.do("DELETE", "/api/v1/ssh-keys/"+id, e.adminKey, nil), 404)
	if l := e.do("GET", "/api/v1/ssh-keys", e.aliceKey, nil).list(t); len(l) != 1 {
		t.Fatalf("alice has %d keys after others tried to delete hers, want 1", len(l))
	}
	e.expect(e.do("DELETE", "/api/v1/ssh-keys/"+id, e.aliceKey, nil), 200)
}

// A download is passed on as it arrives: it may be larger than what the
// gateway keeps of a command's output, and one that breaks off fails.
func TestFiles_DownloadStreams(t *testing.T) {
	e := newEnv(t, nil)
	e.grant(e.alice, "root")
	prev := maxExecOutput
	maxExecOutput = 1 << 20
	t.Cleanup(func() { maxExecOutput = prev })
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<17)
	encoded := base64.StdEncoding.EncodeToString(big)
	var status uint32
	e.withAgentBridge(func(cmd string, _ []byte) (string, uint32) {
		switch {
		case strings.Contains(cmd, "/empty"):
			return "", 0
		case strings.Contains(cmd, "/missing"):
			return "", 1
		}
		return encoded, status
	})
	const url = "/api/v1/files/download?machine=web-01&path="

	r := e.do("GET", url+"/big", e.aliceKey, nil)
	e.expect(r, 200)
	if !bytes.Equal(r.body, big) {
		t.Errorf("download returned %d bytes, want %d", len(r.body), len(big))
	}
	sum := sha256.Sum256(big)
	if m := e.lastAudit("files.download").Metadata; m["size"] != float64(len(big)) || m["sha256"] != hex.EncodeToString(sum[:]) {
		t.Errorf("audit = %v", m)
	}
	r = e.do("GET", url+"/empty", e.aliceKey, nil)
	e.expect(r, 200)
	if len(r.body) != 0 || !strings.Contains(r.hdr.Get("Content-Disposition"), "filename=empty") {
		t.Errorf("empty file = %q %v", r.body, r.hdr)
	}
	e.expect(e.do("GET", url+"/missing", e.aliceKey, nil), 502)

	// A read error after part of the file went out must not look complete.
	status = 1
	srv := httptest.NewServer(e.srv.router)
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+url+"/big", nil)
	req.Header.Set("X-API-Key", e.aliceKey)
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Error("a download that failed on the host ended normally")
	}

	// Output that is kept in memory is capped.
	e.expect(e.do("GET", "/api/v1/files/list?machine=web-01&path=/big", e.aliceKey, nil), 502)
}
