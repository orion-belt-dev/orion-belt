// Package siemforwarder streams access, approval, login and session events to
// a SIEM: Splunk's HTTP Event Collector, or any endpoint that accepts a JSON
// array of events.
//
// Events wait in a bounded in-memory queue and leave in batches from a single
// background worker, so a slow or unreachable SIEM never holds up a login or
// a session hook. A failed batch stays at the head of the queue and is retried
// with exponential backoff until the SIEM accepts it, so delivery is
// at-least-once: a batch whose response was lost may arrive twice, and every
// event carries a unique id the SIEM can deduplicate on. The queue is not
// written to disk; events still queued when the server stops are lost.
package siemforwarder

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/orion-belt-dev/orion-belt/pkg/plugin"
)

// Name is the plugin's registered name.
const Name = "siem-forwarder"

// Output formats.
const (
	FormatJSON      = "json"
	FormatSplunkHEC = "splunk_hec"
)

const (
	defaultBatchSize  = 100
	defaultQueueSize  = 10000
	defaultMaxBackoff = 5 * time.Minute
	maxBatchSize      = 1000
	maxQueueSize      = 1000000
	requestTimeout    = 15 * time.Second
	// shutdownFlushTimeout bounds the last delivery attempt when the server
	// stops and the caller's context carries no deadline of its own.
	shutdownFlushTimeout = 5 * time.Second
)

// defaultEvents are the hooks forwarded when the config names none: who
// asked for access, who got it, who logged in, and when sessions ran.
var defaultEvents = []plugin.Hook{
	plugin.HookAccessRequest,
	plugin.HookAccessGranted,
	plugin.HookPostAuth,
	plugin.HookSessionStart,
	plugin.HookSessionEnd,
}

// knownEvents are the hooks the server fires today.
var knownEvents = map[plugin.Hook]bool{
	plugin.HookAccessRequest: true,
	plugin.HookAccessGranted: true,
	plugin.HookPostAuth:      true,
	plugin.HookSessionStart:  true,
	plugin.HookSessionEnd:    true,
}

type config struct {
	format     string
	url        string
	token      string
	events     map[plugin.Hook]bool
	index      string
	source     string
	sourceType string
	batchSize  int
	queueSize  int
	maxBackoff time.Duration
	client     *http.Client
}

// Event is one forwarded record. ID is unique per event, so a SIEM can drop
// the duplicates at-least-once delivery may produce.
type Event struct {
	ID        string                 `json:"id"`
	Event     string                 `json:"event"`
	Timestamp time.Time              `json:"timestamp"`
	UserID    string                 `json:"user_id,omitempty"`
	MachineID string                 `json:"machine_id,omitempty"`
	SessionID string                 `json:"session_id,omitempty"`
	Data      map[string]interface{} `json:"data,omitempty"`
	Source    string                 `json:"source"`

	seq uint64
}

// hecEvent is the Splunk HTTP Event Collector envelope.
type hecEvent struct {
	Time       float64 `json:"time"`
	Host       string  `json:"host,omitempty"`
	Source     string  `json:"source"`
	SourceType string  `json:"sourcetype"`
	Index      string  `json:"index,omitempty"`
	Event      Event   `json:"event"`
}

// Forwarder is the siem-forwarder plugin.
type Forwarder struct {
	version  string
	hostname string

	// initialBackoff is the first retry delay; it doubles up to the
	// configured maximum. A field so tests need not wait seconds.
	initialBackoff time.Duration

	mu         sync.Mutex
	cfg        *config // nil until a valid config arrives
	queue      []Event
	nextSeq    uint64
	dropped    uint64
	delivered  uint64
	wake       chan struct{}
	stopWorker context.CancelFunc
	workerDone chan struct{}
}

// NewPlugin is the entry point registerBuiltinPlugins calls.
func NewPlugin() plugin.Plugin {
	host, _ := os.Hostname()
	return &Forwarder{
		version:        "1.0.0",
		hostname:       host,
		initialBackoff: time.Second,
		wake:           make(chan struct{}, 1),
	}
}

