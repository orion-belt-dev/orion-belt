package main

import (
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/orion-belt-dev/orion-belt/pkg/cliflags"
	"github.com/orion-belt-dev/orion-belt/pkg/sdk"
	"github.com/spf13/cobra"
)

func newAccessRolesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "access-roles",
		Short: "Bundle machine grants into roles and assign them to users",
		Long: `An access role is a named set of machine grants. Assigning it to a user gives
them those grants as ordinary permissions; unassigning it, or removing a grant
from the role, takes them away. Editing a role applies the change to everyone
who holds it, and a grant selected by tags covers machines added later.

A role can also be given by a single sign-on group: see
"oadmin idp-mappings create --access-role". Grants made by hand are never
changed or removed by a role.`,
	}

	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List access roles",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			roles, err := api().ListAccessRoles(ctx())
			if err != nil {
				cliflags.Fatalf("listing access roles: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(roles)
				return
			}
			t := cliflags.NewTable("ID", "NAME", "GRANTS", "MEMBERS")
			for _, r := range roles {
				t.Row(r.ID, r.Name, describeRoleGrants(r.Grants), len(memberIDs(r.Members)))
			}
			t.Flush()
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "show <id>",
		Short: "Show an access role and who holds it",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			r, err := api().GetAccessRole(ctx(), args[0])
			if err != nil {
				cliflags.Fatalf("getting access role: %v", err)
			}
			printAccessRole(r, "")
		},
	})

	var createFile, updateFile string
	create := &cobra.Command{
		Use:   "create",
		Short: "Add an access role from a JSON file (admin only)",
		Example: `  oadmin access-roles create --file - <<'JSON'
  {
    "name": "dba",
    "description": "Database administrators",
    "grants": [
      {"machine_tags": {"role": "db"}, "access_type": "ssh", "remote_users": ["postgres"]},
      {"machine_id": "6f1c...", "access_type": "rdp"}
    ]
  }
  JSON`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			r, err := api().CreateAccessRole(ctx(), readAccessRole(createFile))
			if err != nil {
				cliflags.Fatalf("creating access role: %v", err)
			}
			printAccessRole(r, "✓ Access role created")
		},
	}
	create.Flags().StringVarP(&createFile, "file", "f", "", "role JSON file, or - for stdin")
	_ = create.MarkFlagRequired("file")
	cmd.AddCommand(create)

	update := &cobra.Command{
		Use:   "update <id>",
		Short: "Replace an access role from a JSON file (admin only)",
		Long:  `Replaces the name, description and grants, and applies the change to everyone who holds the role. Start from "oadmin access-roles show <id> --json".`,
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			r, err := api().UpdateAccessRole(ctx(), args[0], readAccessRole(updateFile))
			if err != nil {
				cliflags.Fatalf("updating access role: %v", err)
			}
			printAccessRole(r, "✓ Access role saved and applied")
		},
	}
	update.Flags().StringVarP(&updateFile, "file", "f", "", "role JSON file, or - for stdin")
	_ = update.MarkFlagRequired("file")
	cmd.AddCommand(update)

	cmd.AddCommand(&cobra.Command{
		Use:   "delete <id>",
		Short: "Revoke what an access role gave, then delete it (admin only)",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if err := api().DeleteAccessRole(ctx(), args[0]); err != nil {
				cliflags.Fatalf("deleting access role: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(map[string]string{"deleted": args[0]})
				return
			}
			cliflags.Print("✓ Access role %s deleted", args[0])
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:     "assign <role-id> <user>",
		Short:   "Give a user an access role (admin only)",
		Example: "  oadmin access-roles assign 2b7e... alice",
		Args:    cobra.ExactArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			userID, err := resolveUserID(api(), args[1])
			if err != nil {
				cliflags.Fatalf("%v", err)
			}
			r, err := api().AssignAccessRole(ctx(), args[0], userID)
			if err != nil {
				cliflags.Fatalf("assigning access role: %v", err)
			}
			printAccessRole(r, "✓ Access role assigned and applied")
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "unassign <role-id> <user>",
		Short: "Take a directly assigned access role away (admin only)",
		Long:  "Removes the direct assignment and the grants it gave. A role given by a single sign-on group stays until the group changes.",
		Args:  cobra.ExactArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			userID, err := resolveUserID(api(), args[1])
			if err != nil {
				cliflags.Fatalf("%v", err)
			}
			r, err := api().UnassignAccessRole(ctx(), args[0], userID)
			if err != nil {
				cliflags.Fatalf("unassigning access role: %v", err)
			}
			printAccessRole(r, "✓ Access role unassigned")
		},
	})
	return cmd
}

func readAccessRole(file string) sdk.AccessRoleInput {
	var data []byte
	var err error
	if file == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(file)
	}
	if err != nil {
		cliflags.Fatalf("reading role: %v", err)
	}
	var in sdk.AccessRoleInput
	if err := json.Unmarshal(data, &in); err != nil {
		cliflags.Fatalf("parsing role: %v", err)
	}
	return in
}

func memberIDs(members []*sdk.AccessRoleMember) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range members {
		if !seen[m.UserID] {
			seen[m.UserID] = true
			out = append(out, m.UserID)
		}
	}
	return out
}

func describeRoleGrants(grants []sdk.IdPGrant) string {
	parts := make([]string, 0, len(grants))
	for i := range grants {
		parts = append(parts, describeIdPGrant(&grants[i]))
	}
	return cliflags.OrDash(strings.Join(parts, "; "))
}

func printAccessRole(r *sdk.AccessRole, headline string) {
	if flags.JSON {
		cliflags.MustPrintJSON(r)
		return
	}
	if headline != "" {
		cliflags.Print("%s (%s)\n", headline, r.ID)
	}
	cliflags.Print("Name:     %s", r.Name)
	if r.Description != "" {
		cliflags.Print("About:    %s", r.Description)
	}
	for i := range r.Grants {
		cliflags.Print("Grant:    %s", describeIdPGrant(&r.Grants[i]))
	}
	if len(r.Members) == 0 {
		cliflags.Print("Members:  -")
		return
	}
	names := newNameIndex(api(), true, false)
	for _, m := range r.Members {
		cliflags.Print("Member:   %s (%s)", names.user(m.UserID), m.Source)
	}
}
