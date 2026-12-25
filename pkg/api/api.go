package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/orion-belt-dev/orion-belt/docs/openapi"
	"github.com/orion-belt-dev/orion-belt/internal/livesessions"
	"github.com/orion-belt-dev/orion-belt/pkg/apperr"
	"github.com/orion-belt-dev/orion-belt/pkg/auth"
	"github.com/orion-belt-dev/orion-belt/pkg/ca"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
	"github.com/orion-belt-dev/orion-belt/pkg/metrics"
	"github.com/orion-belt-dev/orion-belt/pkg/plugin"
	"github.com/orion-belt-dev/orion-belt/pkg/recording"
	"github.com/orion-belt-dev/orion-belt/pkg/version"
	"github.com/orion-belt-dev/orion-belt/web"
	"golang.org/x/crypto/ssh"
)

// APIServer provides REST API endpoints
type APIServer struct {
	store           database.Store
	authService     *auth.AuthService
	jwt             *auth.JWTManager
	pluginManager   *plugin.Manager
	logger          *common.Logger
	router          *gin.Engine
	rateLimiter     *rateLimiter
	publicLimiter   *rateLimiter
	agentCommander  AgentCommander
	kubeReconciler  KubeReconciler
	mfaRequired     bool
	recordingCrypt  *recording.Crypto
	recorder        *recording.Recorder
	webAuthn        *webauthn.WebAuthn
	oidc            *oidcLogin
	// idpMu serializes group and access role syncs, so a sign-in, a
	// mapping change and a role change cannot both create the same grant.
	idpMu sync.Mutex
	// webAuthnConfigErr is set when auth.webauthn.enabled was true but
	// library init failed (bad rp_id / origins). Surfaced as an in-app
	// notification so admins see it when they open the console.
	webAuthnConfigErr string
	webAuthnConfigRPID string
	terminalBridge     TerminalBridge
	ca              *ca.Authority
	challenges      *challengeStore
	bootstrap       *bootstrapStore
	passwordTickets *passwordTicketStore
	serverCfg       common.ServerConfig

	// webSessions are the live web terminals, ended and waited for on
	// Shutdown.
	webSessions livesessions.Tracker

	// The HTTP server Start runs, kept for Shutdown.
	httpMu     sync.Mutex
	httpSrv    *http.Server
	httpClosed bool
}

// AgentCommander sends control commands to connected agents.
type AgentCommander interface {
	SendAgentCommand(machineID, command string) ([]byte, error)
	ListConnectedAgents() []string
	DisconnectAgent(machineID string) error
}

// Options configures optional API server dependencies.
type Options struct {
	JWTSecret          string
	JWTExpiryHours     int
	PluginManager      *plugin.Manager
	AgentCommander     AgentCommander
	MetricsEnabled     bool
	MFARequired        bool
	RecordingCrypt     *recording.Crypto
	Recorder           *recording.Recorder
	WebAuthn           *webauthn.WebAuthn
	// WebAuthnConfigError is a human-readable reason WebAuthn was disabled at
	// startup despite auth.webauthn.enabled (empty when healthy / not enabled).
	WebAuthnConfigError string
	WebAuthnConfigRPID  string
	TerminalBridge      TerminalBridge
	RateLimitPerMinute int
	CA                 *ca.Authority
	// Server is the gateway's server.* config block (advertise URLs for UI/agents).
	Server common.ServerConfig
	// OIDC is auth.oidc: single sign-on to the web console.
	OIDC common.OIDCConfig
}

// NewAPIServer creates a new API server
func NewAPIServer(store database.Store, authService *auth.AuthService, logger *common.Logger, opts ...Options) *APIServer {
	gin.SetMode(gin.ReleaseMode)

	var opt Options
	if len(opts) > 0 {
		opt = opts[0]
	}

	ttl := time.Duration(opt.JWTExpiryHours) * time.Hour
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}

	rateLimit := opt.RateLimitPerMinute
	if rateLimit <= 0 {
		rateLimit = 600 // SPA-friendly default (was 60; too low for /ui)
	}

	api := &APIServer{
		store:           store,
		authService:     authService,
		jwt:             auth.NewJWTManager(opt.JWTSecret, ttl),
		pluginManager:   opt.PluginManager,
		agentCommander:  opt.AgentCommander,
		logger:          logger,
		router:          gin.New(),
		rateLimiter:     newRateLimiter(rateLimit, time.Minute),
		publicLimiter:   newRateLimiter(publicAuthRateLimitPerMinute, time.Minute),
		mfaRequired:     opt.MFARequired,
		recordingCrypt:  opt.RecordingCrypt,
		recorder:        opt.Recorder,
		webAuthn:           opt.WebAuthn,
		webAuthnConfigErr:  strings.TrimSpace(opt.WebAuthnConfigError),
		webAuthnConfigRPID: strings.TrimSpace(opt.WebAuthnConfigRPID),
		terminalBridge:     opt.TerminalBridge,
		ca:              opt.CA,
		challenges:      newChallengeStore(),
		bootstrap:       newBootstrapStore(),
		passwordTickets: newPasswordTicketStore(),
		serverCfg:       opt.Server,
	}

	if login, err := newOIDCLogin(opt.OIDC); err != nil {
		logger.Error("Single sign-on disabled: %v", err)
	} else {
		api.oidc = login
	}

	// Gin trusts X-Forwarded-For from every peer by default, which makes
	// ClientIP() — and so per-IP rate limits and audit IPs — attacker-chosen.
	if err := api.router.SetTrustedProxies(opt.Server.TrustedProxies); err != nil {
		logger.Error("Invalid server.trusted_proxies %v: %v; trusting no proxies", opt.Server.TrustedProxies, err)
		_ = api.router.SetTrustedProxies(nil)
	}

	api.router.Use(gin.Recovery())
	api.router.Use(securityHeadersMiddleware(opt.Server.PublicURL))
	api.router.Use(bodyLimitMiddleware())
	api.router.Use(api.loggingMiddleware())
	api.router.Use(api.metricsMiddleware())
	api.setupRoutes(opt.MetricsEnabled)

	return api
}

// SetTerminalBridge wires web terminal / file browser after construction.
func (s *APIServer) SetTerminalBridge(b TerminalBridge) {
	s.terminalBridge = b
}

// SetAgentCommander wires remote agent control after the server is constructed.
func (s *APIServer) SetAgentCommander(c AgentCommander) {
	s.agentCommander = c
}

