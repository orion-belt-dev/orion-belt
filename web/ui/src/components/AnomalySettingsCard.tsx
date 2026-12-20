import { useState } from "react";
import type { FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../lib/api";
import type { AnomalyPreview, AnomalySettings } from "../lib/types";
import { fmtTime, shortId } from "../lib/format";
import { useToast } from "./Toast";

const KIND_LABEL: Record<string, string> = {
  first_time_access: "First access",
  off_hours: "Off hours",
};

function kindList(kinds: string[]): string {
  return kinds.length ? kinds.map((k) => KIND_LABEL[k] || k).join(", ") : "—";
}

/**
 * Thresholds for the anomaly detector. Admins and operators can read and
 * preview them; only admins can save (the API enforces it as well).
 */
export function AnomalySettingsCard({ canSave }: { canSave: boolean }) {
  const settings = useQuery({
    queryKey: ["anomaly-settings"],
    queryFn: () => api<AnomalySettings>("/admin/anomaly-settings"),
  });
  if (settings.isLoading) return null;
  if (settings.error) {
    return (
      <div className="card">
        <h3>Anomaly thresholds</h3>
        <div className="err">{String(settings.error)}</div>
      </div>
    );
  }
  // Keyed on the saved version so the form restarts from what the server holds.
  return <AnomalySettingsForm key={settings.data?.updated_at || "defaults"} initial={settings.data || {}} canSave={canSave} />;
}

function AnomalySettingsForm({ initial, canSave }: { initial: AnomalySettings; canSave: boolean }) {
  const { toast } = useToast();
  const qc = useQueryClient();
  const [firstAccess, setFirstAccess] = useState(initial.first_access_enabled ?? true);
  const [minSensitivity, setMinSensitivity] = useState<"medium" | "high">(initial.first_access_min_sensitivity || "high");
  const [offHours, setOffHours] = useState(initial.off_hours_enabled ?? true);
  const [historyLimit, setHistoryLimit] = useState(String(initial.history_limit ?? 500));
  const [minHistory, setMinHistory] = useState(String(initial.min_history ?? 10));
  const [tolerance, setTolerance] = useState(String(initial.hour_tolerance ?? 1));
  const [preview, setPreview] = useState<AnomalyPreview | null>(null);

  function body(): AnomalySettings {
    return {
      first_access_enabled: firstAccess,
      first_access_min_sensitivity: minSensitivity,
      off_hours_enabled: offHours,
      history_limit: Number(historyLimit),
      min_history: Number(minHistory),
      hour_tolerance: Number(tolerance),
    };
  }

  const runPreview = useMutation({
    mutationFn: () => api<AnomalyPreview>("/admin/anomaly-settings/preview", { method: "POST", body: JSON.stringify(body()) }),
    onSuccess: setPreview,
    onError: (e: Error) => toast(e.message, "err"),
  });
  const save = useMutation({
    mutationFn: () => api<AnomalySettings>("/admin/anomaly-settings", { method: "PUT", body: JSON.stringify(body()) }),
    onSuccess: (saved) => {
      qc.setQueryData(["anomaly-settings"], saved);
      toast("Anomaly thresholds saved");
    },
    onError: (e: Error) => toast(e.message, "err"),
  });

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (canSave) save.mutate();
  }
  // Any edit makes an earlier preview stale.
  function edit<T>(set: (v: T) => void) {
    return (v: T) => {
      set(v);
      setPreview(null);
    };
  }

  return (
    <form className="card" onSubmit={onSubmit} aria-labelledby="anomaly-settings-title">
      <h3 id="anomaly-settings-title">Anomaly thresholds</h3>
      <p className="muted" style={{ marginTop: 0 }}>
        When a session is flagged for review. A change applies to the next session that starts.
      </p>
      <label className="check-row">
        <input type="checkbox" checked={firstAccess} onChange={(e) => edit(setFirstAccess)(e.target.checked)} />
        Flag a user's first session on a sensitive machine
      </label>
      <label className="check-row" style={{ marginTop: "0.5rem" }}>
        <input type="checkbox" checked={offHours} onChange={(e) => edit(setOffHours)(e.target.checked)} />
        Flag sessions started outside the user's usual hours
      </label>
      <div className="form-grid" style={{ marginTop: "0.75rem" }}>
        <div>
          <label className="field" htmlFor="anomaly-min-sensitivity">
            Sensitive means
          </label>
          <select
            id="anomaly-min-sensitivity"
            value={minSensitivity}
            onChange={(e) => edit(setMinSensitivity)(e.target.value as "medium" | "high")}
          >
            <option value="high">High only</option>
            <option value="medium">Medium and high</option>
          </select>
        </div>
        <div>
          <label className="field" htmlFor="anomaly-min-history">
            Sessions before off-hours is judged
          </label>
          <input id="anomaly-min-history" type="number" min={1} max={5000} required value={minHistory} onChange={(e) => edit(setMinHistory)(e.target.value)} />
        </div>
        <div>
          <label className="field" htmlFor="anomaly-tolerance">
            Hours of tolerance either side
          </label>
          <input id="anomaly-tolerance" type="number" min={0} max={6} required value={tolerance} onChange={(e) => edit(setTolerance)(e.target.value)} />
        </div>
        <div>
          <label className="field" htmlFor="anomaly-history-limit">
            Past sessions read per user
          </label>
          <input id="anomaly-history-limit" type="number" min={1} max={5000} required value={historyLimit} onChange={(e) => edit(setHistoryLimit)(e.target.value)} />
        </div>
      </div>
      <div className="row" style={{ marginTop: "0.75rem", gap: "0.75rem", alignItems: "center", flexWrap: "wrap" }}>
        <button className="btn secondary sm" type="button" disabled={runPreview.isPending} onClick={() => runPreview.mutate()}>
          Preview on recent sessions
        </button>
        {canSave ? (
          <button className="btn sm" type="submit" disabled={save.isPending}>
            Save thresholds
          </button>
        ) : (
          <span className="muted">Only admins can save changes.</span>
        )}
        {initial.updated_at ? <span className="muted">Last changed {fmtTime(initial.updated_at)}</span> : null}
      </div>
      {preview ? <PreviewResult preview={preview} /> : null}
    </form>
  );
}

function PreviewResult({ preview }: { preview: AnomalyPreview }) {
  return (
    <div style={{ marginTop: "1rem" }}>
      <output style={{ display: "block", marginBottom: "0.5rem" }}>
        Replayed {preview.sessions_checked} recent sessions. First access: {preview.current.first_time_access ?? 0} →{" "}
        {preview.proposed.first_time_access ?? 0}. Off hours: {preview.current.off_hours ?? 0} → {preview.proposed.off_hours ?? 0}.
      </output>
      {preview.changes.length === 0 ? (
        <div className="empty">No session's flags would change.</div>
      ) : (
        <section className="table-scroll" tabIndex={0} aria-label="Sessions whose flags would change">
          <table>
            <thead>
              <tr>
                <th>Started</th>
                <th>Session</th>
                <th>Now</th>
                <th>With these thresholds</th>
              </tr>
            </thead>
            <tbody>
              {preview.changes.map((c) => (
                <tr key={c.session_id}>
                  <td className="mono">{fmtTime(c.start_time)}</td>
                  <td className="mono">{shortId(c.session_id)}</td>
                  <td>{kindList(c.current)}</td>
                  <td>{kindList(c.proposed)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </section>
      )}
      {preview.changes_truncated ? <p className="muted">More sessions change than are listed.</p> : null}
    </div>
  );
}
