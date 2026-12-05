// Package jiratickets opens and updates Jira issues for access requests, so
// every grant can be traced to a change-management record.
//
// On an access request it opens an issue (or, when the requester named an
// existing issue, comments on it) and records the issue key on the request.
// On approval it comments on that issue, or opens one when issues are only
// created on approval. Calls run on a background worker in hook order, so a
// slow Jira never delays a request, and transient failures are retried a few
// times. The REST API v2 is used, which Jira Cloud and Jira Data Center both
// serve.
package jiratickets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/plugin"
)

// Name is the plugin's registered name.
const Name = "jira-tickets"

// When issues are opened.
const (
	CreateOnRequest  = "request"
	CreateOnApproval = "approval"
)

const (
	defaultIssueType = "Task"
	queueSize        = 1000
	maxAttempts      = 3
	requestTimeout   = 15 * time.Second
	// rememberLimit bounds the request-to-issue map kept for requests whose
	// issue could not be recorded on the request itself.
	rememberLimit = 5000
)

// issueKey matches a Jira issue key such as OPS-123. A requester-supplied
// reference that does not look like one is never put in a URL.
var issueKey = regexp.MustCompile(`^[A-Z][A-Z0-9_]+-[0-9]+$`)

type config struct {
	baseURL    string
	email      string
	token      string
	project    string
	issueType  string
	createOn   string
	consoleURL string
	labels     []string
}

type job struct {
	hook plugin.Hook
	ctx  plugin.HookContext
}

// Plugin is the jira-tickets plugin.
type Plugin struct {
	version string
	client  *http.Client
	// retryDelay is the wait before the first retry; it doubles after that.
	retryDelay time.Duration

	mu       sync.Mutex
	cfg      *config
	recorder plugin.TicketRecorder
	issues   map[string]string // request id -> issue key, see rememberLimit
	order    []string

	jobs     chan job
	stopOnce sync.Once
	stop     chan struct{}
	done     chan struct{}
}

// NewPlugin is the entry point registerBuiltinPlugins calls.
func NewPlugin() plugin.Plugin {
	p := &Plugin{
		version:    "1.0.0",
		client:     &http.Client{Timeout: requestTimeout},
		retryDelay: time.Second,
		issues:     map[string]string{},
		jobs:       make(chan job, queueSize),
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
	}
	go p.run()
	return p
}

func (p *Plugin) Name() string    { return Name }
func (p *Plugin) Version() string { return p.version }

func (p *Plugin) ConfigSchema() []plugin.ConfigField {
	return []plugin.ConfigField{
		{Key: "base_url", Label: "Jira URL", Type: "string", Required: true, Destination: true, Placeholder: "https://example.atlassian.net"},
		{Key: "email", Label: "Account email", Type: "string", Help: "Jira Cloud: the account the API token belongs to. Leave empty for Jira Data Center, where the token is a personal access token."},
		{Key: "api_token", Label: "API token", Type: "string", Secret: true, Required: true},
		{Key: "project_key", Label: "Project key", Type: "string", Required: true, Placeholder: "OPS"},
		{Key: "issue_type", Label: "Issue type", Type: "string", Placeholder: defaultIssueType},
		{Key: "create_on", Label: "Open issues on", Type: "string", Placeholder: CreateOnRequest, Help: `"request" opens an issue for every new access request; "approval" only for approved ones. Either way, a request that names an existing issue gets comments on it instead.`},
		{Key: "console_url", Label: "Console URL", Type: "string", Placeholder: "https://orion.example.com", Help: "Optional. Adds a link back to the request in the issue."},
		{Key: "labels", Label: "Extra labels", Type: "string", Placeholder: "access,change", Help: "Comma-separated labels added to every issue, next to orion-belt."},
	}
}

// SetTicketRecorder implements plugin.TicketPlugin.
func (p *Plugin) SetTicketRecorder(rec plugin.TicketRecorder) {
	p.mu.Lock()
	p.recorder = rec
	p.mu.Unlock()
}

