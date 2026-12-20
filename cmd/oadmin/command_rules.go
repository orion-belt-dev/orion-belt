package main

import (
	"os"
	"strings"

	"github.com/orion-belt-dev/orion-belt/pkg/cliflags"
	"github.com/orion-belt-dev/orion-belt/pkg/sdk"
	"github.com/spf13/cobra"
)

func newCommandRulesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "command-rules",
		Short: "Allow or deny commands on machines",
		Long: `A command rule restricts the commands anyone may run on one machine, or on
every machine with given tags, through the gateway, the console terminal and
the file browser. Refused commands never reach the machine and are audited
as session.command.denied.

  --deny   refuses a command matching any pattern; checked first
  --allow  refuses every command matching no pattern, refuses commands with
           shell special characters, and refuses interactive shells

Patterns compare words with runs of spaces collapsed; "*" matches anything.
Deny patterns guard against mistakes but cannot stop a command that hides
what it runs (for example a script or "sh -c"); an allow list is the control
to rely on. The file browser runs its own commands, so it stops working on a
machine with an allow list.`,
	}

	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List command rules",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			rules, err := api().ListCommandRules(ctx())
			if err != nil {
				cliflags.Fatalf("listing command rules: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(rules)
				return
			}
			t := cliflags.NewTable("ID", "NAME", "APPLIES TO", "ALLOW", "DENY")
			for _, r := range rules {
				t.Row(r.ID, r.Name, describeTargetMachines(sdk.CapabilityTarget{MachineID: r.MachineID, MachineTags: r.MachineTags}),
					cliflags.OrDash(strings.Join(r.Allow, " | ")), cliflags.OrDash(strings.Join(r.Deny, " | ")))
			}
			t.Flush()
		},
	})

	var in commandRuleFlags
	create := &cobra.Command{
		Use:   "create",
		Short: "Add a command rule (admin only)",
		Example: `  oadmin command-rules create --name payments --tag role=payments \
    --allow "systemctl restart payments" --allow "systemctl status *"
  oadmin command-rules create --name no-rm --tag env=prod --deny "rm *" --deny "shutdown*"`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			r, err := api().CreateCommandRule(ctx(), in.input())
			if err != nil {
				cliflags.Fatalf("creating command rule: %v", err)
			}
			printCommandRule(r, "✓ Command rule created")
		},
	}
	in.register(create)
	cmd.AddCommand(create)

	var up commandRuleFlags
	update := &cobra.Command{
		Use:   "update <id>",
		Short: "Replace a command rule (admin only)",
		Long:  "Replaces the rule with the flags given; flags left out are cleared, not kept.",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			r, err := api().UpdateCommandRule(ctx(), args[0], up.input())
			if err != nil {
				cliflags.Fatalf("updating command rule: %v", err)
			}
			printCommandRule(r, "✓ Command rule saved")
		},
	}
	up.register(update)
	cmd.AddCommand(update)

	cmd.AddCommand(&cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a command rule (admin only)",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if err := api().DeleteCommandRule(ctx(), args[0]); err != nil {
				cliflags.Fatalf("deleting command rule: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(map[string]string{"deleted": args[0]})
				return
			}
			cliflags.Print("✓ Command rule %s deleted", args[0])
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "check <machine> [command]",
		Short: "Show whether a command would be allowed",
		Long:  "Checks a command against the rules in force without running it. Leave the command out to check an interactive shell.",
		Example: `  oadmin command-rules check pay-01 "systemctl restart payments"
  oadmin command-rules check pay-01`,
		Args: cobra.RangeArgs(1, 2),
		Run: func(cmd *cobra.Command, args []string) {
			command := ""
			if len(args) == 2 {
				command = args[1]
			}
			res, err := api().CheckCommand(ctx(), args[0], command)
			if err != nil {
				cliflags.Fatalf("checking command: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(res)
			} else if res.Allowed {
				cliflags.Print("allowed")
			} else {
				cliflags.Print("refused: %s", res.Reason)
				if len(res.RuleIDs) > 0 {
					cliflags.Print("rules:   %s", strings.Join(res.RuleIDs, ", "))
				}
			}
			if !res.Allowed {
				os.Exit(1)
			}
		},
	})
	return cmd
}

type commandRuleFlags struct {
	name, machine string
	tags          map[string]string
	allow, deny   []string
}

func (f *commandRuleFlags) register(c *cobra.Command) {
	c.Flags().StringVar(&f.name, "name", "", "name of the rule")
	c.Flags().StringVar(&f.machine, "machine", "", "machine ID the rule applies to")
	c.Flags().StringToStringVar(&f.tags, "tag", nil, "apply to every machine with these tags (key=value, repeatable)")
	c.Flags().StringArrayVar(&f.allow, "allow", nil, "allowed command pattern (repeatable)")
	c.Flags().StringArrayVar(&f.deny, "deny", nil, "denied command pattern (repeatable)")
	_ = c.MarkFlagRequired("name")
}

func (f *commandRuleFlags) input() sdk.CommandRuleInput {
	return sdk.CommandRuleInput{Name: f.name, MachineID: f.machine, MachineTags: f.tags, Allow: f.allow, Deny: f.deny}
}

func printCommandRule(r *sdk.CommandRule, headline string) {
	if flags.JSON {
		cliflags.MustPrintJSON(r)
		return
	}
	cliflags.Print("%s (%s)\n", headline, r.ID)
	cliflags.Print("Name:        %s", r.Name)
	cliflags.Print("Applies to:  %s", describeTargetMachines(sdk.CapabilityTarget{MachineID: r.MachineID, MachineTags: r.MachineTags}))
	cliflags.Print("Allow:       %s", cliflags.OrDash(strings.Join(r.Allow, " | ")))
	cliflags.Print("Deny:        %s", cliflags.OrDash(strings.Join(r.Deny, " | ")))
}