func (f *Forwarder) Name() string    { return Name }
func (f *Forwarder) Version() string { return f.version }

func (f *Forwarder) ConfigSchema() []plugin.ConfigField {
	return []plugin.ConfigField{
		{
			Key:         "url",
			Label:       "Endpoint URL",
			Type:        "string",
			Secret:      true,
			Destination: true,
			Required:    true,
			Placeholder: "https://splunk.example.com:8088/services/collector/event",
			Help:        "Splunk HEC: the /services/collector/event endpoint. JSON: any URL that accepts a POSTed JSON array of events.",
		},
		{
			Key:         "format",
			Label:       "Format",
			Type:        "string",
			Placeholder: FormatSplunkHEC,
			Help:        `"splunk_hec" (events in HEC envelopes, Authorization: Splunk <token>) or "json" (a JSON array, Authorization: Bearer <token> when a token is set). Default splunk_hec.`,
		},
		{
			Key:    "token",
			Label:  "Token",
			Type:   "string",
			Secret: true,
			Help:   "HEC token, or bearer token for the JSON format. Required for splunk_hec.",
		},
		{
			Key:         "events",
			Label:       "Events",
			Type:        "string",
			Placeholder: "access_request,access_granted,post_auth,session_start,session_end",
			Help:        "Comma-separated events to forward. Empty forwards all of them.",
		},
		{Key: "index", Label: "Splunk index", Type: "string", Help: "Optional. Empty uses the token's default index."},
		{Key: "source", Label: "Splunk source", Type: "string", Placeholder: "orion-belt"},
		{Key: "sourcetype", Label: "Splunk sourcetype", Type: "string", Placeholder: "orion-belt:event"},
		{
			Key:   "ca_file",
			Label: "CA certificate file",
			Type:  "string",
			Help:  "Optional absolute path to a .pem, .crt or .cer file on the server, for an endpoint whose certificate the system trust store does not cover.",
		},
		{Key: "batch_size", Label: "Batch size", Type: "int", Placeholder: strconv.Itoa(defaultBatchSize), Help: "Most events per request (1-1000)."},
		{Key: "queue_size", Label: "Queue size", Type: "int", Placeholder: strconv.Itoa(defaultQueueSize), Help: "Most events held while the endpoint is unreachable. When full, the oldest event is dropped and logged."},
		{Key: "max_backoff_seconds", Label: "Max retry delay (s)", Type: "int", Placeholder: "300", Help: "Retries start at 1s and double up to this delay."},
	}
}

// Initialize validates the config and (re)starts delivery with it. Events
// already queued are kept, so fixing a broken endpoint delivers them. An
// invalid config stops delivery until a valid one arrives.
func (f *Forwarder) Initialize(ctx context.Context, raw map[string]interface{}) error {
	cfg, err := parseConfig(raw)
	f.stop()
	if err != nil {
		f.mu.Lock()
		f.cfg = nil
		f.mu.Unlock()
		return err
	}

	f.mu.Lock()
	f.cfg = cfg
	f.trimLocked(cfg.queueSize)
	workerCtx, cancel := context.WithCancel(context.Background())
	f.stopWorker = cancel
	f.workerDone = make(chan struct{})
	done := f.workerDone
	f.mu.Unlock()

	go f.run(workerCtx, cfg, done)
	f.signal()
	log.Printf("[SIEMForwarder] Initialized format=%s events=%d batch=%d queue=%d", cfg.format, len(cfg.events), cfg.batchSize, cfg.queueSize)
	return nil
}

// Shutdown stops the worker and makes one last attempt to deliver what is
// queued, bounded by ctx (or shutdownFlushTimeout without a deadline).
func (f *Forwarder) Shutdown(ctx context.Context) error {
	f.stop()

	f.mu.Lock()
	cfg := f.cfg
	f.mu.Unlock()
	if cfg == nil {
		return nil
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, shutdownFlushTimeout)
		defer cancel()
	}
	for {
		batch := f.peek(cfg.batchSize)
		if len(batch) == 0 {
			break
		}
		if err := f.send(ctx, cfg, batch); err != nil {
			f.mu.Lock()
			left := len(f.queue)
			f.mu.Unlock()
			log.Printf("[SIEMForwarder] Shutdown with %d undelivered event(s): %v", left, err)
			return nil
		}
		f.ack(batch[len(batch)-1].seq)
	}
	log.Printf("[SIEMForwarder] Shutdown complete")
	return nil
}