// setupRoutes configures all API routes
func (s *APIServer) setupRoutes(metricsEnabled bool) {
	// Health check endpoint
	s.router.GET("/health", func(c *gin.Context) {
		c.JSON(200, gin.H{
			"status":  "healthy",
			"service": "orion-belt-api",
			"version": version.Info(),
		})
	})

	s.router.GET("/api/v1/version", func(c *gin.Context) {
		c.JSON(200, version.Info())
	})

	// Advertised addresses for UI / agent install defaults (not bind addresses).
	s.router.GET("/api/v1/gateway-info", s.gatewayInfo)

	s.router.GET("/api/v1/openapi.yaml", func(c *gin.Context) {
		c.Header("Cache-Control", "public, max-age=300")
		c.Data(http.StatusOK, "application/yaml; charset=utf-8", openapi.Spec)
	})
	s.router.GET("/api/v1/openapi.json", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"message": "Use /api/v1/openapi.yaml for the full OpenAPI 3.0 specification",
			"yaml":    "/api/v1/openapi.yaml",
			"docs":    "https://github.com/orion-belt-dev/orion-belt/blob/master/docs/openapi/openapi.yaml",
		})
	})

	if metricsEnabled {
		s.router.GET("/metrics", gin.WrapH(metrics.Default.Handler()))
	}

	web.Register(s.router)

	v1 := s.router.Group("/api/v1")

	// Inbound plugin webhooks (e.g. chat-platform interaction callbacks).
	// Unauthenticated at this layer; each plugin verifies its own caller.
	// Kept off the auth rate limiter below so chat-platform bursts aren't
	// throttled alongside login attempts.
	webhooks := v1.Group("/public")
	webhooks.Any("/plugins/:name/*proxyPath", s.pluginWebhook)

	// Public endpoints. These take unauthenticated credential guesses
	// (password, TOTP, signatures), so they get a per-IP limit of their own.
	public := v1.Group("/public")
	public.Use(s.publicRateLimitMiddleware())
	{
		public.POST("/register/agent", s.registerAgent)
		public.POST("/register/client", s.registerClient)
		public.POST("/auth/challenge", s.issueChallenge)
		public.POST("/auth/browser-bootstrap/redeem", s.redeemBrowserBootstrap)
		public.POST("/login", s.login)
		public.POST("/login/key", s.loginWithKey)
		public.POST("/login/token", s.loginJWT)
		public.GET("/auth/oidc", s.getOIDCInfo)
		public.GET("/auth/oidc/login", s.startOIDCLogin)
		public.GET("/auth/oidc/callback", s.oidcCallback)
	}

	// Protected endpoints
	protected := v1.Group("/")
	protected.Use(s.authMiddleware())
	protected.Use(s.rateLimitMiddleware())
	{
		// Authentication & current user
		protected.POST("/logout", s.logout)
		protected.GET("/auth/me", s.getCurrentUser)

		// API Key management
		protected.POST("/api-keys", s.createAPIKey)
		protected.GET("/api-keys", s.listAPIKeys)
		protected.POST("/api-keys/:id/revoke", s.revokeAPIKey)
		protected.DELETE("/api-keys/:id", s.deleteAPIKey)

		// User management
		protected.GET("/users", s.listUsers)
		protected.GET("/users/:id", s.getUser)

		// Machine management
		protected.GET("/machines", s.listMachines)
		protected.GET("/machines/:id", s.getMachine)

		// Permission management
		protected.GET("/permissions/user/:id", s.getUserPermissions)
		protected.GET("/permissions/machine/:id", s.getMachinePermissions)

		// What the caller could ask for, given their current relationships
		protected.GET("/capabilities", s.listCapabilities)

		// Why a user can or cannot reach a machine as a given account
		protected.GET("/access/explain", s.explainAccess)

		// Access request management
		protected.GET("/access-requests", s.listAccessRequests)
		protected.POST("/access-requests", s.createAccessRequest)
		protected.GET("/access-requests/:id", s.getAccessRequest)
		protected.GET("/ticket-policy", s.getTicketPolicy)
		protected.GET("/capability-definitions", s.listCapabilityDefinitions)
		protected.GET("/capability-definitions/:id", s.getCapabilityDefinition)
		protected.GET("/capability-definitions/:id/versions", s.listCapabilityVersions)
		protected.GET("/capability-definitions/:id/versions/:version", s.getCapabilityVersion)

		// Session management
		protected.GET("/sessions", s.listSessions)
		protected.GET("/sessions/active", s.listActiveSessions)
		protected.GET("/sessions/:id", s.getSession)
		protected.GET("/sessions/:id/content", s.getSessionContent)

		// Audit logs
		protected.GET("/audit-logs", s.listAuditLogs)
		protected.GET("/reports/:name/export", s.exportReport)
		protected.GET("/dashboard/usage", s.usageDashboard)
		protected.GET("/anomalies", s.listAnomalies)

		// Notifications (in-app, scoped to the authenticated user)
		protected.GET("/notifications", s.listNotifications)
		protected.GET("/notifications/unread-count", s.unreadNotificationCount)
		protected.POST("/notifications/:id/read", s.markNotificationRead)
		protected.POST("/notifications/read-all", s.markAllNotificationsRead)
		protected.GET("/notifications/prefs", s.getNotificationPrefs)
		protected.PUT("/notifications/prefs", s.putNotificationPrefs)

		// First-run / operator setup checklist
		protected.GET("/setup/status", s.adminMiddleware(), s.setupStatus)

		// Browser session bootstrap (see `osh login`)
		protected.POST("/auth/browser-bootstrap", s.issueBrowserBootstrap)

		// MFA + password+TOTP login
		s.registerMFARoutes(protected)
		s.registerPasswordRoutes(protected, public)

		// WebAuthn / FIDO2, terminal, files, SSH keys
		s.registerWebAuthnRoutes(protected, public)
		s.registerTerminalRoutes(protected)
	}

	// Admin-only endpoints
	admin := v1.Group("/admin")
	admin.Use(s.authMiddleware())
	admin.Use(s.adminMiddleware())
	{
		// User management
		admin.POST("/users", s.createUser)
		admin.PUT("/users/:id", s.updateUser)
		admin.DELETE("/users/:id", s.deleteUser)

		// Machine management
		admin.POST("/machines", s.createMachine)
		admin.PUT("/machines/:id", s.updateMachine)
		admin.DELETE("/machines/:id", s.deleteMachine)
		admin.GET("/machines/:id/kubernetes/reconcile", s.kubeReconcile)
		admin.POST("/machines/:id/kubernetes/reconcile", s.kubeReconcile)

		// Notification policy (bounds for per-user preferences)
		admin.GET("/risk-policy", s.getRiskPolicy)
		admin.PUT("/risk-policy", s.putRiskPolicy)
		admin.GET("/anomaly-settings", s.getAnomalySettings)
		admin.PUT("/anomaly-settings", s.putAnomalySettings)
		admin.POST("/anomaly-settings/preview", s.previewAnomalySettings)
		admin.GET("/command-rules", s.listCommandRules)
		admin.POST("/command-rules", s.createCommandRule)
		admin.POST("/command-rules/check", s.checkCommandRule)
		admin.PUT("/command-rules/:id", s.updateCommandRule)
		admin.DELETE("/command-rules/:id", s.deleteCommandRule)
		admin.GET("/access-roles", s.listAccessRoles)
		admin.POST("/access-roles", s.createAccessRole)
		admin.GET("/access-roles/:id", s.getAccessRole)
		admin.PUT("/access-roles/:id", s.updateAccessRole)
		admin.DELETE("/access-roles/:id", s.deleteAccessRole)
		admin.PUT("/access-roles/:id/members/:user_id", s.addAccessRoleMember)
		admin.DELETE("/access-roles/:id/members/:user_id", s.removeAccessRoleMember)
		admin.PUT("/ticket-policy", s.putTicketPolicy)
		admin.POST("/capability-definitions", s.createCapabilityDefinition)
		admin.PUT("/capability-definitions/:id", s.updateCapabilityDefinition)
		admin.DELETE("/capability-definitions/:id", s.archiveCapabilityDefinition)
		admin.GET("/idp-group-mappings", s.listIdPGroupMappings)
		admin.POST("/idp-group-mappings", s.createIdPGroupMapping)
		admin.PUT("/idp-group-mappings/:id", s.updateIdPGroupMapping)
		admin.DELETE("/idp-group-mappings/:id", s.deleteIdPGroupMapping)
		admin.GET("/notifications/policy", s.getNotificationPolicy)
		admin.PUT("/notifications/policy", s.putNotificationPolicy)

		// Notification copy (admin-editable per-event templates)
		admin.GET("/notifications/templates", s.listNotificationTemplates)
		admin.PUT("/notifications/templates/:event", s.putNotificationTemplate)
		admin.DELETE("/notifications/templates/:event", s.deleteNotificationTemplate)

		// Permission management
		admin.GET("/permissions", s.listAllPermissions)
		admin.POST("/permissions", s.grantPermission)
		admin.POST("/permissions/bulk", s.bulkGrantPermissions)
		admin.POST("/permissions/bulk-revoke", s.bulkRevokePermissions)
		admin.GET("/permissions/effective", s.effectivePermissions)
		admin.PATCH("/permissions/:id", s.updatePermission)
		admin.DELETE("/permissions/:id", s.revokePermission)

		// Access request management
		admin.GET("/access-requests/pending", s.listPendingAccessRequests)
		admin.POST("/access-requests/:id/approve", s.approveAccessRequest)
		admin.POST("/access-requests/:id/reject", s.rejectAccessRequest)

		// Plugin management
		admin.GET("/plugins", s.listPlugins)
		admin.PUT("/plugins/:name/config", s.updatePluginConfig)
		admin.POST("/plugins/:name/enable", s.enablePlugin)
		admin.POST("/plugins/:name/disable", s.disablePlugin)

		// Agent remote management
		admin.GET("/agents/connected", s.listConnectedAgents)
		admin.POST("/agents/:machine_id/command", s.sendAgentCommand)
		admin.POST("/agents/:machine_id/disconnect", s.disconnectAgent)
		admin.POST("/agents/install-script", s.generateAgentInstallScript)
	}

	// SSH Certificate Authority (cert issuance/trust lookup on `protected`,
	// lifecycle management on `admin`)
	s.registerSSHCARoutes(protected, admin)
}

