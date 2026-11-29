import { useState } from "react";
import type { FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../lib/api";
import { useToast } from "./Toast";
import { useAuth } from "../auth/AuthContext";
import { roleOf } from "../lib/nav";

type PrefsResponse = {
  in_app_enabled?: boolean;
  email_enabled?: boolean;
  event_types?: string[];
  allowed_channels?: string[];
  known_events?: string[];
  mandatory_events?: Record<string, string[]>;
};

type EventInfo = { label: string; detail: string; group: string; adminOnly?: boolean };

// Wording for the event types the gateway sends. An event the server lists
// but this table does not know still shows up, under "Other", by its code.
const EVENTS: Record<string, EventInfo> = {
  "access_request.approved": {
    label: "Request approved",
    detail: "An approver granted one of your access requests.",
    group: "Your access requests",
  },
  "access_request.rejected": {
    label: "Request rejected",
    detail: "An approver turned down one of your access requests.",
    group: "Your access requests",
  },
  "access_request.expired": {
    label: "Request expired",
    detail: "One of your requests ran out of time before anyone reviewed it.",
    group: "Your access requests",
  },
  "webauthn.config_disabled": {
    label: "Passkey sign-in turned off",
    detail: "The gateway started with passkeys disabled because of a configuration error.",
    group: "Gateway health",
    adminOnly: true,
  },
};

const FALLBACK_EVENTS = Object.keys(EVENTS);

function eventInfo(code: string): EventInfo {
  return EVENTS[code] ?? { label: code, detail: "", group: "Other" };
}

/**
 * The signed-in user's notification settings: which channels deliver, and
 * which events they hear about. Admin policy bounds both; the server clamps
 * what is saved, and this card shows the bounds instead of hiding them.
 */
export function NotificationPreferencesCard() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const { user } = useAuth();
  const isAdmin = roleOf(user) === "admin";
  const prefs = useQuery({
    queryKey: ["notification-prefs"],
    queryFn: () => api<PrefsResponse>("/notifications/prefs"),
  });

  const [inApp, setInApp] = useState(true);
  const [email, setEmail] = useState(false);
  const [everything, setEverything] = useState(true);
  const [chosen, setChosen] = useState<Set<string>>(new Set());
  const [saving, setSaving] = useState(false);

  // Load the form from fresh preferences (set during render, as React
  // recommends over an effect).
  const [loadedFrom, setLoadedFrom] = useState<PrefsResponse | undefined>(undefined);
  if (prefs.data && prefs.data !== loadedFrom) {
    setLoadedFrom(prefs.data);
    setInApp(prefs.data.in_app_enabled !== false);
    setEmail(Boolean(prefs.data.email_enabled));
    const types = prefs.data.event_types ?? [];
    setEverything(types.length === 0);
    setChosen(new Set(types));
  }

  const allowed = prefs.data?.allowed_channels ?? ["in_app", "email"];
  const mandatory = prefs.data?.mandatory_events ?? {};
  const required = new Set([...(mandatory.in_app ?? []), ...(mandatory.email ?? [])]);
  const inAppAllowed = allowed.includes("in_app");
  const inAppLocked = (mandatory.in_app ?? []).length > 0;

  const known = (prefs.data?.known_events?.length ? prefs.data.known_events : FALLBACK_EVENTS).filter(
    (code) => isAdmin || !eventInfo(code).adminOnly || required.has(code),
  );
  const groups = new Map<string, string[]>();
  for (const code of known) {
    const g = eventInfo(code).group;
    groups.set(g, [...(groups.get(g) ?? []), code]);
  }

  function toggle(code: string, on: boolean) {
    setChosen((prev) => {
      const next = new Set(prev);
      if (on) next.add(code);
      else next.delete(code);
      return next;
    });
  }

  async function save(e: FormEvent) {
    e.preventDefault();
    // An empty list means every event, so a chosen set always carries at
    // least one entry; required events are kept in it for that reason.
    const picked = [...new Set([...chosen, ...required])];
    if (!everything && picked.length === 0) {
      toast("Choose at least one event, or switch to all events.", "err");
      return;
    }
    setSaving(true);
    try {
      const saved = await api<{ adjusted?: boolean }>("/notifications/prefs", {
        method: "PUT",
        body: JSON.stringify({
          in_app_enabled: inApp,
          // Email is not delivered yet; the stored value is sent back as is.
          email_enabled: email,
          event_types: everything ? [] : picked,
        }),
      });
      // The server clamps preferences into the admin policy, so what was
      // stored can differ from what was submitted. Say so instead of letting
      // the controls snap back without a word.
      toast(saved.adjusted ? "Saved. Some choices were changed to fit your administrator's policy." : "Notification settings saved");
      void qc.invalidateQueries({ queryKey: ["notification-prefs"] });
    } catch (ex) {
      toast(ex instanceof Error ? ex.message : String(ex), "err");
    } finally {
      setSaving(false);
    }
  }

  if (prefs.isLoading) {
    return (
      <div className="card" aria-busy="true">
        <h2 className="card-title">Notifications</h2>
        <p className="muted">Loading your settings…</p>
      </div>
    );
  }
  if (prefs.isError) {
    return (
      <div className="card">
        <h2 className="card-title">Notifications</h2>
        <p className="err" role="alert">
          Your notification settings could not be loaded. {prefs.error instanceof Error ? prefs.error.message : ""}
        </p>
        <button type="button" className="btn secondary sm" onClick={() => void prefs.refetch()}>
          Try again
        </button>
      </div>
    );
  }

  return (
    <form className="card notif-prefs" onSubmit={(e) => void save(e)} aria-labelledby="notif-prefs-title">
      <h2 className="card-title" id="notif-prefs-title">
        Notifications
      </h2>
      <p className="muted notif-lead">Choose where Orion Belt tells you about your requests and which events you hear about.</p>

      <section className="pref-section" aria-labelledby="notif-channels">
        <h3 id="notif-channels">Where</h3>
        <div className="pref-row">
          <div>
            <span className="pref-label" id="notif-inapp-label">
              In the console
            </span>
            <span className="pref-detail" id="notif-inapp-detail">
              {!inAppAllowed
                ? "Turned off by your administrator."
                : inAppLocked
                  ? "Required by your administrator, so it stays on."
                  : "The bell in the top bar shows a count and the latest events."}
            </span>
          </div>
          <Switch
            checked={inApp && inAppAllowed}
            disabled={!inAppAllowed || inAppLocked}
            onChange={setInApp}
            labelledBy="notif-inapp-label"
            describedBy="notif-inapp-detail"
          />
        </div>
        <div className="pref-row">
          <div>
            <span className="pref-label" id="notif-email-label">
              Email <span className="pill">Not available yet</span>
            </span>
            <span className="pref-detail" id="notif-email-detail">
              Email to your own address is not sent yet. Administrators can send event emails to a team address with the email plugin.
            </span>
          </div>
          <Switch checked={false} disabled onChange={() => undefined} labelledBy="notif-email-label" describedBy="notif-email-detail" />
        </div>
      </section>

      <section className="pref-section" aria-labelledby="notif-events">
        <h3 id="notif-events">What</h3>
        <fieldset className="plain-group">
          <legend className="sr-only">Which events to receive</legend>
          <label className="choice">
            <input type="radio" name="notif-scope" checked={everything} onChange={() => setEverything(true)} />
            <span className="pref-label">Every event</span>
            <span className="pref-detail">Includes event types added in later releases.</span>
          </label>
          <label className="choice">
            <input type="radio" name="notif-scope" checked={!everything} onChange={() => setEverything(false)} />
            <span className="pref-label">Only the events I choose</span>
          </label>
        </fieldset>

        {!everything ? (
          <div className="event-groups">
            {[...groups.entries()].map(([group, codes]) => (
              <fieldset key={group} className="event-group">
                <legend>{group}</legend>
                {codes.map((code) => {
                  const info = eventInfo(code);
                  const locked = required.has(code);
                  const id = `notif-event-${code.replace(/[^a-z0-9]/gi, "-")}`;
                  return (
                    <label key={code} className={`event-item${locked ? " locked" : ""}`} htmlFor={id}>
                      <input
                        id={id}
                        type="checkbox"
                        checked={locked || chosen.has(code)}
                        disabled={locked}
                        onChange={(e) => toggle(code, e.target.checked)}
                        aria-describedby={`${id}-detail`}
                      />
                      <span className="pref-label">
                        {info.label}
                        {locked ? <span className="pill">Required</span> : null}
                      </span>
                      <span className="pref-detail" id={`${id}-detail`}>
                        {locked ? "Your administrator requires this one. " : ""}
                        {info.detail}
                      </span>
                    </label>
                  );
                })}
              </fieldset>
            ))}
          </div>
        ) : required.size > 0 ? (
          <p className="pref-detail notif-required-note">
            Your administrator requires {[...required].map((c) => eventInfo(c).label.toLowerCase()).join(", ")}.
          </p>
        ) : null}
      </section>

      <div className="row notif-actions">
        <button className="btn" type="submit" disabled={saving}>
          {saving ? "Saving…" : "Save notification settings"}
        </button>
      </div>
    </form>
  );
}

function Switch({
  checked,
  disabled,
  onChange,
  labelledBy,
  describedBy,
}: {
  checked: boolean;
  disabled?: boolean;
  onChange: (on: boolean) => void;
  labelledBy: string;
  describedBy?: string;
}) {
  return (
    <button
      type="button"
      role="switch"
      className="switch"
      aria-checked={checked}
      aria-labelledby={labelledBy}
      aria-describedby={describedBy}
      disabled={disabled}
      onClick={() => onChange(!checked)}
    >
      <span className="switch-thumb" aria-hidden="true" />
    </button>
  );
}
