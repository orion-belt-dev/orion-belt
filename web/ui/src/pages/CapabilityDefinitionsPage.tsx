import { Fragment, useMemo, useState } from "react";
import type { FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../lib/api";
import type { CapabilityDefinition, CapabilityTarget, CapabilityVersion, Machine } from "../lib/types";
import { fmtTime, shortId } from "../lib/format";
import { useToast } from "../components/Toast";
import { Badge } from "../components/Badge";

const RELATIONSHIPS: { value: string; label: string }[] = [
  { value: "grant", label: "Has a grant on the machine" },
  { value: "request", label: "Has requested it before" },
  { value: "session", label: "Has had a session on it" },
  { value: "tag", label: "Uses a machine with a shared tag" },
  { value: "directory", label: "Anyone in the directory" },
];

const ACCESS_TYPES = ["ssh", "scp", "both", "rdp", "vnc", "k8s"];

// A target as the form holds it: lists as editable text.
type TargetDraft = {
  by: "machine" | "tags";
  machineId: string;
  tags: string;
  accessType: string;
  logins: string;
  commands: string;
};

type Draft = {
  id?: string;
  version?: number;
  name: string;
  description: string;
  relationships: string[];
  targets: TargetDraft[];
};

const emptyTarget = (): TargetDraft => ({ by: "machine", machineId: "", tags: "", accessType: "ssh", logins: "", commands: "" });
const emptyDraft = (): Draft => ({ name: "", description: "", relationships: [], targets: [emptyTarget()] });

function splitList(s: string, sep: RegExp): string[] {
  return s
    .split(sep)
    .map((v) => v.trim())
    .filter(Boolean);
}

function parseTags(s: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const pair of splitList(s, /[,\n]/)) {
    const i = pair.indexOf("=");
    if (i > 0) out[pair.slice(0, i).trim()] = pair.slice(i + 1).trim();
  }
  return out;
}

function formatTags(tags?: Record<string, string>): string {
  return Object.entries(tags || {})
    .toSorted(([a], [b]) => a.localeCompare(b))
    .map(([k, v]) => `${k}=${v}`)
    .join(", ");
}

function toDraft(d: CapabilityDefinition): Draft {
  return {
    id: d.id,
    version: d.version,
    name: d.name,
    description: d.description || "",
    relationships: d.relationships || [],
    targets: d.targets.map((t) => ({
      by: t.machine_id ? "machine" : "tags",
      machineId: t.machine_id || "",
      tags: formatTags(t.machine_tags),
      accessType: t.access_type,
      logins: (t.remote_users || []).join(", "),
      commands: (t.commands || []).join("\n"),
    })),
  };
}

function toTarget(t: TargetDraft): CapabilityTarget {
  const tunnel = t.accessType === "rdp" || t.accessType === "vnc";
  return {
    ...(t.by === "machine" ? { machine_id: t.machineId } : { machine_tags: parseTags(t.tags) }),
    access_type: t.accessType,
    remote_users: tunnel ? [] : splitList(t.logins, /[,\s]+/),
    commands: splitList(t.commands, /\n/),
  };
}

