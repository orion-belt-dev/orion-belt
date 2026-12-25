export type Role = "admin" | "operator" | "auditor" | "user";

export type User = {
  id: string;
  username: string;
  email: string;
  is_admin?: boolean;
  role?: string;
  mfa_enabled?: boolean;
  webauthn_enabled?: boolean;
  password_set?: boolean;
  must_set_password?: boolean;
  public_key?: string;
};

export type Machine = {
  id: string;
  name: string;
  hostname: string;
  port: number;
  is_active?: boolean;
  admin_state?: "active" | "paused" | "revoked" | "archived";
  tags?: Record<string, string>;
  agent_id?: string;
  last_seen_at?: string | null;
};

export type Session = {
  id: string;
  user_id: string;
  machine_id: string;
  remote_user?: string;
  source?: string;
  start_time?: string;
  end_time?: string | null;
  recording_path?: string;
  status?: string;
};

export type AccessRequest = {
  id: string;
  user_id: string;
  machine_id: string;
  remote_users?: string[];
  access_type?: string;
  reason?: string;
  status?: string;
  duration?: number;
  requested_at?: string;
  reviewed_at?: string | null;
  created_at?: string;
  expires_at?: string | null;
  risk_signals?: RiskSignals;
  risk_decision?: RiskDecision;
  ticket_ref?: string;
};

// An admin-defined, named capability; every edit adds a version.
export type CapabilityTarget = {
  machine_id?: string;
  machine_tags?: Record<string, string>;
  access_type: string;
  remote_users?: string[];
  commands?: string[];
};

export type IdPGrant = {
  machine_id?: string;
  machine_tags?: Record<string, string>;
  access_type: string;
  remote_users?: string[];
};

export type AccessRoleMember = {
  role_id: string;
  user_id: string;
  source: "direct" | "idp";
  assigned_by?: string;
  assigned_at: string;
};

export type AccessRole = {
  id: string;
  name: string;
  description?: string;
  grants: IdPGrant[];
  members: AccessRoleMember[];
  created_by?: string;
  created_at: string;
  updated_at: string;
};

export type IdPGroupMapping = {
  id: string;
  group: string;
  role?: string;
  grant?: IdPGrant;
  access_role_id?: string;
  created_by?: string;
  created_at: string;
  updated_at: string;
};

export type CapabilityDefinition = {
  id: string;
  name: string;
  description?: string;
  targets: CapabilityTarget[];
  relationships?: string[];
  version: number;
  archived_at?: string;
  created_at: string;
  created_by?: string;
  updated_at: string;
  updated_by?: string;
};

export type CapabilityVersion = Omit<CapabilityDefinition, "id" | "archived_at" | "updated_at" | "updated_by"> & {
  definition_id: string;
};

// Whether access requests must name a change ticket, and how to link one.
export type AnomalySettings = {
  first_access_enabled?: boolean;
  first_access_min_sensitivity?: "medium" | "high";
  off_hours_enabled?: boolean;
  history_limit?: number;
  min_history?: number;
  hour_tolerance?: number;
  updated_at?: string;
  updated_by?: string;
};

export type AnomalyPreview = {
  sessions_checked: number;
  current: Record<string, number>;
  proposed: Record<string, number>;
  changes: { session_id: string; user_id: string; machine_id: string; start_time: string; current: string[]; proposed: string[] }[];
  changes_truncated: boolean;
};

export type CommandRule = {
  id: string;
  name: string;
  machine_id?: string;
  machine_tags?: Record<string, string>;
  allow?: string[];
  deny?: string[];
  created_by?: string;
  created_at: string;
  updated_at: string;
};

export type CommandCheck = { allowed: boolean; reason?: string; rule_ids?: string[] };

export type TicketPolicy = {
  required?: boolean;
  pattern?: string;
  url_template?: string;
  updated_at?: string;
  updated_by?: string;
};

// How the risk policy routed a request, and why.
export type RiskDecision = {
  outcome: "manual" | "auto_approve" | "escalate";
  reasons: string[];
};

// Captured when an access request is made, as input for risk-based approval.
export type RiskSignals = {
  source_ip?: string;
  device?: string;
  auth_method?: string;
  mfa_enrolled: boolean;
  hour_utc: number;
  weekday: string;
  target_sensitivity: "low" | "medium" | "high" | "unset";
  collected_at: string;
};

