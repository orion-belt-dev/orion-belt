# Client CLI flags (osh / ocp / oadmin)

Shared persistent flags (all three tools):

| Flag | Env | Purpose |
|------|-----|---------|
| `-c, --config` | `ORION_CONFIG` | Client YAML path (default `~/.orion-belt/client.yaml`) |
| `-u, --user` | `ORION_USER` | Gateway username |
| `--api-endpoint` | `ORION_API_ENDPOINT` | HTTP API base (no trailing `/api`) |
| `-i, --identity` | — | Private key path (overrides `auth.key_file`) |
| `-v, --verbose` | — | Debug logging |
| `--json` | — | JSON output where implemented |
| `--timeout` | — | HTTP / dial timeout (default 30s) |

SSH clients (`osh`, `ocp`) additionally:

| Flag | Purpose |
|------|---------|
| `--proxy` | Gateway SSH host (overrides `server.host`) |
| `--proxy-port` | Gateway SSH port |
| `--insecure` / `--no-host-key-check` | Skip host-key verify (`strict_host_key_checking=no`) |

### First run (no config yet)

If `~/.orion-belt/client.yaml` (or `-c` path) is missing, `osh` / `ocp` / `oadmin`
start an interactive wizard: host, SSH port, API URL, username, key path. It
checks that the private key parses and that the API answers (`/api/v1/version`
or `/health`). If the API is down you can abort or save anyway.

### `osh login`

```bash
osh login                 # SSH key auth → open browser with one-time code
osh login --code          # print code + URL instead (CI / headless)
osh login --password      # prompt for password + TOTP, then open browser
osh login --password --code
```

If the organization sets `auth.mfa_required`, `osh login` / `ocp` / `oadmin`
prompt for a TOTP code after the SSH key proof. Otherwise device login with an
SSH key alone is enough (password console login still always needs TOTP).

Password login requires an account password and enrolled TOTP (set once in the
console under Security, or via the post-login setup gate). For hardware keys on
SSH itself, use an `sk-*` identity (`-i ~/.ssh/id_ed25519_sk`); browser WebAuthn
stays a console login method.

### Examples

```bash
osh -c ./client.yaml -u admin --api-endpoint http://localhost:8080 login
osh -u alice login --password
osh -u alice --proxy bastion.example.com --proxy-port 2222 -i ~/.ssh/alice web-01
ocp -u alice --insecure ./file web-01:/tmp/file
oadmin -u admin --api-endpoint http://localhost:8080 requests list --json
```

## Commands

`osh` connects to machines and manages your own account. `ocp` copies files and
browses remote filesystems. `oadmin` covers the admin surface of the console.
Every listing command accepts `--json`.

### `osh` — connect and manage your account

| Command | Purpose |
|---------|---------|
| `osh [user@]machine` | Open a session through the gateway |
| `osh --list` | List machines you can reach |
| `osh --request-access [user@]machine --reason … [--duration secs] [--ticket CHG-1]` | Raise a JIT access request; `--ticket` names the change ticket (also on `osh rdp`/`vnc`/`kube`) |
| `osh rdp machine` / `osh vnc machine [--listen addr] [-r --reason …]` | Open a local port to RDP or VNC on a machine ([RDP_VNC.md](RDP_VNC.md)) |
| `osh kube cluster [-r --scope ns/role --reason …]` | kubectl access to a cluster through its in-cluster agent ([KUBERNETES.md](KUBERNETES.md)) |
| `osh explain [user@]machine [--for user]` | Explain why you (or, for admins and auditors, someone else) can or cannot reach a machine as an account |
| `osh login` | Sign in to the web console (see above) |
| `osh whoami` | Show the identity and role the gateway resolved |
| `osh requests list [--status …]` / `get <id>` | Track your own access requests |
| `osh keys list` / `add <name> --key-file …` / `remove <id>` | Manage your SSH public keys |
| `osh api-keys list` / `create <name> [--expires-in secs]` / `revoke <id>` / `delete <id>` | Manage automation credentials |
| `osh mfa status` / `enroll` / `disable` | Manage the TOTP second factor |
| `osh password set` / `clear` | Manage your console password |
| `osh webauthn list` / `remove <id>` | Review hardware security keys (enrollment is a console ceremony) |
| `osh notifications list [--unread]` / `read <id>` / `read --all` / `prefs` | Read notifications, set delivery preferences |

