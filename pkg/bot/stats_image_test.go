package bot

import (
	"bytes"
	"image/png"
	"testing"
	"time"

	"github.com/angch/gogcbot/pkg/db"
)

func TestRenderStats7DImage(t *testing.T) {
	stats := &db.ModerationStats7D{
		StartDate: "2026-11-30",
		EndDate:   "2026-12-06",
		Days: []db.DailyModerationStat{
			{Date: "2026-11-30", Joins: 24, Messages: 15, Flags: 42, Bans: 33},
			{Date: "2026-12-01", Joins: 15, Messages: 6, Flags: 14, Bans: 11},
			{Date: "2026-12-02", Joins: 28, Messages: 29, Flags: 13, Bans: 12},
			{Date: "2026-12-03", Joins: 19, Messages: 18, Flags: 12, Bans: 7},
			{Date: "2026-12-04", Joins: 26, Messages: 18, Flags: 11, Bans: 9},
			{Date: "2026-12-05", Joins: 27, Messages: 61, Flags: 46, Bans: 32},
			{Date: "2026-12-06", Joins: 38, Messages: 17, Flags: 109, Bans: 41},
		},
		TotalJoins:    177,
		TotalMessages: 164,
		TotalFlags:    247,
		TotalBans:     145,
		PendingFlags:  102,
		TopTriggers: []db.TriggerStat{
			{Name: "new_user_spam_bio", Count: 98},
			{Name: "username_anomaly", Count: 65},
			{Name: "statistical_profile", Count: 42},
			{Name: "auto_flag_links", Count: 18},
		},
	}

	raw, err := RenderStats7DImage(stats)
	if err != nil {
		t.Fatalf("RenderStats7DImage failed: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("failed to decode rendered PNG: %v", err)
	}
	if cfg.Width != 800 || cfg.Height != 440 {
		t.Errorf("expected 800x440 PNG, got %dx%d", cfg.Width, cfg.Height)
	}
}

func TestDB_GetModerationStats7Days(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	now := time.Now()
	_ = b.db.LogUserJoinWithMessage(1001, -1001, "TestGroup", "supergroup", 0, now)
	_, _ = b.db.CreateResolvedFlaggedPost(-1001, 10, 1001, "Detection trigger (new_user_spam_bio): spam", "banned", 0)

	stats, err := b.db.GetModerationStats7Days(now)
	if err != nil {
		t.Fatalf("GetModerationStats7Days failed: %v", err)
	}
	if len(stats.Days) != 7 {
		t.Fatalf("expected 7 daily buckets, got %d", len(stats.Days))
	}
	if stats.TotalJoins != 1 || stats.TotalFlags != 1 || stats.TotalBans != 1 {
		t.Errorf("unexpected totals: %+v", stats)
	}
	if len(stats.TopTriggers) != 1 || stats.TopTriggers[0].Name != "new_user_spam_bio" {
		t.Errorf("unexpected TopTriggers: %+v", stats.TopTriggers)
	}
}
