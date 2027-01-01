# Orion Belt — Development Roadmap

## Current Status

**Version:** v1.8.3
**Status:** Stable SSH PAM with RDP/VNC and just-in-time Kubernetes access through the agent tunnel, compliance reports, risk policy and anomaly flags, OIDC console sign-in with provisioning, group mappings and a group poll, access roles, command rules, SIEM forwarding, change tickets and capability definitions. SAML/LDAP, the secrets vault, OPA and the database gateway are next.

## Unreleased on `master`

Nothing yet.

## Releases since v1.0.0

| Version | Highlights |
|---------|------------|
| v1.1.0 | OpenTelemetry tracing (#65), per-user notification preferences (#68), report export PDF/CSV/SIEM (#50), usage analytics dashboard (#53), Go SDK (#60), coverage above 86% (#72), benchmark suite (#74) |
| v1.2.0 | Notification templates (#67), installer, agent delete cascade fix (#90) |
| v1.3.0 / v1.3.1 | Capability catalog UI (#57), CLI coverage for new endpoints (#64), auth/authz/proxy hardening, terminal resize fix (#103), packages for every Linux distro and clients for every OS, pkgs.orion-belt.dev |
| v1.4.0 | Compliance reports SOC2/ISO 27001/PCI (#47–#49), explain-access (#59), risk signals and auto-approve/escalate policy (#40, #41), anomaly flags (#45), recording compression (#69), break-glass admin (#17), integration suites (#73), RDP/VNC tunnel (#29), JIT Kubernetes RoleBindings (#37–#39), reports for non-SSH protocols (#54) |
| v1.5.0 | Python and TypeScript SDKs for every `/api/v1` endpoint (PR #155, #161), agent remote management: reload, drain, update (#71), permission editor with bulk grants and effective access (#70), standardised API errors (#66), tunnels survive network drops, fixes from a security audit by maintainer Mohamed Zrouga and Alex McHugh (PR #150), relicensed to AGPL-3.0-only, SLSA level 3 provenance and attestations for every release file and image |
| v1.5.1 | Server package installs on Fedora Atomic and CoreOS (rpm-ostree) (#193) |
| v1.6.0 | Add agent onboards Kubernetes clusters and RDP/VNC relays (#195, #198), notification settings rework (#197), readable PDF compliance reports (#194) |
| v1.7.0 | OIDC console sign-in (#11), SIEM forwarding (#51), change tickets with Jira (#52), capability definitions (#55) |
| v1.8.0 | SSO provisioning and IdP group mappings (#14, #15, PR #211), group poll with stored refresh tokens (#16), access roles on top of ReBAC grants (#43), command rules for exec requests and shells (#44), anomaly thresholds edited live with a preview (part of #46), `APIError.Kind` in the SDKs (PR #220) |
| v1.8.1 | Security release: shell and YAML injection in agent install scripts and Kubernetes manifests, reported by Ugur Celik (PR #235) |
| v1.8.2 | Security release: agent control commands refused in user sessions, signed remote updates, machine admin state, agent certificates and SSO accounts bound to their subject, sessions refused when recording cannot start; reported by Ugur Celik, one issue found internally (PR #242) |
| v1.8.3 | Dependency and runtime refresh: latest compatible Go modules, console built with Vite 8.4.6, container images take Alpine package fixes (busybox CVE-2026-124747); no API or configuration changes |

## Open work

Open issues grouped by what they wait on. "Ready" means nothing else has to land first.

### Ready

| Issue | Size | Notes |
|-------|------|-------|
| #12 SAML login, #13 LDAP/AD sync | L | Independent of OIDC; need an IdP in the test lab |
| #20 Secrets vault: storage | L | Reuses the recording AES-256-GCM approach; unblocks #21–#28 |
| #42 OPA policy integration | L | Unblocks #46 and #56 |
| #58 Relationship graph explorer | L | Builds on `/access/explain` |
| #19 HA / DB replicas for the auth path | L | |
| #30 Cloud privilege broker (AWS/Azure/GCP) | L | Needs cloud test accounts |
| #34 Database gateway: connection proxying | L | Unblocks #35, #36 |
| #32 RDP/VNC recording + live watch, #33 clipboard/file-transfer control | M/S | Build on the RDP/VNC tunnel from v1.4.0 |

### Needs a design decision

- #63 Workflow automation rules: scope not defined yet.

### Blocked

| Issue | Waits on |
|-------|----------|
| #21 credential injection, #22 scoped retrieval, #23–#25 rotation, #26 rotation failures, #27 Vault backend, #28 secret audit log | #20 |
| #31 Cloud broker JIT workflow | #30 |
| #35 query policy, #36 SQL audit log | #34 |
| #46 Policy authoring UI: thresholds are editable in v1.8.0; policies wait on OPA | #42 |
| #56 Capability-based access request | #42 |

### Not tracked as issues

- [ ] Alerting
- [ ] Log shipping to Loki/ELK (logs are JSON slog today)
- [ ] Config validation improvements

## What Orion Belt Is

Orion Belt is a lightweight, self-hosted Privileged Access Management (PAM) system built in Go. It implements a bastion host pattern using *reverse SSH tunnels*, fine-grained access control (ReBAC), session recording, and an approval-based workflow for temporary access. The goal is secure, auditable access to infrastructure with no open inbound ports.

---

## Done

### v0.1 — Core System

#### Gateway Server

* **SSH Proxy (Port 2222)**
  - [x] Full SSH implementation using **golang.org/x/crypto/ssh**
  - [x] Public-key auth backed by PostgreSQL
  - [x] Concurrent multi-session handling
  - [x] Session routing to agents (exec/shell; OpenSSH `user+machine` form)
  - [x] Full session lifecycle support

* **REST API (Port 8080)**
  - [x] Endpoints for user/machine/permission management
  - [x] Access request endpoints
  - [x] Session listing and audit log retrieval
  - [x] Agent registration
  - [x] Built with Gin and produces structured JSON responses

* **Database Layer**
  - [x] PostgreSQL backend with well-defined schema
  - [x] Interface-based abstraction
  - [x] Connection pooling
  - [x] Transaction support

* **Session Recording**
  - [x] Captures all SSH I/O with timestamps
  - [x] Structured, replay-ready format
  - [x] Stored by session ID

#### Agent

- [x] Reverse SSH agent that dials the gateway
- [x] Auto-reconnect functionality
- [x] Machine registration/heartbeat
- [x] Agent key authentication

#### Client Tools

* **osh / ocp**
  - [x] Authenticates with the gateway
  - [x] Proxies to target machines / SCP via gateway

### Security & Access Control (v0.1)

- [x] SSH public key auth for users/agents
- [x] Relationship-Based Access Control (ReBAC)
- [x] Machine-specific grants, permission expiry, admin bypass
- [x] Temporary access request/approve/reject workflow
- [x] Audit logging via API

### v0.2 — API & Auth Foundations

- [x] REST API surface expansion
- [x] API key generation, hashing, validation, revoke/delete
- [x] Session-token auth for HTTP clients
- [x] `login/key` (SSH pubkey → API key) for CLI tools

### v0.3 — Client Workflows & Plugins

- [x] Dynamic `.so` plugin loader with lifecycle hooks *(superseded 2026-07-14, see "Compiled-in plugin platform" below)*
- [x] Slack notification plugin
- [x] Audit-logger plugin
- [x] Remote user specification (`user@machine`, `--user`, `remote_users`)
- [x] Client machine listing (`osh --list`)
- [x] Access request creation + polling from client
- [x] Admin CLI (`oadmin`) for approve/reject
- [x] Docker Compose local-dev stack

### v0.3.1 — Hardening

* **SSH Host Key Verification**
  - [x] Replace `InsecureIgnoreHostKey` in client (`osh`/`ocp`)
  - [x] Replace `InsecureIgnoreHostKey` in agent
  - [x] TOFU (Trust On First Use) via `strict_host_key_checking: ask`
  - [x] Strict mode (`yes`) and insecure opt-out (`no`)
  - [x] Known hosts file management (`auth.known_hosts`)

* **API Authentication & Authorization**
  - [x] JWT bearer tokens (`Authorization: Bearer`, `POST /api/v1/public/login/token`)
  - [x] API key generation, validation, and management (from v0.2)
  - [x] Database-backed API key validation
  - [x] Rate limiting per user/IP on protected routes
  - [x] Login requires SSH public key verification (no passwordless username login)

* **Notifications & Integrations**
  - [x] Slack Incoming Webhook plugin
  - [x] SMTP email notification plugin
  - [x] Generic webhook notification plugin
  - [x] Access-request / access-granted hooks fired from API
  - [x] Post-auth hook fired after successful SSH auth
  - [x] Template system for notification content (v1.2.0, #67)
  - [x] User notification preferences management (per-user channel/event
        choices bounded by an admin policy; admin-mandated events cannot be
        switched off — `GET/PUT /admin/notifications/policy`)

* **Agent Command Interface**
  - [x] Agent control commands: `orion:ping`, `orion:health`, `orion:status`, `orion:info`
  - [x] Admin API: `GET /api/v1/admin/agents/connected`, `POST /api/v1/admin/agents/:machine_id/command`, `POST /api/v1/admin/agents/install-script`
  - [x] Richer remote management: reload, drain, update ([AGENT_MANAGEMENT.md](AGENT_MANAGEMENT.md), #71)

* **Observability**
  - [x] Prometheus-format metrics at `GET /metrics`
  - [x] OpenTelemetry tracing (OTLP export, W3C context across the agent hop)
  - [ ] Alerting system

---

### v0.4 — MFA, Admin UI, OpenFGA, Recording Hardening

* **MFA (TOTP)**
  - [x] TOTP enrollment (`POST /mfa/enroll`, `/mfa/confirm`)
  - [x] Backup codes (hashed, single-use)
  - [x] Disable with MFA proof
  - [x] Enforcement on API login paths (`totp_code`)
  - [x] `auth.mfa_required` blocks SSH until enrolled
  - [x] WebAuthn / hardware keys (YubiKey FIDO2)
  - [x] FIDO SSH public keys (`sk-ssh-ed25519@openssh.com`, etc.)
  - [x] OpenSSH agentless clients (`user+machine@gateway`)
  - [x] High-fidelity web console with roles, web terminal, file browser
  - [x] Certificate lifecycle / SSH CA (`docs/SSH_CA.md`)

* **OpenFGA**
  - [x] Optional OpenFGA HTTP client (`auth.openfga`)
  - [x] Check on permission paths with ReBAC fallback
  - [x] Write/delete tuples on grant/revoke
  - [x] Example model in `docs/openfga-model.fga`

* **Recording encryption & retention**
  - [x] AES-256-GCM at-rest encryption (`recording.encryption_key`)
  - [x] Decrypt on playback API
  - [x] Retention enforcement loop (`recording.retention_days`)
  - [x] Compression (#69)

---

### Compiled-in plugin platform, ChatOps approvals & console theming (2026-07-14)

* **Plugin platform**
  - [x] Plugins compiled directly into the server binary, replacing dynamic `.so` loading — sidesteps Go plugin buildmode's CGO/same-toolchain/same-arch/same-libc constraints; server binary is static again
  - [x] Plugin enable/configure state moved to the database (`plugin_settings` table), editable at runtime with no restart and no YAML
  - [x] New admin API (`GET`/`PUT`/`POST /api/v1/admin/plugins...`) plus a Plugins settings page in the web console
  - [x] Each plugin declares a `ConfigSchema()` so the UI renders real form fields (text/bool/int/nested groups); secret fields are partially revealed (e.g. `xoxb****9f2c`) and reconciled back to the stored secret on save instead of requiring full re-entry
  - [x] `audit-logger` ships enabled and auto-configured by default; WebAuthn/FIDO2 enabled by default across Docker, qemu lab, and lab compose
  - [x] Build pipeline (`make build-server`, qemu lab scripts, GoReleaser) always rebuilds the embedded web console before producing a server binary, so a release cannot ship a stale committed UI snapshot

* **ChatOps**
  - [x] New `chatops-access-request` plugin posts access requests to Slack, Discord, Microsoft Teams, and Rocket.Chat
  - [x] Slack/Discord get native, signature-verified interactive Approve/Deny buttons; Teams/Rocket.Chat use signed magic links (documented limitation — no bot registration required)
  - [x] Calls back into Orion Belt's own approve/reject API

* **Console**
  - [x] Dark and light themes, switchable from a toggle on the login page and app shell; defaults to light, remembers an explicit choice
  - [x] Nav icons rewritten as inline SVG (currentColor + active-item glow) instead of static PNGs, so they follow either theme automatically

* **Docs**
  - [x] `docs/PLUGIN_DEVELOPMENT.md` rewritten for the compiled-in plugin model
  - [x] `docs/SRS-UI.md` palette/typography notes updated for dark/light theming

---

## Post-v0.4 follow-ups

- [ ] HashiCorp Vault integration (#20, #27)
- [x] Structured logs (JSON slog); shipping to Loki/ELK still open
- [x] OpenTelemetry tracing
- [x] Notification templates / user preferences
- [x] Recording compression
- [x] Richer permission editor in UI (#70)
- [x] Machine CRUD in UI
- [x] Session recording playback + audit trail + user management in `/ui`
- [x] Web terminal sessions recorded with `source=web`
- [x] Timed cast (`.cast`) recordings + xterm playback; UI **Add agent** install scripts
- [x] Build version on binaries, `/health`, `/api/v1/version`, and UI
- [x] GPG signing for release checksums + APT/RPM repos (`make packaging-key`, `make repos`)

### v0.5 — Packaging and release

- [x] Go 1.26.6 + dependency bump; `govulncheck` 0-CVE gate (`make cve`, CI)
- [x] Native packages: deb / rpm / apk via GoReleaser + nFPM (`make packages`)
- [x] Multi-distro lab: Docker Compose + QEMU cloud images (Ubuntu, Alpine, openSUSE, Debian, Rocky)
- [x] QEMU lab clean/start pipeline + formal E2E QA plan (`docs/E2E_TEST_PLAN.md`)

## Roadmap — Later Phases

### v1.0.0 — call it stable (shipped)

Notes: [V1_RELEASE_CRITERIA.md](V1_RELEASE_CRITERIA.md), [API_STABILITY.md](API_STABILITY.md), [RELEASE_SMOKE.md](RELEASE_SMOKE.md) (`make release-smoke`).

### After 1.0 — identity and bigger features

- [x] OIDC console sign-in (Okta / Entra / Keycloak / Google / …) ([SETUP.md](SETUP.md#single-sign-on-oidc), #11)
- [x] Map IdP groups to roles/grants ([SETUP.md](SETUP.md#mapping-groups-to-roles-and-grants), #15)
- [x] Local break-glass admin (#17)
- [ ] HA / DB replicas
- [x] JIT access (TTL, `access_type`, reject notify, stale expiry)
- [x] Risk-based policies ([RISK.md](RISK.md), #40, #41)
- [x] RBAC next to ReBAC: access roles ([ACCESS_ROLES.md](ACCESS_ROLES.md), #43)
- [x] Live session watch
- [x] Command filtering for exec requests ([COMMAND_RULES.md](COMMAND_RULES.md), #44)
- [ ] SAML / LDAP
- [x] SIEM hooks ([PLUGIN_DEVELOPMENT.md](PLUGIN_DEVELOPMENT.md#siem-forwarding), #51)
- [x] Ticketing hooks: ticket policy and Jira ([PLUGIN_DEVELOPMENT.md](PLUGIN_DEVELOPMENT.md#change-tickets-and-jira), #52); ServiceNow not yet

### After 1.0 — compliance-ish

- [x] Compliance reporting packs ([COMPLIANCE_REPORTS.md](COMPLIANCE_REPORTS.md), #47–#49)
- [ ] Declarative policy engine (OPA, #42)
- [ ] Extra network segmentation proxies
- [x] Usage analytics (dashboard: access volume, approval latency, top targets)
- [x] Anomaly / security analytics (flag, don't block; #45)

### After 1.0 — other protocols / platform

- [x] RDP / VNC ([RDP_VNC.md](RDP_VNC.md)) and Kubernetes ([KUBERNETES.md](KUBERNETES.md))
- [ ] DB proxies (#34–#36)
- [x] Go SDK ([GO_SDK.md](GO_SDK.md))
- [x] Python and TypeScript SDKs ([MULTI_LANGUAGE_SDK.md](MULTI_LANGUAGE_SDK.md), #61, #62)
- [ ] Workflow automation
- [ ] AI/ML access analytics (maybe)
- [x] CLI coverage for new endpoints (#64)

---

## Technical Debt & Improvements

**Code Quality**

- [x] Hit ~80% unit test coverage (above 86%, #72)
- [x] Integration test suites (#73)
- [x] End-to-end CVE gate (`e2e/cve`, `scripts/cve-check.sh`)
- [x] Multi-distro e2e lab (compose + QEMU) + [E2E test plan](E2E_TEST_PLAN.md)
- [x] Performance benchmarks (`pkg/server/bench_test.go`, nightly gate) — [BENCHMARKS.md](BENCHMARKS.md)
- [ ] Architecture Decision Records (ADRs)

**Refactoring**

- [x] Error handling standardization ([ERROR_HANDLING.md](ERROR_HANDLING.md), #66)
- [x] Logging standardization (JSON slog)
- [ ] Config validation improvements
- [x] Complete remaining machine CRUD admin stubs
- [x] Session recording playback + audit trail + user management in `/ui`
- [x] Timed cast recordings + **Add agent** OS install scripts (`POST /admin/agents/install-script`)

**Documentation**

- [x] OpenAPI/Swagger specification (`docs/openapi/openapi.yaml`, `GET /api/v1/openapi.yaml`)
- [x] Web console SRS (`docs/SRS-UI.md`)
- [x] Deployment hardening guides (`docs/DEPLOYMENT_HARDENING.md`)
- [x] Plugin development guides
- [x] Contributing guidelines
- [x] Architecture documentation

---

## Version Milestones

* **v0.1:** Core SSH proxy, session recording, ReBAC
* **v0.2:** REST API, API keys / session auth
* **v0.3:** Plugins (dynamic), remote users, client access workflow, `oadmin`
* **v0.3.1:** Host key verification (TOFU), JWT, rate limits, email/webhook plugins, agent control commands, Prometheus metrics
* **v0.4:** MFA (TOTP + WebAuthn/FIDO), OpenSSH agentless clients (`user+machine@gateway`), role-aware `/ui` (terminal + files), optional OpenFGA, recording encryption + retention
* **v0.5:** Native packages (deb/rpm/apk) + GPG-signed repos, 0-CVE CI gate, multi-distro QEMU/Compose lab, React web console rebuild, web terminal session recording, setup wizard, OpenAPI + binary versioning, agent install-script UX
* **v0.6:** Docker Compose quickstart (server/agent), Commons Clause license (replaced by AGPL-3.0-only after v1.4.0), security hardening (file-browser command injection fix, remote-user exec impersonation, plugin hook timeouts, session cleanup)
* **v0.7:** Compiled-in plugin platform (replaced `.so` loading) with DB-backed live config + admin UI, `chatops-access-request` (Slack/Discord/Teams/Rocket.Chat), dark/light console theming, inline SVG nav
* **v0.8:** SSH Certificate Authority (user/host certs, agent Host-cert identity, renewal, revoke), challenge-response pubkey API login, browser bootstrap codes, in-app notification bell, password+TOTP login — see `docs/SSH_CA.md`
* **v0.9:** Richer permissions UI, recording compression, live session watch, notification prefs, JIT polish, ops docs (folded into the v1.0 cut)
* **v1.0:** Stable SSH PAM — `/api/v1` compatibility promise, ops docs, release smoke; see [V1_RELEASE_CRITERIA.md](V1_RELEASE_CRITERIA.md)
* **v1.1:** OpenTelemetry tracing, per-user notification preferences, report export, usage analytics dashboard, Go SDK, benchmark suite
* **v1.2:** Notification templates, installer
* **v1.3:** Capability catalog, CLI coverage for new endpoints, security hardening, packages for every Linux distro and clients for every OS (pkgs.orion-belt.dev)
* **v1.4:** Compliance reports, explain-access, risk policy, anomaly flags, recording compression, break-glass admin, RDP/VNC and JIT Kubernetes access
* **v1.5:** Python and TypeScript SDKs, agent remote management, permission editor, standardised API errors, AGPL-3.0-only, SLSA provenance
* **v1.6:** Add agent for Kubernetes clusters and remote desktops, notification settings, readable PDF reports
* **v1.7:** OIDC console sign-in, SIEM forwarding, change tickets with Jira, capability definitions
* **v1.8:** SSO provisioning, group mappings and group poll, access roles, command rules, live anomaly thresholds
* **Later:** SAML/LDAP, secrets vault, database gateway, HA, OPA — see [Open work](#open-work)

---

## Contribution

Helpful directions right now:

- SAML login and LDAP/AD sync (#12, #13)
- Secrets vault (#20)
- ServiceNow ticketing on top of the ticket policy (#52 shipped Jira)
- Relationship graph explorer (#58)

---

## Notes

Tags and merged PRs are the history. **v1.0.0** is the first release we call stable SSH PAM (API notes + ops docs + smoke). Open GitHub issues (FR-x.y) are the source of truth for planned work; this file summarises them.

**Last updated:** 2027-01-01  
**Maintainer:** Mohamed Zrouga ([@zrougamed](https://github.com/zrougamed))