// What the logged-in user could ask for, and why it is being offered.
export type CapabilityStatus = "granted" | "pending" | "requestable";
export type CapabilitySource = "grant" | "request" | "session" | "tag" | "directory";

export type Capability = {
  id: string;
  machine_id: string;
  machine_name: string;
  hostname?: string;
  port?: number;
  machine_active: boolean;
  tags?: Record<string, string>;
  remote_user: string; // "" means any login the approver allows
  access_type: string;
  status: CapabilityStatus;
  source: CapabilitySource;
  reason: string;
  permission_id?: string;
  request_id?: string;
  expires_at?: string | null;
  last_used_at?: string | null;
};

export type CapabilityCatalog = {
  user_id: string;
  scope: "related" | "all";
  generated_at: string;
  truncated?: boolean;
  capabilities: Capability[];
};

// A session flagged as unusual for review; it was not blocked.
export type AccessAnomaly = {
  id: string;
  kind: "first_time_access" | "off_hours" | string;
  signal: string;
  user_id: string;
  machine_id?: string;
  machine?: string;
  remote_user?: string;
  session_id?: string;
  ip_address?: string;
  flagged_at: string;
};

export type AccessLink = {
  relation: "role" | "grant" | "access_request" | "openfga" | "none";
  ref?: string;
  holds: boolean;
  detail: string;
  via?: string;
  reason?: string;
  granted_by?: string;
  at?: string;
  expires_at?: string;
};

export type AccessExplanation = {
  allowed: boolean;
  summary: string;
  user_id: string;
  username: string;
  machine_id: string;
  machine: string;
  access_type: string;
  remote_user: string;
  chain: AccessLink[];
};

export type UsageDashboard = {
  window_hours: number;
  from: string;
  to: string;
  generated_at: string;
  access_volume: {
    sessions_total: number;
    sessions_active: number;
    requests_total: number;
    requests_pending: number;
    requests_approved: number;
    requests_rejected: number;
  };
  approval_latency: {
    sample_size: number;
    average_seconds: number;
    p50_seconds: number;
    p95_seconds: number;
  };
  top_targets: Array<{
    machine_id: string;
    machine_name: string;
    session_count: number;
  }>;
};

export type AuditLog = {
  id: string;
  user_id?: string;
  action: string;
  resource?: string;
  ip_address?: string;
  timestamp?: string;
  metadata?: Record<string, unknown>;
};

export type PluginConfigField = {
  key: string;
  label: string;
  type: "string" | "bool" | "int" | "object";
  secret?: boolean;
  destination?: boolean; // decides where secrets are sent; a new host needs them entered again
  required?: boolean;
  placeholder?: string;
  help?: string;
  fields?: PluginConfigField[]; // present when type === "object"
};

export type PluginInfo = {
  name: string;
  version: string;
  enabled: boolean;
  configured: boolean;
  last_error?: string;
  config: Record<string, unknown>;
  has_webhook: boolean;
  schema?: PluginConfigField[];
};

export type VersionInfo = {
  version?: string;
  commit?: string;
  date?: string;
  display?: string;
};

export type Permission = {
  id: string;
  user_id: string;
  machine_id: string;
  access_type: string;
  remote_users?: string[];
  granted_by?: string;
  granted_at?: string;
  expires_at?: string | null;
};

export type Notification = {
  id: string;
  user_id: string;
  type: string;
  title: string;
  body?: string;
  metadata?: Record<string, unknown>;
  read_at?: string | null;
  created_at?: string;
};

export class ApiError extends Error {
  status: number;
  data: unknown;
  constructor(message: string, status: number, data: unknown) {
    super(message);
    this.status = status;
    this.data = data;
  }
}

export type EffectiveAccess = {
  user_id: string;
  username: string;
  machine_id: string;
  machine_name: string;
  access_type: string; // "*" from a role
  remote_users?: string[] | null;
  source: string; // role:<role> | permission:<id>
  expires_at?: string | null;
};

export type BulkResult = {
  granted?: number;
  revoked?: number;
  failed: { user_id?: string; machine_id?: string; permission_id?: string; error: string }[];
};
