package jiratickets

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/plugin"
)

// fakeJira answers issue creation with OPS-<n> and records every call.
type fakeJira struct {
	*httptest.Server
	mu       sync.Mutex
	calls    []call
	failNext int
	status   int
	next     int
}

type call struct {
	method, path, auth string
	body               map[string]interface{}
}

func newFakeJira(t *testing.T) *fakeJira {
	t.Helper()
	j := &fakeJira{next: 1}
	j.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]interface{}
		_ = json.Unmarshal(raw, &body)
		j.mu.Lock()
		defer j.mu.Unlock()
		j.calls = append(j.calls, call{r.Method, r.URL.Path, r.Header.Get("Authorization"), body})
		if j.failNext > 0 {
			j.failNext--
			w.WriteHeader(j.status)
			_, _ = io.WriteString(w, `{"errorMessages":["try later"]}`)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/2/issue":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"id":"1000%d","key":"OPS-%d"}`, j.next, j.next)
			j.next++
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comment"):
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"1"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(j.Close)
	return j
}

func (j *fakeJira) snapshot() []call {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]call(nil), j.calls...)
}

func (j *fakeJira) fail(n, status int) {
	j.mu.Lock()
	j.failNext, j.status = n, status
	j.mu.Unlock()
}

type recorded struct {
	mu    sync.Mutex
	links map[string]string
}

func (r *recorded) record(ctx context.Context, requestID, ref string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.links == nil {
		r.links = map[string]string{}
	}
	if _, ok := r.links[requestID]; ok {
		return false, nil
	}
	r.links[requestID] = ref
	return true, nil
}

func (r *recorded) get(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.links[id]
}

func newPlugin(t *testing.T, j *fakeJira, extra map[string]interface{}) (*Plugin, *recorded) {
	t.Helper()
	p := NewPlugin().(*Plugin)
	p.retryDelay = time.Millisecond
	rec := &recorded{}
	p.SetTicketRecorder(rec.record)
	cfg := map[string]interface{}{
		"base_url":    j.URL + "/",
		"email":       "bot@example.com",
		"api_token":   "tok",
		"project_key": "ops",
		"console_url": "https://orion.example.com/",
		"labels":      "access, change",
	}
	for k, v := range extra {
		cfg[k] = v
	}
	if err := p.Initialize(context.Background(), cfg); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	t.Cleanup(func() { _ = p.Shutdown(context.Background()) })
	return p, rec
}

func requestData(id string, extra map[string]interface{}) map[string]interface{} {
	d := map[string]interface{}{
		"request_id":   id,
		"username":     "alice",
		"machine_name": "web-01",
		"remote_users": []string{"root"},
		"access_type":  "ssh",
		"reason":       "deploy hotfix",
		"duration":     1800,
	}
	for k, v := range extra {
		d[k] = v
	}
	return d
}

