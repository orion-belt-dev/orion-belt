import { useEffect, useRef, useState } from "react";
import type { FormEvent, ReactNode, RefObject } from "react";
import { Link } from "react-router-dom";
import { api } from "../lib/api";
import { useToast } from "../components/Toast";
import { useAuth } from "../auth/AuthContext";
import { ClusterIcon, HostIcon } from "../components/icons";

import logoDebian from "../assets/distros/debian.png";
import logoUbuntu from "../assets/distros/ubuntu.png";
import logoRhel from "../assets/distros/rhel.png";
import logoRocky from "../assets/distros/rocky.png";
import logoFedora from "../assets/distros/fedora.png";
import logoSuse from "../assets/distros/suse.png";
import logoAlpine from "../assets/distros/alpine.png";
import logoLinux from "../assets/distros/linux.png";

/** Public package site. Local builds: make serve-packages serves :8765. */
const DEFAULT_PACKAGE_BASE_URL = "https://pkgs.orion-belt.dev";
/** Used only until VERSION has been read from the package site. */
const DEFAULT_PACKAGE_VERSION = "1.1.0";

function normalizePackageVersion(raw: string): string {
  let v = String(raw || "").trim();
  if (v.startsWith("v")) v = v.slice(1);
  return v;
}

/** Read `${base}/VERSION` from the package site. */
async function fetchPackageVersion(baseUrl: string): Promise<string | null> {
  const base = baseUrl.replace(/\/+$/, "");
  if (!base) return null;
  try {
    const res = await fetch(`${base}/VERSION`, { cache: "no-cache" });
    if (!res.ok) return null;
    const v = normalizePackageVersion(await res.text());
    if (!v || v === "dev" || v === "0.0.0") return null;
    return v;
  } catch {
    return null;
  }
}

const OS_OPTIONS = [
  {
    id: "debian",
    label: "Debian / Ubuntu",
    hint: "deb + systemd",
    logos: [logoDebian, logoUbuntu],
    versions: "Debian 11 to 13, Ubuntu 20.04, 22.04 and 24.04 (amd64, arm64)",
  },
  {
    id: "rhel",
    label: "RHEL / Rocky / Fedora",
    hint: "rpm + systemd",
    logos: [logoRhel, logoRocky, logoFedora],
    versions: "RHEL and Rocky 8 to 10, Fedora 39 and later (amd64, arm64)",
  },
  {
    id: "suse",
    label: "openSUSE",
    hint: "rpm via zypper",
    logos: [logoSuse],
    versions: "Leap 15.5 and later, Tumbleweed (amd64)",
  },
  {
    id: "alpine",
    label: "Alpine",
    hint: "apk or binary",
    logos: [logoAlpine],
    versions: "Alpine 3.18 and later (amd64, arm64)",
  },
  {
    id: "linux",
    label: "Generic Linux",
    hint: "raw binary",
    logos: [logoLinux],
    versions: "Any glibc or musl Linux with systemd or nohup (amd64, arm64)",
  },
];

type Target = "host" | "kubernetes";

const TARGETS: { id: Target; label: string; body: string; Icon: typeof HostIcon }[] = [
  {
    id: "host",
    label: "Linux host",
    body: "SSH and file transfer to the machine, plus RDP and VNC to desktops on it or on its network.",
    Icon: HostIcon,
  },
  {
    id: "kubernetes",
    label: "Kubernetes cluster",
    body: "Time-limited kubectl access. Approved grants become RoleBindings that are removed when the grant ends.",
    Icon: ClusterIcon,
  },
];

type RelayID = "rdp" | "vnc";
type RelayMode = "local" | "remote" | "off";
type Relay = { mode: RelayMode; address: string };

const RELAYS: { id: RelayID; label: string; port: number; example: string }[] = [
  { id: "rdp", label: "RDP", port: 3389, example: "10.0.4.20:3389" },
  { id: "vnc", label: "VNC", port: 5900, example: "10.0.4.21:5900" },
];