// OnHook queues the event; delivery happens on the worker.
func (f *Forwarder) OnHook(ctx context.Context, hook plugin.Hook, hookCtx *plugin.HookContext) error {
	f.mu.Lock()
	cfg := f.cfg
	if cfg == nil || !cfg.events[hook] {
		f.mu.Unlock()
		return nil
	}
	ev := Event{
		ID:        uuid.NewString(),
		Event:     string(hook),
		Timestamp: time.Now().UTC(),
		Source:    "orion-belt",
	}
	if hookCtx != nil {
		ev.UserID = hookCtx.UserID
		ev.MachineID = hookCtx.MachineID
		ev.SessionID = hookCtx.SessionID
		if len(hookCtx.Data) > 0 {
			// The caller owns Data and may reuse it after the hook returns.
			ev.Data = make(map[string]interface{}, len(hookCtx.Data))
			for k, v := range hookCtx.Data {
				ev.Data[k] = v
			}
		}
	}
	f.nextSeq++
	ev.seq = f.nextSeq
	f.queue = append(f.queue, ev)
	f.trimLocked(cfg.queueSize)
	f.mu.Unlock()

	f.signal()
	return nil
}

// Stats reports what the forwarder has done since it started.
type Stats struct {
	Queued    int
	Delivered uint64
	Dropped   uint64
}

// Stats returns the current queue depth and delivery counters.
func (f *Forwarder) Stats() Stats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return Stats{Queued: len(f.queue), Delivered: f.delivered, Dropped: f.dropped}
}

// trimLocked drops the oldest events beyond limit. Callers hold f.mu.
func (f *Forwarder) trimLocked(limit int) {
	over := len(f.queue) - limit
	if over <= 0 {
		return
	}
	f.queue = append(f.queue[:0:0], f.queue[over:]...)
	before := f.dropped
	f.dropped += uint64(over)
	// One line per power of two keeps a long outage from flooding the log.
	if before == 0 || bitsLen(before) != bitsLen(f.dropped) {
		log.Printf("[SIEMForwarder] Queue full (%d): dropped %d oldest event(s) so far", limit, f.dropped)
	}
}

func bitsLen(n uint64) int {
	l := 0
	for n > 0 {
		l++
		n >>= 1
	}
	return l
}

func (f *Forwarder) signal() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// stop cancels the worker and waits for it, so no request is in flight once
// it returns.
func (f *Forwarder) stop() {
	f.mu.Lock()
	cancel, done := f.stopWorker, f.workerDone
	f.stopWorker, f.workerDone = nil, nil
	f.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

// peek copies up to n events from the head of the queue.
func (f *Forwarder) peek(n int) []Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queue) < n {
		n = len(f.queue)
	}
	return append([]Event(nil), f.queue[:n]...)
}

// ack removes delivered events: everything up to and including seq. Events
// the overflow already dropped are simply no longer there.
func (f *Forwarder) ack(seq uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := 0
	for i < len(f.queue) && f.queue[i].seq <= seq {
		i++
	}
	f.queue = f.queue[i:]
	f.delivered += uint64(i)
}

// dropBatch discards a batch the endpoint refused for good.
func (f *Forwarder) dropBatch(seq uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := 0
	for i < len(f.queue) && f.queue[i].seq <= seq {
		i++
	}
	f.queue = f.queue[i:]
	f.dropped += uint64(i)
}

