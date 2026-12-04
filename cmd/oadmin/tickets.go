package main

import (
	"github.com/orion-belt-dev/orion-belt/pkg/cliflags"
	"github.com/orion-belt-dev/orion-belt/pkg/sdk"
	"github.com/spf13/cobra"
)

func newTicketPolicyCmd() *cobra.Command {
	tp := &cobra.Command{
		Use:   "ticket-policy",
		Short: "Require change tickets on access requests",
		Long: `The ticket policy decides whether access requests must name a change ticket
(osh --ticket, or the Ticket field in the console), what a reference must look
like, and how the console links it to the ticket.`,
	}

	tp.AddCommand(&cobra.Command{
		Use:   "show",
		Short: "Show the ticket policy",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			policy, err := api().GetTicketPolicy(ctx())
			if err != nil {
				cliflags.Fatalf("getting ticket policy: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(policy)
				return
			}
			printTicketPolicy(policy)
		},
	})

	var (
		required    bool
		pattern     string
		urlTemplate string
	)
	set := &cobra.Command{
		Use:   "set",
		Short: "Replace the ticket policy (admin only)",
		Long: `Replaces the whole policy. --pattern is a regular expression the whole
reference must match; --url-template links a reference to its ticket, with
{ticket} standing for the reference. Omitted flags are cleared.`,
		Example: `  oadmin ticket-policy set --required --pattern '[A-Z][A-Z0-9]+-[0-9]+' \
    --url-template 'https://example.atlassian.net/browse/{ticket}'
  oadmin ticket-policy set            # tickets optional, no format`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			saved, err := api().PutTicketPolicy(ctx(), sdk.TicketPolicy{
				Required:    required,
				Pattern:     pattern,
				URLTemplate: urlTemplate,
			})
			if err != nil {
				cliflags.Fatalf("saving ticket policy: %v", err)
			}
			cliflags.Print("✓ Ticket policy saved\n")
			printTicketPolicy(saved)
		},
	}
	set.Flags().BoolVar(&required, "required", false, "refuse access requests that name no ticket")
	set.Flags().StringVar(&pattern, "pattern", "", "regular expression a reference must match in full")
	set.Flags().StringVar(&urlTemplate, "url-template", "", "link for a reference, with {ticket} for the reference")
	tp.AddCommand(set)
	return tp
}

func printTicketPolicy(p *sdk.TicketPolicy) {
	cliflags.Print("Required:      %s", cliflags.YesNo(p.Required))
	cliflags.Print("Format:        %s", cliflags.OrDash(p.Pattern))
	cliflags.Print("Link:          %s", cliflags.OrDash(p.URLTemplate))
	if !p.UpdatedAt.IsZero() {
		cliflags.Print("Updated:       %s", cliflags.FormatTime(p.UpdatedAt))
	}
}