// RegisterAgentRequest represents an agent registration request
type RegisterAgentRequest struct {
	Name      string            `json:"name" binding:"required"`
	Hostname  string            `json:"hostname" binding:"required"`
	Port      int               `json:"port" binding:"required"`
	PublicKey string            `json:"public_key" binding:"required"`
	Tags      map[string]string `json:"tags"`
}

// RegisterAgentResponse represents an agent registration response
type RegisterAgentResponse struct {
	UserID          string `json:"user_id,omitempty"`
	MachineID       string `json:"machine_id"`
	Message         string `json:"message"`
	HostCertificate string `json:"host_certificate,omitempty"`
	HostCAPublicKey string `json:"host_ca_public_key,omitempty"`
}

// LoginWithKeyRequest represents an API key login request
type LoginWithKeyRequest struct {
	Username        string `json:"username" binding:"required"`
	PublicKey       string `json:"public_key" binding:"required"`
	Challenge       string `json:"challenge" binding:"required"`
	SignatureFormat string `json:"signature_format" binding:"required"`
	Signature       string `json:"signature" binding:"required"`
	TOTPCode        string `json:"totp_code,omitempty"`
}

// LoginWithKeyResponse represents an API key login response
type LoginWithKeyResponse struct {
	APIKey    string     `json:"api_key"`
	ExpiresAt *time.Time `json:"expires_at"`
	User      struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Email    string `json:"email"`
		IsAdmin  bool   `json:"is_admin"`
	} `json:"user"`
}

// loginWithKey handles API key-based authentication for client tools
// This is specifically for osh/ocp/oadmin tools, not web sessions
func (s *APIServer) loginWithKey(c *gin.Context) {
	var req LoginWithKeyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ctx := c.Request.Context()

	// Get user by username
	user, err := s.store.GetUserByUsername(ctx, req.Username)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid credentials"})
		return
	}

	presented, _, _, _, err := ssh.ParseAuthorizedKey([]byte(req.PublicKey))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid public_key"})
		return
	}
	if _, ok := s.authService.UserKeyMatches(ctx, user, presented); !ok {
		s.logger.Warn("Public key mismatch for user: %s", req.Username)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid credentials"})
		return
	}
	if err := s.verifyPossession(req.Username, req.Challenge, req.SignatureFormat, req.Signature, presented); err != nil {
		s.logger.Warn("Proof-of-possession failed for user %s: %v", req.Username, err)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid credentials"})
		return
	}

	if !s.enforceMFAAfterPubkey(c, user.ID, req.TOTPCode) {
		return
	}

	// Generate API key with 24 hour expiration for CLI tools
	expiresAt := time.Now().Add(24 * time.Hour)
	apiKey, rawKey, err := s.authService.GenerateAPIKey(
		ctx,
		user.ID,
		"CLI Authentication",
		&expiresAt,
	)
	if err != nil {
		s.logger.Error("Failed to create API key: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create API key"})
		return
	}

	s.logger.Info("API key created for user: %s (ID: %s)", user.Username, user.ID)

	response := LoginWithKeyResponse{
		APIKey:    rawKey, // Return the raw key, not the hash
		ExpiresAt: apiKey.ExpiresAt,
	}
	response.User.ID = user.ID
	response.User.Username = user.Username
	response.User.Email = user.Email
	response.User.IsAdmin = user.IsAdmin

	s.auditLogin(c, user, "key")
	c.JSON(http.StatusOK, response)
}

// registerAgent handles agent registration. It sits on the public router so
// existing scripts keep their URL, but it mints a machine (and, with the SSH
// CA on, a signed host certificate; without it, a synthetic user holding the
// caller's key), so the caller must be an authenticated admin or operator.
func (s *APIServer) registerAgent(c *gin.Context) {
	caller := s.optionalCaller(c)
	if caller == nil {
		metrics.Default.IncAuthFailure()
		c.JSON(http.StatusUnauthorized, gin.H{"error": "authentication required to register an agent"})
		return
	}
	if !caller.HasRole(common.RoleOperator) {
		c.JSON(http.StatusForbidden, gin.H{"error": "admin or operator privileges required"})
		return
	}

	var req RegisterAgentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ctx := c.Request.Context()

	existingMachine, _ := s.store.GetMachineByName(ctx, req.Name)
	if existingMachine != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "agent already registered"})
		return
	}

	machine := common.NewMachine(req.Name, req.Hostname, req.Port, req.Tags)

	if s.ca != nil {
		if err := s.store.CreateMachine(ctx, machine); err != nil {
			s.logger.Error("Failed to create machine: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to register agent"})
			return
		}
		pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(req.PublicKey))
		if err != nil {
			_ = s.store.DeleteMachine(ctx, machine.ID)
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid public_key"})
			return
		}
		hostCert, err := s.ca.IssueHostCert(ctx, machine.ID, []string{req.Name}, pub, s.ca.HostCertTTL())
		if err != nil {
			_ = s.store.DeleteMachine(ctx, machine.ID)
			s.logger.Error("Failed to issue agent host certificate: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to register agent"})
			return
		}
		_, hostCA := s.ca.ExportPublicKeys()
		s.logger.Info("Agent registered with Host CA: %s (machine_id=%s)", req.Name, machine.ID)
		s.auditAgentRegistration(c, caller, machine, "")
		c.JSON(http.StatusCreated, RegisterAgentResponse{
			MachineID:       machine.ID,
			HostCertificate: string(ssh.MarshalAuthorizedKey(hostCert)),
			HostCAPublicKey: hostCA,
			Message:         "Agent registered successfully (host certificate issued)",
		})
		return
	}

	// Legacy: synthetic agent user + machine
	agentUser := common.NewUser(req.Name, common.AgentUserEmail(req.Name), req.PublicKey, false)
	if err := s.store.CreateUser(ctx, agentUser); err != nil {
		s.logger.Error("Failed to create agent user: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to register agent"})
		return
	}

	machine.AgentID = agentUser.ID
	if err := s.store.CreateMachine(ctx, machine); err != nil {
		_ = s.store.DeleteUser(ctx, agentUser.ID)
		s.logger.Error("Failed to create machine: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to register agent"})
		return
	}

	s.logger.Info("Agent registered: %s (user_id=%s, machine_id=%s)", req.Name, agentUser.ID, machine.ID)
	s.auditAgentRegistration(c, caller, machine, agentUser.ID)

	c.JSON(http.StatusCreated, RegisterAgentResponse{
		UserID:    agentUser.ID,
		MachineID: machine.ID,
		Message:   "Agent registered successfully",
	})
}

