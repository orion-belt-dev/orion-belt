# First-run setup

This guide takes a new server from package installation to a first recorded
session. It assumes you installed the `orion-belt` package or ran
[`scripts/install-server.sh`](../scripts/install-server.sh). That script
checks every package and archive against the release's signed
`checksums.txt` before installing it, as the agent install script does (see
[Install script](#install-script-recommended)); `--allow-unsigned-build`
accepts a local snapshot build on `--package-base`.

## 1. Configure the server

```bash
sudoedit /etc/orion-belt/server.yaml
```

Set at least these values:

| Setting | Value |
|---|---|
| `server.public_url` | The origin browsers and API clients use, such as `https://orion.example.com`. This is not the bind address. Agents connect to this URL's host on port 2222 unless `public_ssh_host` or `public_ssh_port` say otherwise. |
| `database.connection_string` | PostgreSQL connection string. |
| `auth.jwt_secret` | Generated on package install (and by `orion-belt-server setup`) when the file still has the example value. Set your own with `openssl rand -hex 32`; the server refuses the example value or anything under 32 bytes. |

The install script and `orion-belt-server setup` both ask for the public URL
and write it for you.

These settings are enough to start the server, but every optional security
control is still at its default. Compare your file with
[`config/server.example.yaml`](../config/server.example.yaml), which documents
each option. The ones to review before going live:

| Setting | Purpose |
|---|---|
| `server.trusted_proxies` | Reverse proxies allowed to report the client address. Required behind a proxy; see [REVERSE_PROXY.md](REVERSE_PROXY.md). |
| `auth.webauthn.*` | Hardware-key (FIDO2) login; see [WebAuthn](#webauthn-fido2). When `rp_id` and `origins` are empty they are derived from `server.public_url`, and `orion-belt-server setup` moves them along when it changes the public URL (values you set to something else are kept). |
| `auth.mfa_required` | Require a TOTP code after SSH-key login from `osh`, `ocp` and `oadmin`. Off by default, so device login (`osh login`) uses the key alone. Password login always requires TOTP. |
| `auth.rate_limit_per_minute` | Request limit per user or IP address on authenticated API routes. Default 600. Sign-in and registration endpoints have a separate, fixed limit of 30 requests per minute per IP address. |
| `auth.openfga.*` | Use an external OpenFGA server for authorization instead of the built-in permission tables. |
| `ssh_ca.enabled`, `ssh_ca.master_key` | Built-in SSH certificate authority for user and host certificates; see [SSH_CA.md](SSH_CA.md). `master_key` encrypts the CA keys at rest and is required when the CA is enabled. |
| `ssh_ca.host_principals` | Hostnames and addresses clients use to reach the gateway, embedded in its host certificate. Usually the host from `public_url`. |
| `recording.encryption_key` | AES-256-GCM key for recordings at rest. Leave it empty only if plaintext recordings are acceptable. |
| `recording.compression` | `gzip` (default) or `none`. |
| `recording.retention_days` | How long recordings are kept before they are deleted. |

See also [DEPLOYMENT_HARDENING.md](DEPLOYMENT_HARDENING.md) and
[OBSERVABILITY.md](OBSERVABILITY.md).

### WebAuthn (FIDO2)

Security keys are registered in the console under **Security > WebAuthn**
while signed in. Login accepts only keys that are already registered.

Configure `auth.webauthn` in `server.yaml` and restart the gateway:

```yaml
server:
  public_url: "https://orion.example.com"
auth:
  webauthn:
    enabled: true
    rp_display_name: "Orion Belt"
    rp_id: "orion.example.com"   # hostname only, without a port; must match public_url
    origins:
      - "https://orion.example.com"
```

- `rp_id` must be the hostname the browser shows.
- Every origin the console is served from must be listed under `origins`.
- After restarting, register a key under **Security > WebAuthn**, then choose
  **Security key** on the login page.

### Single sign-on (OIDC)

The console can sign people in through an OpenID Connect provider such as
Okta, Microsoft Entra ID, Keycloak or Google. The login page then shows a
**Sign in with …** button. The gateway uses the authorization code flow with
PKCE and a nonce, and verifies the ID token's signature, issuer, audience and
expiry.

A provider login is matched to the Orion Belt user whose username equals the
configured claim. By default nobody gets an account from the provider alone:
create users first (`oadmin users create`) with the usernames the provider
asserts, or turn on provisioning (below). CLIs keep signing in with SSH keys.

Register a web application (confidential client) with the provider, with this
redirect URI:

```text
https://orion.example.com/api/v1/public/auth/oidc/callback
```

Then configure `auth.oidc` in `server.yaml` and restart the gateway:

```yaml
auth:
  oidc:
    enabled: true
    issuer: "https://example.okta.com/oauth2/default"
    client_id: "0oa1b2c3d4"
    client_secret: "…"                  # keep server.yaml readable by the service user only
    redirect_url: "https://orion.example.com/api/v1/public/auth/oidc/callback"
    display_name: "Okta"                # button label; default "SSO"
    username_claim: "preferred_username" # default; "email" also requires email_verified
    # scopes: [profile, email]          # default; openid is always requested
    # require_amr: [mfa, hwk, otp]      # refuse logins without a second factor at the provider
```

| Provider | `issuer` |
|----------|----------|
| Okta | `https://<org>.okta.com/oauth2/default` |
| Microsoft Entra ID | `https://login.microsoftonline.com/<tenant-id>/v2.0` |
| Keycloak | `https://<host>/realms/<realm>` |
| Google | `https://accounts.google.com` |

- `issuer` and `redirect_url` must be `https` (plain `http` is accepted only
  for `localhost`). `redirect_url` must end in
  `/api/v1/public/auth/oidc/callback`. With a bad setting, the gateway logs why
  and starts without single sign-on.
- The provider is contacted on the first sign-in, not at startup, so a
  provider outage does not stop the gateway.
- Single sign-on does not ask for the local authenticator code. Enforce a
  second factor at the provider, and set `require_amr` if the provider reports
  it in the `amr` claim.
- With single sign-on on, a user without a local password is not asked to set
  one.
- Each sign-in is audited as `auth.login.oidc`, with the provider's issuer and
  subject. A verified identity with no matching user, a missing claim or a
  missing second factor is audited as `auth.login.oidc.denied`.
- A user's first single sign-on links the account to the provider's subject
  (audited as `user.sso.link`). After that the subject decides who signs in:
  renaming someone at the provider does not change their Orion Belt account,
  and a different subject with the same username is refused with reason
  `identity_mismatch`. If a person's provider account was replaced, unlink
  them with `orion-belt-server user unlink-sso <username>`; `--all` unlinks
  everyone, for a provider that issued new subjects.
- A sign-in has to finish on the gateway it started on (its state is kept in
  memory for ten minutes).

#### Creating users on first sign-in

With `provision.enabled`, a first sign-in from someone with no account creates
one with the `user` role, no password and no SSH key:

```yaml
auth:
  oidc:
    # …
    scopes: [profile, email, groups]   # most providers send groups only when asked
    groups_claim: "groups"             # default
    provision:
      enabled: true
      allowed_domains: [example.com]   # verified email claim in one of these
      allowed_groups: [orion-users]    # member of at least one of these
      denied_groups: [suspended]       # refused whatever the allow lists say
```

- Every allow list that is set must match, and no denied group may. At least
  one allow list is required; the gateway refuses to enable provisioning
  without one.
- `allowed_domains` needs the provider to assert `email_verified`.
- A username containing `+`, `%` or whitespace is refused: the gateway reads
  `alice+web-01` as user `alice` on machine `web-01`, so such an account could
  not sign in over SSH. Email-style usernames such as `alice@example.com` work
  (`ssh -p 2222 alice@example.com@gateway-host`).
- Each account created is audited as `user.provision`; a refused sign-in as
  `auth.login.oidc.denied` with a `provision_*` reason.
- The new user signs in to the console and enrolls an SSH key under
  **Security > SSH keys**. Enrolled keys work for `osh login`, the gateway and
  SSH certificates as they do for any other account.

#### Mapping groups to roles and grants

A group mapping gives members of a provider group a role, a machine grant,
an [access role](ACCESS_ROLES.md), or several of these. Manage mappings under
**Users > Single sign-on groups** or with `oadmin idp-mappings`:

```bash
oadmin idp-mappings create --group prod-dba --role operator
oadmin idp-mappings create --group prod-dba --tag env=prod --access ssh --remote-user postgres
oadmin idp-mappings create --group dba --access-role <role-id>
oadmin idp-mappings list
```

- Mappings are applied at every sign-in through the provider, for new and
  existing accounts alike. A grant selected by tag covers machines tagged
  later, from the next sign-in.
- When a sign-in stops listing a group, the grants that only that group
  justified are revoked. Grants shared by two mappings stay while one of them
  still matches.
- A mapping raises a role (the highest matching role wins). It lowers a role
  only if an earlier sign-in gave it and no admin has changed it since.
- Grants and roles an admin set by hand are never changed or taken over.
- Creating, editing or deleting a mapping applies at once to every user who
  has signed in through the provider, using the groups from their last
  sign-in. Deleting a mapping removes the access it gave before the mapping
  itself.
- Only admins can change mappings, since a mapping can give the admin role.
  Operators can list them.
- Each change is audited: `idp.mapping.create|update|delete` for the mapping,
  and `idp.grant.add`, `idp.grant.update`, `idp.grant.revoke`,
  `idp.role.change`, `idp.access_role.add` and `idp.access_role.remove` for
  what it did to each user, with the trigger and the groups.
- Without polling, removals are seen at the next sign-in or mapping change,
  so someone removed from a group keeps the mapped access until one of those
  happens. Turn on polling (below) to read groups between sign-ins, or remove
  the user in Orion Belt for an immediate cut-off.
- If a sign-in's group sync fails (for example the database is unreachable),
  the sign-in is refused rather than letting someone in with access the
  provider may have withdrawn.

#### Reading groups between sign-ins

With `poll_interval` set, the server reads each user's groups from the
provider on that interval and applies the mappings as a sign-in would:

```yaml
auth:
  oidc:
    # …
    poll_interval: 15m                  # at least 1m
    refresh_token_key: "…"              # 32-byte key or a passphrase; keep it with the other secrets
```

- The offline_access scope is requested, and the refresh token from each
  sign-in is stored encrypted with `refresh_token_key`. Users who signed in
  before polling was turned on are polled from their next sign-in. If the
  provider issues no refresh token, the server logs a warning and that user
  is read only at sign-in.
- Each round refreshes the token and reads the groups claim from the new ID
  token, or from the userinfo endpoint when the provider sends no ID token.
  A provider that rotates refresh tokens is supported. If the response
  carries no groups claim at all, nothing is changed for that user.
- If the provider refuses the refresh token (`invalid_grant`, for example
  after the account is disabled or its sessions revoked), the user loses
  every role, grant and access role the mappings gave, as if they had signed
  in with no groups, and the token is deleted. Signing in again restores
  whatever the groups then justify. The same happens if the token's subject
  has changed, or if the stored token cannot be decrypted because
  `refresh_token_key` changed.
- If the provider cannot be reached, nothing is changed and the round is
  tried again at the next interval.
- With several server replicas, one runs each round. Changes are audited
  like sign-in changes, with the trigger `idp.poll`. A revoke is also
  audited as `idp.poll.revoked` with its reason.

### Start the service

```bash
sudo systemctl enable --now orion-belt-server
# Alpine (OpenRC):
#   sudo rc-update add orion-belt-server default
#   sudo rc-service orion-belt-server start
```

The console is at `<public_url>/ui`. Plain `http://<host>:8080/ui` is only
suitable for local labs; in production, terminate TLS in a reverse proxy as
described in [REVERSE_PROXY.md](REVERSE_PROXY.md).

To confirm the running build, check the console footer or run:

```bash
curl -s http://localhost:8080/api/v1/version
curl -s http://localhost:8080/api/v1/gateway-info   # advertised public URL and SSH host
orion-belt-server --version
```

The OpenAPI specification is served at `/api/v1/openapi.yaml`; see
[API/README.md](API/README.md).

## 2. Run the setup wizard

```bash
sudo -u orionbelt orion-belt-server -c /etc/orion-belt/server.yaml setup
```

The wizard sets `public_url` if it is missing, creates the first admin
account if none exists, and prints next steps for agents and users.

To run it without prompts:

```bash
export ORION_SETUP_PUBLIC_URL=https://orion.example.com
export ORION_SETUP_ADMIN_NAME=admin
export ORION_SETUP_ADMIN_EMAIL=admin@example.com
export ORION_SETUP_ADMIN_KEY_FILE=/path/to/admin.pub   # a YubiKey sk-*.pub also works
orion-belt-server -c /etc/orion-belt/server.yaml setup
```

### Creating the first admin over the API

On a new install with no accounts, `POST /api/v1/public/register/client` with
`"is_admin": true` creates the first admin without authentication. The check
and the insert happen in one transaction, so two simultaneous requests cannot
both succeed. Once any account exists, the endpoint requires an admin or
operator credential. Prefer the setup wizard, which does not expose this
window on the network.

## 3. Add agents

### Install script (recommended)

1. Sign in as an admin or operator.
2. Open **Add agent**.
3. Choose the target OS: Debian or Ubuntu, RHEL or Rocky, openSUSE, Alpine, or
   generic Linux.
4. Enter the agent name, the gateway host (SSH port 2222), and the package base
   URL. The console defaults to the public mirror at
   [`https://pkgs.orion-belt.dev`](https://pkgs.orion-belt.dev)
   and reads the package version from that mirror's `VERSION` file. A mirror
   of a release's files works too (`make serve-packages` serves `dist/` on
   `http://127.0.0.1:8765`), as long as the files are that release's: see
   below.
5. Select **Generate install script**. The server registers the agent and
   returns a shell script that contains the agent's private key, downloads the
   package, writes `/etc/orion-belt/agent.yaml` and starts the service. Treat
   the script as a secret.
6. Run the script as root on the target host.

The API equivalent is `POST /api/v1/admin/agents/install-script`.

The script installs nothing it cannot verify. It carries the release signing
key (`packaging/keys/orion-belt.asc`, fingerprint pinned), fetches the
release's `checksums.txt` and `checksums.txt.sig` from the package base URL or
else the GitHub release, and checks each download against them before
installing it. It installs `gnupg` first if the host lacks it. A file that does
not match is skipped for the next source; if none matches, the script stops.
Local snapshot builds are not signed with the release key. To install one
from a `dist/` mirror, tick **Allow an unsigned local build** (API:
`"allow_unsigned_build": true`; `oadmin agents install-script
--allow-unsigned-build`). The script then still prefers signed checksums, falls
back to the mirror's unsigned `checksums.txt` (which catches a corrupt
download, not a swapped one), and installs unchecked only when the mirror has
none, warning at each step. The `agent.install_script` audit entry records
`allow_unsigned_build`, the package base URL and the version.

### Manual installation

On each target host:

1. Install `orion-belt-agent`; see [PACKAGING.md](PACKAGING.md) for apt, dnf,
   apk and Arch.
2. Edit `/etc/orion-belt/agent.yaml` and set the gateway host and port 2222.
3. Generate a key with `ssh-keygen -t ed25519 -f /etc/orion-belt/agent_key -N ""`
   and register its public half, either with
   `orion-belt-server agent register` on the gateway or with
   `POST /api/v1/public/register/agent` using an admin or operator API key or
   session.
   - With the SSH CA enabled, registration returns a host certificate. Save it
     as `/etc/orion-belt/agent_key-cert.pub` and set
     `auth.host_ca_public_key` from `oadmin ca export`; see
     [SSH_CA.md](SSH_CA.md).
   - Without the CA, registration creates a service account for the agent
     (the legacy path).
4. Run `systemctl enable --now orion-belt-agent`.

Connected agents appear under **Agents**.

## 4. Users and grants

There is no self-service signup. An admin or operator creates each account,
either in the console under **Users** or from the command line. Operators can
create operator, auditor and user accounts; only admins can create or modify
admins.

Access to a machine is granted per remote account through `remote_users`, for
example `root`:

```bash
orion-belt-server user create --name alice --email alice@example.com --key "$(cat alice.pub)"
orion-belt-server permission grant --user alice --machine web-01 --type both --remote-users root
```

## 5. Connect

Every session through the gateway is recorded. With OpenSSH:

```bash
ssh -i alice.pem -p 2222 alice+web-01@gateway-host
```

The console's **Terminal** also creates recorded sessions.

Connecting to an agent host directly, without the gateway, bypasses Orion Belt
and is not recorded. Point users at the gateway and restrict direct SSH access
to the targets.

## Break-glass admin access

Keep one local admin account that does not depend on anything outside the
gateway: no identity provider, no other admin, and no working console
session. This is the recommended recovery path when sign-in through the
usual route fails.

1. Create it once, with a key kept offline (a hardware key or a sealed file):

   ```bash
   orion-belt-server user create --name breakglass --email security@example.com \
     --key "$(cat breakglass.pub)" --admin
   ```

2. To use it, sign in like any admin. `osh login` signs the server's
   challenge with the key and opens the console. `ssh -i breakglass.pem -p 2222
   breakglass+web-01@gateway-host` reaches a machine.

3. If even that key is lost, someone with shell access to the server host can
   create a fresh admin with the same `orion-belt-server user create ... --admin`
   command. It reads the server's configuration and writes to the database
   directly.

Nothing about this path is silent. Its sign-ins are the same `auth.login`
audit events as any other admin's. Every `orion-belt-server` command that
changes state records an audit entry marked `via: server-cli`, with the host
and the operating-system account that ran it. That covers `user create`,
`user delete`, `permission grant`, `agent register`, `agent delete` and the
setup wizard's admin. Review the audit log for these entries after any
recovery, and rotate the break-glass key once it has been used.

## In the console

Admins and operators see **Setup guide** and **Add agent** in the navigation,
and a dashboard banner until the first agent connects.

Admins, operators and auditors also see an **Access analytics** card on the
dashboard with access volume, approval latency and most-used targets over a
selectable window.

Web terminal sessions are recorded as `.cast` files with `source=web` and can
be replayed under **Sessions**. The full UI requirements are in
[SRS-UI.md](SRS-UI.md).
