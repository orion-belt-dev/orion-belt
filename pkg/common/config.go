package common

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config represents the base configuration structure
type Config struct {
	Server    ServerConfig                      `yaml:"server"`
	Database  DatabaseConfig                    `yaml:"database,omitempty"`
	Auth      AuthConfig                        `yaml:"auth,omitempty"`
	Agent     AgentConfig                       `yaml:"agent,omitempty"`
	Recording RecordingConfig                   `yaml:"recording,omitempty"`
	SSHCA     SSHCAConfig                       `yaml:"ssh_ca,omitempty"`
	Tracing   TracingConfig                     `yaml:"tracing,omitempty"`
	Plugins   map[string]map[string]interface{} `yaml:"plugins"`
}

// TracingConfig configures optional OpenTelemetry distributed tracing across
// the gateway -> agent -> target path, exported over OTLP. Shared by the
// gateway and the agent: both need to be enabled for a trace to span the whole
// path, and either can be enabled alone.
//
// Disabled unless Enabled is true, in which case no exporter is created and no
// tracer is installed. See pkg/tracing.
type TracingConfig struct {
	Enabled bool `yaml:"enabled"`
	// Endpoint is the OTLP collector address. Empty falls back to the
	// standard OTEL_EXPORTER_OTLP_* environment variables.
	Endpoint string `yaml:"endpoint,omitempty"`
	// Protocol is the OTLP transport: grpc (default) or http.
	Protocol string `yaml:"protocol,omitempty"`
	// Insecure disables TLS to the collector (localhost / trusted network).
	Insecure bool `yaml:"insecure,omitempty"`
	// ServiceName overrides the default per-binary service name.
	ServiceName string `yaml:"service_name,omitempty"`
	// SampleRatio is the head-sampling probability from 0.0 to 1.0. Unset
	// means 1.0. Sampling is parent-based, so the gateway's decision carries
	// to the agent and multi-hop traces stay whole.
	SampleRatio float64 `yaml:"sample_ratio,omitempty"`
	// Headers are extra OTLP headers, e.g. auth for a hosted collector.
	Headers map[string]string `yaml:"headers,omitempty"`
}

// ServerConfig contains server-specific configuration
type ServerConfig struct {
	Host    string `yaml:"host"`
	Port    int    `yaml:"port"`
	APIPort int    `yaml:"api_port,omitempty"`
	// SSHHostKey is the path to the gateway's SSH host private key.
	SSHHostKey string `yaml:"ssh_host_key,omitempty"`
	// APIEndpoint is a legacy client-oriented field (often ".../api"). Prefer
	// PublicURL for the advertised UI/API origin.
	APIEndpoint string `yaml:"api_endpoint,omitempty"`
	// PublicURL is the origin browsers and clients use to reach this gateway
	// (scheme + host[:port], no path). Example: https://orion.example.com
	// or http://192.0.2.10:8080. Not a bind address — server.host is.
	PublicURL string `yaml:"public_url,omitempty"`
	// PublicSSHHost is the hostname/IP agents and SSH clients dial. Empty
	// means derive from PublicURL's host, then fall back to server.host.
	PublicSSHHost string `yaml:"public_ssh_host,omitempty"`
	// PublicSSHPort is the SSH port agents dial. Empty/0 means server.port.
	PublicSSHPort  int  `yaml:"public_ssh_port,omitempty"`
	MetricsEnabled bool `yaml:"metrics_enabled,omitempty"`
	// TrustedProxies lists reverse-proxy IPs/CIDRs whose X-Forwarded-For /
	// X-Real-IP headers the API honors for the client address. Empty means
	// trust none and use the TCP peer address, so clients can't spoof their
	// IP to dodge per-IP rate limits or falsify audit-log addresses.
	TrustedProxies []string `yaml:"trusted_proxies,omitempty"`
}

// EffectiveAPIPort returns the HTTP API listen port (default 8080).
func (s ServerConfig) EffectiveAPIPort() int {
	if s.APIPort > 0 {
		return s.APIPort
	}
	return 8080
}

// EffectiveSSHPort returns the SSH listen port (default 2222).
func (s ServerConfig) EffectiveSSHPort() int {
	if s.Port > 0 {
		return s.Port
	}
	return 2222
}

