package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/angch/gogcbot/pkg/db"
	"github.com/spf13/cobra"
)

var (
	userOutputFile string
	userJSON       bool
)

var userCmd = &cobra.Command{
	Use:     "user <@username|user_id>",
	Aliases: []string{"userinfo", "inspect-user", "get-user", "dump-user", "u"},
	Short:   "Dump all database information about a telegram user, including profiles",
	Long: `Dump all stored database records for a specified Telegram user by @username or numeric User ID.
Includes core user record, cached Telegram profile & bio, spam bio matching status,
logged messages, reputation change logs, and moderation flags/bans.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, database, _, err := openConfigAndDB(cfgFile)
		if err != nil {
			return err
		}
		defer database.Close()

		dump, err := database.GetUserFullDump(args[0], cfg.SuperAdminID, cfg.AutoFlag.BlockedKeywords...)
		if err != nil {
			return fmt.Errorf("failed to find user: %w", err)
		}

		var outputContent string
		if userJSON {
			data, err := json.MarshalIndent(dump, "", "  ")
			if err != nil {
				return fmt.Errorf("failed to marshal user data to JSON: %w", err)
			}
			outputContent = string(data) + "\n"
		} else {
			outputContent = db.FormatUserDump(dump)
		}

		return writeReportOutput(cmd.OutOrStdout(), userOutputFile, outputContent, "User dossier successfully saved to")
	},
}

func init() {
	userCmd.Flags().StringVarP(&userOutputFile, "output", "o", "", "output file path to write the user dossier (default is stdout)")
	userCmd.Flags().BoolVar(&userJSON, "json", false, "output raw user record in JSON format")
	rootCmd.AddCommand(userCmd)
}
