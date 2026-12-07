package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/angch/gogcbot/pkg/db"
	"github.com/spf13/cobra"
)

var (
	backfillForce   bool
	backfillDelayMs int
)

var backfillProfilesCmd = &cobra.Command{
	Use:   "backfill-profiles",
	Short: "Backfill user profiles (bio and profile pictures) from Telegram API",
	RunE: func(cmd *cobra.Command, args []string) error {
		_, database, b, dbPath, err := openBot(cfgFile)
		if err != nil {
			return err
		}
		defer database.Close()

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		delay := time.Duration(backfillDelayMs) * time.Millisecond
		if delay <= 0 {
			delay = 100 * time.Millisecond
		}

		fmt.Println("🚀 Starting Telegram user profile backfill...")
		fmt.Printf("Database: %s | Delay: %v | Force All: %t\n", dbPath, delay, backfillForce)

		success, failed, err := b.BackfillUserProfiles(ctx, delay, backfillForce, func(curr, total int, u *db.User, p *db.UserProfile, err error) {
			if err != nil {
				if p != nil && p.NotFound {
					fmt.Printf("[%d/%d] ⚠️ User %d (@%s): profile not found on Telegram (marked as not found)\n", curr, total, u.UserID, u.Username)
				} else {
					fmt.Printf("[%d/%d] ❌ User %d (@%s): %v\n", curr, total, u.UserID, u.Username, err)
				}
			} else {
				bioSnippet := truncateSnippet(p.Bio, 30, "(no bio)")
				fmt.Printf("[%d/%d] ✅ User %d (@%s) | Photos: %d | Bio: %s\n", curr, total, u.UserID, u.Username, p.PhotoCount, bioSnippet)
			}
		})

		fmt.Println("\n📊 === Profile Backfill Summary ===")
		fmt.Printf("Successfully Fetched : %d\n", success)
		fmt.Printf("Failed / Not Found   : %d\n", failed)
		if err != nil && !errors.Is(err, context.Canceled) {
			return err
		}
		return nil
	},
}

func init() {
	backfillProfilesCmd.Flags().BoolVar(&backfillForce, "force", false, "Force re-fetching profiles for all users even if already saved")
	backfillProfilesCmd.Flags().IntVar(&backfillDelayMs, "delay-ms", 100, "Delay in milliseconds between Telegram API requests to prevent rate limiting")
	rootCmd.AddCommand(backfillProfilesCmd)
}
