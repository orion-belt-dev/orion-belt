import type { TicketPolicy } from "../lib/types";

/** The change-ticket input on access request forms, shaped by the ticket policy. */
export function TicketField({
  id,
  value,
  onChange,
  policy,
}: {
  id: string;
  value: string;
  onChange: (v: string) => void;
  policy: TicketPolicy | undefined;
}) {
  const required = !!policy?.required;
  const hintId = `${id}-hint`;
  return (
    <div>
      <label className="field" htmlFor={id}>
        Change ticket{required ? "" : " (optional)"}
      </label>
      <input
        id={id}
        className="mono"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        required={required}
        maxLength={128}
        autoComplete="off"
        spellCheck={false}
        placeholder="e.g. CHG-1234"
        aria-describedby={policy?.pattern ? hintId : undefined}
      />
      {policy?.pattern ? (
        <div id={hintId} className="muted" style={{ fontSize: "0.8rem", marginTop: "0.2rem" }}>
          Format: <code>{policy.pattern}</code>
        </div>
      ) : null}
    </div>
  );
}
