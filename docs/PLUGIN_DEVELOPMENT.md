# Orion-Belt Plugin Development Guide

## Overview

Orion-Belt plugins are **compiled directly into the server binary** — regular
importable Go packages, not dynamically loaded `.so` files. This sidesteps Go
plugin buildmode's CGO requirement and its strict same-toolchain /
same-dependency-versions / same-arch / same-libc constraints, so
`orion-belt-server` stays a single static binary.

Enable, disable, and reconfigure any plugin at runtime from the **Plugins**
page in the web console (or the admin REST API) — no restart, no editing
`server.yaml`. Config is stored in the database (`plugin_settings` table).

## Plugin Architecture

Plugins implement `Plugin`, and optionally `HookPlugin` (react to system
events), `ConfigurablePlugin` (describe config fields so the UI renders a real
form instead of raw JSON), and `HTTPPlugin` (receive inbound webhooks, e.g.
chat-platform callbacks):

```go
type Plugin interface {
    Name() string
    Version() string
    Initialize(ctx context.Context, config map[string]interface{}) error
    Shutdown(ctx context.Context) error
}

type HookPlugin interface {
    Plugin
    OnHook(ctx context.Context, hook Hook, hookCtx *HookContext) error
}

type ConfigurablePlugin interface {
    Plugin
    ConfigSchema() []ConfigField
}

type HTTPPlugin interface {
    Plugin
    Handler() http.Handler // mounted at /api/v1/public/plugins/{name}/, unauthenticated
}
```

## Available Hooks

- `HookPreAuth` - Before user authentication
- `HookPostAuth` - After successful authentication
- `HookPreConnect` - Before establishing connection to target machine
- `HookPostConnect` - After connection established
- `HookPreDisconnect` - Before disconnection
- `HookPostDisconnect` - After disconnection
- `HookSessionStart` - When a session starts
- `HookSessionEnd` - When a session ends
- `HookAccessRequest` - When user requests access
- `HookAccessGranted` - When access is granted

## Creating a Plugin

### Step 1: Create the package

```bash
mkdir -p plugins/my-plugin
cd plugins/my-plugin
```

### Step 2: Implement the plugin

