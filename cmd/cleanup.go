package cmd

import (
	"fmt"

	"github.com/angch/gogcbot/pkg/cleaner"
	"github.com/spf13/cobra"
)

var cleanupCmd = &cobra.Command{
	Use:   "cleanup",
	Short: "Execute a manual database retention cleanup (7-day logs & 50 posts per user)",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, database, _, err := openConfigAndDB(cfgFile)
		if err != nil {
			return err
		}
		defer database.Close()

		rc := cleaner.NewRetentionCleaner(database, cfg.CleanupIntervalHr)
		oldP, userP, err := rc.RunOnce()
		if err != nil {
			return fmt.Errorf("retention cleanup execution failed: %w\n-> Action: Check if database is locked or corrupted.", err)
		}

		fmt.Println("🧹 === Database Retention Cleanup Complete ===")
		fmt.Printf("Purged Old Messages (>7 days)     : %d\n", oldP)
		fmt.Printf("Purged Excess User Posts (>50/user): %d\n", userP)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(cleanupCmd)
}
