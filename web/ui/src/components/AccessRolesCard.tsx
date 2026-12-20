import { useMemo, useState } from "react";
import type { FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../lib/api";
import type { AccessRole, IdPGrant, Machine, User } from "../lib/types";
import { shortId } from "../lib/format";
import { formatTags, parseTags } from "../lib/tags";
import { useToast } from "./Toast";

const ACCESS_TYPES = ["ssh", "scp", "both", "rdp", "vnc", "k8s"];

type GrantDraft = {
  key: number;
  by: "machine" | "tags";
  machineId: string;
  tags: string;
  accessType: string;
  logins: string;
};

type Draft = {
  id?: string;
  name: string;
  description: string;
  grants: GrantDraft[];
};

let nextKey = 1;

const emptyGrant = (): GrantDraft => ({
  key: nextKey++,
  by: "tags",
  machineId: "",
  tags: "",
  accessType: "ssh",
  logins: "",
});

const emptyDraft = (): Draft => ({ name: "", description: "", grants: [emptyGrant()] });

const isTunnel = (t: string) => t === "rdp" || t === "vnc";

function splitList(s: string): string[] {
  return s
    .split(/[,\s]+/)
    .map((v) => v.trim())
    .filter(Boolean);
}

function toDraft(r: AccessRole): Draft {
  return {
    id: r.id,
    name: r.name,
    description: r.description || "",
    grants: r.grants.map((g) => ({
      key: nextKey++,
      by: g.machine_tags && Object.keys(g.machine_tags).length ? "tags" : "machine",
      machineId: g.machine_id || "",
      tags: formatTags(g.machine_tags),
      accessType: g.access_type,
      logins: (g.remote_users || []).join(", "),
    })),
  };
}

function toBody(d: Draft) {
  const grants: IdPGrant[] = d.grants.map((g) => ({
    access_type: g.accessType,
    remote_users: isTunnel(g.accessType) ? [] : splitList(g.logins),
    ...(g.by === "machine" ? { machine_id: g.machineId } : { machine_tags: parseTags(g.tags) }),
  }));
  return { name: d.name.trim(), description: d.description.trim() || undefined, grants };
}

/**
 * Access roles: named sets of machine grants assigned to users. Admins edit
 * and assign; operators see the roles read-only.
 */
export function AccessRolesCard({
  canEdit,
  machines,
  users,
}: {
  canEdit: boolean;
  machines: Machine[];
  users: User[];
}) {
  const { toast } = useToast();
  const qc = useQueryClient();
  const [draft, setDraft] = useState<Draft>(emptyDraft);
  const [assignTo, setAssignTo] = useState<Record<string, string>>({});

  const roles = useQuery({ queryKey: ["access-roles"], queryFn: () => api<AccessRole[]>("/admin/access-roles") });
  const machineName = useMemo(() => {
    const map = new Map(machines.map((m) => [m.id, m.name]));
    return (id: string) => map.get(id) || shortId(id);
  }, [machines]);
  const userName = useMemo(() => {
    const map = new Map(users.map((u) => [u.id, u.username]));
    return (id: string) => map.get(id) || shortId(id);
  }, [users]);

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["access-roles"] });
    void qc.invalidateQueries({ queryKey: ["permissions"] });
  };
  const failed = (e: Error) => {
    toast(e.message, "err");
    refresh();
  };

  const save = useMutation({
    mutationFn: (d: Draft) =>
      d.id
        ? api<AccessRole>(`/admin/access-roles/${encodeURIComponent(d.id)}`, {
            method: "PUT",
            body: JSON.stringify(toBody(d)),
          })
        : api<AccessRole>("/admin/access-roles", { method: "POST", body: JSON.stringify(toBody(d)) }),
    onSuccess: (_, d) => {
      toast(d.id ? "Access role saved and applied" : "Access role added");
      setDraft(emptyDraft());
      refresh();
    },
    onError: failed,
  });

  const remove = useMutation({
    mutationFn: (r: AccessRole) => api(`/admin/access-roles/${encodeURIComponent(r.id)}`, { method: "DELETE" }),
    onSuccess: (_, r) => {
      toast(`Access role “${r.name}” deleted; the grants it gave are revoked`);
      if (draft.id === r.id) setDraft(emptyDraft());
      refresh();
    },
    onError: failed,
  });

  const member = useMutation({
    mutationFn: ({ role, userId, add }: { role: AccessRole; userId: string; add: boolean }) =>
      api<AccessRole>(`/admin/access-roles/${encodeURIComponent(role.id)}/members/${encodeURIComponent(userId)}`, {
        method: add ? "PUT" : "DELETE",
      }),
    onSuccess: (_, { role, userId, add }) => {
      toast(
        add ? `${userName(userId)} now holds “${role.name}”` : `“${role.name}” taken from ${userName(userId)}`,
      );
      if (add) setAssignTo((a) => ({ ...a, [role.id]: "" }));
      refresh();
    },
    onError: failed,
  });

  function setGrant(key: number, patch: Partial<GrantDraft>) {
    setDraft((d) => ({ ...d, grants: d.grants.map((g) => (g.key === key ? { ...g, ...patch } : g)) }));
  }

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (draft.grants.length === 0) {
      toast("Add at least one machine grant", "err");
      return;
    }
    save.mutate(draft);
  }

  function describeGrant(g: IdPGrant): string {
    const where = g.machine_id ? machineName(g.machine_id) : `machines tagged ${formatTags(g.machine_tags)}`;
    const as = (g.remote_users || []).length ? ` as ${(g.remote_users || []).join(", ")}` : "";
    return `${g.access_type} on ${where}${as}`;
  }

  const list = roles.data || [];
  return (
    <section className="card" aria-labelledby="access-roles-title">
      <h2 className="card-title" id="access-roles-title">
        Access roles
      </h2>
      <p className="muted" style={{ marginTop: 0 }}>
        A role is a named set of machine grants. Holders get the grants as ordinary permissions, kept in step when the
        role changes and when tagged machines are added. Grants made by hand are left alone. A single sign-on group can
        also give a role: see <strong>Users → Single sign-on groups</strong>.
      </p>

      {roles.isLoading ? (
        <p className="muted">Loading access roles…</p>
      ) : roles.error ? (
        <p className="err-text">Could not load access roles: {(roles.error as Error).message}</p>
      ) : list.length === 0 ? (
        <p className="empty">No access roles yet.{canEdit ? " Add one below." : ""}</p>
      ) : (
        <section className="table-scroll" tabIndex={0} aria-label="Access roles">
          <table>
            <thead>
              <tr>
                <th>Role</th>
                <th>Machine access</th>
                <th>Holders</th>
                {canEdit ? (
                  <th>
                    <span className="sr-only">Actions</span>
                  </th>
                ) : null}
              </tr>
            </thead>
            <tbody>
              {list.map((r) => (
                <tr key={r.id}>
                  <td>
                    <strong>{r.name}</strong>
                    {r.description ? <div className="muted">{r.description}</div> : null}
                  </td>
                  <td className="mono">
                    {r.grants.map((g, i) => (
                      <div key={i}>{describeGrant(g)}</div>
                    ))}
                  </td>
                  <td>
                    {r.members.length === 0 ? <span className="muted">None</span> : null}
                    <ul className="plain-list" style={{ margin: 0, padding: 0, listStyle: "none" }}>
                      {r.members.map((m) => (
                        <li key={`${m.user_id}-${m.source}`} className="row" style={{ gap: "0.4rem" }}>
                          <span>{userName(m.user_id)}</span>
                          {m.source === "idp" ? <span className="muted">(single sign-on group)</span> : null}
                          {canEdit && m.source === "direct" ? (
                            <button
                              type="button"
                              className="btn secondary sm"
                              aria-label={`Take ${r.name} from ${userName(m.user_id)}`}
                              disabled={member.isPending}
                              onClick={() => member.mutate({ role: r, userId: m.user_id, add: false })}
                            >
                              Remove
                            </button>
                          ) : null}
                        </li>
                      ))}
                    </ul>
                    {canEdit ? (
                      <div className="row" style={{ gap: "0.4rem", marginTop: "0.4rem" }}>
                        <label className="sr-only" htmlFor={`assign-${r.id}`}>
                          Give {r.name} to
                        </label>
                        <select
                          id={`assign-${r.id}`}
                          value={assignTo[r.id] || ""}
                          onChange={(e) => setAssignTo((a) => ({ ...a, [r.id]: e.target.value }))}
                        >
                          <option value="">Give to…</option>
                          {users
                            .filter((u) => !r.members.some((m) => m.user_id === u.id && m.source === "direct"))
                            .map((u) => (
                              <option key={u.id} value={u.id}>
                                {u.username}
                              </option>
                            ))}
                        </select>
                        <button
                          type="button"
                          className="btn sm"
                          disabled={!assignTo[r.id] || member.isPending}
                          onClick={() => member.mutate({ role: r, userId: assignTo[r.id], add: true })}
                        >
                          Assign
                        </button>
                      </div>
                    ) : null}
                  </td>
                  {canEdit ? (
                    <td>
                      <div className="row" style={{ gap: "0.4rem" }}>
                        <button
                          type="button"
                          className="btn sm"
                          aria-label={`Edit role ${r.name}`}
                          onClick={() => setDraft(toDraft(r))}
                        >
                          Edit
                        </button>
                        <button
                          type="button"
                          className="btn secondary sm"
                          aria-label={`Delete role ${r.name}`}
                          disabled={remove.isPending}
                          onClick={() => {
                            if (window.confirm(`Delete “${r.name}”? Its holders lose the grants it gave them now.`))
                              remove.mutate(r);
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
        <form onSubmit={onSubmit} aria-labelledby="access-role-form-title" style={{ marginTop: "1rem" }}>
          <h3 id="access-role-form-title">{draft.id ? `Edit “${draft.name}”` : "Add an access role"}</h3>
          <div className="form-grid">
            <div>
              <label className="field" htmlFor="ar-name">
                Name
              </label>
              <input
                id="ar-name"
                value={draft.name}
                maxLength={100}
                onChange={(e) => setDraft((d) => ({ ...d, name: e.target.value }))}
                placeholder="dba"
                autoComplete="off"
                required
              />
            </div>
            <div>
              <label className="field" htmlFor="ar-description">
                Description
              </label>
              <input
                id="ar-description"
                value={draft.description}
                maxLength={500}
                onChange={(e) => setDraft((d) => ({ ...d, description: e.target.value }))}
                placeholder="Database administrators"
              />
            </div>
          </div>

          {draft.grants.map((g, i) => {
            const n = i + 1;
            const tunnel = isTunnel(g.accessType);
            return (
              <fieldset key={g.key} className="form-section" style={{ border: 0, padding: 0, margin: "0.75rem 0 0" }}>
                <legend className="field">Machine grant {n}</legend>
                <div className="form-grid">
                  <div>
                    <label className="field" htmlFor={`ar-by-${g.key}`}>
                      Machines
                    </label>
                    <select
                      id={`ar-by-${g.key}`}
                      value={g.by}
                      onChange={(e) => setGrant(g.key, { by: e.target.value as GrantDraft["by"] })}
                    >
                      <option value="tags">Machines with these tags</option>
                      <option value="machine">One machine</option>
                    </select>
                  </div>
                  {g.by === "machine" ? (
                    <div>
                      <label className="field" htmlFor={`ar-machine-${g.key}`}>
                        Machine
                      </label>
                      <select
                        id={`ar-machine-${g.key}`}
                        value={g.machineId}
                        onChange={(e) => setGrant(g.key, { machineId: e.target.value })}
                        required
                      >
                        <option value="">Select…</option>
                        {machines.map((m) => (
                          <option key={m.id} value={m.id}>
                            {m.name}
                          </option>
                        ))}
                      </select>
                    </div>
                  ) : (
                    <div>
                      <label className="field" htmlFor={`ar-tags-${g.key}`}>
                        Tags
                      </label>
                      <input
                        id={`ar-tags-${g.key}`}
                        className="mono"
                        value={g.tags}
                        onChange={(e) => setGrant(g.key, { tags: e.target.value })}
                        placeholder="role=db, env=prod"
                        spellCheck={false}
                        required
                      />
                    </div>
                  )}
                  <div>
                    <label className="field" htmlFor={`ar-access-${g.key}`}>
                      Access type
                    </label>
                    <select
                      id={`ar-access-${g.key}`}
                      value={g.accessType}
                      onChange={(e) => setGrant(g.key, { accessType: e.target.value })}
                    >
                      {ACCESS_TYPES.map((a) => (
                        <option key={a} value={a}>
                          {a}
                        </option>
                      ))}
                    </select>
                  </div>
                  <div>
                    <label className="field" htmlFor={`ar-logins-${g.key}`}>
                      {g.accessType === "k8s" ? "Scopes (namespace/role)" : "Logins"}
                    </label>
                    <input
                      id={`ar-logins-${g.key}`}
                      className="mono"
                      value={tunnel ? "" : g.logins}
                      disabled={tunnel}
                      onChange={(e) => setGrant(g.key, { logins: e.target.value })}
                      placeholder={
                        tunnel ? "The target asks for its own login" : g.accessType === "k8s" ? "payments/view" : "postgres"
                      }
                      spellCheck={false}
                      required={!tunnel}
                    />
                  </div>
                </div>
                {draft.grants.length > 1 ? (
                  <button
                    type="button"
                    className="btn secondary sm"
                    style={{ marginTop: "0.5rem" }}
                    onClick={() => setDraft((d) => ({ ...d, grants: d.grants.filter((x) => x.key !== g.key) }))}
                  >
                    Remove grant {n}
                  </button>
                ) : null}
              </fieldset>
            );
          })}

          <div className="form-actions row" style={{ marginTop: "1rem", gap: "0.5rem" }}>
            <button
              type="button"
              className="btn secondary sm"
              disabled={draft.grants.length >= 50}
              onClick={() => setDraft((d) => ({ ...d, grants: [...d.grants, emptyGrant()] }))}
            >
              Add a machine grant
            </button>
            <button className="btn sm" type="submit" disabled={save.isPending}>
              {draft.id ? "Save and apply" : "Add role"}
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