// AdvertisedURL returns the public UI/API origin with no trailing slash.
// Empty when neither PublicURL nor a usable APIEndpoint is set.
func (s ServerConfig) AdvertisedURL() string {
	if u := strings.TrimRight(strings.TrimSpace(s.PublicURL), "/"); u != "" {
		return u
	}
	ep := strings.TrimSpace(s.APIEndpoint)
	if ep == "" {
		return ""
	}
	ep = strings.TrimSuffix(ep, "/")
	ep = strings.TrimSuffix(ep, "/api")
	return strings.TrimRight(ep, "/")
}

// AdvertisedSSHHost is what agents / OpenSSH clients should dial.
func (s ServerConfig) AdvertisedSSHHost() string {
	if h := strings.TrimSpace(s.PublicSSHHost); h != "" {
		return h
	}
	if u := s.AdvertisedURL(); u != "" {
		if parsed, err := url.Parse(u); err == nil {
			if host := parsed.Hostname(); host != "" {
				return host
			}
		}
	}
	h := strings.TrimSpace(s.Host)
	if h != "" && h != "0.0.0.0" && h != "::" && h != "[::]" {
		return h
	}
	return "localhost"
}

// AdvertisedSSHPort is the SSH port agents / OpenSSH clients should dial.
func (s ServerConfig) AdvertisedSSHPort() int {
	if s.PublicSSHPort > 0 {
		return s.PublicSSHPort
	}
	return s.EffectiveSSHPort()
}

// UIURL is the console URL operators should open.
func (s ServerConfig) UIURL() string {
	if base := s.AdvertisedURL(); base != "" {
		return base + "/ui"
	}
	return fmt.Sprintf("http://localhost:%d/ui", s.EffectiveAPIPort())
}

