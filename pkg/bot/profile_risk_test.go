package bot

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/angch/gogcbot/pkg/db"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func createTestAvatarPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8((x * 3) % 256), uint8((y * 3) % 256), 140, 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestEvaluateUserContext_ProfileRiskFallback_PhotoAndWhatsAppOrder(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.Detector.Enabled = true
	b.cfg.Detector.ProfileRisk.Enabled = true
	b.cfg.Detector.ProfileRisk.FetchPhoto = true
	b.cfg.Detector.ProfileRisk.BanScoreThreshold = 50
	b.cfg.Detector.ProfileRisk.FlagScoreThreshold = 30
	b.cfg.Detector.ProfileRisk.BanPenalty = 50
	b.detector = BuildDetector(b.cfg, b.db)

	photoDownloaded := false
	b.SetMockDownloadFileFunc(func(fileID string) ([]byte, error) {
		photoDownloaded = true
		return createTestAvatarPNG(200, 200), nil
	})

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

	userID := int64(7151464322)
	user, _, err := b.db.GetOrCreateUser(userID, "", "Jesicca", "Jess", 0)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	profile := &db.UserProfile{
		UserID:      userID,
		FirstName:   "Jesicca",
		LastName:    "Jess",
		Bio:         "https://wa.me/message/F7MFQSOPMBQCL1 Sila wasabi bila nak order",
		HasPhoto:    true,
		PhotoCount:  1,
		PhotoFileID: "AQADBAAD1xFrG_NuCVAACAMAA4KvQqoBAAOd5_MG1FzE2T0E",
		FetchedAt:   time.Now(),
	}
	if err := b.db.SaveUserProfile(profile); err != nil {
		t.Fatalf("failed to save user profile: %v", err)
	}

	results, err := b.EvaluateUserContext(user, profile, -1001072966891, "Golang Malaysia", true, 0)
	if err != nil {
		t.Fatalf("EvaluateUserContext failed: %v", err)
	}
	if !photoDownloaded {
		t.Fatalf("expected fallback check to download profile photo after primary checks passed")
	}
	if len(results) != 1 || !results[0].Triggered || results[0].TriggerID != "profile_risk" {
		t.Fatalf("expected profile_risk trigger to fire, got %+v", results)
	}

	alertMsg := &db.Message{
		ChatID:    -1001072966891,
		MessageID: 0,
		UserID:    userID,
		Text:      FormatUserTriggerAlertSnippet(results[0].TriggerID, user, profile),
		CreatedAt: time.Now(),
	}
	b.ExecuteActions(-1001072966891, user, alertMsg, results[0].Actions)

	if !banned {
		t.Errorf("expected BanChatMemberConfig to be sent")
	}
	updated, err := b.db.GetUserByID(userID)
	if err != nil || updated == nil {
		t.Fatalf("failed to reload user: %v", err)
	}
	if !updated.IsBanned {
		t.Errorf("expected user to be marked banned in DB")
	}
	if updated.Reputation > -50 {
		t.Errorf("expected user reputation to be devalued to <= -50, got %d", updated.Reputation)
	}
}
