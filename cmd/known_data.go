package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
)

var (
	knownDataSync bool
	knownDataList bool
)

var knownDataCmd = &cobra.Command{
	Use:     "known-data",
	Aliases: []string{"knowndata", "test-data"},
	Short:   "Manage known good and known bad datasets for rule regression testing",
	Long: `Inspect and synchronize the known good (rep >= 50) and known bad (banned users)
datasets stored in SQLite for rule validation and regression testing.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		_, database, _, err := openConfigAndDB(cfgFile)
		if err != nil {
			return err
		}
		defer database.Close()

		out := cmd.OutOrStdout()
		if knownDataSync {
			goodCnt, err := database.PopulateKnownGoodFromUsers(50)
			if err != nil {
				return fmt.Errorf("failed to populate known good data: %w", err)
			}
			badCnt, err := database.PopulateKnownBadFromUsers()
			if err != nil {
				return fmt.Errorf("failed to populate known bad data: %w", err)
			}
			fmt.Fprintf(out, "✅ Synchronized Known Datasets:\n  • Known Good (rep >= 50): %d entries\n  • Known Bad (banned users): %d entries\n", goodCnt, badCnt)
			return nil
		}

		goodUsers, err := database.GetKnownGoodUsers()
		if err != nil {
			return fmt.Errorf("failed to query known good users: %w", err)
		}
		badUsers, err := database.GetKnownBadUsers()
		if err != nil {
			return fmt.Errorf("failed to query known bad users: %w", err)
		}

		_, _ = fmt.Fprintln(out, "📊 === Known Datasets Summary ===")
		_, _ = fmt.Fprintf(out, "Known Good Users (rep >= 50) : %d\n", len(goodUsers))
		_, _ = fmt.Fprintf(out, "Known Bad Users (banned)     : %d\n\n", len(badUsers))

		if knownDataList {
			_, _ = fmt.Fprintln(out, "🟢 Known Good Profiles:")
			for i, u := range goodUsers {
				username := "@" + u.Username
				if u.Username == "" {
					username = "(no handle)"
				}
				_, _ = fmt.Fprintf(out, "  %d. %d | %s | %s | Rep: %d\n", i+1, u.UserID, username, u.DisplayName(), u.Reputation)
			}

			_, _ = fmt.Fprintln(out, "\n🔴 Known Bad Profiles (Sample):")
			maxBad := 20
			for i, u := range badUsers {
				if i >= maxBad {
					_, _ = fmt.Fprintf(out, "  ... and %d more known bad entries\n", len(badUsers)-maxBad)
					break
				}
				username := "@" + u.Username
				if u.Username == "" {
					username = "(no handle)"
				}
				_, _ = fmt.Fprintf(out, "  %d. %d | %s | %s | Reason: %s\n", i+1, u.UserID, username, u.DisplayName(), u.BanReason)
			}
		} else {
			_, _ = fmt.Fprintln(out, "💡 Use --list to inspect entries or --sync to update from users table.")
		}

		return nil
	},
}

func init() {
	knownDataCmd.Flags().BoolVar(&knownDataSync, "sync", false, "Synchronize known good and known bad datasets from users and profiles tables")
	knownDataCmd.Flags().BoolVar(&knownDataList, "list", false, "List all known good and sample known bad profiles")
	rootCmd.AddCommand(knownDataCmd)
}