// WebAuthnDefaultsFromPublicURL fills empty WebAuthn RPID/origins from PublicURL.
// Existing explicit values are left alone.
func (s ServerConfig) WebAuthnDefaultsFromPublicURL(wa *WebAuthnConfig) {
	if wa == nil {
		return
	}
	base := s.AdvertisedURL()
	if base == "" {
		return
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Hostname() == "" {
		return
	}
	if strings.TrimSpace(wa.RPID) == "" {
		wa.RPID = parsed.Hostname()
	}
	if len(wa.Origins) == 0 {
		wa.Origins = []string{base}
	}
}

// WebAuthnFollowPublicURL moves WebAuthn RPID/origins that were set for
// oldBase (the public URL before a change) to the current PublicURL, and
// fills empty ones. Values that never matched oldBase were chosen on purpose
// and are left alone; other origins in the list are kept.
func (s ServerConfig) WebAuthnFollowPublicURL(wa *WebAuthnConfig, oldBase string) {
	if wa == nil {
		return
	}
	base := s.AdvertisedURL()
	parsed, err := url.Parse(base)
	if base == "" || err != nil || parsed.Hostname() == "" {
		return
	}
	oldBase = strings.TrimRight(strings.TrimSpace(oldBase), "/")
	oldHost := ""
	if old, err := url.Parse(oldBase); err == nil {
		oldHost = old.Hostname()
	}

	rpid := strings.TrimSpace(wa.RPID)
	if rpid == "" || (oldHost != "" && rpid == oldHost) {
		wa.RPID = parsed.Hostname()
	}
	if len(wa.Origins) == 0 {
		wa.Origins = []string{base}
		return
	}
	for i, origin := range wa.Origins {
		if oldBase != "" && strings.TrimRight(strings.TrimSpace(origin), "/") == oldBase {
			wa.Origins[i] = base
		}
	}
}

// DatabaseConfig contains database configuration
type DatabaseConfig struct {
	Driver           string `yaml:"driver"`
	ConnectionString string `yaml:"connection_string"`
}

// AuthConfig contains authentication configuration
type AuthConfig struct {
	KeyFile               string         `yaml:"key_file,omitempty"`
	User                  string         `yaml:"user,omitempty"`
	ReBACEnabled          bool           `yaml:"rebac_enabled,omitempty"`
	AllowTempAccess       bool           `yaml:"allow_temp_access,omitempty"`
	KnownHosts            string         `yaml:"known_hosts,omitempty"`
	StrictHostKeyChecking string         `yaml:"strict_host_key_checking,omitempty"` // yes | ask | no
	JWTSecret             string         `yaml:"jwt_secret,omitempty"`
	JWTExpiryHours        int            `yaml:"jwt_expiry_hours,omitempty"`
	MFARequired           bool           `yaml:"mfa_required,omitempty"`
	RateLimitPerMinute    int            `yaml:"rate_limit_per_minute,omitempty"` // API requests per user/IP; default 600
	OpenFGA               OpenFGAConfig  `yaml:"openfga,omitempty"`
	WebAuthn              WebAuthnConfig `yaml:"webauthn,omitempty"`
	HostCAPublicKey       string         `yaml:"host_ca_public_key,omitempty"` // trusted Host CA pubkey (authorized_keys line); empty = pure TOFU
	OIDC                  OIDCConfig     `yaml:"oidc,omitempty"`
}

// OIDCConfig configures single sign-on to the web console through an OpenID
// Connect provider (authorization code flow with PKCE). A provider login is
// mapped to the local user of the same name; Provision decides whether one
// is created when there is none.
type OIDCConfig struct {
	Enabled bool `yaml:"enabled"`
	// Issuer is the provider's issuer URL; its discovery document is read
	// from <issuer>/.well-known/openid-configuration.
	Issuer       string `yaml:"issuer"`
	ClientID     string `yaml:"client_id"`
	ClientSecret string `yaml:"client_secret,omitempty"`
	// RedirectURL is registered with the provider; it must end in
	// /api/v1/public/auth/oidc/callback on this server.
	RedirectURL string `yaml:"redirect_url"`
	// Scopes requested in addition to openid. Default: profile, email.
	Scopes []string `yaml:"scopes,omitempty"`
	// UsernameClaim names the ID token claim matched against local
	// usernames. Default: preferred_username. With "email", the provider
	// must also assert email_verified.
	UsernameClaim string `yaml:"username_claim,omitempty"`
	// DisplayName labels the console's sign-in button. Default: SSO.
	DisplayName string `yaml:"display_name,omitempty"`
	// RequireAMR, when set, refuses logins whose ID token amr claim names
	// none of these methods (e.g. [mfa, hwk, otp]), so the provider must
	// have used a second factor.
	RequireAMR []string `yaml:"require_amr,omitempty"`
	// GroupsClaim names the ID token claim listing the user's groups, used
	// by provisioning rules and group mappings. Default: groups. Most
	// providers send it only when asked for a scope such as "groups".
	GroupsClaim string `yaml:"groups_claim,omitempty"`
	// Provision creates a local user on the first sign-in of someone who
	// has none.
	Provision OIDCProvisionConfig `yaml:"provision,omitempty"`
	// PollInterval, when set (at least 1m), reads each user's groups from
	// the provider again on this interval between sign-ins, with the
	// refresh token from their last sign-in, and applies the group mappings.
	// The offline_access scope is requested for it. A user whose refresh
	// token the provider refuses loses all access the mappings gave.
	PollInterval time.Duration `yaml:"poll_interval,omitempty"`
	// RefreshTokenKey encrypts the stored refresh tokens (32-byte key,
	// base64 or raw 32 characters, or a passphrase). Required with
	// PollInterval: refresh tokens are never stored in plain text.
	RefreshTokenKey string `yaml:"refresh_token_key,omitempty"`
}

// OIDCProvisionConfig decides who gets an account on first sign-in. A user
// is created only when every allow list that is set matches and no denied
// group does. At least one allow list is required, so turning provisioning
// on never admits every account the provider knows.
type OIDCProvisionConfig struct {
	Enabled bool `yaml:"enabled"`
	// AllowedDomains admits users whose verified email claim is in one of
	// these domains (exact match, case-insensitive).
	AllowedDomains []string `yaml:"allowed_domains,omitempty"`
	// AllowedGroups admits users in at least one of these groups.
	AllowedGroups []string `yaml:"allowed_groups,omitempty"`
	// DeniedGroups refuses users in any of these groups, whatever the
	// allow lists say.
	DeniedGroups []string `yaml:"denied_groups,omitempty"`
}

// WebAuthnConfig configures FIDO2/WebAuthn (YubiKey, etc.).
type WebAuthnConfig struct {
	Enabled   bool     `yaml:"enabled"`
	RPDisplay string   `yaml:"rp_display_name"` // e.g. Orion Belt
	RPID      string   `yaml:"rp_id"`           // e.g. orion.example.com
	Origins   []string `yaml:"origins"`         // e.g. https://orion.example.com
}

// OpenFGAConfig configures optional OpenFGA authorization.
type OpenFGAConfig struct {
	Enabled  bool   `yaml:"enabled"`
	APIURL   string `yaml:"api_url"`
	StoreID  string `yaml:"store_id"`
	ModelID  string `yaml:"model_id,omitempty"`
	APIToken string `yaml:"api_token,omitempty"`
	Relation string `yaml:"relation,omitempty"` // default: can_access
}

// AgentConfig contains agent-specific configuration
type AgentConfig struct {
	Name string            `yaml:"name"`
	Tags map[string]string `yaml:"tags,omitempty"`
	// Tunnels maps a tunnel protocol (rdp, vnc) to the host:port the agent
	// relays it to. Unset protocols use DefaultAgentTunnels; "off" disables
	// one. Pointing at another host lets an agent front a machine on its
	// network that cannot run one, such as a Windows desktop.
	Tunnels map[string]string `yaml:"tunnels,omitempty"`
	// Kubernetes turns the agent into a cluster's in-cluster agent.
	Kubernetes KubernetesAgentConfig `yaml:"kubernetes,omitempty"`
	// RemoteUpdate lets the gateway replace this agent's binary
	// (orion:update). On unless set to false.
	RemoteUpdate *bool `yaml:"remote_update,omitempty"`
	// AllowUnsignedUpdate accepts remote updates without a signature by the
	// Orion Belt release key, for hosts that run their own builds.
	AllowUnsignedUpdate bool `yaml:"allow_unsigned_update,omitempty"`
}

// KubernetesAgentConfig configures an agent running inside a cluster. Empty
// connection fields use the pod's service account.
type KubernetesAgentConfig struct {
	Enabled   bool   `yaml:"enabled"`
	APIServer string `yaml:"api_server,omitempty"` // default https://$KUBERNETES_SERVICE_HOST:$KUBERNETES_SERVICE_PORT
	TokenFile string `yaml:"token_file,omitempty"`
	CAFile    string `yaml:"ca_file,omitempty"`
}

// TunnelAddress returns where the agent relays protocol, or "" when it does
// not relay it.
func (c AgentConfig) TunnelAddress(protocol string) string {
	addr, set := c.Tunnels[protocol]
	if !set {
		return DefaultAgentTunnels[protocol]
	}
	if addr == "off" {
		return ""
	}
	return addr
}

// RecordingConfig contains session recording configuration
type RecordingConfig struct {
	Enabled       bool   `yaml:"enabled"`
	StoragePath   string `yaml:"storage_path"`
	RetentionDays int    `yaml:"retention_days,omitempty"`
	EncryptionKey string `yaml:"encryption_key,omitempty"` // 32-byte key, base64 or raw 32 chars
	// Compression: gzip | none (default gzip for new recordings)
	Compression string `yaml:"compression,omitempty"`
}

// SSHCAConfig configures the server-side SSH Certificate Authority: short-
// lived signed user certs replacing static pubkey login, and a Host CA
// signing the gateway's own host key plus agent identity certs.
type SSHCAConfig struct {
	Enabled bool `yaml:"enabled"`
	// MasterKey encrypts the CA private key material at rest (32-byte,
	// base64 or raw). Required whenever Enabled is true: unlike
	// Recording.EncryptionKey, there is no plaintext fallback here — the
	// blast radius of a leaked CA private key (mint certs for any
	// principal, indefinitely) is categorically worse than a leaked
	// recording, so this is deliberately not optional.
	MasterKey string `yaml:"master_key,omitempty"`
	// UserCertTTLHours is the default lifetime of an issued user cert
	// (12h when unset).
	UserCertTTLHours int `yaml:"user_cert_ttl_hours,omitempty"`
	// MaxUserCertTTLHours caps a caller-requested TTL.
	MaxUserCertTTLHours int `yaml:"max_user_cert_ttl_hours,omitempty"`
	// HostCertTTLHours is the lifetime of the gateway's own host cert and
	// of agent identity certs. Long-lived by default; renewed
	// automatically well before expiry (see pkg/ca RenewalMargin).
	HostCertTTLHours int `yaml:"host_cert_ttl_hours,omitempty"`
	// HostPrincipals lists the hostnames/IPs clients actually use to reach
	// this gateway, embedded in its own host cert. server.host is often a
	// bind-all address (0.0.0.0) and not meaningful here, so this is
	// separate; defaults to [server.host] if left empty (fine for
	// single-hostname deployments where server.host is a real address).
	HostPrincipals []string `yaml:"host_principals,omitempty"`
}

// LoadConfig loads configuration from a YAML file
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	var config Config
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	return &config, nil
}

// SaveConfig saves configuration to a YAML file
func SaveConfig(path string, config *Config) error {
	data, err := yaml.Marshal(config)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	return nil
}
