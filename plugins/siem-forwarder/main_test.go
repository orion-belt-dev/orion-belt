package siemforwarder

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/plugin"
)

// sink is a SIEM endpoint that fails the first failN requests with
// failStatus, then accepts everything, recording each accepted body.
type sink struct {
	*httptest.Server
	mu         sync.Mutex
	failN      int
	failStatus int
	attempts   int
	bodies     [][]byte
	headers    []http.Header
}

func newSink(t *testing.T, failN, failStatus int) *sink {
	t.Helper()
	s := &sink{failN: failN, failStatus: failStatus}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.attempts++
		if s.attempts <= s.failN {
			w.WriteHeader(s.failStatus)
			return
		}
		s.bodies = append(s.bodies, body)
		s.headers = append(s.headers, r.Header.Clone())
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *sink) snapshot() (attempts int, bodies [][]byte, headers []http.Header) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attempts, append([][]byte(nil), s.bodies...), append([]http.Header(nil), s.headers...)
}

func newForwarder(t *testing.T, cfg map[string]interface{}) *Forwarder {
	t.Helper()
	f := NewPlugin().(*Forwarder)
	f.initialBackoff = 5 * time.Millisecond
	if err := f.Initialize(context.Background(), cfg); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	t.Cleanup(func() { _ = f.Shutdown(context.Background()) })
	return f
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func fire(t *testing.T, f *Forwarder, hook plugin.Hook, user string) {
	t.Helper()
	if err := f.OnHook(context.Background(), hook, &plugin.HookContext{UserID: user, MachineID: "m1", Data: map[string]interface{}{"request_id": "r-" + user}}); err != nil {
		t.Fatalf("OnHook: %v", err)
	}
}

// decodeJSONEvents reads every event from the json format's bodies.
func decodeJSONEvents(t *testing.T, bodies [][]byte) []Event {
	t.Helper()
	var out []Event
	for _, b := range bodies {
		var batch []Event
		if err := json.Unmarshal(b, &batch); err != nil {
			t.Fatalf("body is not a JSON array: %v: %s", err, b)
		}
		out = append(out, batch...)
	}
	return out
}

func TestMetadataAndSchema(t *testing.T) {
	f := NewPlugin().(*Forwarder)
	if f.Name() != "siem-forwarder" || f.Version() == "" {
		t.Fatalf("name=%q version=%q", f.Name(), f.Version())
	}
	secrets := map[string]bool{}
	for _, field := range f.ConfigSchema() {
		if field.Secret {
			secrets[field.Key] = true
		}
	}
	if !secrets["url"] || !secrets["token"] {
		t.Fatalf("url and token must be secret, got %v", secrets)
	}
}

func TestParseConfigRejectsBadInput(t *testing.T) {
	for name, cfg := range map[string]map[string]interface{}{
		"no url":           {},
		"bad scheme":       {"url": "ftp://x", "format": "json"},
		"no host":          {"url": "https://", "format": "json"},
		"unknown format":   {"url": "https://x", "format": "syslog"},
		"hec needs token":  {"url": "https://x"},
		"unknown event":    {"url": "https://x", "format": "json", "events": "access_request,coffee_break"},
		"batch too big":    {"url": "https://x", "format": "json", "batch_size": float64(5000)},
		"fractional queue": {"url": "https://x", "format": "json", "queue_size": 1.5},
		"queue not number": {"url": "https://x", "format": "json", "queue_size": "lots"},
		"backoff zero":     {"url": "https://x", "format": "json", "max_backoff_seconds": 0},
		"missing ca file":  {"url": "https://x", "format": "json", "ca_file": "/nonexistent/ca.pem"},
		"bool as number":   {"url": "https://x", "format": "json", "batch_size": true},
	} {
		if _, err := parseConfig(cfg); err == nil {
			t.Errorf("%s: parseConfig accepted %v", name, cfg)
		}
	}
}

func TestParseConfigDefaults(t *testing.T) {
	cfg, err := parseConfig(map[string]interface{}{"url": "https://splunk:8088/services/collector/event", "token": "t", "batch_size": "25", "queue_size": 7})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.format != FormatSplunkHEC || cfg.source != "orion-belt" || cfg.sourceType != "orion-belt:event" {
		t.Fatalf("defaults: %+v", cfg)
	}
	if cfg.batchSize != 25 || cfg.queueSize != 7 || cfg.maxBackoff != defaultMaxBackoff {
		t.Fatalf("numbers: batch=%d queue=%d backoff=%s", cfg.batchSize, cfg.queueSize, cfg.maxBackoff)
	}
	for _, h := range defaultEvents {
		if !cfg.events[h] {
			t.Errorf("default events miss %s", h)
		}
	}
}

// The endpoint fails a few times; every event still arrives exactly in the
// order it happened, once the endpoint recovers.
func TestRetriesUntilDelivered(t *testing.T) {
	s := newSink(t, 3, http.StatusServiceUnavailable)
	f := newForwarder(t, map[string]interface{}{"url": s.URL, "format": "json", "batch_size": float64(2)})

	for _, u := range []string{"a", "b", "c", "d", "e"} {
		fire(t, f, plugin.HookAccessRequest, u)
	}
	waitFor(t, "all events delivered", func() bool { return f.Stats().Delivered == 5 })

	attempts, bodies, _ := s.snapshot()
	if attempts < 4 {
		t.Fatalf("expected the failing attempts to be retried, saw %d attempts", attempts)
	}
	events := decodeJSONEvents(t, bodies)
	var users []string
	ids := map[string]bool{}
	for _, ev := range events {
		users = append(users, ev.UserID)
		ids[ev.ID] = true
		if ev.Event != "access_request" || ev.Source != "orion-belt" || ev.MachineID != "m1" {
			t.Fatalf("event fields: %+v", ev)
		}
	}
	if strings.Join(users, "") != "abcde" {
		t.Fatalf("delivery order %v", users)
	}
	if len(ids) != 5 {
		t.Fatalf("event ids are not unique: %v", ids)
	}
	if st := f.Stats(); st.Queued != 0 || st.Dropped != 0 {
		t.Fatalf("stats %+v", st)
	}
}

func TestRateLimitIsRetried(t *testing.T) {
	s := newSink(t, 2, http.StatusTooManyRequests)
	f := newForwarder(t, map[string]interface{}{"url": s.URL, "format": "json"})
	fire(t, f, plugin.HookSessionStart, "a")
	waitFor(t, "delivery after 429s", func() bool { return f.Stats().Delivered == 1 })
}

// A refusal that retrying cannot fix (bad token) drops the batch instead of
// blocking every later event behind it.
func TestPermanentRefusalDropsBatch(t *testing.T) {
	s := newSink(t, 1, http.StatusForbidden)
	f := newForwarder(t, map[string]interface{}{"url": s.URL, "format": "json", "batch_size": float64(1)})
	fire(t, f, plugin.HookAccessRequest, "refused")
	waitFor(t, "refused event dropped", func() bool { return f.Stats().Dropped == 1 })
	fire(t, f, plugin.HookAccessRequest, "next")
	waitFor(t, "next event delivered", func() bool { return f.Stats().Delivered == 1 })

	attempts, bodies, _ := s.snapshot()
	if attempts != 2 {
		t.Fatalf("a permanent refusal must not be retried: %d attempts", attempts)
	}
	if events := decodeJSONEvents(t, bodies); len(events) != 1 || events[0].UserID != "next" {
		t.Fatalf("delivered %+v", events)
	}
}

func TestSplunkHECEnvelope(t *testing.T) {
	s := newSink(t, 0, 0)
	f := newForwarder(t, map[string]interface{}{
		"url": s.URL, "token": "hec-token", "index": "security", "sourcetype": "ob", "events": "session_end",
	})
	fire(t, f, plugin.HookSessionStart, "ignored") // not in the event list
	if err := f.OnHook(context.Background(), plugin.HookSessionEnd, &plugin.HookContext{UserID: "u1", SessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "HEC delivery", func() bool { return f.Stats().Delivered == 1 })

	_, bodies, headers := s.snapshot()
	if got := headers[0].Get("Authorization"); got != "Splunk hec-token" {
		t.Fatalf("Authorization = %q", got)
	}
	var envs []hecEvent
	sc := bufio.NewScanner(bytes.NewReader(bytes.Join(bodies, nil)))
	for sc.Scan() {
		var env hecEvent
		if err := json.Unmarshal(sc.Bytes(), &env); err != nil {
			t.Fatalf("bad HEC line %q: %v", sc.Text(), err)
		}
		envs = append(envs, env)
	}
	if len(envs) != 1 {
		t.Fatalf("want 1 HEC event, got %d", len(envs))
	}
	env := envs[0]
	if env.Index != "security" || env.SourceType != "ob" || env.Source != "orion-belt" || env.Time == 0 {
		t.Fatalf("envelope %+v", env)
	}
	if env.Event.Event != "session_end" || env.Event.UserID != "u1" || env.Event.SessionID != "s1" {
		t.Fatalf("event %+v", env.Event)
	}
}

func TestBearerTokenForJSON(t *testing.T) {
	s := newSink(t, 0, 0)
	f := newForwarder(t, map[string]interface{}{"url": s.URL, "format": "json", "token": "abc"})
	fire(t, f, plugin.HookPostAuth, "u")
	waitFor(t, "delivery", func() bool { return f.Stats().Delivered == 1 })
	_, _, headers := s.snapshot()
	if got := headers[0].Get("Authorization"); got != "Bearer abc" {
		t.Fatalf("Authorization = %q", got)
	}
}

// While the endpoint is down the queue stays bounded, losing the oldest
// events first and counting them.
func TestQueueOverflowDropsOldest(t *testing.T) {
	f := NewPlugin().(*Forwarder)
	f.initialBackoff = time.Hour // the first failure parks the worker
	if err := f.Initialize(context.Background(), map[string]interface{}{
		"url": "http://127.0.0.1:1", "format": "json", "queue_size": float64(3), "batch_size": float64(1),
	}); err != nil {
		t.Fatal(err)
	}
	defer f.stop()
	for _, u := range []string{"1", "2", "3", "4", "5"} {
		fire(t, f, plugin.HookAccessRequest, u)
	}
	st := f.Stats()
	if st.Queued != 3 || st.Dropped != 2 {
		t.Fatalf("stats %+v", st)
	}
	var users []string
	for _, ev := range f.peek(10) {
		users = append(users, ev.UserID)
	}
	if strings.Join(users, "") != "345" {
		t.Fatalf("kept %v, want the newest three", users)
	}
}

// Reconfiguring (a new URL, say) keeps what is queued and delivers it to the
// new endpoint; an invalid config pauses delivery without losing events.
func TestReconfigureKeepsQueue(t *testing.T) {
	f := NewPlugin().(*Forwarder)
	f.initialBackoff = time.Hour
	if err := f.Initialize(context.Background(), map[string]interface{}{"url": "http://127.0.0.1:1", "format": "json"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Shutdown(context.Background()) })
	fire(t, f, plugin.HookAccessGranted, "queued")

	if err := f.Initialize(context.Background(), map[string]interface{}{"format": "json"}); err == nil {
		t.Fatal("config without url accepted")
	}
	fire(t, f, plugin.HookAccessGranted, "while-unconfigured")
	if st := f.Stats(); st.Queued != 1 {
		t.Fatalf("an unconfigured forwarder must keep the queue and ignore new events: %+v", st)
	}

	s := newSink(t, 0, 0)
	f.initialBackoff = 5 * time.Millisecond
	if err := f.Initialize(context.Background(), map[string]interface{}{"url": s.URL, "format": "json"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "queued event delivered after reconfigure", func() bool { return f.Stats().Delivered == 1 })
	_, bodies, _ := s.snapshot()
	if events := decodeJSONEvents(t, bodies); len(events) != 1 || events[0].UserID != "queued" {
		t.Fatalf("delivered %+v", events)
	}
}

func TestShutdownFlushesQueue(t *testing.T) {
	s := newSink(t, 0, 0)
	f := NewPlugin().(*Forwarder)
	if err := f.Initialize(context.Background(), map[string]interface{}{"url": s.URL, "format": "json"}); err != nil {
		t.Fatal(err)
	}
	f.stop() // park the worker so only Shutdown can deliver
	fire(t, f, plugin.HookSessionEnd, "late")
	if err := f.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, bodies, _ := s.snapshot()
	if events := decodeJSONEvents(t, bodies); len(events) != 1 || events[0].UserID != "late" {
		t.Fatalf("shutdown delivered %+v", events)
	}
}

func TestShutdownGivesUpOnDeadEndpoint(t *testing.T) {
	s := newSink(t, 100, http.StatusBadGateway)
	f := NewPlugin().(*Forwarder)
	if err := f.Initialize(context.Background(), map[string]interface{}{"url": s.URL, "format": "json"}); err != nil {
		t.Fatal(err)
	}
	f.stop()
	fire(t, f, plugin.HookSessionEnd, "lost")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := f.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if st := f.Stats(); st.Queued != 1 {
		t.Fatalf("stats %+v", st)
	}
}

func TestUnconfiguredIgnoresHooks(t *testing.T) {
	f := NewPlugin().(*Forwarder)
	fire(t, f, plugin.HookAccessRequest, "x")
	if err := f.OnHook(context.Background(), plugin.HookAccessRequest, nil); err != nil {
		t.Fatal(err)
	}
	if st := f.Stats(); st.Queued != 0 {
		t.Fatalf("stats %+v", st)
	}
	if err := f.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// Hook data is copied: the server may reuse its map after the hook returns.
func TestHookDataIsCopied(t *testing.T) {
	f := NewPlugin().(*Forwarder)
	f.initialBackoff = time.Hour
	if err := f.Initialize(context.Background(), map[string]interface{}{"url": "http://127.0.0.1:1", "format": "json"}); err != nil {
		t.Fatal(err)
	}
	defer f.stop()
	data := map[string]interface{}{"k": "before"}
	_ = f.OnHook(context.Background(), plugin.HookAccessRequest, &plugin.HookContext{Data: data})
	data["k"] = "after"
	if got := f.peek(1)[0].Data["k"]; got != "before" {
		t.Fatalf("queued data changed with the caller's map: %v", got)
	}
}

func TestTransportErrorHidesURL(t *testing.T) {
	cfg, err := parseConfig(map[string]interface{}{"url": "http://user:secret@127.0.0.1:1/hook", "format": "json"})
	if err != nil {
		t.Fatal(err)
	}
	f := NewPlugin().(*Forwarder)
	err = f.send(context.Background(), cfg, []Event{{ID: "1"}})
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("send error %v", err)
	}
}

func TestCAFileIsTrusted(t *testing.T) {
	var got int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got++
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(caPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	// Without the CA the test server's certificate is untrusted.
	plain, err := parseConfig(map[string]interface{}{"url": srv.URL, "format": "json"})
	if err != nil {
		t.Fatal(err)
	}
	f := NewPlugin().(*Forwarder)
	if err := f.send(context.Background(), plain, []Event{{ID: "1"}}); err == nil {
		t.Fatal("untrusted certificate accepted")
	}

	withCA, err := parseConfig(map[string]interface{}{"url": srv.URL, "format": "json", "ca_file": caPath})
	if err != nil {
		t.Fatal(err)
	}
	if tr := withCA.client.Transport.(*http.Transport); tr.TLSClientConfig == nil || tr.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatal("ca_file did not set a TLS config")
	}
	if err := f.send(context.Background(), withCA, []Event{{ID: "1"}}); err != nil {
		t.Fatalf("send with ca_file: %v", err)
	}
	if got != 1 {
		t.Fatalf("server saw %d requests", got)
	}

	bad := filepath.Join(t.TempDir(), "bad.pem")
	if err := os.WriteFile(bad, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := parseConfig(map[string]interface{}{"url": srv.URL, "format": "json", "ca_file": bad}); err == nil {
		t.Fatal("ca_file without certificates accepted")
	}
	dir := t.TempDir()
	big := filepath.Join(dir, "big.pem")
	if err := os.WriteFile(big, make([]byte, maxCAFileSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"relative":     "ca.pem",
		"dot-dot":      dir + "/../ca.pem",
		"unclean":      dir + "//ca.pem",
		"not a cert":   "/etc/passwd",
		"directory":    dir + ".pem",
		"too large":    big,
		"missing":      filepath.Join(dir, "missing.pem"),
		"dir with ext": mkdirPEM(t),
	} {
		if _, err := readCAFile(path); err == nil {
			t.Errorf("%s: ca_file %q accepted", name, path)
		}
	}
}

func mkdirPEM(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "certs.pem")
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRefuseMetadataAddrs(t *testing.T) {
	for addr, ok := range map[string]bool{
		"10.0.0.5:8088":           true,
		"127.0.0.1:8088":          true,
		"[::1]:8088":              true,
		"203.0.113.9:443":         true,
		"169.254.169.254:80":      false,
		"[fe80::1]:80":            false,
		"[fd00:ec2::254]:80":      false,
		"[::ffff:169.254.1.1]:80": false,
		"0.0.0.0:80":              false,
		"224.0.0.1:80":            false,
		"no-port":                 false,
		"host.example:80":         false,
	} {
		if err := refuseMetadataAddrs("tcp", addr, nil); (err == nil) != ok {
			t.Errorf("%s: err=%v, want allowed=%v", addr, err, ok)
		}
	}
}

// The forwarder does not follow redirects: a 3xx is a permanent failure.
func TestRedirectNotFollowed(t *testing.T) {
	hits := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	cfg, err := parseConfig(map[string]interface{}{"url": srv.URL, "format": "json"})
	if err != nil {
		t.Fatal(err)
	}
	err = NewPlugin().(*Forwarder).send(context.Background(), cfg, []Event{{ID: "1"}})
	var perm *permanentError
	if !errors.As(err, &perm) || hits != 0 {
		t.Fatalf("redirect: err=%v hits=%d", err, hits)
	}
}

func TestNextDelay(t *testing.T) {
	d := time.Duration(0)
	var got []time.Duration
	for i := 0; i < 5; i++ {
		d = nextDelay(d, time.Second, 5*time.Second)
		got = append(got, d)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("delays %v, want %v", got, want)
		}
	}
}