// auditAgentRegistration records a machine joining through the registration
// API, as the install script path does, so the fleet has no unaudited way in.
// The route is public, so the caller is passed in rather than read from the
// request context.
func (s *APIServer) auditAgentRegistration(c *gin.Context, caller *common.User, machine *common.Machine, agentUserID string) {
	meta := map[string]interface{}{
		"agent_name": machine.Name,
		"hostname":   machine.Hostname,
		"ssh_ca":     s.ca != nil,
	}
	if agentUserID != "" {
		meta["agent_user_id"] = agentUserID
	}
	s.recordAuditAs(c, caller.ID, "agent.register", "machine:"+machine.ID, meta)
	s.syncAccessRoleHolders(c, map[string]interface{}{"trigger": "agent.register", "machine_id": machine.ID})
}

// RegisterClientRequest represents a client registration request
type RegisterClientRequest struct {
	Username  string `json:"username" binding:"required"`
	Email     string `json:"email" binding:"required"`
	PublicKey string `json:"public_key" binding:"required"`
	IsAdmin   bool   `json:"is_admin"`
}

// RegisterClientResponse represents a client registration response
type RegisterClientResponse struct {
	UserID  string `json:"user_id"`
	Message string `json:"message"`
}

// registerClient creates a user account. Open signup is not supported: the
// caller must be an authenticated admin or operator, and only an admin may
// create another admin. The single exception is first-run bootstrap: while
// no account exists, an anonymous caller may create the first one, which
// must be an admin (otherwise nobody could manage the install). The
// emptiness check and insert are one atomic store operation, so concurrent
// bootstrap attempts cannot both succeed.
func (s *APIServer) registerClient(c *gin.Context) {
	var req RegisterClientRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ctx := c.Request.Context()
	user := common.NewUser(req.Username, req.Email, req.PublicKey, req.IsAdmin)

	caller := s.optionalCaller(c)
	if caller == nil {
		if !req.IsAdmin {
			metrics.Default.IncAuthFailure()
			c.JSON(http.StatusUnauthorized, gin.H{"error": "authentication required to create accounts"})
			return
		}
		err := s.store.CreateFirstUser(ctx, user)
		if errors.Is(err, database.ErrAlreadyInitialized) {
			metrics.Default.IncAuthFailure()
			s.logger.Warn("Rejected anonymous registration of %q from %s: install already bootstrapped", req.Username, c.ClientIP())
			c.JSON(http.StatusUnauthorized, gin.H{"error": "authentication required to create accounts"})
			return
		}
		if err != nil {
			s.logger.Error("Failed to create bootstrap admin: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to register client"})
			return
		}
		s.logger.Info("Bootstrap admin registered: %s (user_id=%s)", user.Username, user.ID)
		s.recordAuditAs(c, user.ID, "user.bootstrap", "user:"+user.ID, map[string]interface{}{"username": user.Username})
		c.JSON(http.StatusCreated, RegisterClientResponse{UserID: user.ID, Message: "Bootstrap admin registered"})
		return
	}

	if !caller.HasRole(common.RoleOperator) {
		c.JSON(http.StatusForbidden, gin.H{"error": "admin or operator privileges required"})
		return
	}
	if req.IsAdmin && !caller.HasRole(common.RoleAdmin) {
		c.JSON(http.StatusForbidden, gin.H{"error": "only an admin can create admin accounts"})
		return
	}

	if existing, _ := s.store.GetUserByUsername(ctx, req.Username); existing != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "username already exists"})
		return
	}
	if err := s.store.CreateUser(ctx, user); err != nil {
		s.logger.Error("Failed to create user: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to register client"})
		return
	}

	s.logger.Info("Client registered: %s (user_id=%s, is_admin=%v) by %s", req.Username, user.ID, req.IsAdmin, caller.Username)
	s.recordAuditAs(c, caller.ID, "user.create", "user:"+user.ID, map[string]interface{}{
		"username": user.Username,
		"role":     user.Role,
	})

	c.JSON(http.StatusCreated, RegisterClientResponse{
		UserID:  user.ID,
		Message: "Client registered successfully",
	})
}

// DefaultAccessRequestTTLSeconds is the JIT access TTL used when a request
// doesn't specify a duration: 30 minutes. A duration of 0 means unlimited.
const DefaultAccessRequestTTLSeconds = 30 * 60

// CreateAccessRequestRequest represents an access request creation
type CreateAccessRequestRequest struct {
	MachineID   string   `json:"machine_id" binding:"required"`
	RemoteUsers []string `json:"remote_users"` // required unless access_type is rdp or vnc
	Reason      string   `json:"reason" binding:"required"`
	AccessType  string   `json:"access_type"` // ssh, scp, both (default both), rdp, vnc
	// Duration in seconds. Omitted -> DefaultAccessRequestTTLSeconds (30m). 0 -> unlimited.
	Duration *int `json:"duration"`
	// TicketRef names the change ticket; the ticket policy may require it.
	TicketRef string `json:"ticket_ref"`
}

// createAccessRequest handles access request creation
func (s *APIServer) createAccessRequest(c *gin.Context) {
	var req CreateAccessRequestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := validateGrantTargets(req.AccessType, req.RemoteUsers); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	duration := DefaultAccessRequestTTLSeconds
	if req.Duration != nil {
		if *req.Duration < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "duration must be >= 0 (0 = unlimited)"})
			return
		}
		duration = *req.Duration
	}

	ticketRef := common.NormalizeTicketRef(req.TicketRef)
	if err := s.checkTicketRef(c.Request.Context(), ticketRef); err != nil {
		s.fail(c, err)
		return
	}

	// Get user ID from context (set by auth middleware)
	userID, _ := c.Get("user_id")

	ctx := context.Background()
	accessReq := common.NewAccessRequest(
		userID.(string),
		req.MachineID,
		req.RemoteUsers,
		req.Reason,
		duration,
	)
	if req.AccessType != "" {
		accessReq.AccessType = req.AccessType
	}
	accessReq.TicketRef = ticketRef
	accessReq.RiskSignals = s.collectRiskSignals(c, userID.(string), req.MachineID)
	accessReq.RiskDecision = s.evaluateRisk(c, accessReq)

	if err := s.store.CreateAccessRequest(ctx, accessReq); err != nil {
		s.logger.Error("Failed to create access request: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create access request"})
		return
	}

	metrics.Default.IncAccessRequest()

	if s.pluginManager != nil {
		_ = s.pluginManager.TriggerHook(ctx, plugin.HookAccessRequest, &plugin.HookContext{
			UserID:    userID.(string),
			MachineID: req.MachineID,
			Data:      s.accessHookData(ctx, accessReq, nil),
		})
	}

	s.logger.Info("Access request created: request_id=%s, user_id=%s, machine_id=%s",
		accessReq.ID, userID, req.MachineID)
	s.recordAudit(c, "access.request", "access_request:"+accessReq.ID, map[string]interface{}{
		"machine_id":   req.MachineID,
		"duration":     duration,
		"access_type":  accessReq.AccessType,
		"remote_users": accessReq.RemoteUsers,
		"ticket_ref":   accessReq.TicketRef,
	})

	c.JSON(http.StatusCreated, s.applyRiskPolicy(c, accessReq))
}

// getAccessRequest gets a specific access request by ID
func (s *APIServer) getAccessRequest(c *gin.Context) {
	requestID := c.Param("id")
	ctx := c.Request.Context()

	request, err := s.store.GetAccessRequest(ctx, requestID)
	if err != nil {
		if err == database.ErrNotFound {
			c.JSON(http.StatusNotFound, gin.H{"error": "access request not found"})
			return
		}
		s.logger.Error("Failed to get access request: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to get access request"})
		return
	}
	if !isPrivilegedViewer(c) {
		userID, _ := c.Get("user_id")
		if uid, _ := userID.(string); request.UserID != uid {
			c.JSON(http.StatusNotFound, gin.H{"error": "access request not found"})
			return
		}
	}

	c.JSON(http.StatusOK, request)
}

