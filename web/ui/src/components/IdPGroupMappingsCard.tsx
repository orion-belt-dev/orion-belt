import { useMemo, useState } from "react";
import type { FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../lib/api";
import type { AccessRole, IdPGrant, IdPGroupMapping, Machine } from "../lib/types";
import { shortId } from "../lib/format";
import { useToast } from "./Toast";

const ACCESS_TYPES = ["ssh", "scp", "both", "rdp", "vnc", "k8s"];
const ROLES = ["", "user", "auditor", "operator", "admin"];

type OIDCInfo = { enabled: boolean };

type Draft = {
  id?: string;
  group: string;
  role: string;
  accessRoleId: string;
  withGrant: boolean;
  by: "machine" | "tags";
  machineId: string;
  tags: string;
  accessType: string;
  logins: string;
};

const emptyDraft = (): Draft => ({
  group: "",
  role: "",
  accessRoleId: "",
  withGrant: false,
  by: "machine",
  machineId: "",
  tags: "",
  accessType: "ssh",
  logins: "",
});

function splitList(s: string): string[] {
  return s
    .split(/[,\s]+/)
    .map((v) => v.trim())
    .filter(Boolean);
}

function parseTags(s: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const pair of s.split(/[,\n]/)) {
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

function toDraft(m: IdPGroupMapping): Draft {
  const g = m.grant;
  return {
    id: m.id,
    group: m.group,
    role: m.role || "",
    accessRoleId: m.access_role_id || "",
    withGrant: !!g,
    by: g?.machine_tags && Object.keys(g.machine_tags).length ? "tags" : "machine",
    machineId: g?.machine_id || "",
    tags: formatTags(g?.machine_tags),
    accessType: g?.access_type || "ssh",
    logins: (g?.remote_users || []).join(", "),
  };
}

function toBody(d: Draft) {
  let grant: IdPGrant | undefined;
  if (d.withGrant) {
    const tunnel = d.accessType === "rdp" || d.accessType === "vnc";
    grant = {
      access_type: d.accessType,
      remote_users: tunnel ? [] : splitList(d.logins),
      ...(d.by === "machine" ? { machine_id: d.machineId } : { machine_tags: parseTags(d.tags) }),
    };
  }
  return { group: d.group.trim(), role: d.role || undefined, grant, access_role_id: d.accessRoleId || undefined };
}

/**
 * Maps identity-provider groups to roles and machine grants. Admins edit;
 * operators see the mappings read-only.
 */
export function IdPGroupMappingsCard({ canEdit }: { canEdit: boolean }) {
  const { toast } = useToast();
  const qc = useQueryClient();
  const [draft, setDraft] = useState<Draft>(emptyDraft);

  const sso = useQuery({
    queryKey: ["oidc-info"],
    queryFn: () => api<OIDCInfo>("/public/auth/oidc"),
    staleTime: 5 * 60_000,
    retry: false,
  });
  const mappings = useQuery({
    queryKey: ["idp-group-mappings"],
    queryFn: () => api<IdPGroupMapping[]>("/admin/idp-group-mappings"),
  });
  const machines = useQuery({ queryKey: ["machines"], queryFn: () => api<Machine[]>("/machines") });
  const accessRoles = useQuery({ queryKey: ["access-roles"], queryFn: () => api<AccessRole[]>("/admin/access-roles") });
  const accessRoleName = useMemo(() => {
    const map = new Map((accessRoles.data || []).map((r) => [r.id, r.name]));
    return (id: string) => map.get(id) || shortId(id);
  }, [accessRoles.data]);
  const machineName = useMemo(() => {
    const map = new Map((machines.data || []).map((m) => [m.id, m.name]));
    return (id: string) => map.get(id) || shortId(id);
  }, [machines.data]);

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["idp-group-mappings"] });
    void qc.invalidateQueries({ queryKey: ["users"] });
    void qc.invalidateQueries({ queryKey: ["access-roles"] });
  };

  const save = useMutation({
    mutationFn: (d: Draft) =>
      d.id
        ? api<IdPGroupMapping>(`/admin/idp-group-mappings/${encodeURIComponent(d.id)}`, {
            method: "PUT",
            body: JSON.stringify(toBody(d)),
          })
        : api<IdPGroupMapping>("/admin/idp-group-mappings", { method: "POST", body: JSON.stringify(toBody(d)) }),
    onSuccess: (_, d) => {
      toast(d.id ? "Group mapping saved and applied" : "Group mapping added and applied");
      setDraft(emptyDraft());
      refresh();
    },
    onError: (e: Error) => {
      toast(e.message, "err");
      refresh();
    },
  });

  const remove = useMutation({
    mutationFn: (m: IdPGroupMapping) =>
      api(`/admin/idp-group-mappings/${encodeURIComponent(m.id)}`, { method: "DELETE" }),
    onSuccess: (_, m) => {
      toast(`Mapping for “${m.group}” deleted; the access it gave is removed`);
      if (draft.id === m.id) setDraft(emptyDraft());
      refresh();
    },
    onError: (e: Error) => toast(e.message, "err"),
  });

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (!draft.role && !draft.withGrant && !draft.accessRoleId) {
      toast("Choose a role, an access role, a machine grant, or several", "err");
      return;
    }
    save.mutate(draft);
  }

  function describeGrant(g?: IdPGrant): string {
    if (!g) return "None";
    const where = g.machine_id ? machineName(g.machine_id) : `machines tagged ${formatTags(g.machine_tags)}`;
    const as = (g.remote_users || []).length ? ` as ${(g.remote_users || []).join(", ")}` : "";
    return `${g.access_type} on ${where}${as}`;
  }

  const tunnel = draft.accessType === "rdp" || draft.accessType === "vnc";
  const list = mappings.data || [];
  return (
    <section className="card" aria-labelledby="idp-mappings-title">
      <h2 className="card-title" id="idp-mappings-title">
        Single sign-on groups
      </h2>
      <p className="muted" style={{ marginTop: 0 }}>
        Give members of an identity provider group a role, an access role, access to machines, or several of these. Access is applied at each
        single sign-on and removed when the provider stops listing the group. A mapping raises a role but only lowers
        one it gave; roles and grants set by hand are left alone.
      </p>
      {sso.data && !sso.data.enabled ? (
        <p className="hint">Single sign-on is off on this server, so these mappings do nothing until it is turned on.</p>
      ) : null}

      {mappings.isLoading ? (
        <p className="muted">Loading group mappings…</p>
      ) : mappings.error ? (
        <p className="err-text">Could not load group mappings: {(mappings.error as Error).message}</p>
      ) : list.length === 0 ? (
        <p className="empty">
          No group mappings yet.{canEdit ? " Add one below to grant access by identity provider group." : ""}
        </p>
      ) : (
        <section className="table-scroll" tabIndex={0} aria-label="Single sign-on group mappings">
          <table>
            <thead>
              <tr>
                <th>Group</th>
                <th>Role</th>
                <th>Machine access</th>
                <th>Access role</th>
                {canEdit ? (
                  <th>
                    <span className="sr-only">Actions</span>
                  </th>
                ) : null}
              </tr>
            </thead>
            <tbody>
              {list.map((m) => (
                <tr key={m.id}>
                  <td className="mono">{m.group}</td>
                  <td>{m.role || "Unchanged"}</td>
                  <td className="mono">{describeGrant(m.grant)}</td>
                  <td>{m.access_role_id ? accessRoleName(m.access_role_id) : "None"}</td>
                  {canEdit ? (
                    <td>
                      <div className="row" style={{ gap: "0.4rem" }}>
                        <button
                          type="button"
                          className="btn sm"
                          aria-label={`Edit mapping for ${m.group}`}
                          onClick={() => setDraft(toDraft(m))}
                        >
                          Edit
                        </button>
                        <button
                          type="button"
                          className="btn secondary sm"
                          aria-label={`Delete mapping for ${m.group}`}
                          disabled={remove.isPending}
                          onClick={() => {
                            if (
                              window.confirm(
                                `Delete the mapping for “${m.group}”? Members lose the role and access it gave them now.`,
                              )
                            )
                              remove.mutate(m);
                          }}
                        >
                          Delete
                        </button>
                      </div>
                    </td>
                  ) : null}
                </tr>
              ))}
            </tbody>
          </table>
        </section>
      )}

      {canEdit ? (
        <form onSubmit={onSubmit} aria-labelledby="idp-mapping-form-title" style={{ marginTop: "1rem" }}>
          <h3 id="idp-mapping-form-title">{draft.id ? `Edit mapping for “${draft.group}”` : "Add a group mapping"}</h3>
          <div className="form-grid">
            <div>
              <label className="field" htmlFor="idp-group">
                Group name
              </label>
              <input
                id="idp-group"
                className="mono"
                value={draft.group}
                maxLength={255}
                onChange={(e) => setDraft((d) => ({ ...d, group: e.target.value }))}
                placeholder="prod-dba"
                aria-describedby="idp-group-hint"
                spellCheck={false}
                autoComplete="off"
                required
              />
              <p className="hint" id="idp-group-hint">
                Exactly as the provider lists it in the groups claim.
              </p>
            </div>
            <div>
              <label className="field" htmlFor="idp-role">
                Role
              </label>
              <select id="idp-role" value={draft.role} onChange={(e) => setDraft((d) => ({ ...d, role: e.target.value }))}>
                {ROLES.map((r) => (
                  <option key={r} value={r}>
                    {r ? r : "Leave the role unchanged"}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="field" htmlFor="idp-access-role">
                Access role
              </label>
              <select
                id="idp-access-role"
                value={draft.accessRoleId}
                onChange={(e) => setDraft((d) => ({ ...d, accessRoleId: e.target.value }))}
                aria-describedby="idp-access-role-hint"
              >
                <option value="">None</option>
                {(accessRoles.data || []).map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.name}
                  </option>
                ))}
              </select>
              <p className="hint" id="idp-access-role-hint">
                Defined under Permissions → Access roles.
              </p>
            </div>
          </div>

          <label className="check-row" style={{ marginTop: "0.75rem" }}>
            <input
              type="checkbox"
              checked={draft.withGrant}
              onChange={(e) => setDraft((d) => ({ ...d, withGrant: e.target.checked }))}
            />
            Also grant access to machines
          </label>

          {draft.withGrant ? (
            <fieldset className="form-section" style={{ border: 0, padding: 0, margin: "0.75rem 0 0" }}>
              <legend className="sr-only">Machine access</legend>
              <div className="form-grid">
                <div>
                  <label className="field" htmlFor="idp-by">
                    Machines
                  </label>
                  <select
                    id="idp-by"
                    value={draft.by}
                    onChange={(e) => setDraft((d) => ({ ...d, by: e.target.value as Draft["by"] }))}
                  >
                    <option value="machine">One machine</option>
                    <option value="tags">Machines with these tags</option>
                  </select>
                </div>
                {draft.by === "machine" ? (
                  <div>
                    <label className="field" htmlFor="idp-machine">
                      Machine
                    </label>
                    <select
                      id="idp-machine"
                      value={draft.machineId}
                      onChange={(e) => setDraft((d) => ({ ...d, machineId: e.target.value }))}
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
                    <label className="field" htmlFor="idp-tags">
                      Tags
                    </label>
                    <input
                      id="idp-tags"
                      className="mono"
                      value={draft.tags}
                      onChange={(e) => setDraft((d) => ({ ...d, tags: e.target.value }))}
                      placeholder="env=prod, team=db"
                      spellCheck={false}
                      required
                    />
                  </div>
                )}
                <div>
                  <label className="field" htmlFor="idp-access">
                    Access type
                  </label>
                  <select
                    id="idp-access"
                    value={draft.accessType}
                    onChange={(e) => setDraft((d) => ({ ...d, accessType: e.target.value }))}
                  >
                    {ACCESS_TYPES.map((a) => (
                      <option key={a} value={a}>
                        {a}
                      </option>
                    ))}
                  </select>
                </div>
                <div>
                  <label className="field" htmlFor="idp-logins">
                    {draft.accessType === "k8s" ? "Scopes (namespace/role)" : "Logins"}
                  </label>
                  <input
                    id="idp-logins"
                    className="mono"
                    value={tunnel ? "" : draft.logins}
                    disabled={tunnel}
                    onChange={(e) => setDraft((d) => ({ ...d, logins: e.target.value }))}
                    placeholder={
                      tunnel ? "The target asks for its own login" : draft.accessType === "k8s" ? "payments/view" : "postgres"
                    }
                    spellCheck={false}
                    required={!tunnel}
                  />
                </div>
              </div>
            </fieldset>
          ) : null}

          <div className="form-actions row" style={{ marginTop: "1rem", gap: "0.5rem" }}>
            <button className="btn sm" type="submit" disabled={save.isPending}>
              {draft.id ? "Save and apply" : "Add and apply"}
            </button>
            {draft.id ? (
              <button type="button" className="btn secondary sm" onClick={() => setDraft(emptyDraft())}>
                Cancel edit
              </button>
            ) : null}
          </div>
        </form>
      ) : null}
    </section>
  );
}
