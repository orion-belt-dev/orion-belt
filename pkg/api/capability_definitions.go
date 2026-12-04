package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/orion-belt-dev/orion-belt/pkg/apperr"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
)

// capabilityDefinitionInput is what a client may set on a definition. The
// server owns the ID, timestamps and authorship.
type capabilityDefinitionInput struct {
	Name          string                    `json:"name"`
	Description   string                    `json:"description"`
	Targets       []common.CapabilityTarget `json:"targets"`
	Relationships []string                  `json:"relationships"`
	// Version is the version the edit is based on. Required on update; an
	// edit based on an older version is refused with 409.
	Version int `json:"version"`
}

func (in *capabilityDefinitionInput) definition() *common.CapabilityDefinition {
	return &common.CapabilityDefinition{
		Name:        in.Name,
		Description: in.Description,
		CapabilitySpec: common.CapabilitySpec{
			Targets:       in.Targets,
			Relationships: in.Relationships,
		},
	}
}

// validateCapabilityDefinition checks d and that every machine it names
// exists.
func (s *APIServer) validateCapabilityDefinition(c *gin.Context, d *common.CapabilityDefinition) error {
	if err := d.Validate(validateGrantTargets); err != nil {
		return apperr.Invalidf(err.Error())
	}
	for i, t := range d.Targets {
		if t.MachineID == "" {
			continue
		}
		if _, err := s.store.GetMachine(c.Request.Context(), t.MachineID); err != nil {
			if errors.Is(err, database.ErrNotFound) {
				return apperr.Invalidf(fmt.Sprintf("targets[%d]: machine %q not found", i, t.MachineID))
			}
			return fmt.Errorf("look up machine: %w", err)
		}
	}
	return nil
}

// listCapabilityDefinitions is GET /capability-definitions. Any signed-in
// user can read definitions; ?archived=true includes archived ones.
func (s *APIServer) listCapabilityDefinitions(c *gin.Context) {
	defs, err := s.store.ListCapabilityDefinitions(c.Request.Context(), c.Query("archived") == "true")
	if err != nil {
		s.fail(c, fmt.Errorf("list capability definitions: %w", err))
		return
	}
	c.JSON(http.StatusOK, defs)
}

// getCapabilityDefinition is GET /capability-definitions/:id.
func (s *APIServer) getCapabilityDefinition(c *gin.Context) {
	d, err := s.store.GetCapabilityDefinition(c.Request.Context(), c.Param("id"))
	if err != nil {
		s.fail(c, fmt.Errorf("get capability definition: %w", err))
		return
	}
	c.JSON(http.StatusOK, d)
}

// listCapabilityVersions is GET /capability-definitions/:id/versions, newest
// first.
func (s *APIServer) listCapabilityVersions(c *gin.Context) {
	versions, err := s.store.ListCapabilityVersions(c.Request.Context(), c.Param("id"))
	if err != nil {
		s.fail(c, fmt.Errorf("list capability versions: %w", err))
		return
	}
	c.JSON(http.StatusOK, versions)
}

// getCapabilityVersion is GET /capability-definitions/:id/versions/:version.
// It resolves archived definitions too, so a stored reference always does.
func (s *APIServer) getCapabilityVersion(c *gin.Context) {
	version, err := strconv.Atoi(c.Param("version"))
	if err != nil || version < 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "version must be a positive integer"})
		return
	}
	v, err := s.store.GetCapabilityVersion(c.Request.Context(), c.Param("id"), version)
	if err != nil {
		s.fail(c, fmt.Errorf("get capability version: %w", err))
		return
	}
	c.JSON(http.StatusOK, v)
}

// createCapabilityDefinition is POST /admin/capability-definitions.
func (s *APIServer) createCapabilityDefinition(c *gin.Context) {
	var in capabilityDefinitionInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	d := in.definition()
	if err := s.validateCapabilityDefinition(c, d); err != nil {
		s.fail(c, err)
		return
	}
	if err := s.store.CreateCapabilityDefinition(c.Request.Context(), d, c.GetString("user_id")); err != nil {
		s.fail(c, fmt.Errorf("create capability definition: %w", err))
		return
	}
	s.recordAudit(c, "capability.create", "capability_definition", map[string]interface{}{
		"definition_id": d.ID,
		"name":          d.Name,
		"version":       d.Version,
	})
	c.JSON(http.StatusCreated, d)
}

// updateCapabilityDefinition is PUT /admin/capability-definitions/:id. The
// body replaces the definition and names the version it was based on. An
// edit that changes nothing returns the current version without adding one.
func (s *APIServer) updateCapabilityDefinition(c *gin.Context) {
	var in capabilityDefinitionInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if in.Version < 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "version (the version this edit is based on) is required"})
		return
	}
	ctx := c.Request.Context()
	current, err := s.store.GetCapabilityDefinition(ctx, c.Param("id"))
	if err != nil {
		s.fail(c, fmt.Errorf("get capability definition: %w", err))
		return
	}
	d := in.definition()
	d.ID = current.ID
	if err := s.validateCapabilityDefinition(c, d); err != nil {
		s.fail(c, err)
		return
	}
	if current.ArchivedAt == nil && current.Version == in.Version && sameCapabilityContent(current, d) {
		c.JSON(http.StatusOK, current)
		return
	}
	if err := s.store.UpdateCapabilityDefinition(ctx, d, in.Version, c.GetString("user_id")); err != nil {
		s.fail(c, fmt.Errorf("update capability definition: %w", err))
		return
	}
	s.recordAudit(c, "capability.update", "capability_definition", map[string]interface{}{
		"definition_id": d.ID,
		"name":          d.Name,
		"version":       d.Version,
	})
	c.JSON(http.StatusOK, d)
}

// archiveCapabilityDefinition is DELETE /admin/capability-definitions/:id.
// Definitions are archived, not deleted: their versions stay resolvable.
func (s *APIServer) archiveCapabilityDefinition(c *gin.Context) {
	ctx := c.Request.Context()
	id := c.Param("id")
	archived, err := s.store.ArchiveCapabilityDefinition(ctx, id, c.GetString("user_id"))
	if err != nil {
		s.fail(c, fmt.Errorf("archive capability definition: %w", err))
		return
	}
	d, err := s.store.GetCapabilityDefinition(ctx, id)
	if err != nil {
		s.fail(c, fmt.Errorf("get capability definition: %w", err))
		return
	}
	if archived {
		s.recordAudit(c, "capability.archive", "capability_definition", map[string]interface{}{
			"definition_id": d.ID,
			"name":          d.Name,
			"version":       d.Version,
		})
	}
	c.JSON(http.StatusOK, d)
}

// sameCapabilityContent reports whether a and b have the same name,
// description and spec, both already normalized.
func sameCapabilityContent(a, b *common.CapabilityDefinition) bool {
	if a.Name != b.Name || a.Description != b.Description {
		return false
	}
	ja, errA := json.Marshal(a.CapabilitySpec)
	jb, errB := json.Marshal(b.CapabilitySpec)
	return errA == nil && errB == nil && bytes.Equal(ja, jb)
}