// run delivers the queue head first. A failed batch is retried, with the
// delay doubling up to cfg.maxBackoff, until it is accepted or refused for
// good, so events leave in the order they happened.
func (f *Forwarder) run(ctx context.Context, cfg *config, done chan struct{}) {
	defer close(done)
	delay := time.Duration(0)
	for {
		batch := f.peek(cfg.batchSize)
		if len(batch) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-f.wake:
			}
			continue
		}

		err := f.send(ctx, cfg, batch)
		last := batch[len(batch)-1].seq
		var perm *permanentError
		switch {
		case err == nil:
			f.ack(last)
			delay = 0
			continue
		case errors.As(err, &perm):
			log.Printf("[SIEMForwarder] Endpoint refused %d event(s), dropping them: %v", len(batch), err)
			f.dropBatch(last)
			delay = 0
			continue
		case ctx.Err() != nil:
			return
		}

		delay = nextDelay(delay, f.initialBackoff, cfg.maxBackoff)
		log.Printf("[SIEMForwarder] Delivery of %d event(s) failed, retrying in %s: %v", len(batch), delay, err)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func nextDelay(prev, initial, max time.Duration) time.Duration {
	if prev <= 0 {
		return min(initial, max)
	}
	return min(prev*2, max)
}

// permanentError marks a response that retrying will not fix, such as a bad
// token or a malformed request.
type permanentError struct{ reason string }

func (e *permanentError) Error() string { return e.reason }

func (f *Forwarder) send(ctx context.Context, cfg *config, batch []Event) error {
	body, err := f.encode(cfg, batch)
	if err != nil {
		return &permanentError{reason: "encode events: " + err.Error()}
	}
	reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, cfg.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "orion-belt-siem-forwarder/"+f.version)
	if cfg.token != "" {
		if cfg.format == FormatSplunkHEC {
			req.Header.Set("Authorization", "Splunk "+cfg.token)
		} else {
			req.Header.Set("Authorization", "Bearer "+cfg.token)
		}
	}

	resp, err := cfg.client.Do(req)
	if err != nil {
		return fmt.Errorf("post: %w", redactURLError(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusRequestTimeout,
		resp.StatusCode >= 500:
		return fmt.Errorf("endpoint returned status %d", resp.StatusCode)
	default:
		return &permanentError{reason: fmt.Sprintf("endpoint returned status %d", resp.StatusCode)}
	}
}

// redactURLError strips the URL from a transport error: endpoint URLs can
// carry credentials, and these errors end up in the server log.
func redactURLError(err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		return uerr.Err
	}
	return err
}

