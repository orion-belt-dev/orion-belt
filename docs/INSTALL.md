# Install Orion Belt

Signed packages live at [pkgs.orion-belt.dev](https://pkgs.orion-belt.dev).
This page has the steps for each system: the gateway, the agent on each
target, and the client tools. For a lab on one machine, the Docker
quickstart in [Try in 10 minutes](TRY_IN_10_MINUTES.md) is faster.

## Gateway

Add the signed repo with the system package manager, install `orion-belt`, then configure and start. You need PostgreSQL reachable (or install it yourself). Set at least `database.connection_string` and `server.public_url` in `/etc/orion-belt/server.yaml`; the install generates `auth.jwt_secret`.

<details>
<summary><b>Debian / Ubuntu</b> (apt)</summary>

```bash
curl -fsSLo /usr/share/keyrings/orion-belt.gpg https://pkgs.orion-belt.dev/orion-belt.gpg
echo 'deb [signed-by=/usr/share/keyrings/orion-belt.gpg] https://pkgs.orion-belt.dev stable main' \
  | sudo tee /etc/apt/sources.list.d/orion-belt.list
sudo apt update
sudo apt install orion-belt

sudoedit /etc/orion-belt/server.yaml
# database.connection_string, server.public_url (auth.jwt_secret is generated)
# (optional) server.public_ssh_host / public_ssh_port if agents dial a different host:port

sudo systemctl enable --now orion-belt-server
sudo -u orionbelt orion-belt-server -c /etc/orion-belt/server.yaml setup
```

</details>

<details>
<summary><b>RHEL / Rocky / AlmaLinux / CentOS</b> (dnf)</summary>

```bash
sudo curl -fsSLo /etc/yum.repos.d/orion-belt.repo https://pkgs.orion-belt.dev/orion-belt.repo
sudo dnf install orion-belt

sudoedit /etc/orion-belt/server.yaml
sudo systemctl enable --now orion-belt-server
sudo -u orionbelt orion-belt-server -c /etc/orion-belt/server.yaml setup
```

</details>

<details>
<summary><b>Fedora</b> (dnf)</summary>

```bash
sudo curl -fsSLo /etc/yum.repos.d/orion-belt.repo https://pkgs.orion-belt.dev/orion-belt.repo
sudo dnf install orion-belt

sudoedit /etc/orion-belt/server.yaml
sudo systemctl enable --now orion-belt-server
sudo -u orionbelt orion-belt-server -c /etc/orion-belt/server.yaml setup
```

</details>

<details>
<summary><b>Fedora Atomic: Silverblue, Kinoite, CoreOS</b> (rpm-ostree)</summary>

```bash
sudo curl -fsSLo /etc/yum.repos.d/orion-belt.repo https://pkgs.orion-belt.dev/orion-belt.repo
sudo rpm-ostree install orion-belt
sudo systemctl reboot

sudoedit /etc/orion-belt/server.yaml
sudo systemctl enable --now orion-belt-server
sudo -u orionbelt orion-belt-server -c /etc/orion-belt/server.yaml setup
```

The server creates its SSH host key on first start.

</details>

<details>
<summary><b>openSUSE</b> (zypper)</summary>

```bash
sudo zypper addrepo https://pkgs.orion-belt.dev/orion-belt.repo
sudo zypper install orion-belt

sudoedit /etc/orion-belt/server.yaml
sudo systemctl enable --now orion-belt-server
sudo -u orionbelt orion-belt-server -c /etc/orion-belt/server.yaml setup
```

</details>

<details>
<summary><b>Alpine</b> (apk, OpenRC)</summary>

```bash
sudo wget -O /etc/apk/keys/orion-belt.rsa.pub https://pkgs.orion-belt.dev/apk/orion-belt.rsa.pub
echo 'https://pkgs.orion-belt.dev/apk' | sudo tee -a /etc/apk/repositories
sudo apk update
sudo apk add orion-belt

sudoedit /etc/orion-belt/server.yaml
sudo rc-update add orion-belt-server default
sudo rc-service orion-belt-server start
sudo -u orionbelt orion-belt-server -c /etc/orion-belt/server.yaml setup
```

If the apk repository index is not signed, `install.sh` installs from checksum-verified release files instead.

</details>

<details>
<summary><b>Arch Linux</b> (pacman)</summary>

```bash
curl -fsSL https://pkgs.orion-belt.dev/orion-belt.asc | sudo pacman-key --add -
sudo pacman-key --lsign-key F1E47F7B036D5202262E174F613B2217A8958DA9
# add [orion-belt] with Server = https://pkgs.orion-belt.dev/archlinux/$arch to pacman.conf
sudo pacman -Sy orion-belt

sudoedit /etc/orion-belt/server.yaml
sudo systemctl enable --now orion-belt-server
sudo -u orionbelt orion-belt-server -c /etc/orion-belt/server.yaml setup
```

</details>

Console: `<public_url>/ui`. Confirm: `curl -s http://127.0.0.1:8080/api/v1/version`. More: [SETUP.md](SETUP.md), [PACKAGING.md](PACKAGING.md).

## Agent: enroll target hosts

Agents dial **out** to the gateway on SSH port **2222** (no inbound hole on the target).

**Recommended:** sign in as admin/operator → **Add agent** → pick OS → package base `https://pkgs.orion-belt.dev` → **Generate install script** → run as root on the target. The script installs the package, writes config + key, and starts the service. Treat it as a secret.

**Manual** — add the same pkgs.orion-belt.dev repo as for the gateway (see above), then install and configure:

<details>
<summary><b>Debian / Ubuntu</b></summary>

```bash
# repo already added (orion-belt.list) — otherwise use the Gateway block above
sudo apt update
sudo apt install orion-belt-agent

sudoedit /etc/orion-belt/agent.yaml
# server.host: orion.example.com
# server.port: 2222
# agent.name: web-01
# auth.key_file: /etc/orion-belt/agent_key

sudo ssh-keygen -t ed25519 -f /etc/orion-belt/agent_key -N ""
# Register agent_key.pub with the gateway (UI, oadmin, or POST /api/v1/public/register/agent)

sudo systemctl enable --now orion-belt-agent
```

</details>

<details>
<summary><b>RHEL / Rocky / AlmaLinux / CentOS</b></summary>

```bash
sudo curl -fsSLo /etc/yum.repos.d/orion-belt.repo https://pkgs.orion-belt.dev/orion-belt.repo
sudo dnf install orion-belt-agent

sudoedit /etc/orion-belt/agent.yaml
# server.host / port 2222 / agent.name / auth.key_file as above

sudo ssh-keygen -t ed25519 -f /etc/orion-belt/agent_key -N ""
# Register agent_key.pub with the gateway

sudo systemctl enable --now orion-belt-agent
```

</details>

<details>
<summary><b>Fedora</b></summary>

```bash
sudo curl -fsSLo /etc/yum.repos.d/orion-belt.repo https://pkgs.orion-belt.dev/orion-belt.repo
sudo dnf install orion-belt-agent

sudoedit /etc/orion-belt/agent.yaml
sudo ssh-keygen -t ed25519 -f /etc/orion-belt/agent_key -N ""
# Register agent_key.pub with the gateway

sudo systemctl enable --now orion-belt-agent
```

</details>

<details>
<summary><b>openSUSE</b></summary>

```bash
sudo zypper addrepo https://pkgs.orion-belt.dev/orion-belt.repo
sudo zypper install orion-belt-agent

sudoedit /etc/orion-belt/agent.yaml
sudo ssh-keygen -t ed25519 -f /etc/orion-belt/agent_key -N ""
# Register agent_key.pub with the gateway

sudo systemctl enable --now orion-belt-agent
```

</details>

<details>
<summary><b>Alpine</b></summary>

```bash
sudo wget -O /etc/apk/keys/orion-belt.rsa.pub https://pkgs.orion-belt.dev/apk/orion-belt.rsa.pub
echo 'https://pkgs.orion-belt.dev/apk' | sudo tee -a /etc/apk/repositories
sudo apk update
sudo apk add orion-belt-agent

sudoedit /etc/orion-belt/agent.yaml
sudo ssh-keygen -t ed25519 -f /etc/orion-belt/agent_key -N ""
# Register agent_key.pub with the gateway

sudo rc-update add orion-belt-agent default
sudo rc-service orion-belt-agent start
```

</details>

<details>
<summary><b>Arch Linux</b></summary>

```bash
# repo already configured (see Gateway Arch block), then:
sudo pacman -Sy orion-belt-agent

sudoedit /etc/orion-belt/agent.yaml
sudo ssh-keygen -t ed25519 -f /etc/orion-belt/agent_key -N ""
# Register agent_key.pub with the gateway

sudo systemctl enable --now orion-belt-agent
```

</details>

<details>
<summary><b>install.sh</b> (any supported Linux)</summary>

```bash
curl -fsSL https://pkgs.orion-belt.dev/install.sh | sh -s -- agent
# then edit /etc/orion-belt/agent.yaml, register the key, and start the service
```

</details>

Connected agents appear under **Agents** / **Machines** in the console. Details: [SETUP.md: Add agents](SETUP.md#3-add-agents).

## Clients: `osh`, `ocp` and `oadmin`

Plain OpenSSH works (`ssh -p 2222 user+machine@gateway`). The tools package adds console login, file copy, JIT requests and admin commands.

<details>
<summary><b>Debian / Ubuntu</b></summary>

```bash
curl -fsSLo /usr/share/keyrings/orion-belt.gpg https://pkgs.orion-belt.dev/orion-belt.gpg
echo 'deb [signed-by=/usr/share/keyrings/orion-belt.gpg] https://pkgs.orion-belt.dev stable main' \
  | sudo tee /etc/apt/sources.list.d/orion-belt.list
sudo apt update
sudo apt install orion-belt-tools
```

</details>

<details>
<summary><b>RHEL / Rocky / AlmaLinux / CentOS</b></summary>

```bash
sudo curl -fsSLo /etc/yum.repos.d/orion-belt.repo https://pkgs.orion-belt.dev/orion-belt.repo
sudo dnf install orion-belt-tools
```

</details>

<details>
<summary><b>Fedora</b></summary>

```bash
sudo curl -fsSLo /etc/yum.repos.d/orion-belt.repo https://pkgs.orion-belt.dev/orion-belt.repo
sudo dnf install orion-belt-tools
```

</details>

<details>
<summary><b>openSUSE</b></summary>

```bash
sudo zypper addrepo https://pkgs.orion-belt.dev/orion-belt.repo
sudo zypper install orion-belt-tools
```

</details>

<details>
<summary><b>Alpine</b></summary>

```bash
sudo wget -O /etc/apk/keys/orion-belt.rsa.pub https://pkgs.orion-belt.dev/apk/orion-belt.rsa.pub
echo 'https://pkgs.orion-belt.dev/apk' | sudo tee -a /etc/apk/repositories
sudo apk update
sudo apk add orion-belt-tools
```

</details>

<details>
<summary><b>Arch Linux</b></summary>

```bash
# after the Gateway Arch repo setup:
sudo pacman -Sy orion-belt-tools
```

</details>

<details>
<summary><b>macOS / BSD / other</b> (`install.sh`)</summary>

```bash
curl -fsSL https://pkgs.orion-belt.dev/install.sh | sh
# installs osh, ocp, oadmin under /usr/local by default (--prefix to change)
# needs gpg to verify the release (macOS: brew install gnupg)
```

</details>

<details>
<summary><b>Windows</b></summary>

```powershell
irm https://pkgs.orion-belt.dev/install.ps1 | iex
# or: scoop install https://pkgs.orion-belt.dev/scoop/orion-belt.json
```

</details>

First run writes `~/.orion-belt/client.yaml` (or pass `-c`). Examples (gateway `orion.example.com`, machine `web-01`, user `alice`):

```bash
osh login                          # browser sign-in via SSH key
osh --list
osh alice@web-01                   # recorded shell through the gateway
ocp ./file web-01:/tmp/file
oadmin requests list

# Plain OpenSSH (no tools package):
ssh -p 2222 'alice+web-01@orion.example.com'
```

More: [CLIENT-CLI.md](CLIENT-CLI.md), [openssh-clients.md](openssh-clients.md).

## From source

```bash
git clone https://github.com/orion-belt-dev/orion-belt.git
cd orion-belt
make build   # Go 1.27.3+ (see go.mod)
```

Local packages: `make packages` → install from `dist/` ([PACKAGING.md](PACKAGING.md)).
