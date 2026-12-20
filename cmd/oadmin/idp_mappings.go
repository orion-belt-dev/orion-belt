package main

import (
	"fmt"
	"strings"

	"github.com/orion-belt-dev/orion-belt/pkg/cliflags"
	"github.com/orion-belt-dev/orion-belt/pkg/sdk"
	"github.com/spf13/cobra"
)

func newIdPMappingsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "idp-mappings",
		Aliases: []string{"group-mappings"},
		Short:   "Map identity-provider groups to roles and machine grants",
		Long: `A mapping gives members of an identity-provider group a role, a machine
grant, or both. Access is applied when a user signs in through single sign-on
and taken away when a sign-in stops listing the group. Creating, changing or
deleting a mapping applies it at once to every user who has signed in through
the provider, from the groups their last sign-in listed.

A mapping raises a role but lowers only a role it gave. Grants made by hand
are never changed.`,
	}

	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List group mappings",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			mappings, err := api().ListIdPGroupMappings(ctx())
			if err != nil {
				cliflags.Fatalf("listing group mappings: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(mappings)
				return
			}
			t := cliflags.NewTable("ID", "GROUP", "ROLE", "GRANT", "ACCESS ROLE")
			for _, m := range mappings {
				t.Row(m.ID, m.Group, cliflags.OrDash(m.Role), describeIdPGrant(m.Grant), cliflags.OrDash(m.AccessRoleID))
			}
			t.Flush()
		},
	})

	var in mappingFlags
	create := &cobra.Command{
		Use:   "create",
		Short: "Add a group mapping",
		Example: `  oadmin idp-mappings create --group prod-dba --role operator
  oadmin idp-mappings create --group prod-dba --tag env=prod --access ssh --remote-user postgres
  oadmin idp-mappings create --group desk --machine 6f1c... --access rdp`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			m, err := api().CreateIdPGroupMapping(ctx(), in.input())
			if err != nil {
				cliflags.Fatalf("creating group mapping: %v", err)
			}
			printIdPMapping(m, "✓ Group mapping created")
		},
	}
	in.register(create)
	cmd.AddCommand(create)

	var up mappingFlags
	update := &cobra.Command{
		Use:   "update <id>",
		Short: "Replace a group mapping",
		Long:  "Replaces the mapping with the flags given; flags left out are cleared, not kept.",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			m, err := api().UpdateIdPGroupMapping(ctx(), args[0], up.input())
			if err != nil {
				cliflags.Fatalf("updating group mapping: %v", err)
			}
			printIdPMapping(m, "✓ Group mapping saved")
		},
	}
	up.register(update)
	cmd.AddCommand(update)

	cmd.AddCommand(&cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a group mapping and the access it gave",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if err := api().DeleteIdPGroupMapping(ctx(), args[0]); err != nil {
				cliflags.Fatalf("deleting group mapping: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(map[string]string{"deleted": args[0]})
				return
			}
			cliflags.Print("✓ Group mapping %s deleted", args[0])
		},
	})
	return cmd
}

type mappingFlags struct {
	group, role, machine, access, accessRole string
	tags                                     map[string]string
	remoteUsers                              []string
}

func (f *mappingFlags) register(c *cobra.Command) {
	c.Flags().StringVar(&f.group, "group", "", "group name as the provider's groups claim lists it")
	c.Flags().StringVar(&f.role, "role", "", "role to give members: admin, operator, auditor or user")
	c.Flags().StringVar(&f.machine, "machine", "", "machine ID to grant access to")
	c.Flags().StringToStringVar(&f.tags, "tag", nil, "grant access to every machine with these tags (key=value, repeatable)")
	c.Flags().StringVar(&f.access, "access", "", "access type of the grant: ssh, scp, both, rdp, vnc or k8s")
	c.Flags().StringSliceVar(&f.remoteUsers, "remote-user", nil, "remote login (or k8s namespace/role) the grant allows (repeatable)")
	c.Flags().StringVar(&f.accessRole, "access-role", "", "access role ID to give members (see oadmin access-roles)")
	_ = c.MarkFlagRequired("group")
}

func (f *mappingFlags) input() sdk.IdPGroupMappingInput {
	in := sdk.IdPGroupMappingInput{Group: f.group, Role: f.role, AccessRoleID: f.accessRole}
	if f.machine != "" || len(f.tags) > 0 || f.access != "" || len(f.remoteUsers) > 0 {
		in.Grant = &sdk.IdPGrant{MachineID: f.machine, MachineTags: f.tags, AccessType: f.access, RemoteUsers: f.remoteUsers}
	}
	return in
}

func printIdPMapping(m *sdk.IdPGroupMapping, headline string) {
	if flags.JSON {
		cliflags.MustPrintJSON(m)
		return
	}
	cliflags.Print("%s (%s)\n", headline, m.ID)
	cliflags.Print("Group:   %s", m.Group)
	cliflags.Print("Role:    %s", cliflags.OrDash(m.Role))
	cliflags.Print("Grant:   %s", describeIdPGrant(m.Grant))
	cliflags.Print("Access role: %s", cliflags.OrDash(m.AccessRoleID))
}

func describeIdPGrant(g *sdk.IdPGrant) string {
	if g == nil {
		return "-"
	}
	t := sdk.CapabilityTarget{MachineID: g.MachineID, MachineTags: g.MachineTags}
	s := fmt.Sprintf("%s %s", describeTargetMachines(t), g.AccessType)
	if len(g.RemoteUsers) > 0 {
		s += " as " + strings.Join(g.RemoteUsers, ", ")
	}
	return s
}
