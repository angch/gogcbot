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

const defaultPhotoCacheTTLDays = 7

// StartPhotoCacheLoop runs a low-priority background worker that periodically
// downloads newly referenced profile photos, computes non-reversible hashes
// (SHA-256 + 64-bit dHash), stores benign copies on disk with a 7-day TTL,
// and never persists raw image bytes for banned/zero-tolerance accounts.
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

// RunPhotoCachePass fetches one batch of uncached referenced profile photos and
// purges expired local files while preserving hash/audit metadata.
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

	// Enforce 7-day TTL on benign cached files while keeping hashes for audit.
	if expiredPaths, err := b.db.PurgeExpiredCachedPhotos(time.Now().Add(-defaultPhotoCacheTTLDays * 24 * time.Hour)); err == nil {
		for _, p := range expiredPaths {
			_ = os.Remove(p)
		}
	}

	candidates, err := b.db.GetUncachedPhotoProfiles(batchSize)
	if err != nil {
		log.Printf("[Photo Cache] Failed to query uncached photos: %v", err)
		return 0
	}
	if len(candidates) == 0 {
		return 0
	}

	dir := b.photoCacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("[Photo Cache] Failed to create dir %s: %v", dir, err)
		return 0
	}

	cachedCount := 0
	for i := range candidates {
		select {
		case <-ctx.Done():
			return cachedCount
		default:
		}

		cand := candidates[i]
		prof := cand.Profile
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
				Label:        labelForCandidate(cand.IsBanned),
				Status:       status,
				Error:        errStr,
				FetchedAt:    time.Now(),
			})
		} else {
			analysis := detector.AnalyzeProfilePhoto(photoBytes)
			matchedBad := b.applyBadPhotoHashMatch(photoBytes, analysis)
			// Never persist raw bytes for banned or bad-hash-matched profiles: fingerprint in-memory only.
			writeToDisk := !cand.IsBanned && !matchedBad
			cp, saveErr := processAndSavePhotoBytesWithAnalysis(dir, key, prof.UserID, fileID, photoBytes, analysis, writeToDisk)
			if saveErr != nil {
				log.Printf("[Photo Cache] Failed to process photo %s: %v", key, saveErr)
			} else {
				if matchedBad && cp != nil {
					cp.Label = analysis.MatchLabel
					cp.AuditReason = fmt.Sprintf("matched_bad_photo_hash:dist=%d", analysis.MatchDistance)
				}
				if err := b.db.UpsertCachedPhoto(cp); err != nil {
					log.Printf("[Photo Cache] Failed to record cached_photos for %s: %v", key, err)
				} else {
					cachedCount++
				}
			}
		}

		if i < len(candidates)-1 {
			select {
			case <-ctx.Done():
				return cachedCount
			case <-time.After(time.Duration(delayMs) * time.Millisecond):
			}
		}
	}
	if cachedCount > 0 {
		log.Printf("[Photo Cache] Processed %d/%d referenced profile photos (dir: %s)", cachedCount, len(candidates), dir)
	}
	return cachedCount
}

// PurgeUserCachedPhoto deletes any local cached photo file for userID and marks
// its DB audit record as purged while keeping non-reversible hashes.
func (b *Bot) PurgeUserCachedPhoto(userID int64, label, reason string) {
	if b.db == nil || userID == 0 {
		return
	}
	paths, err := b.db.PurgeCachedPhotoByUserID(userID, label, reason)
	if err != nil {
		log.Printf("[Photo Cache] Failed to purge cached photo for user %d: %v", userID, err)
		return
	}
	for _, p := range paths {
		_ = os.Remove(p)
	}
}

func labelForCandidate(isBanned bool) string {
	if isBanned {
		return "banned"
	}
	return "clean"
}

func (b *Bot) applyBadPhotoHashMatch(data []byte, analysis *detector.PhotoAnalysis) bool {
	if b.db == nil || len(data) == 0 || analysis == nil {
		return false
	}
	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])
	matched, dist, err := b.db.MatchBadPhotoHash(shaHex, analysis.DHash, 6)
	if err != nil || matched == nil {
		return false
	}
	analysis.MatchedBadHash = true
	analysis.MatchDistance = dist
	analysis.MatchLabel = matched.Label
	return true
}

func processAndSavePhotoBytes(dir, key string, userID int64, fileID string, data []byte, writeToDisk bool) (*db.CachedPhoto, error) {
	return processAndSavePhotoBytesWithAnalysis(dir, key, userID, fileID, data, detector.AnalyzeProfilePhoto(data), writeToDisk)
}

func processAndSavePhotoBytesWithAnalysis(dir, key string, userID int64, fileID string, data []byte, analysis *detector.PhotoAnalysis, writeToDisk bool) (*db.CachedPhoto, error) {
	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])

	ext := "bin"
	if analysis != nil && analysis.Format != "" {
		ext = analysis.Format
	}

	now := time.Now()
	cp := &db.CachedPhoto{
		FileUniqueID: key,
		UserID:       userID,
		FileID:       fileID,
		ByteSize:     len(data),
		SHA256:       shaHex,
		Label:        "clean",
		Status:       "cached",
		FetchedAt:    now,
	}
	if writeToDisk {
		safeKey := sanitizePhotoFilename(key)
		relPath := filepath.Join(dir, fmt.Sprintf("%s.%s", safeKey, ext))
		if err := os.WriteFile(relPath, data, 0o644); err != nil {
			return nil, err
		}
		cp.LocalPath = relPath
	} else {
		cp.Label = "banned"
		cp.Status = "purged"
		cp.AuditReason = "no_store_banned_profile"
		cp.PurgedAt = &now
	}

	if analysis != nil {
		cp.Format = analysis.Format
		cp.Width = analysis.Width
		cp.Height = analysis.Height
		cp.DHash = analysis.DHash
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
