package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/angch/gogcbot/pkg/config"
	"github.com/angch/gogcbot/pkg/db"
	"github.com/angch/gogcbot/pkg/detector"
	"github.com/spf13/cobra"
)

var (
	photoAuditStatus         string
	photoAuditLabel          string
	photoAuditLimit          int
	photoAuditDHash          string
	photoAuditMaxHamming     int
	photoAuditPurgeBanned    bool
	photoAuditPurgeOlderDays int
)

var photoAuditCmd = &cobra.Command{
	Use:   "photo-audit",
	Short: "Offline CLI audit of cached_photos fingerprints, labels, and retention purges",
	Long: `Inspects cached_photos hashes (SHA-256, 64-bit dHash), visual risk scores,
and purge audit records directly from SQLite without starting the Telegram bot
or transmitting any images over Telegram.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.LoadConfig(cfgFile)
		if err != nil {
			return fmt.Errorf("failed to load config from '%s': %w", cfgFile, err)
		}
		dbPath := cfg.DBPath
		if !filepath.IsAbs(dbPath) {
			dbPath = filepath.Join(filepath.Dir(cfgFile), dbPath)
		}
		database, err := db.OpenDB(dbPath)
		if err != nil {
			return fmt.Errorf("failed to open database at '%s': %w", dbPath, err)
		}
		defer database.Close()

		out := cmd.OutOrStdout()

		if photoAuditPurgeOlderDays > 0 {
			cutoff := time.Now().Add(-time.Duration(photoAuditPurgeOlderDays) * 24 * time.Hour)
			paths, err := database.PurgeExpiredCachedPhotos(cutoff)
			if err != nil {
				return err
			}
			removed := 0
			for _, p := range paths {
				if os.Remove(p) == nil {
					removed++
				}
			}
			fmt.Fprintf(out, "Purged %d expired local photo files (older than %d days); hashes retained.\n", removed, photoAuditPurgeOlderDays)
		}

		if photoAuditPurgeBanned {
			rows, err := database.Query(`SELECT DISTINCT c.user_id FROM cached_photos c JOIN users u ON c.user_id = u.user_id WHERE u.is_banned = 1 AND c.status = 'cached'`)
			if err != nil {
				return err
			}
			var bannedUIDs []int64
			for rows.Next() {
				var uid int64
				if rows.Scan(&uid) == nil {
					bannedUIDs = append(bannedUIDs, uid)
				}
			}
			rows.Close()
			purgedFiles := 0
			for _, uid := range bannedUIDs {
				paths, err := database.PurgeCachedPhotoByUserID(uid, "banned", "manual_audit_purge_banned")
				if err == nil {
					for _, p := range paths {
						if os.Remove(p) == nil {
							purgedFiles++
						}
					}
				}
			}
			fmt.Fprintf(out, "Purged %d banned user records (%d local files removed); hashes retained.\n", len(bannedUIDs), purgedFiles)
		}

		records, err := database.ListCachedPhotos(photoAuditStatus, photoAuditLabel, photoAuditLimit)
		if err != nil {
			return err
		}

		if photoAuditDHash != "" {
			fmt.Fprintf(out, "Matching dHash %s (max Hamming distance %d):\n", photoAuditDHash, photoAuditMaxHamming)
			matches := 0
			for _, r := range records {
				dist := detector.HammingDistanceHex(photoAuditDHash, r.DHash)
				if dist >= 0 && dist <= photoAuditMaxHamming {
					matches++
					fmt.Fprintf(out, "  dist=%d user=%d unique=%s status=%s label=%s sha256=%.12s dhash=%s risk=%d reason=%s\n",
						dist, r.UserID, r.FileUniqueID, r.Status, r.Label, r.SHA256, r.DHash, r.RiskScore, r.AuditReason)
				}
			}
			fmt.Fprintf(out, "Total dHash matches: %d\n", matches)
			return nil
		}

		fmt.Fprintf(out, "Cached Photos Audit (%d rows shown):\n", len(records))
		for _, r := range records {
			fmt.Fprintf(out, "  user=%d unique=%s status=%s label=%s %dx%d fmt=%s risk=%d sha256=%.12s dhash=%s fetched=%s\n",
				r.UserID, r.FileUniqueID, r.Status, r.Label, r.Width, r.Height, r.Format,
				r.RiskScore, r.SHA256, r.DHash, r.FetchedAt.Format("2006-01-02 15:04"))
		}
		return nil
	},
}

func init() {
	photoAuditCmd.Flags().StringVar(&photoAuditStatus, "status", "", "Filter by status (cached, purged, unavailable, error)")
	photoAuditCmd.Flags().StringVar(&photoAuditLabel, "label", "", "Filter by label (clean, banned, zero_tolerance)")
	photoAuditCmd.Flags().IntVar(&photoAuditLimit, "limit", 50, "Max rows to display")
	photoAuditCmd.Flags().StringVar(&photoAuditDHash, "dhash", "", "Find photos within Hamming distance of this 16-hex dHash")
	photoAuditCmd.Flags().IntVar(&photoAuditMaxHamming, "max-hamming", 6, "Max Hamming distance for --dhash matching")
	photoAuditCmd.Flags().BoolVar(&photoAuditPurgeBanned, "purge-banned", false, "Purge local cached files for all banned users while retaining hashes")
	photoAuditCmd.Flags().IntVar(&photoAuditPurgeOlderDays, "purge-older-than", 0, "Purge local cached files older than N days while retaining hashes")
	rootCmd.AddCommand(photoAuditCmd)
}
