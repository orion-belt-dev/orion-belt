package api

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/orion-belt-dev/orion-belt/pkg/apperr"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
)

// commandRuleInput is the writable part of a command rule.
type commandRuleInput struct {
	Name        string            `json:"name"`
	MachineID   string            `json:"machine_id"`
	MachineTags map[string]string `json:"machine_tags"`
	Allow       []string          `json:"allow"`
	Deny        []string          `json:"deny"`
}

func (in commandRuleInput) apply(r *common.CommandRule) {
	r.Name, r.MachineID, r.MachineTags, r.Allow, r.Deny = in.Name, in.MachineID, in.MachineTags, in.Allow, in.Deny
	r.Normalize()
}

func requireAdminForCommandRules(c *gin.Context) bool {
	if !callerIsAdmin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "only admins can change command rules"})
		return false
	}
	return true
}

func (s *APIServer) validateCommandRule(c *gin.Context, r *common.CommandRule) error {
	if err := r.Validate(); err != nil {
		return apperr.Invalidf(err.Error())
	}
	if r.MachineID != "" {
		if _, err := s.store.GetMachine(c.Request.Context(), r.MachineID); err != nil {
			if errors.Is(err, database.ErrNotFound) {
				return apperr.Invalidf(fmt.Sprintf("machine %q not found", r.MachineID))
			}
			return fmt.Errorf("look up machine: %w", err)
		}
	}
	return nil
}

func commandRuleAudit(r *common.CommandRule) map[string]interface{} {
	meta := map[string]interface{}{"name": r.Name, "allow": r.Allow, "deny": r.Deny}
	if r.MachineID != "" {
		meta["machine_id"] = r.MachineID
	} else {
		meta["machine_tags"] = r.MachineTags
	}
	return meta
}

// listCommandRules is GET /admin/command-rules.
func (s *APIServer) listCommandRules(c *gin.Context) {
	rules, err := s.store.ListCommandRules(c.Request.Context())
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, rules)
}

// createCommandRule is POST /admin/command-rules.
func (s *APIServer) createCommandRule(c *gin.Context) {
	if !requireAdminForCommandRules(c) {
		return
	}
	var in commandRuleInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	r := &common.CommandRule{CreatedBy: c.GetString("user_id")}
	in.apply(r)
	if err := s.validateCommandRule(c, r); err != nil {
		s.fail(c, err)
		return
	}
	if err := s.store.CreateCommandRule(c.Request.Context(), r); err != nil {
		s.fail(c, err)
		return
	}
	s.recordAudit(c, "command_rule.create", "command_rule:"+r.ID, commandRuleAudit(r))
	c.JSON(http.StatusCreated, r)
}

// updateCommandRule is PUT /admin/command-rules/:id.
func (s *APIServer) updateCommandRule(c *gin.Context) {
	if !requireAdminForCommandRules(c) {
		return
	}
	var in commandRuleInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx := c.Request.Context()
	r, err := s.store.GetCommandRule(ctx, c.Param("id"))
	if err != nil {
		s.fail(c, err)
		return
	}
	before := commandRuleAudit(r)
	in.apply(r)
	if err := s.validateCommandRule(c, r); err != nil {
		s.fail(c, err)
		return
	}
	if err := s.store.UpdateCommandRule(ctx, r); err != nil {
		s.fail(c, err)
		return
	}
	s.recordAudit(c, "command_rule.update", "command_rule:"+r.ID, map[string]interface{}{"before": before, "after": commandRuleAudit(r)})
	c.JSON(http.StatusOK, r)
}

// deleteCommandRule is DELETE /admin/command-rules/:id.
func (s *APIServer) deleteCommandRule(c *gin.Context) {
	if !requireAdminForCommandRules(c) {
		return
	}
	ctx := c.Request.Context()
	r, err := s.store.GetCommandRule(ctx, c.Param("id"))
	if err != nil {
		s.fail(c, err)
		return
	}
	if err := s.store.DeleteCommandRule(ctx, r.ID); err != nil {
		s.fail(c, err)
		return
	}
	s.recordAudit(c, "command_rule.delete", "command_rule:"+r.ID, commandRuleAudit(r))
	c.JSON(http.StatusOK, gin.H{"message": "command rule deleted"})
}

// commandCheckInput names a machine and a command to test against the rules.
type commandCheckInput struct {
	Machine string `json:"machine" binding:"required"`
	// Command is empty for an interactive shell.
	Command string `json:"command"`
}

// CommandCheckResult says whether a command would run.
type CommandCheckResult struct {
	Allowed bool     `json:"allowed"`
	Reason  string   `json:"reason,omitempty"`
	RuleIDs []string `json:"rule_ids,omitempty"`
}

// checkCommandRule is POST /admin/command-rules/check: what the rules in
// force would decide for a command on a machine, by name or ID. Nothing is
// run or audited.
func (s *APIServer) checkCommandRule(c *gin.Context) {
	var in commandCheckInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx := c.Request.Context()
	m, err := s.store.GetMachineByName(ctx, in.Machine)
	if err != nil {
		m, err = s.store.GetMachine(ctx, in.Machine)
	}
	if err != nil {
		s.fail(c, err)
		return
	}
	rules, err := s.store.ListCommandRules(ctx)
	if err != nil {
		s.fail(c, err)
		return
	}
	d := common.CheckCommand(rules, m, in.Command, in.Command == "")
	c.JSON(http.StatusOK, CommandCheckResult{Allowed: d.Allowed, Reason: d.Reason, RuleIDs: d.RuleIDs})
}
