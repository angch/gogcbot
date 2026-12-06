package detector

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/angch/gogcbot/pkg/db"
)

func makeTestPNG(w, h int, graphicBanner bool) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if graphicBanner {
				// Solid white background with high-contrast black text/QR-like stripes
				if y > h/3 && y < 2*h/3 && (x/4)%2 == 0 {
					img.Set(x, y, color.RGBA{0, 0, 0, 255})
				} else {
					img.Set(x, y, color.RGBA{255, 255, 255, 255})
				}
			} else {
				// Smooth gradient like a natural photo
				img.Set(x, y, color.RGBA{uint8((x * 2) % 256), uint8((y * 2) % 256), 128, 255})
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestAnalyzeProfilePhoto(t *testing.T) {
	natural := AnalyzeProfilePhoto(makeTestPNG(200, 200, false))
	if !natural.Analyzed || natural.Width != 200 || natural.Height != 200 {
		t.Fatalf("expected analyzed 200x200 photo, got %+v", natural)
	}
	if natural.IsGraphicOrBanner {
		t.Errorf("expected smooth gradient not to be classified as graphic banner: %+v", natural)
	}
	if natural.RiskScore != 5 {
		t.Errorf("expected natural photo base RiskScore 5, got %d", natural.RiskScore)
	}

	banner := AnalyzeProfilePhoto(makeTestPNG(200, 200, true))
	if !banner.Analyzed || !banner.IsGraphicOrBanner {
		t.Fatalf("expected high-contrast graphic banner detection, got %+v", banner)
	}
	if banner.RiskScore < 20 {
		t.Errorf("expected graphic banner RiskScore >= 20, got %d", banner.RiskScore)
	}

	invalid := AnalyzeProfilePhoto([]byte("not-an-image"))
	if invalid.Analyzed || invalid.RiskScore != 0 {
		t.Errorf("expected invalid image not to be analyzed, got %+v", invalid)
	}
}

func TestProfileRiskTrigger_Evaluate(t *testing.T) {
	trig := NewProfileRiskTrigger(ProfileRiskTriggerConfig{
		Enabled:            true,
		MaxReputation:      5,
		MaxUserPosts:       5,
		BanScoreThreshold:  50,
		FlagScoreThreshold: 30,
		BanPenalty:         50,
		FetchPhoto:         true,
	})

	t.Run("Jesicca Jess profile with wa.me, order, and photo triggers ban & rep devaluation", func(t *testing.T) {
		photo := AnalyzeProfilePhoto(makeTestPNG(200, 200, false))
		ctx := &TriggerContext{
			User: &db.User{
				UserID:     7151464322,
				FirstName:  "Jesicca",
				LastName:   "Jess",
				Reputation: 0,
			},
			UserBio:       "https://wa.me/message/F7MFQSOPMBQCL1 Sila wasabi bila nak order",
			HasPhoto:      true,
			PhotoCount:    1,
			PhotoAnalysis: photo,
		}
		res, err := trig.Evaluate(ctx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Triggered {
			t.Fatalf("expected trigger to fire for wa.me + order + photo")
		}
		hasBan := false
		repDelta := 0
		for _, act := range res.Actions {
			if act.Type == ActionBanUser {
				hasBan = true
			}
			if act.Type == ActionAdjustReputation {
				repDelta = act.RepDelta
			}
		}
		if !hasBan {
			t.Errorf("expected ActionBanUser in actions, got %+v", res.Actions)
		}
		if repDelta > -50 {
			t.Errorf("expected reputation devaluation <= -50, got %d", repDelta)
		}
	})

	t.Run("Graphic banner photo + wa.me triggers ban with higher devaluation", func(t *testing.T) {
		photo := AnalyzeProfilePhoto(makeTestPNG(200, 200, true))
		ctx := &TriggerContext{
			User: &db.User{
				UserID:     7151464323,
				FirstName:  "Promo",
				Reputation: 0,
			},
			UserBio:       "https://wa.me/60123456789",
			HasPhoto:      true,
			PhotoAnalysis: photo,
		}
		res, err := trig.Evaluate(ctx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Triggered {
			t.Fatalf("expected trigger to fire for wa.me + graphic banner")
		}
		hasBan := false
		for _, act := range res.Actions {
			if act.Type == ActionBanUser {
				hasBan = true
			}
		}
		if !hasBan {
			t.Errorf("expected ActionBanUser, got %+v", res.Actions)
		}
	})

	t.Run("Normal user with photo and clean bio does not trigger", func(t *testing.T) {
		photo := AnalyzeProfilePhoto(makeTestPNG(200, 200, false))
		ctx := &TriggerContext{
			User: &db.User{
				UserID:     1234567,
				FirstName:  "Alice",
				Reputation: 0,
			},
			UserBio:       "Go developer in KL, loves coffee",
			HasPhoto:      true,
			PhotoAnalysis: photo,
		}
		res, err := trig.Evaluate(ctx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Triggered {
			t.Errorf("expected clean user not to trigger, got %+v", res)
		}
	})

	t.Run("Telegram Star (IsPremium) bias increases risk score for new users", func(t *testing.T) {
		photo := AnalyzeProfilePhoto(makeTestPNG(200, 200, false))
		// With only "order" (+15) + photo (+5) = 20 (below flag threshold 30),
		// adding Telegram Star (+15) pushes it to 35 >= 30 (flagged & rep devalued).
		ctx := &TriggerContext{
			User: &db.User{
				UserID:     777777,
				FirstName:  "StarSpam",
				Reputation: 0,
				IsPremium:  true,
			},
			IsPremium:     true,
			UserBio:       "DM to order",
			HasPhoto:      true,
			PhotoAnalysis: photo,
		}
		res, err := trig.Evaluate(ctx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Triggered {
			t.Fatalf("expected Telegram Star bias + order + photo to trigger")
		}
		if res.Actions[0].Type != ActionFlagMessage {
			t.Errorf("expected ActionFlagMessage, got %v", res.Actions[0].Type)
		}
		if res.Actions[1].Type != ActionAdjustReputation || res.Actions[1].RepDelta != -35 {
			t.Errorf("expected rep devaluation of -35, got %+v", res.Actions[1])
		}

		// Without any other risk signals, Telegram Star + normal photo alone should NOT trigger.
		cleanStarCtx := &TriggerContext{
			User: &db.User{
				UserID:     777778,
				FirstName:  "LegitStar",
				Reputation: 0,
				IsPremium:  true,
			},
			IsPremium:     true,
			UserBio:       "Go engineer",
			HasPhoto:      true,
			PhotoAnalysis: photo,
		}
		cleanRes, err := trig.Evaluate(cleanStarCtx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cleanRes.Triggered {
			t.Errorf("expected Telegram Star with clean bio not to trigger alone, got %+v", cleanRes)
		}
	})

	t.Run("High reputation user is exempt", func(t *testing.T) {
		photo := AnalyzeProfilePhoto(makeTestPNG(200, 200, true))
		ctx := &TriggerContext{
			User: &db.User{
				UserID:     999,
				FirstName:  "Trusted",
				Reputation: 50,
			},
			UserBio:       "https://wa.me/123 order",
			HasPhoto:      true,
			PhotoAnalysis: photo,
		}
		res, err := trig.Evaluate(ctx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Triggered {
			t.Errorf("expected high rep user not to trigger")
		}
	})

	t.Run("Stuffed mixed-script name with suggestive emojis and bio solicitation triggers ban", func(t *testing.T) {
		photo := AnalyzeProfilePhoto(makeTestPNG(200, 200, false))
		ctx := &TriggerContext{
			User: &db.User{
				UserID:     9000000001,
				FirstName:  "Promo account 👅 item1 👩 item2 beauty 👄 item3 💋",
				LastName:   "👙測試一 測試二 測試三 測試四 各種測試文字👅",
				Reputation: 0,
			},
			UserBio:       "If you need a video, please contact @SPAM99999",
			HasPhoto:      true,
			PhotoCount:    1,
			PhotoAnalysis: photo,
		}
		res, err := trig.Evaluate(ctx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Triggered {
			t.Fatalf("expected structural profile_risk to trigger ban")
		}
		hasBan := false
		for _, act := range res.Actions {
			if act.Type == ActionBanUser {
				hasBan = true
			}
		}
		if !hasBan {
			t.Errorf("expected ActionBanUser, got %+v", res.Actions)
		}
	})

	t.Run("Normal new user with emoji in name and clean bio does not trigger", func(t *testing.T) {
		photo := AnalyzeProfilePhoto(makeTestPNG(200, 200, false))
		ctx := &TriggerContext{
			User: &db.User{
				UserID:     7151464399,
				FirstName:  "Alice 🚀",
				Username:   "alice_go",
				Reputation: 0,
			},
			UserBio:       "Gopher & Rustacean",
			HasPhoto:      true,
			PhotoAnalysis: photo,
		}
		res, err := trig.Evaluate(ctx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Triggered {
			t.Errorf("expected normal user not to trigger, got %+v", res)
		}
	})

	t.Run("Matched bad photo hash triggers immediate ban", func(t *testing.T) {
		photo := AnalyzeProfilePhoto(makeTestPNG(200, 200, false))
		photo.MatchedBadHash = true
		photo.MatchDistance = 2
		photo.MatchLabel = "banned"
		ctx := &TriggerContext{
			User: &db.User{
				UserID:     7151464400,
				FirstName:  "Innocent Name",
				Username:   "innocent_user",
				Reputation: 0,
			},
			HasPhoto:      true,
			PhotoAnalysis: photo,
		}
		res, err := trig.Evaluate(ctx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Triggered {
			t.Fatalf("expected MatchedBadHash to trigger ban")
		}
		hasBan := false
		for _, act := range res.Actions {
			if act.Type == ActionBanUser {
				hasBan = true
			}
		}
		if !hasBan {
			t.Errorf("expected ActionBanUser on bad photo hash match, got %+v", res.Actions)
		}
	})
}