func (f *Forwarder) encode(cfg *config, batch []Event) ([]byte, error) {
	if cfg.format == FormatJSON {
		return json.Marshal(batch)
	}
	// HEC takes concatenated event objects in one request.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, ev := range batch {
		if err := enc.Encode(hecEvent{
			Time:       float64(ev.Timestamp.UnixNano()) / 1e9,
			Host:       f.hostname,
			Source:     cfg.source,
			SourceType: cfg.sourceType,
			Index:      cfg.index,
			Event:      ev,
		}); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func parseConfig(raw map[string]interface{}) (*config, error) {
	cfg := &config{
		format:     strings.ToLower(stringValue(raw, "format")),
		url:        stringValue(raw, "url"),
		token:      stringValue(raw, "token"),
		index:      stringValue(raw, "index"),
		source:     stringValue(raw, "source"),
		sourceType: stringValue(raw, "sourcetype"),
	}
	if cfg.url == "" {
		return nil, errors.New("url is required")
	}
	u, err := url.Parse(cfg.url)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errors.New("url must be an http or https URL")
	}
	switch cfg.format {
	case "":
		cfg.format = FormatSplunkHEC
	case FormatSplunkHEC, FormatJSON:
	default:
		return nil, fmt.Errorf("format must be %q or %q", FormatSplunkHEC, FormatJSON)
	}
	if cfg.format == FormatSplunkHEC && cfg.token == "" {
		return nil, errors.New("token is required for the splunk_hec format")
	}
	if cfg.source == "" {
		cfg.source = "orion-belt"
	}
	if cfg.sourceType == "" {
		cfg.sourceType = "orion-belt:event"
	}

	cfg.events = map[plugin.Hook]bool{}
	for _, name := range strings.Split(stringValue(raw, "events"), ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !knownEvents[plugin.Hook(name)] {
			return nil, fmt.Errorf("unknown event %q", name)
		}
		cfg.events[plugin.Hook(name)] = true
	}
	if len(cfg.events) == 0 {
		for _, h := range defaultEvents {
			cfg.events[h] = true
		}
	}

	if cfg.batchSize, err = intValue(raw, "batch_size", defaultBatchSize, 1, maxBatchSize); err != nil {
		return nil, err
	}
	if cfg.queueSize, err = intValue(raw, "queue_size", defaultQueueSize, 1, maxQueueSize); err != nil {
		return nil, err
	}
	backoff, err := intValue(raw, "max_backoff_seconds", int(defaultMaxBackoff/time.Second), 1, 24*3600)
	if err != nil {
		return nil, err
	}
	cfg.maxBackoff = time.Duration(backoff) * time.Second

	transport := http.DefaultTransport.(*http.Transport).Clone()
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: refuseMetadataAddrs}
	transport.DialContext = dialer.DialContext
	if caFile := stringValue(raw, "ca_file"); caFile != "" {
		pem, err := readCAFile(caFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("ca_file holds no PEM certificates")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	cfg.client = &http.Client{
		Transport: transport,
		// A redirect could point the forwarder somewhere the admin never
		// configured; the endpoint must answer at the configured URL.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return cfg, nil
}

// maxCAFileSize bounds ca_file; a CA bundle is a few hundred KiB at most.
const maxCAFileSize = 1 << 20

// readCAFile reads a PEM bundle named by ca_file. It must be an absolute,
// clean path to a regular .pem, .crt or .cer file, so the setting cannot be
// used to read arbitrary files through the plugin.
func readCAFile(name string) ([]byte, error) {
	if !filepath.IsAbs(name) || strings.Contains(name, "..") || filepath.Clean(name) != name {
		return nil, errors.New("ca_file must be an absolute path without ..")
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pem", ".crt", ".cer":
	default:
		return nil, errors.New("ca_file must end in .pem, .crt or .cer")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, fmt.Errorf("read ca_file: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("read ca_file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxCAFileSize {
		return nil, errors.New("ca_file must be a regular file of at most 1 MiB")
	}
	return io.ReadAll(io.LimitReader(f, maxCAFileSize))
}

// refuseMetadataAddrs stops connections to link-local, multicast and
// unspecified addresses, where cloud metadata services live
// (169.254.169.254, fd00:ec2::254). It runs on the resolved address, so a
// hostname that resolves there is refused too. Private and loopback
// addresses stay allowed: SIEM collectors usually sit on them.
func refuseMetadataAddrs(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("unexpected dial address %q", host)
	}
	ip = ip.Unmap()
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() ||
		ip == netip.MustParseAddr("fd00:ec2::254") {
		return fmt.Errorf("refusing to connect to %s: link-local and metadata addresses are not allowed", ip)
	}
	return nil
}

func stringValue(raw map[string]interface{}, key string) string {
	s, _ := raw[key].(string)
	return strings.TrimSpace(s)
}

// intValue reads an integer that may arrive as a JSON number, a YAML int or a
// numeric string. Absent or empty means def.
func intValue(raw map[string]interface{}, key string, def, lo, hi int) (int, error) {
	var n float64
	switch v := raw[key].(type) {
	case nil:
		return def, nil
	case float64:
		n = v
	case int:
		n = float64(v)
	case int64:
		n = float64(v)
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return 0, fmt.Errorf("%s must be a number", key)
		}
		n = f
	case string:
		if strings.TrimSpace(v) == "" {
			return def, nil
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return 0, fmt.Errorf("%s must be a number", key)
		}
		n = f
	default:
		return 0, fmt.Errorf("%s must be a number", key)
	}
	if n != math.Trunc(n) || n < float64(lo) || n > float64(hi) {
		return 0, fmt.Errorf("%s must be a whole number from %d to %d", key, lo, hi)
	}
	return int(n), nil
}

var _ plugin.Plugin = (*Forwarder)(nil)
var _ plugin.HookPlugin = (*Forwarder)(nil)
var _ plugin.ConfigurablePlugin = (*Forwarder)(nil)