// ApproveAccessRequestRequest represents an approval request
type ApproveAccessRequestRequest struct {
	ReviewerID string `json:"reviewer_id"` // optional; defaults to authenticated user
	// Duration lets the approver override the requester's TTL (seconds).
	// 0 = unlimited. Omitted = keep the originally requested duration.
	Duration *int `json:"duration"`
}

// resolveReviewerID returns the authenticated caller as the reviewer.
// reviewer_id in the body is accepted only when it names the caller: the
// reviewer is recorded as the grantor of the resulting permission and in the
// audit trail, so it must never be attributable to someone else.
func resolveReviewerID(c *gin.Context, requested string) (string, bool) {
	uid, _ := c.Get("user_id")
	callerID, _ := uid.(string)
	if callerID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
		return "", false
	}
	if requested != "" && requested != callerID {
		c.JSON(http.StatusForbidden, gin.H{"error": "reviewer_id must be the authenticated user"})
		return "", false
	}
	return callerID, true
}

// approveAccessRequest handles access request approval
func (s *APIServer) approveAccessRequest(c *gin.Context) {
	requestID := c.Param("id")

	var req ApproveAccessRequestRequest
	_ = c.ShouldBindJSON(&req)

	reviewerID, ok := resolveReviewerID(c, req.ReviewerID)
	if !ok {
		return
	}
	if req.Duration != nil && *req.Duration < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "duration must be >= 0 (0 = unlimited)"})
		return
	}

	ctx := c.Request.Context()

	// A request the risk policy escalated needs an admin, not an operator.
	if pending, err := s.store.GetAccessRequest(ctx, requestID); err == nil && pending.RiskDecision != nil &&
		pending.RiskDecision.Outcome == common.RiskOutcomeEscalate && !callerIsAdmin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "this request was escalated by the risk policy and needs an admin to approve it"})
		return
	}

	if err := s.authService.ApproveAccessRequestWithTTL(ctx, requestID, reviewerID, req.Duration); err != nil {
		s.logger.Error("Failed to approve access request: %v", err)
		s.fail(c, err)
		return
	}

	accessReq, err := s.store.GetAccessRequest(ctx, requestID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "request approved but failed to fetch"})
		return
	}

	s.logger.Info("Access request approved: request_id=%s, reviewer_id=%s", requestID, reviewerID)
	s.recordAudit(c, "access.approve", "access_request:"+requestID, map[string]interface{}{
		"user_id":      accessReq.UserID,
		"machine_id":   accessReq.MachineID,
		"duration":     accessReq.Duration,
		"access_type":  accessReq.AccessType,
		"remote_users": accessReq.RemoteUsers,
	})
	s.kubeGrantChanged(accessReq.MachineID, accessReq.AccessType)

	s.notifyAccessRequestApproved(ctx, accessReq)

	if s.pluginManager != nil {
		extra := map[string]interface{}{
			"reviewer_id": reviewerID,
			"status":      "approved",
		}
		if reviewer, err := s.store.GetUser(ctx, reviewerID); err == nil && reviewer != nil {
			extra["reviewer_username"] = reviewer.Username
		}
		_ = s.pluginManager.TriggerHook(ctx, plugin.HookAccessGranted, &plugin.HookContext{
			UserID:    accessReq.UserID,
			MachineID: accessReq.MachineID,
			Data:      s.accessHookData(ctx, accessReq, extra),
		})
	}

	c.JSON(http.StatusOK, accessReq)
}

// RejectAccessRequestRequest represents a rejection request
type RejectAccessRequestRequest struct {
	ReviewerID string `json:"reviewer_id"`
}

// rejectAccessRequest handles access request rejection
func (s *APIServer) rejectAccessRequest(c *gin.Context) {
	requestID := c.Param("id")

	var req RejectAccessRequestRequest
	_ = c.ShouldBindJSON(&req)

	reviewerID, ok := resolveReviewerID(c, req.ReviewerID)
	if !ok {
		return
	}

	ctx := c.Request.Context()

	if err := s.authService.RejectAccessRequest(ctx, requestID, reviewerID); err != nil {
		s.logger.Error("Failed to reject access request: %v", err)
		s.fail(c, err)
		return
	}

	accessReq, err := s.store.GetAccessRequest(ctx, requestID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "request rejected but failed to fetch"})
		return
	}

	s.logger.Info("Access request rejected: request_id=%s, reviewer_id=%s", requestID, reviewerID)
	s.recordAudit(c, "access.reject", "access_request:"+requestID, map[string]interface{}{
		"user_id":    accessReq.UserID,
		"machine_id": accessReq.MachineID,
	})

	s.notifyAccessRequestRejected(ctx, accessReq)

	c.JSON(http.StatusOK, accessReq)
}

// listPendingAccessRequests lists all pending access requests
func (s *APIServer) listPendingAccessRequests(c *gin.Context) {
	ctx := c.Request.Context()

	requests, err := s.store.ListPendingAccessRequests(ctx)
	if err != nil {
		s.logger.Error("Failed to list pending access requests: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list requests"})
		return
	}

	c.JSON(http.StatusOK, requests)
}

// listAccessRequests lists access requests with pagination. Privileged
// roles (admin/operator/auditor) see every request; a plain user only sees
// their own request history (all statuses).
func (s *APIServer) listAccessRequests(c *gin.Context) {
	ctx := c.Request.Context()
	var (
		requests []*common.AccessRequest
		err      error
	)
	if isPrivilegedViewer(c) {
		requests, err = s.store.ListAllAccessRequests(ctx, 200, 0)
	} else {
		userID, _ := c.Get("user_id")
		uid, _ := userID.(string)
		requests, err = s.store.ListUserAccessRequests(ctx, uid, 200, 0)
	}
	if err != nil {
		s.fail(c, err)
		return
	}
	if requests == nil {
		requests = []*common.AccessRequest{}
	}
	c.JSON(http.StatusOK, requests)
}

// listUsers returns the user directory to admins, operators and auditors.
// A plain user only ever sees their own records elsewhere in the API, so
// they get their own account back and nothing about anyone else (emails,
// public keys, roles).
func (s *APIServer) listUsers(c *gin.Context) {
	ctx := c.Request.Context()
	if !isPrivilegedViewer(c) {
		self, err := s.store.GetUser(ctx, c.GetString("user_id"))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load user"})
			return
		}
		c.JSON(http.StatusOK, []*common.User{self})
		return
	}
	users, err := s.store.ListUsers(ctx, 100, 0)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, users)
}

