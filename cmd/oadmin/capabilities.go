package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/orion-belt-dev/orion-belt/pkg/cliflags"
	"github.com/orion-belt-dev/orion-belt/pkg/sdk"
	"github.com/spf13/cobra"
)

const capabilityFileExample = `{
    "name": "Restart payment service",
    "description": "Restart the payments daemon after a config push",
    "targets": [
      {"machine_tags": {"app": "payments"}, "access_type": "ssh",
       "remote_users": ["deploy"], "commands": ["sudo systemctl restart payments"]}
    ],
    "relationships": ["grant", "tag"]
  }`

func newCapabilitiesCmd() *cobra.Command {
	caps := &cobra.Command{
		Use:     "capabilities",
		Aliases: []string{"caps"},
		Short:   "Define named capabilities (machines, logins and commands)",
		Long: `A capability definition gives a name people understand, such as "restart
payment service", to the machines, logins and commands it stands for. Every
edit stores a new version and archiving replaces deletion, so a stored
(definition, version) reference always resolves. Commands are recorded, not
enforced.`,
	}

	var archived bool
	list := &cobra.Command{
		Use:   "list",
		Short: "List capability definitions",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			defs, err := api().ListCapabilityDefinitions(ctx(), archived)
			if err != nil {
				cliflags.Fatalf("listing capabilities: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(defs)
				return
			}
			t := cliflags.NewTable("ID", "NAME", "VERSION", "TARGETS", "STATE", "UPDATED")
			for _, d := range defs {
				state := "live"
				if d.ArchivedAt != nil {
					state = "archived"
				}
				t.Row(d.ID, d.Name, d.Version, len(d.Targets), state, cliflags.FormatTime(d.UpdatedAt))
			}
			t.Flush()
		},
	}
	list.Flags().BoolVar(&archived, "archived", false, "include archived definitions")
	caps.AddCommand(list)

	caps.AddCommand(&cobra.Command{
		Use:   "show <id> [version]",
		Short: "Show a definition, or one of its versions",
		Args:  cobra.RangeArgs(1, 2),
		Run: func(cmd *cobra.Command, args []string) {
			if len(args) == 2 {
				version, err := strconv.Atoi(args[1])
				if err != nil || version < 1 {
					cliflags.Fatalf("version must be a positive integer")
				}
				v, err := api().GetCapabilityVersion(ctx(), args[0], version)
				if err != nil {
					cliflags.Fatalf("getting capability version: %v", err)
				}
				if flags.JSON {
					cliflags.MustPrintJSON(v)
					return
				}
				printCapability(v.Name, v.Description, v.Version, v.Targets, v.Relationships)
				cliflags.Print("Created:       %s", cliflags.FormatTime(v.CreatedAt))
				return
			}
			d, err := api().GetCapabilityDefinition(ctx(), args[0])
			if err != nil {
				cliflags.Fatalf("getting capability: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(d)
				return
			}
			printCapabilityDefinition(d)
		},
	})

	caps.AddCommand(&cobra.Command{
		Use:   "history <id>",
		Short: "List every version of a definition, newest first",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			versions, err := api().ListCapabilityVersions(ctx(), args[0])
			if err != nil {
				cliflags.Fatalf("listing capability versions: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(versions)
				return
			}
			t := cliflags.NewTable("VERSION", "NAME", "TARGETS", "CREATED", "BY")
			for _, v := range versions {
				t.Row(v.Version, v.Name, len(v.Targets), cliflags.FormatTime(v.CreatedAt), cliflags.OrDash(v.CreatedBy))
			}
			t.Flush()
		},
	})

	var createFile string
	create := &cobra.Command{
		Use:     "create",
		Short:   "Create a definition from a JSON file",
		Example: "  oadmin capabilities create --file - <<'JSON'\n  " + capabilityFileExample + "\n  JSON",
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			in := readCapabilityInput(createFile)
			in.Version = 0
			d, err := api().CreateCapabilityDefinition(ctx(), in)
			if err != nil {
				cliflags.Fatalf("creating capability: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(d)
				return
			}
			cliflags.Print("✓ Capability created (%s)\n", d.ID)
			printCapabilityDefinition(d)
		},
	}
	create.Flags().StringVarP(&createFile, "file", "f", "", "definition JSON file, or - for stdin")
	_ = create.MarkFlagRequired("file")
	caps.AddCommand(create)

	var updateFile string
	update := &cobra.Command{
		Use:   "update <id>",
		Short: "Replace a definition from a JSON file, adding a version",
		Long: `Replaces the definition with the JSON in --file. The file's "version" must be
the current version; start from "oadmin capabilities show <id> --json". An edit
based on an older version is refused, so two admins cannot overwrite each other.`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			in := readCapabilityInput(updateFile)
			if in.Version < 1 {
				cliflags.Fatalf(`the file needs "version": the version this edit is based on`)
			}
			d, err := api().UpdateCapabilityDefinition(ctx(), args[0], in)
			if err != nil {
				cliflags.Fatalf("updating capability: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(d)
				return
			}
			cliflags.Print("✓ Capability saved as version %d\n", d.Version)
			printCapabilityDefinition(d)
		},
	}
	update.Flags().StringVarP(&updateFile, "file", "f", "", "definition JSON file, or - for stdin")
	_ = update.MarkFlagRequired("file")
	caps.AddCommand(update)

	caps.AddCommand(&cobra.Command{
		Use:   "archive <id>",
		Short: "Archive a definition; its versions stay readable",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			d, err := api().ArchiveCapabilityDefinition(ctx(), args[0])
			if err != nil {
				cliflags.Fatalf("archiving capability: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(d)
				return
			}
			cliflags.Print("✓ Capability %q archived", d.Name)
		},
	})
	return caps
}

func readCapabilityInput(file string) sdk.CapabilityDefinitionInput {
	var data []byte
	var err error
	if file == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(file)
	}
	if err != nil {
		cliflags.Fatalf("reading definition: %v", err)
	}
	var in sdk.CapabilityDefinitionInput
	if err := json.Unmarshal(data, &in); err != nil {
		cliflags.Fatalf("parsing definition: %v", err)
	}
	return in
}