`osh api-keys create` prints the raw key once — capture it there. Enrolling MFA
prints backup codes once, for the same reason.

### `ocp` — copy and browse files

| Command | Purpose |
|---------|---------|
| `ocp source destination` | Copy over the SSH tunnel (`machine:/path` on either side) |
| `ocp ls machine:/path` | List a remote directory |
| `ocp mkdir machine:/path` | Create a remote directory |
| `ocp rm machine:/path [-f]` | Delete a remote path (audited) |

### `oadmin` — operate the gateway

| Command | Purpose |
|---------|---------|
| `oadmin requests list` / `approve <id>` / `reject <id>` | Review pending access requests |
| `oadmin users list` / `get` / `create` / `update` / `delete` | Manage accounts |
| `oadmin machines list` / `get` / `create` / `update` / `delete` | Manage target machines |
| `oadmin machines update <machine> --state active\|paused\|revoked\|archived` | Block a machine or its agent ([AGENT_MANAGEMENT.md](AGENT_MANAGEMENT.md#pause-revoke-and-archive)) |
| `oadmin machines kube-reconcile <cluster> [--apply]` | Check (or fix) a cluster's Kubernetes bindings against its k8s grants |
| `oadmin permissions list [--user\|--machine]` / `grant` / `update` / `revoke` | Manage standing access |
| `oadmin permissions bulk-grant --user … --machine … [--access-type …]` / `bulk-revoke <id>…` | Grant to every user × machine pair (up to 500), or revoke several grants |
| `oadmin permissions effective --user …\|--machine …` | What a user can actually do, or who can reach a machine, after roles and grants are resolved |
| `oadmin sessions list [--active]` / `get <id>` / `content <id>` | Inspect sessions, download recordings |
| `oadmin audit list [--limit N] [--action …]` | Read the audit log |
| `oadmin agents list` / `command` / `disconnect` / `install-script` | Operate connected agents |
| `oadmin agents reload` / `drain [--timeout]` / `undrain` / `update --url --sha256` | Manage agents remotely ([AGENT_MANAGEMENT.md](AGENT_MANAGEMENT.md)) |
| `oadmin plugins list` / `enable` / `disable` / `config` | Manage plugins |
| `oadmin notifications policy` / `set-policy` | Set the org-wide notification bounds |
| `oadmin notifications templates [--body]` / `set-template` / `reset-template` | Edit the copy recipients see per event |
| `oadmin ca export` / `list-certs` / `revoke <serial>` | Manage the SSH CA |
| `oadmin anomalies list [--for user]` | Review sessions flagged as unusual (see [RISK.md](RISK.md)) |
| `oadmin risk-policy show` / `set --file …` | Auto-approve low-risk requests, escalate high-risk ones to admins (see [RISK.md](RISK.md)) |
| `oadmin capabilities list` / `show` / `history` / `create --file` / `update --file` / `archive` | Named, versioned capability definitions (see [CAPABILITIES.md](CAPABILITIES.md)) |
| `oadmin idp-mappings list` / `create` / `update <id>` / `delete <id>` | Map identity provider groups to roles and machine grants (see [SETUP.md](SETUP.md#mapping-groups-to-roles-and-grants)) |
| `oadmin ticket-policy show` / `set [--required] [--pattern …] [--url-template …]` | Require change tickets on access requests (see [PLUGIN_DEVELOPMENT.md](PLUGIN_DEVELOPMENT.md#change-tickets-and-jira)) |
| `oadmin reports export <name> [--from/--to/--as-of]` | Export a report: `sessions`, `audit`, or a compliance report (see [COMPLIANCE_REPORTS.md](COMPLIANCE_REPORTS.md)) |
| `oadmin usage [--window H]` | Access volume and approval latency |
| `oadmin setup status` | First-run checklist |
| `oadmin gateway-info` | Addresses the gateway advertises to clients and agents |
| `oadmin version` | CLI and gateway versions (also a reachability check) |

Commands that take a user or machine accept the name as well as the ID:
`oadmin permissions grant --user alice --machine web-01`.

### Keeping the CLI in step with the API

`pkg/cliparity` records, for every route registered in `pkg/api`, either the CLI
command that exposes it or the reason none does. Its tests fail when a new
endpoint lands without that decision being made, and when a mapping names a
command that no longer exists — so a new endpoint from any theme has to be
answered with either a command or a stated exemption.


