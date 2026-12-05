package bot

import (
	"context"
	"testing"
	"time"

	"github.com/angch/gogcbot/pkg/db"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func TestRunSleeperProfileRescan_CatchesDelayedBioEdit(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.Detector.Enabled = true
	b.cfg.Detector.NewUserSpamBio.Enabled = true
	b.cfg.SleeperRescan.Enabled = true
	b.cfg.SleeperRescan.MaxReputation = 5
	b.cfg.SleeperRescan.FastIntervalMinutes = 5
	b.cfg.SleeperRescan.FastWindowHours = 1
	b.cfg.SleeperRescan.SlowIntervalMinutes = 60
	b.cfg.SleeperRescan.SlowWindowHours = 24
	b.detector = BuildDetector(b.cfg, b.db)

	var banned bool
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if _, ok := c.(tgbotapi.BanChatMemberConfig); ok {
			banned = true
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})
	b.SetMockSendFunc(func(c tgbotapi.Chattable) (tgbotapi.Message, error) {
		return tgbotapi.Message{MessageID: 1}, nil
	})

	now := time.Now()
	userID := int64(9052830931)
	_, _, err := b.db.GetOrCreateUser(userID, "", "Pink", "", 0)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	_ = b.db.LogUserJoin(userID, -1001072966891, "Golang Malaysia", "supergroup")
	_, _ = b.db.Exec(`UPDATE user_joins SET joined_at = ? WHERE user_id = ?`, now.Add(-15*time.Minute), userID)

	// Simulate sleeper user updating their bio after joining (fetched_at was 10m ago, now has spam bio in mock GetChat)
	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:    userID,
		FirstName: "Pink",
		Bio:       "https://t.me/+hHQkZ40iezg4YzQy 无-风-险-项-目 小额代收 2个小时赚/9OOO",
		FetchedAt: now.Add(-10 * time.Minute),
	})

	res, err := b.RunSleeperProfileRescan(context.Background(), now)
	if err != nil {
		t.Fatalf("RunSleeperProfileRescan failed: %v", err)
	}
	if res.BannedCount != 1 {
		t.Fatalf("expected 1 sleeper user banned, got %+v", res)
	}
	if !banned {
		t.Errorf("expected BanChatMemberConfig to be sent")
	}

	u, err := b.db.GetUserByID(userID)
	if err != nil || u == nil || !u.IsBanned {
		t.Errorf("expected user %d to be marked banned in DB, got %+v", userID, u)
	}
}