func (p *Plugin) Initialize(ctx context.Context, raw map[string]interface{}) error {
	cfg, err := parseConfig(raw)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		p.cfg = nil
		return err
	}
	p.cfg = cfg
	log.Printf("[JiraPlugin] Initialized project=%s create_on=%s", cfg.project, cfg.createOn)
	return nil
}

// Shutdown stops the worker after the job in hand; queued jobs are dropped.
func (p *Plugin) Shutdown(ctx context.Context) error {
	p.stopOnce.Do(func() { close(p.stop) })
	select {
	case <-p.done:
	case <-ctx.Done():
	}
	return nil
}

func (p *Plugin) OnHook(ctx context.Context, hook plugin.Hook, hookCtx *plugin.HookContext) error {
	if hook != plugin.HookAccessRequest && hook != plugin.HookAccessGranted {
		return nil
	}
	if p.config() == nil || hookCtx == nil {
		return nil
	}
	j := job{hook: hook, ctx: *hookCtx}
	j.ctx.Data = make(map[string]interface{}, len(hookCtx.Data))
	for k, v := range hookCtx.Data {
		j.ctx.Data[k] = v
	}
	select {
	case p.jobs <- j:
	default:
		log.Printf("[JiraPlugin] Queue full, skipping %s for request %s", hook, str(j.ctx.Data, "request_id"))
	}
	return nil
}

func (p *Plugin) config() *config {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg
}

func (p *Plugin) run() {
	defer close(p.done)
	for {
		select {
		case <-p.stop:
			return
		case j := <-p.jobs:
			cfg := p.config()
			if cfg == nil {
				continue
			}
			ctx, cancel := context.WithCancel(context.Background())
			go func() {
				select {
				case <-p.stop:
					cancel()
				case <-ctx.Done():
				}
			}()
			if err := p.handle(ctx, cfg, j); err != nil {
				log.Printf("[JiraPlugin] %s for request %s: %v", j.hook, str(j.ctx.Data, "request_id"), err)
			}
			cancel()
		}
	}
}

func (p *Plugin) handle(ctx context.Context, cfg *config, j job) error {
	requestID := str(j.ctx.Data, "request_id")
	ticket := str(j.ctx.Data, "ticket_ref")
	if ticket == "" {
		ticket = p.remembered(requestID)
	}

	switch j.hook {
	case plugin.HookAccessRequest:
		if ticket != "" {
			return p.comment(ctx, cfg, ticket, requestComment(cfg, j.ctx.Data))
		}
		if cfg.createOn != CreateOnRequest {
			return nil
		}
		return p.open(ctx, cfg, requestID, "Access request", j.ctx.Data)
	case plugin.HookAccessGranted:
		if ticket != "" {
			return p.comment(ctx, cfg, ticket, approvalComment(j.ctx.Data))
		}
		if cfg.createOn != CreateOnApproval {
			return nil
		}
		return p.open(ctx, cfg, requestID, "Access granted", j.ctx.Data)
	}
	return nil
}

func (p *Plugin) open(ctx context.Context, cfg *config, requestID, title string, data map[string]interface{}) error {
	labels := append([]string{"orion-belt"}, cfg.labels...)
	if requestID != "" {
		labels = append(labels, "orion-belt-"+requestID)
	}
	fields := map[string]interface{}{
		"project":     map[string]string{"key": cfg.project},
		"issuetype":   map[string]string{"name": cfg.issueType},
		"summary":     summary(title, data),
		"description": description(cfg, data),
		"labels":      labels,
	}
	var created struct {
		Key string `json:"key"`
	}
	if err := p.call(ctx, cfg, http.MethodPost, "/rest/api/2/issue", map[string]interface{}{"fields": fields}, &created); err != nil {
		return fmt.Errorf("open issue: %w", err)
	}
	if !issueKey.MatchString(created.Key) {
		return fmt.Errorf("open issue: Jira returned an unexpected key %q", created.Key)
	}
	log.Printf("[JiraPlugin] Opened %s for request %s", created.Key, requestID)
	if requestID == "" {
		return nil
	}
	p.remember(requestID, created.Key)

	p.mu.Lock()
	rec := p.recorder
	p.mu.Unlock()
	if rec != nil {
		if _, err := rec(ctx, requestID, created.Key); err != nil {
			return fmt.Errorf("record %s on the request: %w", created.Key, err)
		}
	}
	return nil
}

