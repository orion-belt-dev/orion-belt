import { useMemo, useState } from "react";
import type { FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../lib/api";
import type { CommandCheck, CommandRule, Machine } from "../lib/types";
import { shortId } from "../lib/format";
import { formatTags, parseTags } from "../lib/tags";
import { useToast } from "./Toast";

type Draft = {
  id?: string;
  name: string;
  by: "machine" | "tags";
  machineId: string;
  tags: string;
  allow: string;
  deny: string;
};

const emptyDraft = (): Draft => ({ name: "", by: "tags", machineId: "", tags: "", allow: "", deny: "" });

// One pattern per line: patterns contain spaces, so they cannot be comma lists.
function lines(s: string): string[] {
  return s
    .split("\n")
    .map((l) => l.trim())
    .filter(Boolean);
}

function toDraft(r: CommandRule): Draft {
  return {
    id: r.id,
    name: r.name,
    by: r.machine_id ? "machine" : "tags",
    machineId: r.machine_id || "",
    tags: formatTags(r.machine_tags),
    allow: (r.allow || []).join("\n"),
    deny: (r.deny || []).join("\n"),
  };
}

function toBody(d: Draft) {
  return {
    name: d.name.trim(),
    ...(d.by === "machine" ? { machine_id: d.machineId } : { machine_tags: parseTags(d.tags) }),
    allow: lines(d.allow),
    deny: lines(d.deny),
  };
}

/**
 * Allow and deny lists for commands on machines. Admins edit; operators see
 * the rules and can check a command.
 */
export function CommandRulesCard({ canEdit, machines }: { canEdit: boolean; machines: Machine[] }) {
  const { toast } = useToast();
  const qc = useQueryClient();
  const [draft, setDraft] = useState<Draft>(emptyDraft);
  const rules = useQuery({ queryKey: ["command-rules"], queryFn: () => api<CommandRule[]>("/admin/command-rules") });
  const machineName = useMemo(() => {
    const map = new Map(machines.map((m) => [m.id, m.name]));
    return (id: string) => map.get(id) || shortId(id);
  }, [machines]);
  const refresh = () => void qc.invalidateQueries({ queryKey: ["command-rules"] });

  const save = useMutation({
    mutationFn: (d: Draft) =>
      d.id
        ? api<CommandRule>(`/admin/command-rules/${encodeURIComponent(d.id)}`, { method: "PUT", body: JSON.stringify(toBody(d)) })
        : api<CommandRule>("/admin/command-rules", { method: "POST", body: JSON.stringify(toBody(d)) }),
    onSuccess: (_, d) => {
      toast(d.id ? "Command rule saved" : "Command rule added");
      setDraft(emptyDraft());
      refresh();
    },
    onError: (e: Error) => toast(e.message, "err"),
  });
  const remove = useMutation({
    mutationFn: (r: CommandRule) => api(`/admin/command-rules/${encodeURIComponent(r.id)}`, { method: "DELETE" }),
    onSuccess: (_, r) => {
      toast(`Command rule “${r.name}” deleted`);
      if (draft.id === r.id) setDraft(emptyDraft());
      refresh();
    },
    onError: (e: Error) => toast(e.message, "err"),
  });

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (!lines(draft.allow).length && !lines(draft.deny).length) {
      toast("Add at least one allowed or denied command", "err");
      return;
    }
    save.mutate(draft);
  }

  const list = rules.data || [];
  return (
    <section className="card" aria-labelledby="command-rules-title">
      <h2 className="card-title" id="command-rules-title">
        Command rules
      </h2>
      <p className="muted" style={{ marginTop: 0 }}>
        Limit what anyone can run on a machine. Denied commands are refused before they reach it. An allow list also
        refuses interactive shells, file copies and commands with shell special characters. “*” matches anything.
      </p>

      {rules.isLoading ? (
        <p className="muted">Loading command rules…</p>
      ) : rules.error ? (
        <p className="err-text">Could not load command rules: {(rules.error as Error).message}</p>
      ) : list.length === 0 ? (
        <p className="empty">No command rules. Commands are limited only by who has a grant.</p>
      ) : (
        <section className="table-scroll" tabIndex={0} aria-label="Command rules">
          <table>
            <thead>
              <tr>
                <th>Name</th>
                <th>Applies to</th>
                <th>Allowed</th>
                <th>Denied</th>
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
                  <td>{r.name}</td>
                  <td className="mono">{r.machine_id ? machineName(r.machine_id) : `tagged ${formatTags(r.machine_tags)}`}</td>
                  <td className="mono">{(r.allow || []).join(" · ") || "—"}</td>
                  <td className="mono">{(r.deny || []).join(" · ") || "—"}</td>
                  {canEdit ? (
                    <td>
                      <div className="row" style={{ gap: "0.4rem" }}>
                        <button type="button" className="btn sm" aria-label={`Edit rule ${r.name}`} onClick={() => setDraft(toDraft(r))}>
                          Edit
                        </button>
                        <button
                          type="button"
                          className="btn secondary sm"
                          aria-label={`Delete rule ${r.name}`}
                          disabled={remove.isPending}
                          onClick={() => {
                            if (window.confirm(`Delete the command rule “${r.name}”? Its machines are no longer restricted by it.`)) remove.mutate(r);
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

      <CommandCheckForm machines={machines} />

      {canEdit ? (
        <form onSubmit={onSubmit} aria-labelledby="command-rule-form-title" style={{ marginTop: "1rem" }}>
          <h3 id="command-rule-form-title">{draft.id ? `Edit “${draft.name}”` : "Add a command rule"}</h3>
          <div className="form-grid">
            <div>
              <label className="field" htmlFor="cr-name">
                Name
              </label>
              <input id="cr-name" value={draft.name} maxLength={100} required onChange={(e) => setDraft((d) => ({ ...d, name: e.target.value }))} placeholder="payments-restart-only" autoComplete="off" />
            </div>
            <div>
              <label className="field" htmlFor="cr-by">
                Applies to
              </label>
              <select id="cr-by" value={draft.by} onChange={(e) => setDraft((d) => ({ ...d, by: e.target.value as Draft["by"] }))}>
                <option value="tags">Machines with these tags</option>
                <option value="machine">One machine</option>
              </select>
            </div>
            {draft.by === "machine" ? (
              <div>
                <label className="field" htmlFor="cr-machine">
                  Machine
                </label>
                <select id="cr-machine" value={draft.machineId} required onChange={(e) => setDraft((d) => ({ ...d, machineId: e.target.value }))}>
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
                <label className="field" htmlFor="cr-tags">
                  Tags
                </label>
                <input id="cr-tags" className="mono" value={draft.tags} required spellCheck={false} placeholder="env=prod, role=payments" onChange={(e) => setDraft((d) => ({ ...d, tags: e.target.value }))} />
              </div>
            )}
          </div>
          <div className="form-grid" style={{ marginTop: "0.75rem" }}>
            <div>
              <label className="field" htmlFor="cr-allow">
                Allowed commands, one per line
              </label>
              <textarea id="cr-allow" className="mono" rows={4} spellCheck={false} value={draft.allow} placeholder={"systemctl restart payments\nsystemctl status *"} onChange={(e) => setDraft((d) => ({ ...d, allow: e.target.value }))} />
            </div>
            <div>
              <label className="field" htmlFor="cr-deny">
                Denied commands, one per line
              </label>
              <textarea id="cr-deny" className="mono" rows={4} spellCheck={false} value={draft.deny} placeholder={"rm *\nshutdown*"} onChange={(e) => setDraft((d) => ({ ...d, deny: e.target.value }))} />
            </div>
          </div>
          <div className="form-actions row" style={{ marginTop: "1rem", gap: "0.5rem" }}>
            <button className="btn sm" type="submit" disabled={save.isPending}>
              {draft.id ? "Save rule" : "Add rule"}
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

function CommandCheckForm({ machines }: { machines: Machine[] }) {
  const [machine, setMachine] = useState("");
  const [command, setCommand] = useState("");
  const check = useMutation({
    mutationFn: () => api<CommandCheck>("/admin/command-rules/check", { method: "POST", body: JSON.stringify({ machine, command }) }),
  });
  function onSubmit(e: FormEvent) {
    e.preventDefault();
    check.mutate();
  }
  return (
    <form onSubmit={onSubmit} aria-labelledby="command-check-title" style={{ marginTop: "1rem" }}>
      <h3 id="command-check-title">Check a command</h3>
      <div className="form-grid">
        <div>
          <label className="field" htmlFor="cc-machine">
            Machine
          </label>
          <select id="cc-machine" value={machine} required onChange={(e) => { setMachine(e.target.value); check.reset(); }}>
            <option value="">Select…</option>
            {machines.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name}
              </option>
            ))}
          </select>
        </div>
        <div>
          <label className="field" htmlFor="cc-command">
            Command
          </label>
          <input id="cc-command" className="mono" value={command} spellCheck={false} placeholder="Leave empty for an interactive shell" onChange={(e) => { setCommand(e.target.value); check.reset(); }} />
        </div>
      </div>
      <div className="row" style={{ marginTop: "0.75rem", gap: "0.75rem", alignItems: "center", flexWrap: "wrap" }}>
        <button className="btn secondary sm" type="submit" disabled={check.isPending}>
          Check
        </button>
        <output>
          {check.error ? <span className="err-text">{(check.error as Error).message}</span> : null}
          {check.data ? (check.data.allowed ? "Allowed" : `Refused: ${check.data.reason}`) : null}
        </output>
      </div>
    </form>
  );
}