func printCapabilityDefinition(d *sdk.CapabilityDefinition) {
	printCapability(d.Name, d.Description, d.Version, d.Targets, d.Relationships)
	if d.ArchivedAt != nil {
		cliflags.Print("Archived:      %s", cliflags.FormatTime(*d.ArchivedAt))
	}
	cliflags.Print("Updated:       %s", cliflags.FormatTime(d.UpdatedAt))
}

func printCapability(name, description string, version int, targets []sdk.CapabilityTarget, rels []string) {
	cliflags.Print("Name:          %s", name)
	cliflags.Print("Version:       %d", version)
	if description != "" {
		cliflags.Print("Description:   %s", description)
	}
	cliflags.Print("Offered via:   %s", cliflags.OrDash(strings.Join(rels, ", ")))
	for i, t := range targets {
		cliflags.Print("Target %d:      %s %s as %s", i+1, describeTargetMachines(t), t.AccessType,
			cliflags.OrDash(strings.Join(t.RemoteUsers, ", ")))
		for _, c := range t.Commands {
			cliflags.Print("                 $ %s", c)
		}
	}
}

func describeTargetMachines(t sdk.CapabilityTarget) string {
	if t.MachineID != "" {
		return "machine " + t.MachineID
	}
	pairs := make([]string, 0, len(t.MachineTags))
	for k, v := range t.MachineTags {
		pairs = append(pairs, fmt.Sprintf("%s=%s", k, v))
	}
	slices.Sort(pairs)
	return "machines tagged " + strings.Join(pairs, ",")
}