Create `main.go` (the package name just needs to be a valid, unique Go
identifier — it's imported like any other package, not built standalone):

```go
package myplugin

import (
    "context"
    "log"

    "github.com/orion-belt-dev/orion-belt/pkg/plugin"
)

type MyPlugin struct {
    name    string
    version string
    config  map[string]interface{}
}

// NewPlugin is the entry point registerBuiltinPlugins calls — no export
// magic required since this is a normal function call, not a dlopen symbol
// lookup.
func NewPlugin() plugin.Plugin {
    return &MyPlugin{
        name:    "my-plugin",
        version: "1.0.0",
    }
}

func (p *MyPlugin) Name() string    { return p.name }
func (p *MyPlugin) Version() string { return p.version }

func (p *MyPlugin) ConfigSchema() []plugin.ConfigField {
    return []plugin.ConfigField{
        {Key: "setting1", Label: "Setting one", Type: "string", Required: true},
        {Key: "endpoint", Label: "Endpoint URL", Type: "string", Destination: true},
        {Key: "setting2", Label: "Setting two", Type: "int"},
        {Key: "api_token", Label: "API token", Type: "string", Secret: true},
    }
}

func (p *MyPlugin) Initialize(ctx context.Context, config map[string]interface{}) error {
    p.config = config
    log.Printf("[%s] Initialized with config: %v", p.name, config)
    return nil
}

func (p *MyPlugin) Shutdown(ctx context.Context) error {
    log.Printf("[%s] Shutting down", p.name)
    return nil
}

// Implement HookPlugin
func (p *MyPlugin) OnHook(ctx context.Context, hook plugin.Hook, hookCtx *plugin.HookContext) error {
    switch hook {
    case plugin.HookSessionStart:
        log.Printf("[%s] Session started: user=%s, machine=%s", p.name, hookCtx.UserID, hookCtx.MachineID)
    case plugin.HookSessionEnd:
        log.Printf("[%s] Session ended: user=%s, machine=%s", p.name, hookCtx.UserID, hookCtx.MachineID)
    }
    return nil
}

var _ plugin.Plugin = (*MyPlugin)(nil)
var _ plugin.HookPlugin = (*MyPlugin)(nil)
var _ plugin.ConfigurablePlugin = (*MyPlugin)(nil)
```

`Secret: true` fields are partially redacted wherever config leaves the
process (e.g. `xoxb****9f2c`) — see `plugin.MaskSecretValue` — and the admin
API safely reconciles an unchanged masked value back to the real secret on
save, so the UI never has to force a full retype of every credential just to
change one field.

Mark the field that decides where those secrets go `Destination: true`: an
endpoint URL or a host. When a save moves it to another host, or from
`https` to `http`, a masked secret is not carried over: the API answers
`400` with the keys to enter again in `reenter`, and the console flags them
as soon as the host is edited. A path change on the same host keeps them.
Without this, anyone allowed to edit the plugin could point it at their own
server and receive the stored credentials. The audit entry
`plugin.configure` lists the names of the changed keys, never their values.

### Step 3: Register it

Add it to `registerBuiltinPlugins` in `pkg/server/plugins_builtin.go`:

```go
import myplugin "github.com/orion-belt-dev/orion-belt/plugins/my-plugin"

func registerBuiltinPlugins(m *plugin.Manager) error {
    for _, p := range []plugin.Plugin{
        auditlogger.NewPlugin(),
        // ...
        myplugin.NewPlugin(),
    } {
        if err := m.Register(p); err != nil {
            return err
        }
    }
    return nil
}
```

That's it — `go build ./cmd/server` now ships it. It shows up in the Plugins
page automatically, `enabled` by default (manager-level) but inert until
someone gives it valid config, exactly like the shipped plugins.

### Step 4: Configure it

From the web console: **Plugins → *my-plugin* → Edit config**. Or via the API:

```bash
curl -X PUT http://localhost:8080/api/v1/admin/plugins/my-plugin/config \
  -H "X-API-Key: $ADMIN_API_KEY" -H 'Content-Type: application/json' \
  -d '{"enabled": true, "config": {"setting1": "value1", "setting2": 42}}'
```

`server.yaml`'s `plugins:` block still works, but only as a one-time seed on
a deployment's first boot — after that, the database (edited via the UI/API)
is the source of truth.

## Plugin Development Best Practices

### 1. Handle configuration safely

Always check types when accessing config values — config arrives as
`map[string]interface{}` from JSON, so nested objects come through as
`map[string]interface{}` too, not typed structs (see
`plugins/chatops-access-request/config.go` for a marshal/unmarshal-through-JSON
pattern that handles nesting cleanly):

```go
func (p *MyPlugin) Initialize(ctx context.Context, config map[string]interface{}) error {
    if val, ok := config["setting"].(string); ok {
        p.setting = val
    } else {
        p.setting = "default"
    }
    return nil
}
```

### 2. Filter hooks in OnHook

```go
func (p *MyPlugin) OnHook(ctx context.Context, hook plugin.Hook, hookCtx *plugin.HookContext) error {
    switch hook {
    case plugin.HookSessionStart, plugin.HookSessionEnd:
        return p.handleSession(hookCtx)
    default:
        return nil
    }
}
```

### 3. Error handling

If a plugin returns an error from `OnHook`, the manager logs it and — for
that hook — stops calling any hook plugins after it in the chain. Don't let
one non-critical failure (a notification webhook being down, say) block
other plugins: log-and-continue internally rather than returning an error,
unless the failure is genuinely something that should halt the hook chain.

```go
func (p *MyPlugin) OnHook(ctx context.Context, hook plugin.Hook, hookCtx *plugin.HookContext) error {
    if !p.validateUser(hookCtx.UserID) {
        return fmt.Errorf("user validation failed") // critical — block
    }
    if err := p.sendNotification(); err != nil {
        log.Printf("Failed to send notification: %v", err) // non-critical — log only
    }
    return nil
}
```

### 4. Resource cleanup

```go
func (p *MyPlugin) Shutdown(ctx context.Context) error {
    if p.connection != nil {
        p.connection.Close()
    }
    return nil
}
```

## Shipped plugins

| Plugin directory | Name (`Name()`) | Purpose |
|------------------|-----------------|---------|
| `plugins/audit-logger` | `audit-logger` | File-based audit trail (enabled and configured out of the box — no credentials needed) |
| `plugins/notification` | `slack-notifications` | Slack Incoming Webhooks |
| `plugins/email-notifications` | `email-notifications` | SMTP email alerts |
| `plugins/webhook-notifications` | `webhook-notifications` | Generic JSON webhooks |
| `plugins/siem-forwarder` | `siem-forwarder` | Streams access, approval, login and session events to Splunk HEC or a JSON endpoint, batched and retried with backoff (see [SIEM forwarding](#siem-forwarding)) |
| `plugins/jira-tickets` | `jira-tickets` | Opens a Jira issue per access request, or comments on the one the requester named, and records the key on the request (see [Change tickets and Jira](#change-tickets-and-jira)) |
| `plugins/chatops-access-request` | `chatops-access-request` | Access-request approvals via Slack/Discord (native interactive buttons) and Teams/Rocket.Chat (signed magic links that open a page to confirm the decision); implements `HTTPPlugin` for the inbound callbacks |

### SIEM forwarding

`siem-forwarder` sends the `access_request`, `access_granted`, `post_auth`,
`session_start` and `session_end` hooks to a SIEM. Configure it on the Plugins
page:

| Field | Meaning |
|-------|---------|
| `url` | Splunk HEC: `https://<splunk>:8088/services/collector/event`. JSON: any URL that accepts a POSTed JSON array. |
| `format` | `splunk_hec` (default) or `json`. |
| `token` | HEC token (sent as `Authorization: Splunk <token>`, required for `splunk_hec`), or a bearer token for `json`. |
| `events` | Comma-separated subset of the hooks above; empty forwards all of them. |
| `index`, `source`, `sourcetype` | HEC envelope fields. `source` defaults to `orion-belt`, `sourcetype` to `orion-belt:event`. |
| `ca_file` | Absolute path to a `.pem`, `.crt` or `.cer` file on the server (at most 1 MiB) to trust for the endpoint's certificate. |
| `batch_size` | Most events per request, 1-1000 (default 100). |
| `queue_size` | Most events held while the endpoint is down (default 10000). |
| `max_backoff_seconds` | Retry delay cap (default 300). |

Each event looks like this (inside the HEC `event` field, or as an element of
the JSON array):

```json
{
  "id": "6f0c1c9e-8a51-4e43-9a43-0f7f1f3c2a10",
  "event": "access_granted",
  "timestamp": "2026-12-04T10:15:00Z",
  "user_id": "…",
  "machine_id": "…",
  "data": {"request_id": "…", "reviewer_id": "…", "status": "approved", "duration": 1800},
  "source": "orion-belt"
}
```

Hooks only add events to an in-memory queue; a background worker sends them
in order. A request that fails with a network error, a timeout, `408`, `429`
or a `5xx` status stays at the head of the queue and is retried, first after
one second and then with the delay doubling up to `max_backoff_seconds`.
Delivery is at-least-once: when a response is lost the batch is sent again,
so deduplicate on `id`. Any other `4xx` (a revoked token, say) drops that
batch with a log line, since retrying cannot fix it. When the queue is full
the oldest event is dropped and logged. The queue lives in memory: on
shutdown the plugin tries once more to deliver it, and whatever is still
queued after that is lost.

The endpoint has to answer at the configured URL: redirects are not
followed, and a `3xx` drops the batch like other `4xx` answers. The plugin
refuses to connect to link-local, multicast and unspecified addresses,
where cloud metadata services live (`169.254.169.254`, `fd00:ec2::254`),
even when a hostname resolves to one. Private and loopback addresses work,
so a collector on the same network or host is fine.

### Change tickets and Jira

An access request can carry a `ticket_ref`: the change ticket it is made
under. Requesters give it with `osh --ticket CHG-1234`, in the **Change
ticket** field of the console's request forms, or as `ticket_ref` in
`POST /api/v1/access-requests`. It is stored on the request, recorded in the
`access.request` audit entry, and passed to plugins in the `access_request`
and `access_granted` hooks.

The ticket policy decides what a request must carry. Admins set it under
**Access requests → Ticket policy** in the console, with
`oadmin ticket-policy set`, or with `PUT /api/v1/admin/ticket-policy`:

| Field | Meaning |
|-------|---------|
| `required` | Refuse requests that name no ticket (`400`). |
| `pattern` | Regular expression (RE2) the whole reference must match, e.g. `[A-Z][A-Z0-9]+-[0-9]+`. |
| `url_template` | Link shown for a reference in the console, with `{ticket}` standing for it, e.g. `https://example.atlassian.net/browse/{ticket}`. |

`jira-tickets` opens tickets for requests that have none. Configure it on
the Plugins page:

| Field | Meaning |
|-------|---------|
| `base_url` | `https://<site>.atlassian.net`, or the Jira Data Center base URL. |
| `email`, `api_token` | Jira Cloud: the account email and an API token (basic auth). Jira Data Center: leave `email` empty and set a personal access token (bearer auth). |
| `project_key`, `issue_type` | Where issues are opened; `issue_type` defaults to `Task`. |
| `create_on` | `request` (default) opens an issue for each new request; `approval` only for approved ones. |
| `console_url` | Optional link back to the console's request list, added to each issue. |
| `labels` | Extra labels; every issue also gets `orion-belt` and `orion-belt-<request id>`. |

When a request has no ticket, the plugin opens an issue summarising who asked
for what, records its key as the request's `ticket_ref` (audited as
`access.ticket_link`), and comments on it when the request is approved. When
the requester named an issue that looks like a Jira key, the plugin comments
on that issue instead of opening one. A reference already on a request is
never replaced. The plugin calls Jira's REST API v2 from a background
worker, retrying network errors, `429` and `5xx` responses up to three times.

Plugins that open tickets implement `TicketPlugin`; the server hands them a
`TicketRecorder` at startup:

```go
type TicketPlugin interface {
    Plugin
    SetTicketRecorder(TicketRecorder)
}

// TicketRecorder sets requestID's ticket_ref if it has none, and reports
// whether it did.
type TicketRecorder func(ctx context.Context, requestID, ticketRef string) (bool, error)
```

## Testing plugins

Since plugins are regular Go packages now, they're unit-testable the normal
way — no `.so` build step required for tests (see
`plugins/chatops-access-request/*_test.go`):

```go
package myplugin

import (
    "context"
    "testing"
)

func TestPluginInitialize(t *testing.T) {
    p := NewPlugin().(*MyPlugin)
    config := map[string]interface{}{"setting1": "value"}
    if err := p.Initialize(context.Background(), config); err != nil {
        t.Fatalf("Initialize failed: %v", err)
    }
}
```

For a manual end-to-end check: `go build ./cmd/server`, run it, and watch
`server.log` for `Registered plugin: <name>` / `Configured plugin: <name>` at
startup, or hit `GET /api/v1/admin/plugins` to see its live state.

## Troubleshooting

### Plugin not showing up

- Is it actually added to `registerBuiltinPlugins` in `pkg/server/plugins_builtin.go`?
- Does `Register` return an error (duplicate name)? Check server startup logs.

### Plugin registered but inert

- Check `GET /api/v1/admin/plugins` — `configured: false` with a `last_error`
  means `Initialize` rejected the current config (often just "not configured
  yet" on a fresh install for anything needing credentials).

### Hook not firing

- Verify the plugin implements `HookPlugin` (not just `Plugin`).
- Check the manager-level `enabled` switch (Plugins page, or
  `GET /api/v1/admin/plugins`) — a disabled plugin's `OnHook` is never called.
- `TriggerHook` recovers panics and enforces a timeout (`defaultHookTimeout`,
  5s) per plugin — a slow or panicking plugin shows up as a logged error, not
  a crashed server.

## Security considerations

1. **Validate all inputs** from config and hooks.
2. **Mark credentials `Secret: true`** in `ConfigSchema()` so they're redacted
   in API responses and the UI, and the field they are sent to
   `Destination: true` so they stay tied to it.
3. **Sanitize data** before using in external systems.
4. **Verify inbound webhook callers** yourself if implementing `HTTPPlugin` —
   the mount point is intentionally unauthenticated at the HTTP layer (chat
   platforms can't send your session/API credentials), so the plugin must
   verify the request itself (see `plugins/chatops-access-request/slack.go`'s
   HMAC signature check and `discord.go`'s Ed25519 check for real examples).
5. **Log security-relevant events** appropriately.
