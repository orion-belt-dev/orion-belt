import { useState } from "react";
import type { FormEvent } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../lib/api";
import { useTicketPolicy } from "../lib/tickets";
import type { TicketPolicy } from "../lib/types";
import { fmtTime } from "../lib/format";
import { useToast } from "./Toast";

/** Admin editor for whether access requests must name a change ticket. */
export function TicketPolicyCard() {
  const policy = useTicketPolicy();
  if (policy.isLoading) return null;
  // Keyed on the saved version so the form restarts from what the server holds.
  return <TicketPolicyForm key={policy.data?.updated_at || "unset"} initial={policy.data || {}} />;
}

function TicketPolicyForm({ initial }: { initial: TicketPolicy }) {
  const { toast } = useToast();
  const qc = useQueryClient();
  const [required, setRequired] = useState(!!initial.required);
  const [pattern, setPattern] = useState(initial.pattern || "");
  const [urlTemplate, setUrlTemplate] = useState(initial.url_template || "");

  const save = useMutation({
    mutationFn: () =>
      api<TicketPolicy>("/admin/ticket-policy", {
        method: "PUT",
        body: JSON.stringify({ required, pattern: pattern.trim(), url_template: urlTemplate.trim() }),
      }),
    onSuccess: (saved) => {
      qc.setQueryData(["ticket-policy"], saved);
      toast("Ticket policy saved");
    },
    onError: (e: Error) => toast(e.message, "err"),
  });

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    save.mutate();
  }

  return (
    <form className="card" onSubmit={onSubmit} style={{ marginTop: "1rem" }} aria-labelledby="ticket-policy-title">
      <h3 id="ticket-policy-title">Ticket policy</h3>
      <p className="muted" style={{ marginTop: 0 }}>
        Tie each access request to a change record. The ticket is stored on the request, shown here and sent to plugins
        such as jira-tickets.
      </p>
      <label className="row" style={{ gap: "0.5rem", alignItems: "center" }}>
        <input type="checkbox" checked={required} onChange={(e) => setRequired(e.target.checked)} />
        Require a ticket on every access request
      </label>
      <div className="form-grid" style={{ marginTop: "0.75rem" }}>
        <div>
          <label className="field" htmlFor="ticket-policy-pattern">
            Ticket format (regular expression)
          </label>
          <input
            id="ticket-policy-pattern"
            className="mono"
            value={pattern}
            onChange={(e) => setPattern(e.target.value)}
            placeholder="[A-Z][A-Z0-9]+-[0-9]+"
            spellCheck={false}
          />
        </div>
        <div>
          <label className="field" htmlFor="ticket-policy-url">
            Ticket link
          </label>
          <input
            id="ticket-policy-url"
            className="mono"
            value={urlTemplate}
            onChange={(e) => setUrlTemplate(e.target.value)}
            placeholder="https://example.atlassian.net/browse/{ticket}"
            spellCheck={false}
          />
        </div>
      </div>
      <div className="row" style={{ marginTop: "0.75rem", gap: "0.75rem", alignItems: "center" }}>
        <button className="btn sm" type="submit" disabled={save.isPending}>
          Save ticket policy
        </button>
        {initial.updated_at ? <span className="muted">Last changed {fmtTime(initial.updated_at)}</span> : null}
      </div>
    </form>
  );
}