func (p *Plugin) comment(ctx context.Context, cfg *config, key, body string) error {
	if !issueKey.MatchString(key) {
		log.Printf("[JiraPlugin] Ticket reference %q is not a Jira issue key; not commenting", key)
		return nil
	}
	path := "/rest/api/2/issue/" + url.PathEscape(key) + "/comment"
	if err := p.call(ctx, cfg, http.MethodPost, path, map[string]string{"body": body}, nil); err != nil {
		return fmt.Errorf("comment on %s: %w", key, err)
	}
	return nil
}

// call sends one request, retrying network errors, 429 and 5xx responses.
func (p *Plugin) call(ctx context.Context, cfg *config, method, path string, in, out interface{}) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	delay := p.retryDelay
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		retry, err := p.once(ctx, cfg, method, path, body, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retry || attempt == maxAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay *= 2
	}
	return lastErr
}

func (p *Plugin) once(ctx context.Context, cfg *config, method, path string, body []byte, out interface{}) (retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, method, cfg.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if cfg.email != "" {
		req.SetBasicAuth(cfg.email, cfg.token)
	} else {
		req.Header.Set("Authorization", "Bearer "+cfg.token)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return ctx.Err() == nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retry = resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return retry, fmt.Errorf("Jira returned %d: %s", resp.StatusCode, jiraError(raw))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return false, fmt.Errorf("decode Jira response: %w", err)
		}
	}
	return false, nil
}

// jiraError pulls the messages out of a Jira error body.
func jiraError(raw []byte) string {
	var e struct {
		ErrorMessages []string          `json:"errorMessages"`
		Errors        map[string]string `json:"errors"`
	}
	if json.Unmarshal(raw, &e) == nil {
		msgs := append([]string(nil), e.ErrorMessages...)
		for field, msg := range e.Errors {
			msgs = append(msgs, field+": "+msg)
		}
		if len(msgs) > 0 {
			return strings.Join(msgs, "; ")
		}
	}
	s := strings.TrimSpace(string(raw))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

func (p *Plugin) remember(requestID, key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.issues[requestID]; !ok {
		p.order = append(p.order, requestID)
	}
	p.issues[requestID] = key
	for len(p.order) > rememberLimit {
		delete(p.issues, p.order[0])
		p.order = p.order[1:]
	}
}

func (p *Plugin) remembered(requestID string) string {
	if requestID == "" {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.issues[requestID]
}

func summary(title string, data map[string]interface{}) string {
	return title + ": " + describeAccess(data)
}

// describeAccess reads "alice on web-01 as root (ssh)".
func describeAccess(data map[string]interface{}) string {
	who := firstNonEmpty(str(data, "username"), "a user")
	target := firstNonEmpty(str(data, "machine_name"), "a machine")
	s := who + " on " + target
	if users := strs(data, "remote_users"); len(users) > 0 {
		s += " as " + strings.Join(users, ", ")
	}
	if at := str(data, "access_type"); at != "" {
		s += " (" + at + ")"
	}
	return s
}

func description(cfg *config, data map[string]interface{}) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Requested in Orion Belt.\n\n")
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(&b, "*%s:* %s\n", label, value)
		}
	}
	line("Requester", str(data, "username"))
	line("Machine", str(data, "machine_name"))
	line("Access type", str(data, "access_type"))
	line("Remote users", strings.Join(strs(data, "remote_users"), ", "))
	line("Duration", duration(data))
	line("Reason", str(data, "reason"))
	line("Request ID", str(data, "request_id"))
	if link := requestLink(cfg); link != "" {
		line("Console", link)
	}
	return b.String()
}

