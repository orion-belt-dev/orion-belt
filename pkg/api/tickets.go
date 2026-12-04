package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/orion-belt-dev/orion-belt/pkg/apperr"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// accessHookData is the plugin hook payload for an access request: its
// fields plus the requester's and target's names, so a plugin can describe
// the request without calling back into the API. Name lookups are best
// effort. extra adds or overrides keys.
func (s *APIServer) accessHookData(ctx context.Context, req *common.AccessRequest, extra map[string]interface{}) map[string]interface{} {
	data := map[string]interface{}{
		"request_id":   req.ID,
		"reason":       req.Reason,
		"duration":     req.Duration,
		"access_type":  req.AccessType,
		"remote_users": append([]string(nil), req.RemoteUsers...),
	}
	if req.TicketRef != "" {
		data["ticket_ref"] = req.TicketRef
	}
	if u, err := s.store.GetUser(ctx, req.UserID); err == nil && u != nil {
		data["username"] = u.Username
	}
	if m, err := s.store.GetMachine(ctx, req.MachineID); err == nil && m != nil {
		data["machine_name"] = m.Name
	}
	for k, v := range extra {
		data[k] = v
	}
	return data
}

// checkTicketRef applies the ticket policy to a new request's reference.
func (s *APIServer) checkTicketRef(ctx context.Context, ref string) error {
	policy, err := s.store.GetTicketPolicy(ctx)
	if err != nil {
		return fmt.Errorf("read ticket policy: %w", err)
	}
	if err := policy.CheckTicketRef(ref); err != nil {
		return apperr.Invalidf(err.Error())
	}
	return nil
}

// getTicketPolicy is GET /ticket-policy. Every signed-in user may read it:
// requesters need to know whether a ticket is required and in what format.
func (s *APIServer) getTicketPolicy(c *gin.Context) {
	policy, err := s.store.GetTicketPolicy(c.Request.Context())
	if err != nil {
		s.fail(c, fmt.Errorf("get ticket policy: %w", err))
		return
	}
	if policy == nil {
		policy = &common.TicketPolicy{}
	}
	c.JSON(http.StatusOK, policy)
}

// putTicketPolicy is PUT /admin/ticket-policy. Admin only, like the risk
// policy: it decides what every requester must supply.
func (s *APIServer) putTicketPolicy(c *gin.Context) {
	if !callerIsAdmin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "only admins can change the ticket policy"})
		return
	}
	var policy common.TicketPolicy
	if err := c.ShouldBindJSON(&policy); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := policy.Validate(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx := c.Request.Context()
	if err := s.store.UpsertTicketPolicy(ctx, &policy, c.GetString("user_id")); err != nil {
		s.fail(c, fmt.Errorf("save ticket policy: %w", err))
		return
	}
	s.recordAudit(c, "ticket_policy.update", "ticket_policy", map[string]interface{}{
		"required":     policy.Required,
		"pattern":      policy.Pattern,
		"url_template": policy.URLTemplate,
	})
	saved, err := s.store.GetTicketPolicy(ctx)
	if err != nil || saved == nil {
		c.JSON(http.StatusOK, policy)
		return
	}
	c.JSON(http.StatusOK, saved)
}
