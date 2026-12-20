package api

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// recordAudit writes a DB audit log entry (best-effort; never fails the request).
func (s *APIServer) recordAudit(c *gin.Context, action, resource string, meta map[string]interface{}) {
	userID, _ := c.Get("user_id")
	uid, _ := userID.(string)
	s.recordAuditAs(c, uid, action, resource, meta)
}

// recordAuditAs writes an audit entry attributed to uid, for public routes
// where the caller is not in the request context.
func (s *APIServer) recordAuditAs(c *gin.Context, uid, action, resource string, meta map[string]interface{}) {
	s.recordAuditCtx(c.Request.Context(), c.ClientIP(), uid, action, resource, meta)
}

// recordAuditCtx is recordAuditAs for work that is not tied to a request,
// such as a background sync; ip is empty then.
func (s *APIServer) recordAuditCtx(ctx context.Context, ip, uid, action, resource string, meta map[string]interface{}) {
	if s.store == nil {
		return
	}
	if meta == nil {
		meta = map[string]interface{}{}
	}
	entry := common.NewAuditLog(uid, action, resource, ip, meta)
	if err := s.store.CreateAuditLog(ctx, entry); err != nil && s.logger != nil {
		s.logger.Warn("audit log write failed: %v", err)
	}
}

// auditLogin records a successful sign-in as auth.login.<method>. Every
// login route records one, so an admin who signs in by any route, including
// a break-glass account, leaves the same trail.
func (s *APIServer) auditLogin(c *gin.Context, user *common.User, method string) {
	s.recordAuditAs(c, user.ID, "auth.login."+method, "user:"+user.ID, map[string]interface{}{
		"username": user.Username,
		"role":     user.EffectiveRole(),
		"method":   method,
	})
}
