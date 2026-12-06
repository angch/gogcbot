package cmd

import (
	"fmt"

	"github.com/angch/gogcbot/pkg/db"
	"github.com/spf13/cobra"
)

var (
	listUsersOutputFile     string
	listUsersGoodOnly       bool
	listUsersBadOnly        bool
	listUsersManualBansOnly bool
	listUsersLimit          int
)

var listUsersCmd = &cobra.Command{
	Use:     "list-users",
	Aliases: []string{"users", "listusers"},
	Short:   "List known good and bad users with metadata in Markdown format",
	Long: `List known good users (username, ID, reputation, message count, role, etc.)
followed by known bad users (banned, highlighting manual moderator bans vs automated trigger bans)
in Markdown format.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, database, _, err := openConfigAndDB(cfgFile)
		if err != nil {
			return err
		}
		defer database.Close()

		goodUsers, badUsers, err := database.GetUserDirectoryReport(cfg.SuperAdminID)
		if err != nil {
			return fmt.Errorf("failed to generate user directory report: %w\n-> Action: Ensure the database schema is intact and accessible.", err)
		}

		opts := db.UserReportOptions{
			SuperAdminID:   cfg.SuperAdminID,
			GoodOnly:       listUsersGoodOnly,
			BadOnly:        listUsersBadOnly,
			ManualBansOnly: listUsersManualBansOnly,
			Limit:          listUsersLimit,
			DatabaseName:   cfg.DBPath,
		}

		markdownReport := db.GenerateUserDirectoryMarkdown(goodUsers, badUsers, opts)

		return writeReportOutput(cmd.OutOrStdout(), listUsersOutputFile, markdownReport, "User directory Markdown report written to")
	},
}

func init() {
	listUsersCmd.Flags().StringVarP(&listUsersOutputFile, "output", "o", "", "Write Markdown output to a file instead of stdout")
	listUsersCmd.Flags().BoolVar(&listUsersGoodOnly, "good-only", false, "List only known good users")
	listUsersCmd.Flags().BoolVar(&listUsersBadOnly, "bad-only", false, "List only known bad users")
	listUsersCmd.Flags().BoolVar(&listUsersManualBansOnly, "manual-bans-only", false, "List only users manually banned by moderators")
	listUsersCmd.Flags().IntVarP(&listUsersLimit, "limit", "l", 0, "Limit number of users displayed per category (0 for unlimited)")
	rootCmd.AddCommand(listUsersCmd)
}
