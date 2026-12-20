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

func newAnomalySettingsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "anomaly-settings",
		Short: "Tune the anomaly detector's thresholds",
		Long: `The anomaly detector flags sessions for review; it never blocks them. These
thresholds decide when it flags:

  first_access_enabled          flag a user's first session on a sensitive machine
  first_access_min_sensitivity  medium or high: the lowest sensitivity that counts
  off_hours_enabled             flag sessions started outside the user's usual hours
  history_limit                 how many of the user's past sessions are read
  min_history                   past sessions needed before off-hours is judged
  hour_tolerance                hours either side of the usual ones that are not flagged

A change applies to the next session that starts.`,
	}

	cmd.AddCommand(&cobra.Command{
		Use:   "show",
		Short: "Show the anomaly thresholds in force",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			s, err := api().GetAnomalySettings(ctx())
			if err != nil {
				cliflags.Fatalf("getting anomaly settings: %v", err)
			}
			if flags.JSON {
				cliflags.MustPrintJSON(s)
				return
			}
			printAnomalySettings(s)
		},
	})

	var file string
	var preview bool
	set := &cobra.Command{
		Use:   "set",
		Short: "Replace the anomaly thresholds from a JSON file (admin only)",
		Long: `Replaces every threshold with the JSON in --file ("-" reads stdin). Start from
"oadmin anomaly-settings show --json". With --preview nothing is saved: the
latest sessions are replayed under the thresholds in force and under the new
ones, and the difference is printed.`,
		Example: `  oadmin anomaly-settings show --json > anomaly.json
  # edit anomaly.json, then check what would change before saving it
  oadmin anomaly-settings set --file anomaly.json --preview
  oadmin anomaly-settings set --file anomaly.json`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			var data []byte
			var err error
			if file == "-" {
				data, err = io.ReadAll(os.Stdin)
			} else {
				data, err = os.ReadFile(file)
			}
			if err != nil {
				cliflags.Fatalf("reading settings: %v", err)
			}
			var s sdk.AnomalySettings
			if err := json.Unmarshal(data, &s); err != nil {
				cliflags.Fatalf("parsing settings: %v", err)
			}
			if preview {
				p, err := api().PreviewAnomalySettings(ctx(), s)
				if err != nil {
					cliflags.Fatalf("previewing anomaly settings: %v", err)
				}
				if flags.JSON {
					cliflags.MustPrintJSON(p)
					return
				}
				printAnomalyPreview(p)
				return
			}
			saved, err := api().PutAnomalySettings(ctx(), s)
			if err != nil {
				cliflags.Fatalf("saving anomaly settings: %v", err)
			}
			cliflags.Print("✓ Anomaly settings saved\n")
			printAnomalySettings(saved)
		},
	}
	set.Flags().StringVarP(&file, "file", "f", "", "settings JSON file, or - for stdin")
	set.Flags().BoolVar(&preview, "preview", false, "show what would change without saving")
	_ = set.MarkFlagRequired("file")
	cmd.AddCommand(set)
	return cmd
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func printAnomalySettings(s *sdk.AnomalySettings) {
	cliflags.Print("First access:   %s (sensitivity %s and above)", onOff(s.FirstAccessEnabled), s.FirstAccessMinSensitivity)
	cliflags.Print("Off hours:      %s (after %d sessions, ±%dh)", onOff(s.OffHoursEnabled), s.MinHistory, s.HourTolerance)
	cliflags.Print("History read:   %d sessions", s.HistoryLimit)
	if !s.UpdatedAt.IsZero() {
		cliflags.Print("Updated:        %s by %s", s.UpdatedAt.Format("2006-01-02 15:04"), cliflags.OrDash(s.UpdatedBy))
	}
}

func printAnomalyPreview(p *sdk.AnomalyPreview) {
	cliflags.Print("Sessions replayed: %d", p.SessionsChecked)
	cliflags.Print("%-20s %8s %9s", "KIND", "CURRENT", "PROPOSED")
	for _, k := range []string{"first_time_access", "off_hours"} {
		cliflags.Print("%-20s %8d %9d", k, p.Current[k], p.Proposed[k])
	}
	if len(p.Changes) == 0 {
		cliflags.Print("\nNo session's flags change.")
		return
	}
	cliflags.Print("\n%-36s %-17s %-28s %s", "SESSION", "STARTED", "CURRENT", "PROPOSED")
	for _, c := range p.Changes {
		cliflags.Print("%-36s %-17s %-28s %s", c.SessionID, c.StartTime.Format("2006-01-02 15:04"),
			cliflags.OrDash(strings.Join(c.Current, ",")), cliflags.OrDash(strings.Join(c.Proposed, ",")))
	}
	if p.ChangesTruncated {
		cliflags.Print("(more sessions change than are listed)")
	}
}