// getUser returns one account: any account to a privileged viewer, only
// their own to a plain user. Other IDs report not-found so the endpoint
// can't be used to probe which IDs exist.
func (s *APIServer) getUser(c *gin.Context) {
	id := c.Param("id")
	if !isPrivilegedViewer(c) && id != c.GetString("user_id") {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	user, err := s.store.GetUser(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	c.JSON(http.StatusOK, user)
}

func (s *APIServer) updateUser(c *gin.Context) {
	ctx := c.Request.Context()
	user, err := s.store.GetUser(ctx, c.Param("id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}

	var req struct {
		Email     *string `json:"email"`
		PublicKey *string `json:"public_key"`
		IsAdmin   *bool   `json:"is_admin"`
		Role      *string `json:"role"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	grantsAdmin := (req.Role != nil && *req.Role == common.RoleAdmin) || (req.IsAdmin != nil && *req.IsAdmin)
	if !callerIsAdmin(c) && (user.HasRole(common.RoleAdmin) || grantsAdmin) {
		c.JSON(http.StatusForbidden, gin.H{"error": "only an admin can modify admin accounts or grant the admin role"})
		return
	}

	if req.Email != nil {
		user.Email = *req.Email
	}
	if req.PublicKey != nil {
		user.PublicKey = *req.PublicKey
	}
	if req.Role != nil {
		switch *req.Role {
		case common.RoleAdmin, common.RoleOperator, common.RoleAuditor, common.RoleUser:
			user.Role = *req.Role
			user.IsAdmin = (*req.Role == common.RoleAdmin)
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid role (admin|operator|auditor|user)"})
			return
		}
	}
	if req.IsAdmin != nil {
		user.IsAdmin = *req.IsAdmin
		if *req.IsAdmin {
			user.Role = common.RoleAdmin
		} else if user.Role == common.RoleAdmin || user.Role == "" {
			user.Role = common.RoleUser
		}
	}

	if err := s.store.UpdateUser(ctx, user); err != nil {
		s.fail(c, err)
		return
	}
	s.recordAudit(c, "user.update", "user:"+user.ID, map[string]interface{}{
		"username": user.Username,
		"role":     user.Role,
	})
	c.JSON(http.StatusOK, user)
}

func (s *APIServer) deleteUser(c *gin.Context) {
	ctx := c.Request.Context()
	id := c.Param("id")
	user, _ := s.store.GetUser(ctx, id)
	if user != nil && user.HasRole(common.RoleAdmin) && !callerIsAdmin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "only an admin can delete admin accounts"})
		return
	}
	if err := s.store.DeleteUser(ctx, id); err != nil {
		s.fail(c, err)
		return
	}
	meta := map[string]interface{}{}
	if user != nil {
		meta["username"] = user.Username
	}
	s.recordAudit(c, "user.delete", "user:"+id, meta)
	c.JSON(http.StatusOK, gin.H{"message": "user deleted"})
}

func (s *APIServer) listMachines(c *gin.Context) {
	ctx := c.Request.Context()
	machines, err := s.store.ListMachines(ctx, 100, 0)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, machines)
}

func (s *APIServer) getMachine(c *gin.Context) {
	ctx := c.Request.Context()
	machine, err := s.store.GetMachine(ctx, c.Param("id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "machine not found"})
		return
	}
	c.JSON(http.StatusOK, machine)
}

func (s *APIServer) getUserPermissions(c *gin.Context) {
	ctx := c.Request.Context()
	if !isPrivilegedViewer(c) && c.Param("id") != c.GetString("user_id") {
		c.JSON(http.StatusForbidden, gin.H{"error": "access denied"})
		return
	}
	permissions, err := s.store.ListUserPermissions(ctx, c.Param("id"))
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, permissions)
}

func (s *APIServer) getMachinePermissions(c *gin.Context) {
	ctx := c.Request.Context()
	permissions, err := s.store.ListMachinePermissions(ctx, c.Param("id"))
	if err != nil {
		s.fail(c, err)
		return
	}
	if !isPrivilegedViewer(c) {
		// A plain user only sees their own grants on the machine, not who
		// else holds access to it.
		uid := c.GetString("user_id")
		own := make([]*common.Permission, 0, len(permissions))
		for _, p := range permissions {
			if p.UserID == uid {
				own = append(own, p)
			}
		}
		permissions = own
	}
	c.JSON(http.StatusOK, permissions)
}

func (s *APIServer) createUser(c *gin.Context) {
	var req struct {
		Username  string `json:"username" binding:"required"`
		Email     string `json:"email" binding:"required"`
		PublicKey string `json:"public_key"`
		Role      string `json:"role"`
		IsAdmin   bool   `json:"is_admin"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	role := req.Role
	if role == "" {
		if req.IsAdmin {
			role = common.RoleAdmin
		} else {
			role = common.RoleUser
		}
	}
	switch role {
	case common.RoleAdmin, common.RoleOperator, common.RoleAuditor, common.RoleUser:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid role (admin|operator|auditor|user)"})
		return
	}
	if role == common.RoleAdmin && !callerIsAdmin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "only an admin can create admin accounts"})
		return
	}

	user := common.NewUser(req.Username, req.Email, req.PublicKey, role == common.RoleAdmin)
	user.Role = role
	user.IsAdmin = role == common.RoleAdmin

	ctx := c.Request.Context()
	if err := s.store.CreateUser(ctx, user); err != nil {
		s.logger.Error("Failed to create user: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create user"})
		return
	}

	s.recordAudit(c, "user.create", "user:"+user.ID, map[string]interface{}{
		"username": user.Username,
		"role":     user.Role,
	})
	c.JSON(http.StatusCreated, user)
}

func (s *APIServer) createMachine(c *gin.Context) {
	var req struct {
		Name     string            `json:"name" binding:"required"`
		Hostname string            `json:"hostname" binding:"required"`
		Port     int               `json:"port"`
		Tags     map[string]string `json:"tags"`
		AgentID  string            `json:"agent_id"`
		IsActive *bool             `json:"is_active"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Port <= 0 {
		req.Port = 22
	}

	ctx := c.Request.Context()
	if existing, err := s.store.GetMachineByName(ctx, req.Name); err == nil && existing != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "machine name already exists"})
		return
	}

	machine := common.NewMachine(req.Name, req.Hostname, req.Port, req.Tags)
	machine.AgentID = req.AgentID
	if req.IsActive != nil {
		machine.IsActive = *req.IsActive
	}

	if err := s.store.CreateMachine(ctx, machine); err != nil {
		s.logger.Error("Failed to create machine: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create machine"})
		return
	}

	s.recordAudit(c, "machine.create", "machine:"+machine.ID, map[string]interface{}{
		"name": machine.Name,
	})
	s.syncAccessRoleHolders(c, map[string]interface{}{"trigger": "machine.create", "machine_id": machine.ID})
	c.JSON(http.StatusCreated, machine)
}

func (s *APIServer) updateMachine(c *gin.Context) {
	ctx := c.Request.Context()
	machine, err := s.store.GetMachine(ctx, c.Param("id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "machine not found"})
		return
	}

	var req struct {
		Name     *string            `json:"name"`
		Hostname *string            `json:"hostname"`
		Port     *int               `json:"port"`
		Tags     *map[string]string `json:"tags"`
		AgentID  *string            `json:"agent_id"`
		// IsActive is the older way to pause (false) and resume (true).
		IsActive   *bool   `json:"is_active"`
		AdminState *string `json:"admin_state"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	previous := machine.AdminState
	state, err := requestedMachineState(previous, req.AdminState, req.IsActive)
	if err != nil {
		s.fail(c, err)
		return
	}

	if req.Name != nil && *req.Name != "" && *req.Name != machine.Name {
		if existing, err := s.store.GetMachineByName(ctx, *req.Name); err == nil && existing != nil && existing.ID != machine.ID {
			c.JSON(http.StatusConflict, gin.H{"error": "machine name already exists"})
			return
		}
		machine.Name = *req.Name
	}
	if req.Hostname != nil {
		machine.Hostname = *req.Hostname
	}
	if req.Port != nil && *req.Port > 0 {
		machine.Port = *req.Port
	}
	if req.Tags != nil {
		machine.Tags = *req.Tags
	}
	if req.AgentID != nil {
		machine.AgentID = *req.AgentID
	}
	if machine, err = s.applyMachineUpdate(ctx, machine, state); err != nil {
		s.fail(c, err)
		return
	}

	meta := map[string]interface{}{"name": machine.Name}
	if state != "" && state != previous {
		meta["admin_state"], meta["previous_admin_state"] = state, previous
	}
	s.recordAudit(c, "machine.update", "machine:"+machine.ID, meta)
	s.syncAccessRoleHolders(c, map[string]interface{}{"trigger": "machine.update", "machine_id": machine.ID})
	c.JSON(http.StatusOK, machine)
}

// requestedMachineState returns the admin state an update asks for, or "" when
// it leaves the state alone. isActive is the older form: false pauses, true
// resumes. It does not reach revoked or archived, which a client that only
// knows is_active cannot see and must not undo.
func requestedMachineState(current string, adminState *string, isActive *bool) (string, error) {
	if adminState != nil {
		if !common.ValidMachineState(*adminState) {
			return "", apperr.Invalidf("admin_state must be active, paused, revoked or archived")
		}
		return *adminState, nil
	}
	if isActive == nil {
		return "", nil
	}
	if !common.MachineStateAllowsAgent(current) {
		if *isActive {
			return "", apperr.Conflictf("machine is " + current + "; set admin_state to active to restore it")
		}
		return "", nil
	}
	if *isActive {
		return common.MachineStateActive, nil
	}
	return common.MachineStatePaused, nil
}

// applyMachineUpdate stores machine with a new admin state ("" keeps the
// stored one), disconnects an agent that may not stay, and returns the
// machine as stored.
func (s *APIServer) applyMachineUpdate(ctx context.Context, machine *common.Machine, state string) (*common.Machine, error) {
	if state != "" && common.ValidMachineState(machine.Tags["status"]) {
		// The console once kept the state in this tag; do not leave it to
		// contradict the new one.
		machine.Tags = maps.Clone(machine.Tags)
		delete(machine.Tags, "status")
	}
	machine.AdminState = state
	if err := s.store.UpdateMachine(ctx, machine); err != nil {
		return nil, err
	}
	switch {
	case state == common.MachineStateActive:
		connected := s.agentCommander != nil && slices.Contains(s.agentCommander.ListConnectedAgents(), machine.ID)
		if _, err := s.store.SetMachineConnection(ctx, machine.ID, connected, nil); err != nil {
			return nil, err
		}
	case state != "" && !common.MachineStateAllowsAgent(state) && s.agentCommander != nil:
		// The error says the agent was not connected.
		_ = s.agentCommander.DisconnectAgent(machine.ID)
	}
	return s.store.GetMachine(ctx, machine.ID)
}

func (s *APIServer) deleteMachine(c *gin.Context) {
	ctx := c.Request.Context()
	id := c.Param("id")
	machine, err := s.store.GetMachine(ctx, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "machine not found"})
		return
	}

	archive := c.Query("archive") == "true" || c.Query("soft") == "true"
	if archive {
		if machine, err = s.applyMachineUpdate(ctx, machine, common.MachineStateArchived); err != nil {
			s.fail(c, err)
			return
		}
		s.recordAudit(c, "machine.archive", "machine:"+id, map[string]interface{}{"name": machine.Name})
		c.JSON(http.StatusOK, gin.H{"message": "machine archived", "machine": machine})
		return
	}

	// Session rows cascade away with the machine, so they are copied into the
	// audit entry first, and the delete stops if that entry cannot be written.
	// Recording files stay on disk: only the recording.retention_days sweep
	// removes them, so one admin action (or a stolen admin key) cannot destroy
	// session evidence.
	sessions, err := s.store.ListMachineSessions(ctx, id)
	if err != nil {
		s.fail(c, err)
		return
	}
	userID, _ := c.Get("user_id")
	uid, _ := userID.(string)
	entry := common.NewAuditLog(uid, "machine.delete", "machine:"+id, c.ClientIP(), map[string]interface{}{
		"name":          machine.Name,
		"hostname":      machine.Hostname,
		"session_count": len(sessions),
		"sessions":      deletedSessionRecords(sessions),
	})
	if err := s.store.CreateAuditLog(ctx, entry); err != nil {
		s.fail(c, fmt.Errorf("audit machine %s delete: %w", id, err))
		return
	}

	if s.agentCommander != nil {
		_ = s.agentCommander.DisconnectAgent(id)
	}

	// Remove the machine's own synthetic agent account along with it, but
	// never a human account: agent_id is a settable field, so deleting
	// whatever it names would let one machine delete turn into the deletion
	// of any user, including an admin that deleteUser itself would refuse.
	var agentUserID string
	if machine.AgentID != "" {
		if u, err := s.store.GetUser(ctx, machine.AgentID); err == nil && common.IsSyntheticAgentUser(u) {
			agentUserID = u.ID
		}
	}

	if err := s.store.DeleteMachine(ctx, id); err != nil {
		s.fail(c, err)
		return
	}
	if agentUserID != "" {
		if err := s.store.DeleteUser(ctx, agentUserID); err != nil && err != database.ErrNotFound {
			if s.logger != nil {
				s.logger.Warn("deleted machine %s but failed to remove agent user %s: %v", id, agentUserID, err)
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"message": "machine deleted"})
}

// deletedSessionRecords is what a machine.delete audit entry keeps of each
// session: enough to find its recording on disk and to show who was on the
// host, and when.
func deletedSessionRecords(sessions []*common.Session) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(sessions))
	for _, sess := range sessions {
		rec := map[string]interface{}{
			"id":             sess.ID,
			"user_id":        sess.UserID,
			"remote_user":    sess.RemoteUser,
			"source":         sess.Source,
			"status":         sess.Status,
			"start_time":     common.FromDBTimestamp(sess.StartTime).Format(time.RFC3339),
			"recording_path": sess.RecordingPath,
		}
		if sess.EndTime != nil {
			rec["end_time"] = common.FromDBTimestamp(*sess.EndTime).Format(time.RFC3339)
		}
		out = append(out, rec)
	}
	return out
}