func requestComment(cfg *config, data map[string]interface{}) string {
	s := "Access requested in Orion Belt: " + describeAccess(data) + "."
	if reason := str(data, "reason"); reason != "" {
		s += "\nReason: " + reason
	}
	if link := requestLink(cfg); link != "" {
		s += "\n" + link
	}
	return s
}

func approvalComment(data map[string]interface{}) string {
	by := str(data, "reviewer_username")
	if str(data, "approved_by") == "risk_policy" {
		by = "the risk policy (auto-approved)"
	}
	s := "Access approved in Orion Belt"
	if by != "" {
		s += " by " + by
	}
	if d := duration(data); d != "" {
		s += " for " + d
	}
	return s + "."
}

// requestLink points at the console's request list; requests have no page of
// their own.
func requestLink(cfg *config) string {
	if cfg.consoleURL == "" {
		return ""
	}
	return cfg.consoleURL + "/ui/requests"
}

func duration(data map[string]interface{}) string {
	var secs float64
	switch v := data["duration"].(type) {
	case int:
		secs = float64(v)
	case int64:
		secs = float64(v)
	case float64:
		secs = v
	default:
		return ""
	}
	if secs == 0 {
		return "no time limit"
	}
	return (time.Duration(secs) * time.Second).String()
}

func str(data map[string]interface{}, key string) string {
	s, _ := data[key].(string)
	return strings.TrimSpace(s)
}

func strs(data map[string]interface{}, key string) []string {
	switch v := data[key].(type) {
	case []string:
		return v
	case []interface{}:
		var out []string
		for _, x := range v {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func parseConfig(raw map[string]interface{}) (*config, error) {
	cfg := &config{
		baseURL:    strings.TrimRight(str(raw, "base_url"), "/"),
		email:      str(raw, "email"),
		token:      str(raw, "api_token"),
		project:    strings.ToUpper(str(raw, "project_key")),
		issueType:  firstNonEmpty(str(raw, "issue_type"), defaultIssueType),
		createOn:   firstNonEmpty(strings.ToLower(str(raw, "create_on")), CreateOnRequest),
		consoleURL: strings.TrimRight(str(raw, "console_url"), "/"),
	}
	if cfg.baseURL == "" {
		return nil, errors.New("base_url is required")
	}
	if u, err := url.Parse(cfg.baseURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errors.New("base_url must be an http or https URL")
	}
	if cfg.token == "" {
		return nil, errors.New("api_token is required")
	}
	if !regexp.MustCompile(`^[A-Z][A-Z0-9_]+$`).MatchString(cfg.project) {
		return nil, errors.New("project_key must be a Jira project key such as OPS")
	}
	if cfg.createOn != CreateOnRequest && cfg.createOn != CreateOnApproval {
		return nil, fmt.Errorf("create_on must be %q or %q", CreateOnRequest, CreateOnApproval)
	}
	if cfg.consoleURL != "" {
		if u, err := url.Parse(cfg.consoleURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, errors.New("console_url must be an http or https URL")
		}
	}
	for _, l := range strings.Split(str(raw, "labels"), ",") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if strings.ContainsAny(l, " \t") {
			return nil, fmt.Errorf("label %q must not contain spaces", l)
		}
		cfg.labels = append(cfg.labels, l)
	}
	return cfg, nil
}

var _ plugin.Plugin = (*Plugin)(nil)
var _ plugin.HookPlugin = (*Plugin)(nil)
var _ plugin.ConfigurablePlugin = (*Plugin)(nil)
var _ plugin.TicketPlugin = (*Plugin)(nil)