export function CapabilityDefinitionsPage() {
  const { toast } = useToast();
  const qc = useQueryClient();
  const [showArchived, setShowArchived] = useState(false);
  const [draft, setDraft] = useState<Draft>(emptyDraft);
  const [historyId, setHistoryId] = useState("");

  const defs = useQuery({
    queryKey: ["capability-definitions", showArchived],
    queryFn: () => api<CapabilityDefinition[]>(`/capability-definitions${showArchived ? "?archived=true" : ""}`),
  });
  const machines = useQuery({ queryKey: ["machines"], queryFn: () => api<Machine[]>("/machines") });
  const machineName = useMemo(() => {
    const map = new Map((machines.data || []).map((m) => [m.id, m.name]));
    return (id: string) => map.get(id) || shortId(id);
  }, [machines.data]);

  const refresh = () => void qc.invalidateQueries({ queryKey: ["capability-definitions"] });

  const save = useMutation({
    mutationFn: (d: Draft) => {
      const body = {
        name: d.name,
        description: d.description,
        relationships: d.relationships,
        targets: d.targets.map(toTarget),
        version: d.version,
      };
      return d.id
        ? api<CapabilityDefinition>(`/admin/capability-definitions/${encodeURIComponent(d.id)}`, {
            method: "PUT",
            body: JSON.stringify(body),
          })
        : api<CapabilityDefinition>("/admin/capability-definitions", { method: "POST", body: JSON.stringify(body) });
    },
    onSuccess: (saved, d) => {
      toast(d.id ? `Saved as version ${saved.version}` : "Capability created");
      setDraft(emptyDraft());
      refresh();
      void qc.invalidateQueries({ queryKey: ["capability-versions", saved.id] });
    },
    onError: (e: Error) => {
      toast(e.message, "err");
      refresh();
    },
  });

  const archive = useMutation({
    mutationFn: (d: CapabilityDefinition) =>
      api<CapabilityDefinition>(`/admin/capability-definitions/${encodeURIComponent(d.id)}`, { method: "DELETE" }),
    onSuccess: (d) => {
      toast(`Archived "${d.name}"`);
      if (draft.id === d.id) setDraft(emptyDraft());
      refresh();
    },
    onError: (e: Error) => toast(e.message, "err"),
  });

  function setTarget(i: number, patch: Partial<TargetDraft>) {
    setDraft((d) => ({ ...d, targets: d.targets.map((t, j) => (j === i ? { ...t, ...patch } : t)) }));
  }

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    save.mutate(draft);
  }

  function describeTarget(t: CapabilityTarget): string {
    const where = t.machine_id ? machineName(t.machine_id) : `machines tagged ${formatTags(t.machine_tags)}`;
    const as = (t.remote_users || []).length ? ` as ${(t.remote_users || []).join(", ")}` : "";
    return `${t.access_type} on ${where}${as}`;
  }

  const editing = !!draft.id;
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Capability definitions</h1>
          <p>
            Give a name people understand, such as “restart payment service”, to the machines, logins and commands it
            stands for. Each save keeps the previous version, so nothing that refers to an older version breaks.
          </p>
        </div>
      </div>

      <form className="card" onSubmit={onSubmit} aria-labelledby="capdef-form-title">
        <h2 className="card-title" id="capdef-form-title">
          {editing ? `Edit “${draft.name}” (version ${draft.version})` : "New capability"}
        </h2>
        <div className="form-grid">
          <div>
            <label className="field" htmlFor="capdef-name">
              Name
            </label>
            <input
              id="capdef-name"
              value={draft.name}
              maxLength={128}
              onChange={(e) => setDraft((d) => ({ ...d, name: e.target.value }))}
              placeholder="Restart payment service"
              required
            />
          </div>
          <div>
            <label className="field" htmlFor="capdef-description">
              Description (optional)
            </label>
            <input
              id="capdef-description"
              value={draft.description}
              maxLength={2000}
              onChange={(e) => setDraft((d) => ({ ...d, description: e.target.value }))}
              placeholder="What it is for, and when to ask for it"
            />
          </div>
        </div>

        <fieldset className="form-section" style={{ border: 0, padding: 0, margin: "1rem 0 0" }}>
          <legend className="field">Offer it to users who…</legend>
          <div className="row" style={{ flexWrap: "wrap", gap: "0.5rem 1.25rem" }}>
            {RELATIONSHIPS.map((r) => (
              <label key={r.value} className="check-row">
                <input
                  type="checkbox"
                  checked={draft.relationships.includes(r.value)}
                  onChange={(e) =>
                    setDraft((d) => ({
                      ...d,
                      relationships: e.target.checked
                        ? [...d.relationships, r.value]
                        : d.relationships.filter((v) => v !== r.value),
                    }))
                  }
                />
                {r.label}
              </label>
            ))}
          </div>
          <p className="hint">Leave all unticked to offer it to everyone.</p>
        </fieldset>

        {draft.targets.map((t, i) => {
          const tunnel = t.accessType === "rdp" || t.accessType === "vnc";
          const pfx = `capdef-t${i}`;
          return (
            <fieldset key={i} className="form-section" style={{ border: 0, padding: 0, margin: "1rem 0 0" }}>
              <legend className="field">Target {i + 1}</legend>
              <div className="form-grid">
                <div>
                  <label className="field" htmlFor={`${pfx}-by`}>
                    Machines
                  </label>
                  <select
                    id={`${pfx}-by`}
                    value={t.by}
                    onChange={(e) => setTarget(i, { by: e.target.value as TargetDraft["by"] })}
                  >
                    <option value="machine">One machine</option>
                    <option value="tags">Every machine with these tags</option>
                  </select>
                </div>
                {t.by === "machine" ? (
                  <div>
                    <label className="field" htmlFor={`${pfx}-machine`}>
                      Machine
                    </label>
                    <select
                      id={`${pfx}-machine`}
                      value={t.machineId}
                      onChange={(e) => setTarget(i, { machineId: e.target.value })}
                      required
                    >
                      <option value="">Select…</option>
                      {(machines.data || []).map((m) => (
                        <option key={m.id} value={m.id}>
                          {m.name}
                        </option>
                      ))}
                    </select>
                  </div>
                ) : (
                  <div>
                    <label className="field" htmlFor={`${pfx}-tags`}>
                      Tags
                    </label>
                    <input
                      id={`${pfx}-tags`}
                      className="mono"
                      value={t.tags}
                      onChange={(e) => setTarget(i, { tags: e.target.value })}
                      placeholder="app=payments, env=prod"
                      required
                    />
                  </div>
                )}
                <div>
                  <label className="field" htmlFor={`${pfx}-access`}>
                    Access type
                  </label>
                  <select id={`${pfx}-access`} value={t.accessType} onChange={(e) => setTarget(i, { accessType: e.target.value })}>
                    {ACCESS_TYPES.map((a) => (
                      <option key={a} value={a}>
                        {a}
                      </option>
                    ))}
                  </select>
                </div>
                <div>
                  <label className="field" htmlFor={`${pfx}-logins`}>
                    {t.accessType === "k8s" ? "Scopes (namespace/role)" : "Logins"}
                  </label>
                  <input
                    id={`${pfx}-logins`}
                    className="mono"
                    value={tunnel ? "" : t.logins}
                    disabled={tunnel}
                    onChange={(e) => setTarget(i, { logins: e.target.value })}
                    placeholder={tunnel ? "The target asks for its own login" : t.accessType === "k8s" ? "payments/view" : "deploy"}
                    required={!tunnel}
                  />
                </div>
              </div>
              <label className="field" htmlFor={`${pfx}-commands`} style={{ marginTop: "0.75rem" }}>
                Commands, one per line (recorded, not enforced)
              </label>
              <textarea
                id={`${pfx}-commands`}
                className="mono"
                rows={2}
                value={t.commands}
                onChange={(e) => setTarget(i, { commands: e.target.value })}
                placeholder="sudo systemctl restart payments"
                spellCheck={false}
              />
              {draft.targets.length > 1 ? (
                <button
                  type="button"
                  className="btn secondary sm"
                  style={{ marginTop: "0.5rem" }}
                  onClick={() => setDraft((d) => ({ ...d, targets: d.targets.filter((_, j) => j !== i) }))}
                >
                  Remove target {i + 1}
                </button>
              ) : null}
            </fieldset>
          );
        })}

        <div className="form-actions row" style={{ marginTop: "1rem", gap: "0.5rem" }}>
          <button
            type="button"
            className="btn secondary sm"
            onClick={() => setDraft((d) => ({ ...d, targets: [...d.targets, emptyTarget()] }))}
          >
            Add target
          </button>
          <button className="btn sm" type="submit" disabled={save.isPending}>
            {editing ? `Save as version ${(draft.version || 0) + 1}` : "Create capability"}
          </button>
          {editing ? (
            <button type="button" className="btn secondary sm" onClick={() => setDraft(emptyDraft())}>
              Cancel edit
            </button>
          ) : null}
        </div>
      </form>

      <div className="card">
        <div className="table-toolbar">
          <label className="check-row">
            <input type="checkbox" checked={showArchived} onChange={(e) => setShowArchived(e.target.checked)} />
            Show archived
          </label>
        </div>
        {defs.isLoading ? (
          <p className="muted">Loading capabilities…</p>
        ) : defs.error ? (
          <p className="err-text">Could not load capabilities: {(defs.error as Error).message}</p>
        ) : (defs.data || []).length === 0 ? (
          <p className="empty">No capabilities defined yet. Create one above to name what people ask for most.</p>
        ) : (
          <section className="table-scroll" tabIndex={0} aria-label="Capability definitions">
            <table>
              <thead>
                <tr>
                  <th>Name</th>
                  <th>Targets</th>
                  <th>Version</th>
                  <th>Updated</th>
                  <th>
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {(defs.data || []).map((d) => (
                  <Fragment key={d.id}>
                    <tr>
                      <td>
                        <strong>{d.name}</strong>
                        {d.archived_at ? (
                          <>
                            {" "}
                            <Badge status="rejected">archived</Badge>
                          </>
                        ) : null}
                        {d.description ? <div className="muted">{d.description}</div> : null}
                      </td>
                      <td>
                        {d.targets.map((t, i) => (
                          <div key={i} className="mono">
                            {describeTarget(t)}
                          </div>
                        ))}
                      </td>
                      <td className="mono">v{d.version}</td>
                      <td className="mono">{fmtTime(d.updated_at)}</td>
                      <td>
                        <div className="row" style={{ gap: "0.4rem" }}>
                          {!d.archived_at ? (
                            <button type="button" className="btn sm" onClick={() => setDraft(toDraft(d))}>
                              Edit
                            </button>
                          ) : null}
                          <button
                            type="button"
                            className="btn secondary sm"
                            aria-expanded={historyId === d.id}
                            onClick={() => setHistoryId((h) => (h === d.id ? "" : d.id))}
                          >
                            History
                          </button>
                          {!d.archived_at ? (
                            <button
                              type="button"
                              className="btn secondary sm"
                              onClick={() => {
                                if (window.confirm(`Archive "${d.name}"? Its versions stay readable, but it can no longer be edited.`))
                                  archive.mutate(d);
                              }}
                            >
                              Archive
                            </button>
                          ) : null}
                        </div>
                      </td>
                    </tr>
                    {historyId === d.id ? (
                      <tr>
                        <td colSpan={5}>
                          <VersionHistory id={d.id} describeTarget={describeTarget} />
                        </td>
                      </tr>
                    ) : null}
                  </Fragment>
                ))}
              </tbody>
            </table>
          </section>
        )}
      </div>
    </>
  );
}

function VersionHistory({ id, describeTarget }: { id: string; describeTarget: (t: CapabilityTarget) => string }) {
  const versions = useQuery({
    queryKey: ["capability-versions", id],
    queryFn: () => api<CapabilityVersion[]>(`/capability-definitions/${encodeURIComponent(id)}/versions`),
  });
  if (versions.isLoading) return <p className="muted">Loading history…</p>;
  if (versions.error) return <p className="err-text">Could not load history: {(versions.error as Error).message}</p>;
  return (
    <ol className="help-list" reversed aria-label="Version history">
      {(versions.data || []).map((v) => (
        <li key={v.version}>
          <strong>v{v.version}</strong> {v.name} <span className="muted">({fmtTime(v.created_at)})</span>
          {v.targets.map((t, i) => (
            <div key={i} className="mono muted">
              {describeTarget(t)}
              {(t.commands || []).map((c) => (
                <div key={c}>$ {c}</div>
              ))}
            </div>
          ))}
        </li>
      ))}
    </ol>
  );
}
