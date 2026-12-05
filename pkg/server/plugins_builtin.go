package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
	"github.com/orion-belt-dev/orion-belt/pkg/plugin"

	auditlogger "github.com/orion-belt-dev/orion-belt/plugins/audit-logger"
	chatops "github.com/orion-belt-dev/orion-belt/plugins/chatops-access-request"
	emailnotifications "github.com/orion-belt-dev/orion-belt/plugins/email-notifications"
	jiratickets "github.com/orion-belt-dev/orion-belt/plugins/jira-tickets"
	slacknotify "github.com/orion-belt-dev/orion-belt/plugins/notification"
	siemforwarder "github.com/orion-belt-dev/orion-belt/plugins/siem-forwarder"
	webhooknotifications "github.com/orion-belt-dev/orion-belt/plugins/webhook-notifications"
)

// registerBuiltinPlugins wires every bundled plugin directly into the
// manager. They're compiled into this binary — no dynamic .so loading, no
// CGO requirement, no arch/libc matching to get wrong. Each is enabled by
// default (see plugin.Manager.Register); whether it actually does anything
// depends on defaultPluginConfigs below plus whatever the operator configures
// from the Plugins settings UI, since most of them need credentials (webhook
// URLs, bot tokens, SMTP creds) that can't have a safe built-in default.
func registerBuiltinPlugins(m *plugin.Manager) error {
	for _, p := range []plugin.Plugin{
		auditlogger.NewPlugin(),
		slacknotify.NewPlugin(),
		emailnotifications.NewPlugin(),
		webhooknotifications.NewPlugin(),
		chatops.NewPlugin(),
		siemforwarder.NewPlugin(),
		jiratickets.NewPlugin(),
	} {
		if err := m.Register(p); err != nil {
			return err
		}
	}
	return nil
}

// defaultPluginConfigs seeds plugin_settings (once, on first boot) for
// plugins that can run with zero operator input, so a fresh install has at
// least one working plugin out of the box instead of everything sitting
// "enabled" but inert until someone visits the UI.
var defaultPluginConfigs = map[string]map[string]interface{}{
	"audit-logger": {"log_path": "/var/log/orion-belt/audit-plugin.log"},
}

// ticketRecorder lets ticketing plugins record the ticket they opened on the
// access request it was opened for. A reference already on the request is
// kept, and each link is audited.
func ticketRecorder(store database.Store, logger *common.Logger) plugin.TicketRecorder {
	return func(ctx context.Context, requestID, ticketRef string) (bool, error) {
		ref := common.NormalizeTicketRef(ticketRef)
		if ref == "" {
			return false, errors.New("empty ticket reference")
		}
		var nopolicy *common.TicketPolicy
		if err := nopolicy.CheckTicketRef(ref); err != nil {
			return false, fmt.Errorf("invalid ticket reference: %w", err)
		}
		set, err := store.SetAccessRequestTicket(ctx, requestID, ref)
		if err != nil || !set {
			return set, err
		}
		entry := common.NewAuditLog("", "access.ticket_link", "access_request:"+requestID, "", map[string]interface{}{
			"ticket_ref": ref,
		})
		if err := store.CreateAuditLog(ctx, entry); err != nil {
			logger.Warn("Failed to audit ticket %s on access request %s: %v", ref, requestID, err)
		}
		return true, nil
	}
}