func (s *APIServer) grantPermission(c *gin.Context) {
	var req struct {
		UserID      string   `json:"user_id" binding:"required"`
		MachineID   string   `json:"machine_id" binding:"required"`
		AccessType  string   `json:"access_type" binding:"required"` // ssh, scp, both, rdp or vnc
		RemoteUsers []string `json:"remote_users"`
		ExpiresAt   string   `json:"expires_at"`
		DurationSec *int     `json:"duration_seconds"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// SSH access is always checked for a specific remote account, so a grant
	// without one could never be used. RDP and VNC targets do their own login;
	// k8s grants name namespace/role scopes instead.
	if err := validateGrantTargets(req.AccessType, req.RemoteUsers); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	adminID, _ := c.Get("user_id")
	grantedBy, _ := adminID.(string)

	var duration *time.Duration
	if req.DurationSec != nil && *req.DurationSec > 0 {
		d := time.Duration(*req.DurationSec) * time.Second
		duration = &d
	} else if req.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339, req.ExpiresAt)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "expires_at must be RFC3339"})
			return
		}
		d := time.Until(t)
		if d <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "expires_at must be in the future"})
			return
		}
		duration = &d
	}

	ctx := c.Request.Context()
	if err := s.authService.GrantPermission(ctx, req.UserID, req.MachineID, req.AccessType, req.RemoteUsers, grantedBy, duration); err != nil {
		s.logger.Error("Failed to grant permission: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to grant permission"})
		return
	}

	s.recordAudit(c, "permission.grant", "machine:"+req.MachineID, map[string]interface{}{
		"user_id":      req.UserID,
		"access_type":  req.AccessType,
		"remote_users": req.RemoteUsers,
	})
	s.kubeGrantChanged(req.MachineID, req.AccessType)

	// Return the latest permission for this pair (best-effort).
	perms, err := s.store.ListUserPermissions(ctx, req.UserID)
	if err == nil {
		for _, p := range perms {
			if p.MachineID == req.MachineID && p.AccessType == req.AccessType {
				c.JSON(http.StatusCreated, p)
				return
			}
		}
	}
	c.JSON(http.StatusCreated, gin.H{"message": "permission granted"})
}

// listAllPermissions lists active grants, filtered and paged in the
// database (q, access_type, user_id, machine_id, limit, offset). The body is
// the page; X-Total-Count is how many match.
func (s *APIServer) listAllPermissions(c *gin.Context) {
	perms, total, err := s.store.SearchPermissions(c.Request.Context(), permissionFilter(c, 500))
	if err != nil {
		s.fail(c, err)
		return
	}
	c.Header("X-Total-Count", strconv.Itoa(total))
	c.JSON(http.StatusOK, perms)
}

func (s *APIServer) updatePermission(c *gin.Context) {
	id := c.Param("id")
	var req struct {
		AccessType  *string  `json:"access_type"`
		RemoteUsers []string `json:"remote_users"`
		ExpiresAt   *string  `json:"expires_at"` // RFC3339 or "" to clear (permanent)
		DurationSec *int     `json:"duration_seconds"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx := c.Request.Context()
	perm, err := s.store.GetPermission(ctx, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "permission not found"})
		return
	}
	if req.AccessType != nil && *req.AccessType != "" {
		perm.AccessType = *req.AccessType
	}
	if req.RemoteUsers != nil {
		perm.RemoteUsers = req.RemoteUsers
	}
	if req.DurationSec != nil {
		if *req.DurationSec <= 0 {
			perm.ExpiresAt = nil
		} else {
			t := time.Now().Add(time.Duration(*req.DurationSec) * time.Second)
			perm.ExpiresAt = &t
		}
	} else if req.ExpiresAt != nil {
		if *req.ExpiresAt == "" {
			perm.ExpiresAt = nil
		} else {
			t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "expires_at must be RFC3339"})
				return
			}
			perm.ExpiresAt = &t
		}
	}
	if err := validateGrantTargets(perm.AccessType, perm.RemoteUsers); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	adminID, _ := c.Get("user_id")
	if g, ok := adminID.(string); ok && g != "" {
		perm.GrantedBy = g
		perm.GrantedAt = time.Now()
	}
	if err := s.store.UpdatePermission(ctx, perm); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update permission"})
		return
	}
	s.recordAudit(c, "permission.update", "permission:"+id, map[string]interface{}{
		"access_type":  perm.AccessType,
		"remote_users": perm.RemoteUsers,
	})
	// A k8s grant that changed type is reconciled away all the same: the
	// reconciler only keeps bindings active k8s grants call for.
	s.kubeGrantChanged(perm.MachineID, common.AccessTypeK8s)
	c.JSON(http.StatusOK, perm)
}

