package cmd

import (
	"fmt"

	"github.com/angch/gogcbot/pkg/bot"
	"github.com/spf13/cobra"
)

var validateRulesCmd = &cobra.Command{
	Use:     "validate-rules",
	Aliases: []string{"check-rules", "test-rules"},
	Short:   "Validate all detector rules against known good and known bad datasets",
	Long: `Validate all registered detector rules against known good data (rep >= 50)
and known bad data (banned spammers) in the SQLite database, bypassing reputation
and banned requirements to ensure no false-positive regressions.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, database, _, err := openConfigAndDB(cfgFile)
		if err != nil {
			return err
		}
		defer database.Close()

		det := bot.BuildDetector(cfg, database)
		report, err := det.ValidateAgainstKnownGoodAndBad(database)
		if err != nil {
			return fmt.Errorf("validation check failed: %w", err)
		}

		out := cmd.OutOrStdout()
		fmt.Fprintln(out, report.Summary)

		if !report.Passed {
			return fmt.Errorf("rule validation failed with %d false positive violation(s)", len(report.FalsePositives))
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(validateRulesCmd)
}
