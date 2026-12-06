package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/angch/gogcbot/pkg/db"
	"github.com/angch/gogcbot/pkg/detector"
)

// StartPhotoCacheLoop runs a low-priority background worker that periodically
// downloads newly referenced profile photos, stores deduplicated copies on disk,
// and records visual/hash metadata in cached_photos for future signals.
func (b *Bot) StartPhotoCacheLoop(ctx context.Context) {
	if b.cfg == nil || !b.cfg.PhotoCache.Enabled {
		return
	}
	intervalMin := b.cfg.PhotoCache.IntervalMinutes
	if intervalMin <= 0 {
		intervalMin = 5
	}
	interval := time.Duration(intervalMin) * time.Minute
	log.Printf("[Photo Cache] Started background photo cache worker (interval: %s, dir: %s)", interval, b.photoCacheDir())

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.RunPhotoCachePass(ctx)
		}
	}
}

func (b *Bot) photoCacheDir() string {
	if b.cfg != nil && strings.TrimSpace(b.cfg.PhotoCache.Dir) != "" {
		return strings.TrimSpace(b.cfg.PhotoCache.Dir)
	}
	return "photo_cache"
}

// RunPhotoCachePass fetches one batch of uncached referenced profile photos.
func (b *Bot) RunPhotoCachePass(ctx context.Context) int {
	if b.cfg == nil || !b.cfg.PhotoCache.Enabled || b.db == nil {
		return 0
	}
	batchSize := b.cfg.PhotoCache.BatchSize
	if batchSize <= 0 {
		batchSize = 10
	}
	delayMs := b.cfg.PhotoCache.DelayMs
	if delayMs <= 0 {
		delayMs = 500
	}

	profiles, err := b.db.GetUncachedPhotoProfiles(batchSize)
	if err != nil {
		log.Printf("[Photo Cache] Failed to query uncached photos: %v", err)
		return 0
	}
	if len(profiles) == 0 {
		return 0
	}

	dir := b.photoCacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("[Photo Cache] Failed to create dir %s: %v", dir, err)
		return 0
	}

	cachedCount := 0
	for i := range profiles {
		select {
		case <-ctx.Done():
			return cachedCount
		default:
		}

		prof := profiles[i]
		key := db.PhotoUniqueKey(&prof)
		fileID := prof.PhotoFileID
		if fileID == "" {
			fileID = prof.PhotoSmallFileID
		}

		photoBytes, err := b.DownloadProfilePhoto(&prof)
		if err != nil {
			status := "error"
			errStr := err.Error()
			if strings.Contains(errStr, "wrong file_id") || strings.Contains(errStr, "temporarily unavailable") || strings.Contains(errStr, "not found") {
				status = "unavailable"
			}
			_ = b.db.UpsertCachedPhoto(&db.CachedPhoto{
				FileUniqueID: key,
				UserID:       prof.UserID,
				FileID:       fileID,
				Status:       status,
				Error:        errStr,
				FetchedAt:    time.Now(),
			})
		} else {
			if cp, saveErr := saveCachedPhotoBytes(dir, key, prof.UserID, fileID, photoBytes); saveErr != nil {
				log.Printf("[Photo Cache] Failed to save photo %s: %v", key, saveErr)
			} else if err := b.db.UpsertCachedPhoto(cp); err != nil {
				log.Printf("[Photo Cache] Failed to record cached_photos for %s: %v", key, err)
			} else {
				cachedCount++
			}
		}

		if i < len(profiles)-1 {
			select {
			case <-ctx.Done():
				return cachedCount
			case <-time.After(time.Duration(delayMs) * time.Millisecond):
			}
		}
	}
	if cachedCount > 0 {
		log.Printf("[Photo Cache] Cached %d/%d referenced profile photos into %s", cachedCount, len(profiles), dir)
	}
	return cachedCount
}

func saveCachedPhotoBytes(dir, key string, userID int64, fileID string, data []byte) (*db.CachedPhoto, error) {
	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])

	analysis := detector.AnalyzeProfilePhoto(data)
	ext := "bin"
	if analysis != nil && analysis.Format != "" {
		ext = analysis.Format
	}
	safeKey := sanitizePhotoFilename(key)
	relPath := filepath.Join(dir, fmt.Sprintf("%s.%s", safeKey, ext))
	if err := os.WriteFile(relPath, data, 0o644); err != nil {
		return nil, err
	}

	cp := &db.CachedPhoto{
		FileUniqueID: key,
		UserID:       userID,
		FileID:       fileID,
		LocalPath:    relPath,
		ByteSize:     len(data),
		SHA256:       shaHex,
		Status:       "cached",
		FetchedAt:    time.Now(),
	}
	if analysis != nil {
		cp.Format = analysis.Format
		cp.Width = analysis.Width
		cp.Height = analysis.Height
		cp.EdgeDensity = analysis.EdgeDensity
		cp.UniformRatio = analysis.UniformRatio
		cp.IsGraphicOrBanner = analysis.IsGraphicOrBanner
		cp.RiskScore = analysis.RiskScore
	}
	return cp, nil
}

func sanitizePhotoFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "photo"
	}
	return b.String()
}
