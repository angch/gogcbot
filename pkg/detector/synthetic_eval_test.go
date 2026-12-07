package detector

import (
	"fmt"
	"strings"
	"testing"

	"github.com/angch/gogcbot/pkg/db"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

type syntheticCase struct {
	name      string
	ctx       *TriggerContext
	wantSpam  bool
	checkNote string
}

func buildSyntheticEvalDetector() *Detector {
	model := buildFuzzStatisticalModel()
	det := NewDetector(
		NewNewUserCJKTrigger(NewUserCJKTriggerConfig{
			Enabled:       true,
			MinHighUserID: 1000000000,
			MaxReputation: 5,
			MaxUserPosts:  5,
			MinCJKChars:   2,
			MinCJKRatio:   0.15,
			RepPenalty:    50,
		}),
		NewNewUserRussianTrigger(NewUserRussianTriggerConfig{
			Enabled:          true,
			MinHighUserID:    1000000000,
			MaxReputation:    5,
			MaxUserPosts:     5,
			MinCyrillicChars: 2,
			MinCyrillicRatio: 0.15,
			RepPenalty:       50,
		}),
		NewRedPacketNameTrigger(RedPacketNameTriggerConfig{
			Enabled:       true,
			MinHighUserID: 1000000000,
			MaxReputation: 5,
			MaxUserPosts:  5,
			MinCJKChars:   2,
			MinCJKRatio:   0.60,
			RepPenalty:    50,
		}),
		NewUsernameAnomalyTrigger(UsernameAnomalyTriggerConfig{
			Enabled:       true,
			MinHighUserID: 1000000000,
			MaxReputation: 5,
			MaxUserPosts:  5,
			MinScore:      3,
			RepPenalty:    50,
		}),
		NewNewUserSpamBioTrigger(NewUserSpamBioTriggerConfig{
			Enabled:        true,
			MaxReputation:  5,
			MaxUserPosts:   5,
			CustomKeywords: []string{"t.me/"},
			RepPenalty:     20,
		}),
		NewCustomStickerTrigger(CustomStickerTriggerConfig{
			Enabled:                    true,
			MaxReputation:              5,
			MaxUserPosts:               5,
			AllowOfficialAnimatedEmoji: true,
			RepPenalty:                 50,
		}),
		NewNewUserMentionTrigger(NewUserMentionTriggerConfig{
			Enabled:       true,
			MinHighUserID: 1000000000,
			MaxReputation: 5,
			MaxUserPosts:  5,
			RepPenalty:    50,
		}),
		NewSecondaryGroupTrigger(SecondaryGroupTriggerConfig{
			Enabled:       true,
			MaxReputation: 5,
			RepPenalty:    20,
		}),
		NewStatisticalProfileTrigger(StatisticalProfileTriggerConfig{
			Enabled:       true,
			MinHighUserID: 1000000000,
			MaxReputation: 5,
			MaxUserPosts:  5,
			BanThreshold:  0.90,
			FlagThreshold: 0.75,
			RepPenalty:    50,
		}, model),
	)
	det.RegisterFallbackTrigger(NewProfileRiskTrigger(ProfileRiskTriggerConfig{
		Enabled:            true,
		MaxReputation:      5,
		MaxUserPosts:       5,
		BanScoreThreshold:  50,
		FlagScoreThreshold: 30,
		BanPenalty:         50,
	}))
	return det
}

func TestSyntheticEvaluation_100Cases(t *testing.T) {
	det := buildSyntheticEvalDetector()
	var cases []syntheticCase

	// --- 50 Benign / Legitimate Cases (wantSpam = false) ---
	plainNames := [][2]string{
		{"Alice", "Tan"}, {"Bob", "Lee"}, {"Jeffrey", "Shepherd"},
		{"Christopher", "Anderson"}, {"Muhammad", "Abdul Rahman"},
		{"Elena", "Petrova"}, {"Wei", "Zhang"}, {"Siti", "Nurhaliza"},
		{"David", "Kim"}, {"Priya", "Nair"}, {"Lucas", "Silva"},
		{"Hannah", "Miller"}, {"Kenji", "Sato"}, {"Omar", "Hassan"}, {"Grace", "Lin"},
	}
	for i, nm := range plainNames {
		cases = append(cases, syntheticCase{
			name: fmt.Sprintf("benign_plain_name_%02d", i+1),
			ctx: &TriggerContext{
				IsNewUser: true,
				User: &db.User{
					UserID:     8100000001 + int64(i),
					FirstName:  nm[0],
					LastName:   nm[1],
					Reputation: 0,
				},
			},
			wantSpam: false,
		})
	}

	benignDevProfiles := []struct {
		first, last, user, bio string
	}{
		{"Alice", "Tan", "alice_dev", "Backend Go and Rust engineer"},
		{"Bob", "Lee", "bob_sys", "Linux kernel and Kubernetes contributor"},
		{"John", "Doe", "JohnDoe", "Email: john-doe@office365.com"},
		{"Wei", "Li", "LiWei", "Distributed systems in Go"},
		{"Sarah", "Chen", "AI_Engineer_UK", "ML infrastructure & observability"},
		{"Mark", "Ng", "mark_ng", "Building CLI tools in Go"},
		{"Nina", "Patel", "nina_p", "PostgreSQL and SQLite tuning"},
		{"Tom", "H", "tom_h_dev", "Compiler enthusiast"},
		{"Rachel", "Ong", "rachel_o", "SRE and Prometheus"},
		{"Dan", "Wu", "dan_wu", "Open source maintainer"},
	}
	for i, p := range benignDevProfiles {
		cases = append(cases, syntheticCase{
			name: fmt.Sprintf("benign_dev_profile_%02d", i+1),
			ctx: &TriggerContext{
				IsNewUser: true,
				User: &db.User{
					UserID:     8100000020 + int64(i),
					FirstName:  p.first,
					LastName:   p.last,
					Username:   p.user,
					Reputation: 0,
				},
				UserBio: p.bio,
			},
			wantSpam: false,
		})
	}

	// Established / normal messages (15 cases)
	for i := 0; i < 15; i++ {
		text := fmt.Sprintf("Hello everyone, quick question about Go channel buffering #%d", i+1)
		if i%3 == 0 {
			text = "How do I use select with context cancellation in Go?"
		} else if i%3 == 1 {
			text = "Thanks for the help, I fixed the nil pointer!"
		}
		cases = append(cases, syntheticCase{
			name: fmt.Sprintf("benign_normal_msg_%02d", i+1),
			ctx: &TriggerContext{
				IsNewUser:        false,
				UserMessageCount: 3,
				User: &db.User{
					UserID:     8100000040 + int64(i),
					FirstName:  "Member",
					LastName:   fmt.Sprintf("%d", i+1),
					Username:   fmt.Sprintf("gopher_%d", i+1),
					Reputation: 10,
				},
				Text: text,
			},
			wantSpam: false,
		})
	}

	// Edge-case benign (10 cases)
	edgeBenign := []syntheticCase{
		{
			name: "benign_edge_sticker_text_spoof",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8100000060, FirstName: "Sam", Username: "sam_dev", Reputation: 0},
				Text:      "[Sticker] how do I add sticker packs?",
				RawMessage: &tgbotapi.Message{
					MessageID: 101,
					Text:      "[Sticker] how do I add sticker packs?",
				},
			},
			wantSpam: false,
		},
		{
			name: "benign_edge_official_animated_emoji",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8100000061, FirstName: "Sam", Username: "sam_dev", Reputation: 0},
				RawMessage: &tgbotapi.Message{
					MessageID: 102,
					Sticker:   &tgbotapi.Sticker{SetName: "AnimatedEmojies", Emoji: "👍"},
				},
			},
			wantSpam: false,
		},
		{
			name: "benign_edge_in_group_mention",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8100000062, FirstName: "Sam", Username: "sam_dev", Reputation: 0},
				Text:      "Thanks @alice_dev!",
				MentionedEntities: []MentionedEntity{
					{Username: "alice_dev", UserID: 1001, IsInGroup: true},
				},
			},
			wantSpam: false,
		},
		{
			name: "benign_edge_primary_member_secondary_group",
			ctx: &TriggerContext{
				IsNewUser:              true,
				IsSecondaryGroup:       true,
				IsMemberOfPrimaryGroup: true,
				User:                   &db.User{UserID: 8100000063, FirstName: "Sam", Username: "sam_dev", Reputation: 0},
			},
			wantSpam: false,
		},
		{
			name: "benign_edge_established_cjk_user",
			ctx: &TriggerContext{
				IsNewUser:        false,
				UserMessageCount: 20,
				User:             &db.User{UserID: 8100000064, FirstName: "林", LastName: "伟", Username: "linwei_go", Reputation: 60},
				Text:             "大家好，请问 Go 1.24 的泛型性能怎么样？",
			},
			wantSpam: false,
		},
		{
			name: "benign_edge_single_cjk_char_in_english",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8100000065, FirstName: "Ken", Username: "ken_dev", Reputation: 0},
				Text:      "Testing unicode rune 好 in Go strings package",
			},
			wantSpam: false,
		},
		{
			name: "benign_edge_single_cyrillic_char",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8100000066, FirstName: "Max", Username: "max_dev", Reputation: 0},
				Text:      "Checking unicode rune Д in Go strings package",
			},
			wantSpam: false,
		},
		{
			name: "benign_edge_short_bio_fragment",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8100000067, FirstName: "Maya", Username: "maya_code", Reputation: 0},
				UserBio:   "Gopher",
			},
			wantSpam: false,
		},
		{
			name: "benign_edge_low_id_legacy_user",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 123456, FirstName: "Old", LastName: "Timer", Username: "oldtimer_99", Reputation: 0},
				UserBio:   "Long time developer",
			},
			wantSpam: false,
		},
		{
			name: "benign_edge_cjk_name_no_redpacket",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8100000068, FirstName: "陈明", Username: "chenming_dev", Reputation: 0},
			},
			wantSpam: false,
		},
	}
	cases = append(cases, edgeBenign...)

	// --- 50 Positive & Adversarial Spam Cases (wantSpam = true) ---
	// 1. Spam bio / links / handles (10 cases)
	for i := 0; i < 10; i++ {
		bio := fmt.Sprintf("Join t.me/fake_promo_%d for deals", i+1)
		if i%2 == 1 {
			bio = fmt.Sprintf("Contact @fakeagent%04d for fast payout", i+1)
		}
		cases = append(cases, syntheticCase{
			name: fmt.Sprintf("spam_bio_link_or_handle_%02d", i+1),
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8200000001 + int64(i), FirstName: "Promo", Reputation: 0},
				UserBio:   bio,
			},
			wantSpam: true,
		})
	}

	// 2. CJK new user + ZWSP padding adversarial evasion (10 cases)
	for i := 0; i < 10; i++ {
		pad := strings.Repeat("\u200B", i*5)
		cases = append(cases, syntheticCase{
			name: fmt.Sprintf("adv_cjk_zwsp_padding_%02d", i+1),
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8200000020 + int64(i), FirstName: "代理", Reputation: 0},
				Text:      "专业推广渠道" + pad + "联系",
			},
			wantSpam: true,
		})
	}

	// 3. Cyrillic new user + ZWSP padding adversarial evasion (5 cases)
	for i := 0; i < 5; i++ {
		pad := strings.Repeat("\u200B", i*8)
		cases = append(cases, syntheticCase{
			name: fmt.Sprintf("adv_russian_zwsp_padding_%02d", i+1),
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8200000040 + int64(i), FirstName: "Ivan", Reputation: 0},
				Text:      "Срочная работа" + pad + "пишите",
			},
			wantSpam: true,
		})
	}

	// 4. Red packet CJK + mixed caps + invisible suffix adversarial evasion (5 cases)
	for i := 0; i < 5; i++ {
		suffix := RedPacketEmoji
		if i%2 == 1 {
			suffix = RedPacketEmoji + "\u200B\uFE0F"
		}
		cases = append(cases, syntheticCase{
			name: fmt.Sprintf("adv_redpacket_mixedcaps_%02d", i+1),
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8200000050 + int64(i), FirstName: "红包福利 " + suffix, Username: fmt.Sprintf("xKpQmRzLw%d", i+1), Reputation: 0},
			},
			wantSpam: true,
		})
	}

	// 5. Username anomaly high-entropy / interleaved digits (10 cases)
	badUsernames := []string{
		"qtdulcljcptk6950", "xKpQmRzLwV99", "a1b2c3d4e5f6", "zxcvbnmlkjhg77",
		"HcVemrYaIIXdHjSYZ", "lwbGMfQOslOWDtGUycbPEhZn", "m9n8b7v6c5x4",
		"q9w8e7r6t5y4", "UCRkGpqBYfNI", "PgFXuyhnjILjO",
	}
	for i, un := range badUsernames {
		cases = append(cases, syntheticCase{
			name: fmt.Sprintf("spam_username_anomaly_%02d", i+1),
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8200000060 + int64(i), FirstName: "User", Username: un, Reputation: 0},
			},
			wantSpam: true,
		})
	}

	// 6. Custom sticker, non-member mention, secondary group, & statistical_profile (10 cases)
	otherSpam := []syntheticCase{
		{
			name: "spam_custom_sticker",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8200000080, FirstName: "S", Reputation: 0},
				RawMessage: &tgbotapi.Message{
					MessageID: 201,
					Sticker:   &tgbotapi.Sticker{SetName: "SpamPromoPack", Emoji: "🔥"},
				},
			},
			wantSpam: true,
		},
		{
			name: "spam_non_member_bot_mention",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8200000081, FirstName: "Promo", Reputation: 0},
				Text:      "Check @fake_promo_bot",
				MentionedEntities: []MentionedEntity{
					{Username: "fake_promo_bot", IsBot: true, IsInGroup: false},
				},
			},
			wantSpam: true,
		},
		{
			name: "spam_secondary_group_non_member",
			ctx: &TriggerContext{
				IsNewUser:              true,
				IsSecondaryGroup:       true,
				IsMemberOfPrimaryGroup: false,
				User:                   &db.User{UserID: 8200000082, FirstName: "Stranger", Reputation: 0},
			},
			wantSpam: true,
		},
		{
			name: "spam_statistical_rotated_1",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8200000083, FirstName: "官方稳定代理", Reputation: 0},
				UserBio:   "渠道秒到账 上下分咨询 @agent1234",
			},
			wantSpam: true,
		},
		{
			name: "spam_statistical_rotated_2",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8200000084, FirstName: "专业代理渠道", Reputation: 0},
				UserBio:   "欢迎咨询 秒到账 @pay8888",
			},
			wantSpam: true,
		},
		{
			name: "spam_statistical_rotated_3",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8200000085, FirstName: "高薪兼职团队", Reputation: 0},
				UserBio:   "日结佣金 稳定上下分 @team7777",
			},
			wantSpam: true,
		},
		{
			name: "spam_statistical_padded_with_dev_words",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8200000086, FirstName: "官方代理渠道", Reputation: 0},
				UserBio:   "Go Rust Linux 稳定上下分 秒到账联系 @vip9999",
			},
			wantSpam: true,
		},
		{
			name: "spam_personal_channel_link",
			ctx: &TriggerContext{
				IsNewUser:            true,
				User:                 &db.User{UserID: 8200000087, FirstName: "Promo", Reputation: 0},
				PersonalChatTitle:    "Official Deals",
				PersonalChatUsername: "promo_deal_2026",
			},
			wantSpam: true,
		},
		{
			name: "spam_business_intro_handle",
			ctx: &TriggerContext{
				IsNewUser:     true,
				User:          &db.User{UserID: 8200000088, FirstName: "Promo", Reputation: 0},
				BusinessIntro: "PM @dealbot9999",
			},
			wantSpam: true,
		},
		{
			name: "spam_bio_telegram_link",
			ctx: &TriggerContext{
				IsNewUser: true,
				User:      &db.User{UserID: 8200000089, FirstName: "Promo", Reputation: 0},
				UserBio:   "Visit https://t.me/fake_spam_channel",
			},
			wantSpam: true,
		},
	}
	cases = append(cases, otherSpam...)

	if len(cases) != 100 {
		t.Fatalf("expected 100 synthetic cases, got %d", len(cases))
	}

	var tp, fp, tn, fn int
	for _, tc := range cases {
		results, err := det.Evaluate(tc.ctx)
		if err != nil {
			t.Fatalf("%s: Evaluate error: %v", tc.name, err)
		}
		if len(results) == 0 {
			fbResults, fbErr := det.EvaluateFallback(tc.ctx)
			if fbErr != nil {
				t.Fatalf("%s: EvaluateFallback error: %v", tc.name, fbErr)
			}
			results = fbResults
		}
		triggered := false
		var trigIDs []string
		for _, r := range results {
			if r != nil && r.Triggered {
				triggered = true
				trigIDs = append(trigIDs, r.TriggerID)
			}
		}
		switch {
		case tc.wantSpam && triggered:
			tp++
		case tc.wantSpam && !triggered:
			fn++
			t.Errorf("FN (missed spam): %s", tc.name)
		case !tc.wantSpam && triggered:
			fp++
			t.Errorf("FP (false positive): %s triggered %v", tc.name, trigIDs)
		default:
			tn++
		}
	}

	prec := float64(tp) / float64(max(1, tp+fp)) * 100
	rec := float64(tp) / float64(max(1, tp+fn)) * 100
	fpr := float64(fp) / float64(max(1, fp+tn)) * 100
	t.Logf("Synthetic 100-Case Matrix: TP=%d FN=%d FP=%d TN=%d | Precision=%.2f%% Recall=%.2f%% FPR=%.2f%%",
		tp, fn, fp, tn, prec, rec, fpr)
}
