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

func TestPhotoCache_DBAndSave(t *testing.T) {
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
	cp, err := saveCachedPhotoBytes(dir, "unique_photo_1", 1001, "file_id_abc", makeTinyPNG(t))
	if err != nil {
		t.Fatalf("saveCachedPhotoBytes: %v", err)
	}
	if cp.Format != "png" || cp.Width != 32 || cp.Height != 32 || cp.SHA256 == "" {
		t.Errorf("unexpected cached photo metadata: %+v", cp)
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
}
