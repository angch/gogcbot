package cmd

import (
	"fmt"

	"github.com/angch/gogcbot/pkg/db"
	"github.com/spf13/cobra"
)

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Inspect database stats and configuration status",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, database, _, err := openConfigAndDB(cfgFile)
		if err != nil {
			return err
		}
		defer database.Close()

		stats, err := database.GetStats()
		if err != nil {
			return fmt.Errorf("failed to query database stats: %w\n-> Action: Ensure the database schema is initialized by running 'gogcbot run'.", err)
		}

		fmt.Println("📊 === GoGCBot Status Summary ===")
		fmt.Printf("Config File Path    : %s\n", cfgFile)
		fmt.Printf("Database Path       : %s\n", cfg.DBPath)
		fmt.Printf("Super Admin ID      : %d\n", cfg.SuperAdminID)
		fmt.Printf("Moderation Group ID : %d\n", cfg.ModerationGroupID)
		fmt.Printf("Auto-Flag Enabled   : %t\n", cfg.AutoFlag.Enabled)
		fmt.Println("---------------------------------")
		fmtPrintfStats(stats)
		if lat, err := database.GetLatencySummary(24, true); err == nil && lat.Count > 0 {
			fmt.Println("---------------------------------")
			fmt.Printf("Spam Latency 24h (n=%d): Avg %.0fms | P50 %dms | P95 %dms | Max %dms (Detect %.0fms, Action %.0fms, TG-Lag %.0fms)\n",
				lat.Count, lat.AvgTotalMs, lat.P50TotalMs, lat.P95TotalMs, lat.MaxTotalMs,
				lat.AvgDetectMs, lat.AvgActionMs, lat.AvgTGLagMs)
		}
		return nil
	},
}

func fmtPrintfStats(stats *db.Stats) {
	fmt.Printf("Total Monitored Groups : %d\n", stats.TotalGroups)
	fmt.Printf("Total Tracked Users    : %d\n", stats.TotalUsers)
	fmt.Printf("Total Logged Messages  : %d\n", stats.TotalMessages)
	fmt.Printf("Pending Mod Flags      : %d\n", stats.PendingFlags)
	fmt.Printf("Resolved Mod Flags     : %d\n", stats.ResolvedFlags)
	fmt.Printf("Cached User Profiles   : %d\n", stats.TotalUserProfiles)
}

func init() {
	rootCmd.AddCommand(statusCmd)
}
