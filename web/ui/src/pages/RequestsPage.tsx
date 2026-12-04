import { useCallback, useMemo, useState } from "react";
import type { FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../lib/api";
import { isTunnel, targetField } from "../lib/access";
import type { AccessRequest, Machine } from "../lib/types";
import { Badge } from "../components/Badge";
import { fmtTime, fmtTTL, shortId } from "../lib/format";
import { useAuth } from "../auth/AuthContext";
import { canApprove, roleOf } from "../lib/nav";
import { ticketUrl, useTicketPolicy } from "../lib/tickets";
import { TicketField } from "../components/TicketField";
import { TicketPolicyCard } from "../components/TicketPolicyCard";
import { useToast } from "../components/Toast";
import { Pagination, SortTh, TableToolbar, useTableState } from "../components/DataTable";
import { useUserDirectory } from "../lib/useUserDirectory";

const DEFAULT_TTL_SECONDS = 30 * 60;

const TTL_OPTIONS = [
  { label: "15 minutes", value: 15 * 60 },
  { label: "30 minutes (default)", value: 30 * 60 },
  { label: "1 hour", value: 60 * 60 },
  { label: "4 hours", value: 4 * 60 * 60 },
  { label: "8 hours", value: 8 * 60 * 60 },
  { label: "24 hours", value: 24 * 60 * 60 },
  { label: "Unlimited", value: 0 },
];

export function RequestsPage() {
  const { user } = useAuth();
  const approve = canApprove(user);
  const { toast } = useToast();
  const qc = useQueryClient();
  const reqs = useQuery({ queryKey: ["requests"], queryFn: () => api<AccessRequest[]>("/access-requests") });
  const machines = useQuery({ queryKey: ["machines"], queryFn: () => api<Machine[]>("/machines") });
  const users = useUserDirectory();
  const table = useTableState<AccessRequest>({ pageSize: 25 });
  const [statusFilter, setStatusFilter] = useState("");
  const [machineId, setMachineId] = useState("");
  const [reason, setReason] = useState("");
  const [ticket, setTicket] = useState("");
  const ticketPolicy = useTicketPolicy();
  const [remote, setRemote] = useState("root");
  const [accessType, setAccessType] = useState("both");
  const [duration, setDuration] = useState(DEFAULT_TTL_SECONDS);
  const [ttlByRequest, setTtlByRequest] = useState<Record<string, number>>({});

  const create = useMutation({
    mutationFn: () =>
      api("/access-requests", {
        method: "POST",
        body: JSON.stringify({
          machine_id: machineId,
          // RDP and VNC targets do their own login; there is no remote user to name.
          remote_users: isTunnel(accessType) ? [] : [remote],
          access_type: accessType,
          reason,
          duration,
          ticket_ref: ticket.trim() || undefined,
        }),
      }),
    onSuccess: () => {
      toast("Request submitted");
      setReason("");
      setTicket("");
      void qc.invalidateQueries({ queryKey: ["requests"] });
    },
    onError: (e: Error) => toast(e.message, "err"),
  });

  function ttlFor(r: AccessRequest): number {
    return ttlByRequest[r.id] ?? r.duration ?? DEFAULT_TTL_SECONDS;
  }

  function approveRequest(r: AccessRequest) {
    void api(`/admin/access-requests/${r.id}/approve`, {
      method: "POST",
      body: JSON.stringify({ duration: ttlFor(r) }),
    })
      .then(() => {
        toast("Approved");
        void qc.invalidateQueries({ queryKey: ["requests"] });
      })
      .catch((e: Error) => toast(e.message, "err"));
  }

  function rejectRequest(id: string) {
    void api(`/admin/access-requests/${id}/reject`, { method: "POST" })
      .then(() => {
        toast("Rejected");
        void qc.invalidateQueries({ queryKey: ["requests"] });
      })
      .catch((e: Error) => toast(e.message, "err"));
  }

  const userName = useCallback(
    (id: string) => users.data?.find((u) => u.id === id)?.username || shortId(id),
    [users.data],
  );
  const machineName = useCallback(
    (id: string) => machines.data?.find((m) => m.id === id)?.name || shortId(id),
    [machines.data],
  );

  function onCreate(e: FormEvent) {
    e.preventDefault();
    create.mutate();
  }

  const filtered = useMemo(() => {
    let rows = reqs.data || [];
    if (statusFilter) rows = rows.filter((r) => r.status === statusFilter);
    return rows;
  }, [reqs.data, statusFilter]);

  const processRows = table.process;
  const processed = useMemo(() => {
    return processRows(
      filtered,
      (r, key) => {
        if (key === "user") return userName(r.user_id);
        if (key === "machine") return machineName(r.machine_id);
        if (key === "status") return r.status || "";
        if (key === "created") return r.requested_at ? new Date(r.requested_at).getTime() : 0;
        return "";
      },
      (r) =>
        `${userName(r.user_id)} ${machineName(r.machine_id)} ${(r.remote_users || []).join(" ")} ${r.status || ""} ${r.reason || ""} ${r.ticket_ref || ""}`,
    );
  }, [filtered, processRows, userName, machineName]);

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Access requests</h1>
          <p>Pending and past access asks.</p>
        </div>
      </div>
      <form className="card" onSubmit={onCreate} style={{ marginBottom: "1rem" }}>
        <h3>New request</h3>
        <div className="form-grid">
          <div>
            <label className="field" htmlFor="requests-machine">Machine</label>
            <select id="requests-machine" value={machineId} onChange={(e) => setMachineId(e.target.value)} required>
              <option value="">Select…</option>
              {(machines.data || []).map((m) => (
                <option key={m.id} value={m.id}>
                  {m.name}
                </option>
              ))}
            </select>
          </div>
          <div>
            <label className="field" htmlFor="request-remote-user">
              {targetField(accessType, false).label}
            </label>
            <input
              id="request-remote-user"
              value={isTunnel(accessType) ? "" : remote}
              onChange={(e) => setRemote(e.target.value)}
              disabled={isTunnel(accessType)}
              placeholder={targetField(accessType, false).placeholder}
            />
          </div>
          <div>
            <label className="field" htmlFor="requests-access-type">Access type</label>
            <select id="requests-access-type" value={accessType} onChange={(e) => setAccessType(e.target.value)}>
              <option value="ssh">ssh</option>
              <option value="scp">scp</option>
              <option value="both">both (ssh + scp)</option>
              <option value="rdp">rdp</option>
              <option value="vnc">vnc</option>
              <option value="k8s">k8s</option>
            </select>
          </div>
          <div>
            <label className="field" htmlFor="requests-reason">Reason</label>
            <input id="requests-reason" value={reason} onChange={(e) => setReason(e.target.value)} required />
          </div>
          <TicketField id="requests-ticket" value={ticket} onChange={setTicket} policy={ticketPolicy.data} />
          <div>
            <label className="field" htmlFor="requests-access-duration">Access duration</label>
            <select id="requests-access-duration" value={duration} onChange={(e) => setDuration(Number(e.target.value))}>
              {TTL_OPTIONS.map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
            </select>
          </div>
        </div>
        <button className="btn sm" type="submit" style={{ marginTop: "0.75rem" }}>
          Submit
        </button>
      </form>
      <div className="card">
        <TableToolbar query={table.query} onQuery={table.setQuery} placeholder="Filter requests…">
          <select
            value={statusFilter}
            onChange={(e) => {
              setStatusFilter(e.target.value);
              table.setPage(0);
            }}
            aria-label="Filter by status"
          >
            <option value="">All statuses</option>
            <option value="pending">pending</option>
            <option value="approved">approved</option>
            <option value="rejected">rejected</option>
          </select>
        </TableToolbar>
        <section className="table-scroll" tabIndex={0} aria-label="Access requests">
          <table>
            <thead>
              <tr>
                <SortTh label="User" col="user" sortKey={table.sortKey} sortDir={table.sortDir} onSort={table.toggleSort} />
                <SortTh label="Machine" col="machine" sortKey={table.sortKey} sortDir={table.sortDir} onSort={table.toggleSort} />
                <th>Remote</th>
                <th>Access</th>
                <SortTh label="Status" col="status" sortKey={table.sortKey} sortDir={table.sortDir} onSort={table.toggleSort} />
                <th>Ticket</th>
                <th>TTL</th>
                <SortTh label="Created" col="created" sortKey={table.sortKey} sortDir={table.sortDir} onSort={table.toggleSort} />
                <th><span className="sr-only">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              {processed.rows.map((r) => (
                <tr key={r.id}>
                  <td>{userName(r.user_id)}</td>
                  <td>{machineName(r.machine_id)}</td>
                  <td className="mono">{(r.remote_users || []).join(", ")}</td>
                  <td>
                    <Badge status={r.access_type || "both"}>{r.access_type || "both"}</Badge>
                  </td>
                  <td>
                    <Badge status={r.status}>{r.status}</Badge>
                    {r.risk_decision && r.risk_decision.outcome !== "manual" ? (
                      <div className="muted" title={r.risk_decision.reasons.join("; ")}>
                        {r.risk_decision.outcome === "escalate" ? "escalated: admin approval" : "auto-approved by policy"}
                      </div>
                    ) : null}
                  </td>
                  <td className="mono">
                    <TicketLink ticket={r.ticket_ref} href={ticketUrl(ticketPolicy.data, r.ticket_ref)} />
                  </td>
                  <td className="mono">
                    {r.status === "approved" && r.expires_at ? `until ${fmtTime(r.expires_at)}` : fmtTTL(r.duration)}
                  </td>
                  <td className="mono">
                    {fmtTime(r.requested_at)}
                    {r.risk_signals ? (
                      <div className="muted" title={r.risk_signals.device || undefined}>
                        {r.risk_signals.source_ip || "unknown source"} · {r.risk_signals.target_sensitivity} sensitivity
                        {r.risk_signals.mfa_enrolled ? "" : " · no MFA"}
                      </div>
                    ) : null}
                  </td>
                  <td>
                    {approve && r.status === "pending" ? (
                      <div className="row">
                        <select
                          aria-label="Approve for"
                          value={ttlFor(r)}
                          onChange={(e) => setTtlByRequest((m) => ({ ...m, [r.id]: Number(e.target.value) }))}
                          style={{ maxWidth: "9.5rem" }}
                        >
                          {TTL_OPTIONS.map((o) => (
                            <option key={o.value} value={o.value}>
                              {o.label}
                            </option>
                          ))}
                        </select>
                        <button type="button" className="btn sm" onClick={() => approveRequest(r)}>
                          Approve
                        </button>
                        <button type="button" className="btn secondary sm" onClick={() => rejectRequest(r.id)}>
                          Reject
                        </button>
                      </div>
                    ) : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </section>
        <Pagination
          page={processed.page}
          pageCount={processed.pageCount}
          total={processed.total}
          pageSize={table.pageSize}
          onPage={table.setPage}
        />
      </div>
      {roleOf(user) === "admin" ? <TicketPolicyCard /> : null}
    </>
  );
}

function TicketLink({ ticket, href }: { ticket?: string; href: string }) {
  if (!ticket) return <span className="muted">—</span>;
  if (!href) return <>{ticket}</>;
  return (
    <a href={href} target="_blank" rel="noopener noreferrer">
      {ticket}
    </a>
  );
}