func (s *APIServer) revokePermission(c *gin.Context) {
	ctx := c.Request.Context()
	id := c.Param("id")
	revoked, _ := s.store.GetPermission(ctx, id)
	fromRole := s.grantFromAccessRole(c, revoked)
	if err := s.authService.RevokePermission(ctx, id); err != nil {
		s.fail(c, err)
		return
	}
	s.recordAudit(c, "permission.revoke", "permission:"+id, nil)
	if revoked != nil {
		s.kubeGrantChanged(revoked.MachineID, revoked.AccessType)
		s.afterGrantRevoked(c, revoked, fromRole)
	}
	c.JSON(http.StatusOK, gin.H{"message": "permission revoked"})
}

// filterSessionsByUser keeps only sessions owned by userID (used to scope
// non-privileged callers to their own session playback/history).
func filterSessionsByUser(sessions []*common.Session, userID string) []*common.Session {
	out := sessions[:0]
	for _, sess := range sessions {
		if sess.UserID == userID {
			out = append(out, sess)
		}
	}
	return out
}

func (s *APIServer) listSessions(c *gin.Context) {
	ctx := c.Request.Context()
	status := strings.TrimSpace(c.Query("status"))
	privileged := isPrivilegedViewer(c)
	userID, _ := c.Get("user_id")
	uid, _ := userID.(string)

	var (
		sessions []*common.Session
		err      error
	)
	switch status {
	case "active":
		sessions, err = s.store.ListActiveSessions(ctx)
	default:
		if privileged {
			sessions, err = s.store.ListSessions(ctx, 200, 0)
		} else {
			sessions, err = s.store.ListUserSessions(ctx, uid, 200, 0)
		}
		if err == nil && status != "" {
			filtered := sessions[:0]
			for _, sess := range sessions {
				if sess.Status == status {
					filtered = append(filtered, sess)
				}
			}
			sessions = filtered
		}
	}
	if err != nil {
		s.fail(c, err)
		return
	}
	if !privileged {
		sessions = filterSessionsByUser(sessions, uid)
	}
	if sessions == nil {
		sessions = []*common.Session{}
	}
	c.JSON(http.StatusOK, sessions)
}

func (s *APIServer) listActiveSessions(c *gin.Context) {
	ctx := c.Request.Context()
	sessions, err := s.store.ListActiveSessions(ctx)
	if err != nil {
		s.fail(c, err)
		return
	}
	if !isPrivilegedViewer(c) {
		userID, _ := c.Get("user_id")
		uid, _ := userID.(string)
		sessions = filterSessionsByUser(sessions, uid)
	}
	if sessions == nil {
		sessions = []*common.Session{}
	}
	c.JSON(http.StatusOK, sessions)
}

func (s *APIServer) getSession(c *gin.Context) {
	ctx := c.Request.Context()
	session, err := s.store.GetSession(ctx, c.Param("id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
		return
	}
	if !isPrivilegedViewer(c) {
		userID, _ := c.Get("user_id")
		if uid, _ := userID.(string); session.UserID != uid {
			c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			return
		}
	}
	c.JSON(http.StatusOK, session)
}

func (s *APIServer) getSessionContent(c *gin.Context) {
	ctx := c.Request.Context()
	session, err := s.store.GetSession(ctx, c.Param("id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
		return
	}
	if !isPrivilegedViewer(c) {
		userID, _ := c.Get("user_id")
		if uid, _ := userID.(string); session.UserID != uid {
			c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			return
		}
	}

	if session.RecordingPath == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "no recording for this session"})
		return
	}
	if _, err := os.Stat(session.RecordingPath); os.IsNotExist(err) {
		c.JSON(http.StatusNotFound, gin.H{"error": "recording file missing on server"})
		return
	}

	s.recordAudit(c, "session.playback", "session:"+session.ID, map[string]interface{}{
		"machine_id": session.MachineID,
		"user_id":    session.UserID,
	})

	contentType := "text/plain; charset=utf-8"
	if strings.HasSuffix(session.RecordingPath, ".cast") {
		contentType = "application/x-asciicast"
	}

	var plain []byte
	var errRead error
	if s.recordingCrypt != nil && s.recordingCrypt.Enabled() {
		plain, errRead = s.recordingCrypt.DecryptFile(session.RecordingPath)
	} else {
		plain, errRead = os.ReadFile(session.RecordingPath)
	}
	if errRead != nil {
		s.logger.Error("Failed to read recording: %v", errRead)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read recording"})
		return
	}
	plain, errRead = recording.MaybeDecompress(plain)
	if errRead != nil {
		s.logger.Error("Failed to decompress recording: %v", errRead)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to decompress recording"})
		return
	}
	c.Data(http.StatusOK, contentType, plain)
}

func (s *APIServer) listAuditLogs(c *gin.Context) {
	ctx := c.Request.Context()
	limit := 100
	if v := c.Query("limit"); v != "" {
		if n, err := fmt.Sscanf(v, "%d", &limit); n == 1 && err == nil && limit > 0 {
			if limit > 500 {
				limit = 500
			}
		}
	}
	var filters map[string]interface{}
	if !isPrivilegedViewer(c) {
		userID, _ := c.Get("user_id")
		filters = map[string]interface{}{"user_id": userID}
	}
	logs, err := s.store.ListAuditLogs(ctx, limit, 0, filters)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, logs)
}