const ADDRESS_RE = /^(\[[0-9a-fA-F:.]+\]|[A-Za-z0-9.-]+):(\d{1,5})$/;

/** Mirrors the server's check; the server stays the source of truth. */
function relayError(r: Relay): string {
  if (r.mode !== "remote") return "";
  const m = ADDRESS_RE.exec(r.address.trim());
  if (!m) return "Enter a host and port, for example 10.0.4.20:3389.";
  const port = Number(m[2]);
  if (port < 1 || port > 65535) return "The port must be between 1 and 65535.";
  return "";
}

type ScriptResp = {
  target?: Target;
  script?: string;
  manifest?: string;
  filename: string;
  message?: string;
  machine_id?: string;
  unsigned_build?: boolean;
};

type Result = {
  target: Target;
  name: string;
  body: string;
  filename: string;
  message: string;
  unsigned: boolean;
  relays: Record<RelayID, Relay>;
};

export function AddAgentPage() {
  const { version } = useAuth();
  const { toast } = useToast();
  const [target, setTarget] = useState<Target>("host");
  const [os, setOs] = useState("debian");
  const [name, setName] = useState("");
  const [hostname, setHostname] = useState("");
  const [port, setPort] = useState(22);
  const [env, setEnv] = useState("production");
  const [gw, setGw] = useState(window.location.hostname || "127.0.0.1");
  const [gwPort, setGwPort] = useState(2222);
  const [pkg, setPkg] = useState(DEFAULT_PACKAGE_BASE_URL);
  const [ver, setVer] = useState(() => {
    let v = normalizePackageVersion(version?.version || version?.display || "");
    if (!v || v === "dev" || v === "0.0.0") v = DEFAULT_PACKAGE_VERSION;
    return v;
  });
  const [verSource, setVerSource] = useState<"mirror" | "manual" | "fallback">("fallback");
  const [relays, setRelays] = useState<Record<RelayID, Relay>>({
    rdp: { mode: "local", address: "" },
    vnc: { mode: "local", address: "" },
  });
  const [touched, setTouched] = useState<Record<RelayID, boolean>>({ rdp: false, vnc: false });
  const [result, setResult] = useState<Result | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [allowUnsigned, setAllowUnsigned] = useState(false);
  const resultHeading = useRef<HTMLHeadingElement>(null);

  // Prefer the server's advertised public SSH address over window.location,
  // which is wrong behind a reverse proxy or when the UI is on another host.
  useEffect(() => {
    let cancelled = false;
    api<{ ssh_host?: string; ssh_port?: number }>("/gateway-info")
      .then((info) => {
        if (cancelled) return;
        if (info.ssh_host) setGw(info.ssh_host);
        if (info.ssh_port && info.ssh_port > 0) setGwPort(info.ssh_port);
      })
      .catch(() => {
        /* keep the window.location defaults */
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // Follow the package site's VERSION, so a gateway running an untagged
  // build still installs the published release.
  useEffect(() => {
    let cancelled = false;
    const base = pkg.trim() || DEFAULT_PACKAGE_BASE_URL;
    const timer = window.setTimeout(() => {
      fetchPackageVersion(base).then((remote) => {
        if (cancelled || !remote) return;
        setVer(remote);
        setVerSource("mirror");
      });
    }, 300);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [pkg]);

  useEffect(() => {
    if (result) resultHeading.current?.focus();
  }, [result]);

  const selected = OS_OPTIONS.find((o) => o.id === os) || OS_OPTIONS[0];
  const isCluster = target === "kubernetes";

  function setRelay(id: RelayID, patch: Partial<Relay>) {
    setRelays((r) => ({ ...r, [id]: { ...r[id], ...patch } }));
  }

  async function onGenerate(e: FormEvent) {
    e.preventDefault();
    setErr("");
    const agentName = name.trim();
    if (!agentName) {
      setErr(isCluster ? "Enter a cluster name." : "Enter an agent name.");
      document.getElementById("addagent-agent-name")?.focus();
      return;
    }
    if (!isCluster) {
      const bad = RELAYS.find((r) => relayError(relays[r.id]));
      if (bad) {
        setTouched({ rdp: true, vnc: true });
        setErr(`Fix the ${bad.label} address before continuing.`);
        document.getElementById(`addagent-relay-${bad.id}-address`)?.focus();
        return;
      }
    }
    const tunnels: Record<string, string> = {};
    if (!isCluster) {
      for (const r of RELAYS) {
        const relay = relays[r.id];
        if (relay.mode === "off") tunnels[r.id] = "off";
        if (relay.mode === "remote") tunnels[r.id] = relay.address.trim();
      }
    }
    const environment = env.trim() || "production";
    setBusy(true);
    try {
      const res = await api<ScriptResp>("/admin/agents/install-script", {
        method: "POST",
        body: JSON.stringify(
          isCluster
            ? {
                target: "kubernetes",
                name: agentName,
                gateway_host: gw.trim(),
                gateway_port: gwPort,
                version: ver.trim(),
                tags: { environment },
              }
            : {
                target: "host",
                name: agentName,
                hostname: hostname.trim() || agentName,
                port,
                os,
                gateway_host: gw.trim(),
                gateway_port: gwPort,
                package_base_url: pkg.trim(),
                version: ver.trim(),
                allow_unsigned_build: allowUnsigned,
                tunnels,
                tags: { os, environment },
              },
        ),
      });
      setResult({
        target,
        name: agentName,
        body: (isCluster ? res.manifest : res.script) || "",
        filename: res.filename || (isCluster ? `orion-belt-agent-${agentName}.yaml` : `orion-belt-install-${agentName}.sh`),
        message: res.message || "",
        unsigned: Boolean(res.unsigned_build),
        relays,
      });
      toast(isCluster ? "Cluster registered. Apply the manifest next." : "Agent registered. Run the script on the host next.");
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : String(ex));
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Add agent</h1>
          <p>Register a machine or a Kubernetes cluster. The agent dials out to the gateway, so the target needs no inbound port.</p>
        </div>
      </div>

      <form className="card" onSubmit={onGenerate} noValidate>
        <fieldset className="plain-group">
          <legend className="field">What are you connecting?</legend>
          <div className="target-picker">
            {TARGETS.map((t) => (
              <button
                key={t.id}
                type="button"
                className={`target-card${target === t.id ? " active" : ""}`}
                aria-pressed={target === t.id}
                onClick={() => {
                  setTarget(t.id);
                  setResult(null);
                  setErr("");
                }}
              >
                <t.Icon width={26} height={26} aria-hidden="true" />
                <span>
                  <strong>{t.label}</strong>
                  <span className="muted">{t.body}</span>
                </span>
              </button>
            ))}
          </div>
        </fieldset>

        <h3 className="form-section">{isCluster ? "Cluster" : "Host"}</h3>
        <div className="form-grid">
          <div>
            <label className="field" htmlFor="addagent-agent-name">
              {isCluster ? "Cluster name" : "Agent name"}
            </label>
            <input
              id="addagent-agent-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={isCluster ? "prod-eu" : "web-01"}
              autoComplete="off"
              spellCheck={false}
              aria-describedby="addagent-agent-name-help"
            />
            <p className="hint" id="addagent-agent-name-help">
              {isCluster ? (
                <>
                  Users pass it to <code>osh kube</code> and admins pick it in grants.
                </>
              ) : (
                <>
                  Users connect with <code>osh user@{name.trim() || "web-01"}</code>.
                </>
              )}
            </p>
          </div>
          {isCluster ? null : (
            <>
              <div>
                <label className="field" htmlFor="addagent-hostname">Hostname</label>
                <input
                  id="addagent-hostname"
                  value={hostname}
                  onChange={(e) => setHostname(e.target.value)}
                  placeholder="Same as the agent name"
                  autoComplete="off"
                  spellCheck={false}
                />
              </div>
              <div>
                <label className="field" htmlFor="addagent-host-ssh-port">Host SSH port</label>
                <input
                  id="addagent-host-ssh-port"
                  type="number"
                  inputMode="numeric"
                  min={1}
                  max={65535}
                  value={port}
                  onChange={(e) => setPort(Number(e.target.value) || 22)}
                />
              </div>
            </>
          )}
          <div>
            <label className="field" htmlFor="addagent-environment-tag">Environment tag</label>
            <input id="addagent-environment-tag" value={env} onChange={(e) => setEnv(e.target.value)} autoComplete="off" />
          </div>
        </div>

        {isCluster ? null : (
          <>
            <fieldset className="plain-group form-section">
              <legend className="field">Operating system</legend>
              <div className="os-picker">
                {OS_OPTIONS.map((o) => (
                  <button
                    key={o.id}
                    type="button"
                    className={`os-card${os === o.id ? " active" : ""}`}
                    aria-pressed={os === o.id}
                    onClick={() => setOs(o.id)}
                  >
                    <span className="os-logos">
                      {o.logos.map((src, i) => (
                        <img key={i} src={src} alt="" width={28} height={28} />
                      ))}
                    </span>
                    <strong>{o.label}</strong>
                    <span className="muted">{o.hint}</span>
                  </button>
                ))}
              </div>
            </fieldset>
            <p className="muted os-versions">
              Supported: <strong>{selected.versions}</strong>
            </p>

            <h3 className="form-section">Remote desktop</h3>
            <p className="muted section-lead">
              The agent relays RDP and VNC to an address you choose. Users sign in to the desktop in their own client;
              the gateway carries the connection and checks the grant. For a Windows machine, install the agent on a
              Linux host on the same network and point RDP at the Windows address.
            </p>
            <div className="relay-grid">
              {RELAYS.map((r) => {
                const relay = relays[r.id];
                const error = touched[r.id] ? relayError(relay) : "";
                return (
                  <div key={r.id} className="relay-row">
                    <label className="field" htmlFor={`addagent-relay-${r.id}`}>
                      {r.label}
                    </label>
                    <select
                      id={`addagent-relay-${r.id}`}
                      value={relay.mode}
                      onChange={(e) => setRelay(r.id, { mode: e.target.value as RelayMode })}
                    >
                      <option value="local">This host (127.0.0.1:{r.port})</option>
                      <option value="remote">Another machine on its network</option>
                      <option value="off">Off: refuse {r.label} on this agent</option>
                    </select>
                    {relay.mode === "remote" ? (
                      <div className="relay-address">
                        <label className="field" htmlFor={`addagent-relay-${r.id}-address`}>
                          {r.label} address
                        </label>
                        <input
                          id={`addagent-relay-${r.id}-address`}
                          value={relay.address}
                          onChange={(e) => setRelay(r.id, { address: e.target.value })}
                          onBlur={() => setTouched((t) => ({ ...t, [r.id]: true }))}
                          placeholder={r.example}
                          autoComplete="off"
                          spellCheck={false}
                          aria-invalid={Boolean(error)}
                          aria-describedby={`addagent-relay-${r.id}-help`}
                        />
                        <p className="hint" id={`addagent-relay-${r.id}-help`}>
                          {error ? <span className="err-text">{error}</span> : "Host and port as the agent reaches it."}
                        </p>
                      </div>
                    ) : null}
                  </div>
                );
              })}
            </div>
          </>
        )}

        <h3 className="form-section">{isCluster ? "Gateway and image" : "Gateway and packages"}</h3>
        <div className="form-grid">
          <div>
            <label className="field" htmlFor="addagent-gateway-host">Gateway host</label>
            <input id="addagent-gateway-host" value={gw} onChange={(e) => setGw(e.target.value)} autoComplete="off" spellCheck={false} />
          </div>
          <div>
            <label className="field" htmlFor="addagent-gateway-ssh-port">Gateway SSH port</label>
            <input
              id="addagent-gateway-ssh-port"
              type="number"
              inputMode="numeric"
              min={1}
              max={65535}
              value={gwPort}
              onChange={(e) => setGwPort(Number(e.target.value) || 2222)}
            />
          </div>
          {isCluster ? null : (
            <div>
              <label className="field" htmlFor="addagent-package-base-url">Package base URL</label>
              <input
                id="addagent-package-base-url"
                type="url"
                value={pkg}
                onChange={(e) => setPkg(e.target.value)}
                placeholder={DEFAULT_PACKAGE_BASE_URL}
                aria-describedby="addagent-package-base-url-help"
              />
              <p className="hint" id="addagent-package-base-url-help">
                For a local build, run <code>make packages</code> and <code>make serve-packages</code>, then use{" "}
                <code>http://127.0.0.1:8765</code>.
              </p>
            </div>
          )}
          <div>
            <label className="field" htmlFor="addagent-package-version">
              {isCluster ? "Agent image version" : "Package version"}
            </label>
            <input
              id="addagent-package-version"
              value={ver}
              onChange={(e) => {
                setVer(e.target.value);
                setVerSource("manual");
              }}
              aria-describedby="addagent-package-version-help"
            />
            <p className="hint" id="addagent-package-version-help">
              {isCluster
                ? "Tag of ghcr.io/orion-belt-dev/orion-belt-agent."
                : verSource === "mirror"
                  ? "Read from the package site."
                  : "Replaced by the package site's version once it can be read."}
            </p>
          </div>
        </div>

        {isCluster ? null : (
          <>
            <label className="check-row form-section">
              <input
                type="checkbox"
                checked={allowUnsigned}
                onChange={(e) => setAllowUnsigned(e.target.checked)}
                aria-describedby="unsigned-build-help"
              />
              <span>
                Allow an unsigned local build
                <span id="unsigned-build-help" className="hint">
                  Off: the script installs only packages that match the release's signed checksums. On: it also accepts
                  a local snapshot build (<code>make serve-packages</code>) the release key did not sign. Recorded in the
                  audit log.
                </span>
              </span>
            </label>
            {allowUnsigned ? (
              <p className="notice warn" role="note">
                Unsigned packages can be swapped by anyone between this host and the package base URL. Use only a build
                you trust.
              </p>
            ) : null}
          </>
        )}

        {err ? (
          <div className="err" role="alert">
            {err}
          </div>
        ) : null}
        <div className="row form-actions">
          <button className="btn" type="submit" disabled={busy}>
            {busy ? "Registering…" : isCluster ? "Register cluster and create manifest" : "Register host and create script"}
          </button>
        </div>
      </form>

      {result ? <OnboardResult result={result} headingRef={resultHeading} /> : null}
    </>
  );
}

type Step = { title: string; body: ReactNode; command?: string };

function relayEnabled(r: Result): boolean {
  return r.relays.rdp.mode !== "off" || r.relays.vnc.mode !== "off";
}

function hostSteps(r: Result): Step[] {
  const desktop = relayEnabled(r);
  return [
    {
      title: "Run the script on the host",
      body: "Copy it to the host and run it as root. It installs the signed agent package, writes the config and key, and starts the service.",
      command: `sudo bash ${r.filename}`,
    },
    {
      title: "Wait for the agent",
      body: (
        <>
          The host shows as online under <Link to="/agents">Agents</Link> a few seconds after the service starts.
        </>
      ),
    },
    {
      title: "Grant access",
      body: (
        <>
          In <Link to="/permissions">Permissions</Link>, grant <code>ssh</code> or <code>scp</code> with the remote users
          allowed
          {desktop ? (
            <>
              , or <code>rdp</code> and <code>vnc</code> for remote desktop, which name no remote user
            </>
          ) : null}
          . Users can also ask for access and wait for approval.
        </>
      ),
    },
    {
      title: "Connect",
      body: desktop
        ? "For RDP and VNC, osh prints a local address. Point mstsc, Remmina or any VNC viewer at it."
        : "Users connect through the gateway with their own key.",
      command: [
        `osh user@${r.name}`,
        r.relays.rdp.mode !== "off" ? `osh rdp ${r.name}` : "",
        r.relays.vnc.mode !== "off" ? `osh vnc ${r.name}` : "",
      ]
        .filter(Boolean)
        .join("\n"),
    },
  ];
}

function clusterSteps(r: Result): Step[] {
  return [
    {
      title: "Apply the manifest",
      body: "Apply it with an account that can create namespaces and RBAC objects. It holds the agent's private key, so delete the file afterwards.",
      command: `kubectl apply -f ${r.filename} && rm ${r.filename}`,
    },
    {
      title: "Wait for the agent",
      body: (
        <>
          The cluster shows as online under <Link to="/agents">Agents</Link> once the pod is running.
        </>
      ),
      command: "kubectl -n orion-belt rollout status deployment/orion-belt-agent",
    },
    {
      title: "Grant access",
      body: (
        <>
          In <Link to="/permissions">Permissions</Link>, choose access type <code>k8s</code> and enter scopes as{" "}
          <code>namespace/role</code> in the remote users field, for example <code>payments/edit</code>, or{" "}
          <code>*/view</code> for the whole cluster. Users can also ask for access and wait for approval.
        </>
      ),
    },
    {
      title: "Use kubectl",
      body: "osh starts a local relay and writes a kubeconfig for it. Requests run as the user and are limited to the granted roles.",
      command: `osh kube ${r.name} -r --scope payments/edit --reason "INC-42" -d 1800`,
    },
  ];
}

function OnboardResult({ result, headingRef }: { result: Result; headingRef: RefObject<HTMLHeadingElement | null> }) {
  const { toast } = useToast();
  const cluster = result.target === "kubernetes";
  const mime = cluster ? "application/yaml" : "text/x-shellscript";
  const steps = cluster ? clusterSteps(result) : hostSteps(result);

  async function copy(text: string, what: string) {
    try {
      await navigator.clipboard.writeText(text);
      toast(`${what} copied`);
    } catch {
      toast("The browser blocked the clipboard. Select the text and copy it instead.", "err");
    }
  }

  return (
    <section className="card onboard-result" aria-labelledby="onboard-result-title">
      <h2 className="card-title" id="onboard-result-title" ref={headingRef} tabIndex={-1}>
        {result.name} is registered
      </h2>
      <p className="muted">{result.message}</p>

      {result.unsigned ? (
        <p className="notice warn" role="alert">
          This script accepts unsigned packages (allow unsigned local build).
        </p>
      ) : null}

      <ol className="next-steps">
        {steps.map((s) => (
          <li key={s.title}>
            <h3>{s.title}</h3>
            <p>{s.body}</p>
            {s.command ? (
              <div className="command">
                <pre>{s.command}</pre>
                <button
                  type="button"
                  className="btn secondary sm"
                  aria-label={`Copy command: ${s.title}`}
                  onClick={() => void copy(s.command!, "Command")}
                >
                  Copy
                </button>
              </div>
            ) : null}
          </li>
        ))}
      </ol>

      <div className="row result-file">
        <h3>{result.filename}</h3>
        <div className="row">
          <button type="button" className="btn secondary sm" onClick={() => void copy(result.body, cluster ? "Manifest" : "Script")}>
            Copy {cluster ? "manifest" : "script"}
          </button>
          <a className="btn sm" href={`data:${mime};charset=utf-8,${encodeURIComponent(result.body)}`} download={result.filename}>
            Download
          </a>
        </div>
      </div>
      <pre className="code">{result.body}</pre>
    </section>
  );
}
