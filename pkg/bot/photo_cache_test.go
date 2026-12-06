package bot

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/angch/gogcbot/pkg/db"
	"github.com/angch/gogcbot/pkg/detector"
)

func makeTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 8), uint8(y * 8), 200, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}
	return buf.Bytes()
}

func TestPhotoCache_DBSaveAndZeroStorePurge(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	// Two users sharing the same photo_file_unique_id should deduplicate cleanly.
	for _, uid := range []int64{1001, 1002} {
		if err := b.db.SaveUserProfile(&db.UserProfile{
			UserID:            uid,
			PhotoFileID:       "file_id_abc",
			PhotoFileUniqueID: "unique_photo_1",
			HasPhoto:          true,
			PhotoCount:        1,
			FetchedAt:         time.Now(),
			UpdatedAt:         time.Now(),
		}); err != nil {
			t.Fatalf("SaveUserProfile: %v", err)
		}
	}

	uncached, err := b.db.GetUncachedPhotoProfiles(10)
	if err != nil {
		t.Fatalf("GetUncachedPhotoProfiles: %v", err)
	}
	if len(uncached) != 2 {
		t.Fatalf("expected 2 uncached profile rows before caching, got %d", len(uncached))
	}

	dir := filepath.Join(t.TempDir(), "photo_cache")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	cp, err := processAndSavePhotoBytes(dir, "unique_photo_1", 1001, "file_id_abc", makeTinyPNG(t), true)
	if err != nil {
		t.Fatalf("processAndSavePhotoBytes: %v", err)
	}
	if cp.Format != "png" || cp.Width != 32 || cp.Height != 32 || cp.SHA256 == "" || len(cp.DHash) != 16 {
		t.Errorf("unexpected cached photo metadata: %+v", cp)
	}
	if detector.HammingDistanceHex(cp.DHash, cp.DHash) != 0 {
		t.Errorf("expected self Hamming distance 0 for dhash %s", cp.DHash)
	}
	if _, err := os.Stat(cp.LocalPath); err != nil {
		t.Errorf("expected cached photo file at %s: %v", cp.LocalPath, err)
	}
	if err := b.db.UpsertCachedPhoto(cp); err != nil {
		t.Fatalf("UpsertCachedPhoto: %v", err)
	}

	// Once unique_photo_1 is cached, neither 1001 nor 1002 should be returned.
	after, err := b.db.GetUncachedPhotoProfiles(10)
	if err != nil {
		t.Fatalf("GetUncachedPhotoProfiles after cache: %v", err)
	}
	if len(after) != 0 {
		t.Errorf("expected 0 uncached profiles after caching unique key, got %d", len(after))
	}

	// Purging on ban must delete the local file while keeping non-reversible hashes.
	b.PurgeUserCachedPhoto(1001, "banned", "test_ban")
	if _, err := os.Stat(cp.LocalPath); !os.IsNotExist(err) {
		t.Errorf("expected local file %s to be deleted on purge, err=%v", cp.LocalPath, err)
	}
	rows, err := b.db.ListCachedPhotos("purged", "banned", 10)
	if err != nil || len(rows) != 1 || rows[0].SHA256 != cp.SHA256 || rows[0].DHash != cp.DHash || rows[0].LocalPath != "" {
		t.Errorf("unexpected purged audit row: %+v (err=%v)", rows, err)
	}

	// Banned no-store mode must never write a file to disk.
	noStore, err := processAndSavePhotoBytes(dir, "unique_banned_2", 2001, "file_id_ban", makeTinyPNG(t), false)
	if err != nil {
		t.Fatalf("processAndSavePhotoBytes(no-store): %v", err)
	}
	if noStore.LocalPath != "" || noStore.Status != "purged" || noStore.Label != "banned" || noStore.DHash == "" {
		t.Errorf("expected purged no-store record with dhash and empty LocalPath, got %+v", noStore)
	}

	// Matching incoming photo bytes against known-bad hashes in cached_photos
	if err := b.db.UpsertCachedPhoto(noStore); err != nil {
		t.Fatalf("UpsertCachedPhoto(noStore): %v", err)
	}
	incoming := detector.AnalyzeProfilePhoto(makeTinyPNG(t))
	if !b.applyBadPhotoHashMatch(makeTinyPNG(t), incoming) {
		t.Fatalf("expected applyBadPhotoHashMatch to match known-bad photo in cached_photos")
	}
	if !incoming.MatchedBadHash || incoming.MatchDistance != 0 || incoming.MatchLabel != "banned" {
		t.Errorf("unexpected hash match metadata: %+v", incoming)
	}

	// Low-entropy (nearly blank/flat-color) dHashes must not fuzzy-match
	_ = b.db.UpsertCachedPhoto(&db.CachedPhoto{
		FileUniqueID: "flat_banned_1",
		UserID:       9000000010,
		SHA256:       "deadbeef01",
		DHash:        "0000006a00000000",
		Label:        "banned",
		Status:       "purged",
	})
	if m, _, err := b.db.MatchBadPhotoHash("different_sha", "0000404848000000", 6); err != nil || m != nil {
		t.Errorf("expected low-entropy dHashes not to fuzzy-match, got %+v (err=%v)", m, err)
	}
}