func waitCalls(t *testing.T, j *fakeJira, n int) []call {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		calls := j.snapshot()
		if len(calls) >= n {
			return calls
		}
		if time.Now().After(deadline) {
			t.Fatalf("want %d Jira calls, got %d: %+v", n, len(calls), calls)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func hook(t *testing.T, p *Plugin, h plugin.Hook, data map[string]interface{}) {
	t.Helper()
	if err := p.OnHook(context.Background(), h, &plugin.HookContext{UserID: "u1", MachineID: "m1", Data: data}); err != nil {
		t.Fatal(err)
	}
}

// A new request opens an issue, records its key on the request, and the
// approval comments on that issue.
func TestOpensIssueOnRequestAndCommentsOnApproval(t *testing.T) {
	j := newFakeJira(t)
	p, rec := newPlugin(t, j, nil)

	hook(t, p, plugin.HookAccessRequest, requestData("r1", nil))
	// The server's approval hook carries the ticket the recorder stored.
	waitCalls(t, j, 1)
	hook(t, p, plugin.HookAccessGranted, requestData("r1", map[string]interface{}{"ticket_ref": "OPS-1", "reviewer_username": "bob"}))
	calls := waitCalls(t, j, 2)

	create := calls[0]
	if create.method != http.MethodPost || create.path != "/rest/api/2/issue" {
		t.Fatalf("first call %s %s", create.method, create.path)
	}
	if !strings.HasPrefix(create.auth, "Basic ") {
		t.Fatalf("Jira Cloud auth must be basic, got %q", create.auth)
	}
	fields := create.body["fields"].(map[string]interface{})
	if got := fields["summary"]; got != "Access request: alice on web-01 as root (ssh)" {
		t.Fatalf("summary %q", got)
	}
	if fields["project"].(map[string]interface{})["key"] != "OPS" || fields["issuetype"].(map[string]interface{})["name"] != "Task" {
		t.Fatalf("project/issuetype %v", fields)
	}
	desc := fields["description"].(string)
	for _, want := range []string{"deploy hotfix", "30m0s", "r1", "https://orion.example.com/ui/requests"} {
		if !strings.Contains(desc, want) {
			t.Errorf("description misses %q:\n%s", want, desc)
		}
	}
	labels := fmt.Sprint(fields["labels"])
	if labels != "[orion-belt access change orion-belt-r1]" {
		t.Fatalf("labels %s", labels)
	}
	if rec.get("r1") != "OPS-1" {
		t.Fatalf("issue key not recorded on the request: %q", rec.get("r1"))
	}

	comment := calls[1]
	if comment.path != "/rest/api/2/issue/OPS-1/comment" {
		t.Fatalf("approval call %s", comment.path)
	}
	if body := comment.body["body"]; body != "Access approved in Orion Belt by bob for 30m0s." {
		t.Fatalf("comment %q", body)
	}
}

// When the request names an existing issue, nothing new is opened: the
// request and its approval become comments on that issue.
func TestCommentsOnRequesterTicket(t *testing.T) {
	j := newFakeJira(t)
	p, rec := newPlugin(t, j, nil)
	hook(t, p, plugin.HookAccessRequest, requestData("r2", map[string]interface{}{"ticket_ref": "CHG-42"}))
	hook(t, p, plugin.HookAccessGranted, requestData("r2", map[string]interface{}{"ticket_ref": "CHG-42", "approved_by": "risk_policy", "duration": 0}))
	calls := waitCalls(t, j, 2)
	for _, c := range calls {
		if c.path != "/rest/api/2/issue/CHG-42/comment" {
			t.Fatalf("unexpected call %s %s", c.method, c.path)
		}
	}
	if got := calls[0].body["body"].(string); !strings.HasPrefix(got, "Access requested in Orion Belt: alice on web-01 as root (ssh).\nReason: deploy hotfix") {
		t.Fatalf("request comment %q", got)
	}
	if got := calls[1].body["body"]; got != "Access approved in Orion Belt by the risk policy (auto-approved) for no time limit." {
		t.Fatalf("approval comment %q", got)
	}
	if rec.get("r2") != "" {
		t.Fatal("a requester-supplied ticket must not be re-recorded")
	}
}

func TestCreateOnApprovalOnly(t *testing.T) {
	j := newFakeJira(t)
	p, rec := newPlugin(t, j, map[string]interface{}{"create_on": "approval", "email": ""})
	hook(t, p, plugin.HookAccessRequest, requestData("r3", nil))
	hook(t, p, plugin.HookAccessGranted, requestData("r3", map[string]interface{}{"reviewer_username": "bob"}))
	calls := waitCalls(t, j, 1)
	time.Sleep(20 * time.Millisecond)
	if calls = j.snapshot(); len(calls) != 1 {
		t.Fatalf("want one call (open on approval), got %+v", calls)
	}
	if calls[0].auth != "Bearer tok" {
		t.Fatalf("Data Center auth must be a bearer token, got %q", calls[0].auth)
	}
	if got := calls[0].body["fields"].(map[string]interface{})["summary"]; got != "Access granted: alice on web-01 as root (ssh)" {
		t.Fatalf("summary %q", got)
	}
	if rec.get("r3") != "OPS-1" {
		t.Fatalf("recorded %q", rec.get("r3"))
	}
}

// If the key could not be recorded on the request (no recorder, say), the
// approval still finds the issue the plugin opened.
func TestRemembersIssueWithoutRecorder(t *testing.T) {
	j := newFakeJira(t)
	p, _ := newPlugin(t, j, nil)
	p.SetTicketRecorder(nil)
	hook(t, p, plugin.HookAccessRequest, requestData("r4", nil))
	hook(t, p, plugin.HookAccessGranted, requestData("r4", nil))
	calls := waitCalls(t, j, 2)
	if calls[1].path != "/rest/api/2/issue/OPS-1/comment" {
		t.Fatalf("approval went to %s", calls[1].path)
	}
}

func TestRetriesTransientFailures(t *testing.T) {
	j := newFakeJira(t)
	j.fail(2, http.StatusServiceUnavailable)
	p, rec := newPlugin(t, j, nil)
	hook(t, p, plugin.HookAccessRequest, requestData("r5", nil))
	waitCalls(t, j, 3)
	deadline := time.Now().Add(2 * time.Second)
	for rec.get("r5") == "" && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if rec.get("r5") != "OPS-1" {
		t.Fatalf("issue not opened after retries: %q", rec.get("r5"))
	}
}

func TestDoesNotRetryClientErrors(t *testing.T) {
	j := newFakeJira(t)
	j.fail(5, http.StatusBadRequest)
	p, rec := newPlugin(t, j, nil)
	hook(t, p, plugin.HookAccessRequest, requestData("r6", nil))
	waitCalls(t, j, 1)
	time.Sleep(30 * time.Millisecond)
	if n := len(j.snapshot()); n != 1 {
		t.Fatalf("a 400 must not be retried: %d calls", n)
	}
	if rec.get("r6") != "" {
		t.Fatal("nothing should be recorded")
	}
}

// A requester's reference is free text; one that is not a Jira key must never
// reach a URL path.
func TestIgnoresNonJiraTicket(t *testing.T) {
	j := newFakeJira(t)
	p, _ := newPlugin(t, j, nil)
	hook(t, p, plugin.HookAccessRequest, requestData("r7", map[string]interface{}{"ticket_ref": "../../admin"}))
	hook(t, p, plugin.HookAccessRequest, requestData("r8", nil))
	calls := waitCalls(t, j, 1)
	time.Sleep(20 * time.Millisecond)
	calls = j.snapshot()
	if len(calls) != 1 || calls[0].path != "/rest/api/2/issue" {
		t.Fatalf("calls %+v", calls)
	}
}

func TestIgnoresOtherHooksAndUnconfigured(t *testing.T) {
	j := newFakeJira(t)
	p, _ := newPlugin(t, j, nil)
	hook(t, p, plugin.HookSessionStart, requestData("r9", nil))
	if err := p.OnHook(context.Background(), plugin.HookAccessRequest, nil); err != nil {
		t.Fatal(err)
	}

	idle := NewPlugin().(*Plugin)
	defer idle.Shutdown(context.Background())
	if err := idle.OnHook(context.Background(), plugin.HookAccessRequest, &plugin.HookContext{Data: requestData("x", nil)}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if n := len(j.snapshot()); n != 0 {
		t.Fatalf("calls %d", n)
	}
}

func TestParseConfig(t *testing.T) {
	ok := map[string]interface{}{"base_url": "https://x.atlassian.net", "api_token": "t", "project_key": "OPS"}
	cfg, err := parseConfig(ok)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.issueType != "Task" || cfg.createOn != CreateOnRequest {
		t.Fatalf("defaults %+v", cfg)
	}
	for name, mutate := range map[string]func(map[string]interface{}){
		"no url":        func(m map[string]interface{}) { delete(m, "base_url") },
		"bad url":       func(m map[string]interface{}) { m["base_url"] = "jira.local" },
		"no token":      func(m map[string]interface{}) { delete(m, "api_token") },
		"bad project":   func(m map[string]interface{}) { m["project_key"] = "ops team" },
		"bad create_on": func(m map[string]interface{}) { m["create_on"] = "always" },
		"bad console":   func(m map[string]interface{}) { m["console_url"] = "orion" },
		"label space":   func(m map[string]interface{}) { m["labels"] = "a b" },
	} {
		m := map[string]interface{}{}
		for k, v := range ok {
			m[k] = v
		}
		mutate(m)
		if _, err := parseConfig(m); err == nil {
			t.Errorf("%s: accepted %v", name, m)
		}
	}

	p := NewPlugin().(*Plugin)
	defer p.Shutdown(context.Background())
	if err := p.Initialize(context.Background(), map[string]interface{}{}); err == nil || p.config() != nil {
		t.Fatal("empty config accepted")
	}
}

func TestSchemaMarksTokenSecret(t *testing.T) {
	p := NewPlugin().(*Plugin)
	defer p.Shutdown(context.Background())
	if p.Name() != "jira-tickets" || p.Version() == "" {
		t.Fatal("metadata")
	}
	for _, f := range p.ConfigSchema() {
		if f.Key == "api_token" && f.Secret {
			return
		}
	}
	t.Fatal("api_token is not secret")
}

func TestJiraErrorMessages(t *testing.T) {
	if got := jiraError([]byte(`{"errorMessages":["no"],"errors":{"summary":"required"}}`)); got != "no; summary: required" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("x", 300)
	if got := jiraError([]byte(long)); len(got) > 210 {
		t.Fatalf("not truncated: %d", len(got))
	}
}

func TestDurationAndStrings(t *testing.T) {
	if duration(map[string]interface{}{"duration": float64(3600)}) != "1h0m0s" {
		t.Fatal("float duration")
	}
	if duration(map[string]interface{}{"duration": int64(60)}) != "1m0s" {
		t.Fatal("int64 duration")
	}
	if duration(map[string]interface{}{}) != "" {
		t.Fatal("missing duration")
	}
	if got := strs(map[string]interface{}{"u": []interface{}{"a", 1, "", "b"}}, "u"); fmt.Sprint(got) != "[a b]" {
		t.Fatalf("strs %v", got)
	}
}

func TestRememberIsBounded(t *testing.T) {
	p := NewPlugin().(*Plugin)
	defer p.Shutdown(context.Background())
	for i := 0; i < rememberLimit+10; i++ {
		p.remember(fmt.Sprint(i), "OPS-1")
	}
	if len(p.issues) != rememberLimit || p.remembered("0") != "" || p.remembered(fmt.Sprint(rememberLimit+9)) == "" {
		t.Fatalf("map size %d", len(p.issues))
	}
}
