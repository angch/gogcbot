package detector

import (
	"strings"
	"testing"
	"unicode"

	"github.com/angch/gogcbot/pkg/db"
)

func buildFuzzStatisticalModel() *StatisticalProfileModel {
	samples := []ProfileSample{
		{Username: "alice_go", DisplayName: "Alice Tan", Bio: "Backend Go & Rust engineer in KL", IsBad: false},
		{Username: "bob_dev", DisplayName: "Bob Lee", Bio: "Haskell and Erlang systems developer", IsBad: false},
		{Username: "charlie_ops", DisplayName: "Charlie Lim", Bio: "Kubernetes and Linux infrastructure engineer", IsBad: false},
		{Username: "david_kl", DisplayName: "David Wong", Bio: "Open source contributor, Go programmer", IsBad: false},
		{Username: "", DisplayName: "VIP代理专员", Bio: "稳定上下分 官网联系 @vip8888", IsBad: true},
		{Username: "", DisplayName: "官方代理渠道", Bio: "秒到账上下分 欢迎咨询 @pay9999", IsBad: true},
		{Username: "", DisplayName: "高薪兼职代理", Bio: "日结佣金 稳定渠道 @job7777", IsBad: true},
		{Username: "", DisplayName: "专业代理团队", Bio: "稳定渠道 秒到账联系 @team6666", IsBad: true},
	}
	return TrainStatisticalProfileModel(samples, 2)
}

func isPlainAlphaName(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, r := range s {
		if r == ' ' {
			continue
		}
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') {
			return false
		}
	}
	return true
}

func FuzzStatisticalProfile_ThinEvidence(f *testing.F) {
	model := buildFuzzStatisticalModel()
	trig := NewStatisticalProfileTrigger(StatisticalProfileTriggerConfig{
		Enabled:       true,
		MinHighUserID: 1000000000,
		MaxReputation: 5,
		MaxUserPosts:  5,
		BanThreshold:  0.98,
		FlagThreshold: 0.90,
		RepPenalty:    50,
	}, model)

	f.Add("Jeffrey", "Shepherd", "", "", "", "", "", int64(8000000001))
	f.Add("Christopher", "Anderson", "", "", "", "", "", int64(8500000002))
	f.Add("Jordyn", "Zieme", "", "", "", "", "", int64(8000000003))
	f.Add("Alice", "Tan", "alice_dev", "hi", "", "", "", int64(8000000004))
	f.Add("Official", "Channel", "", "t.me/spamlink", "", "", "", int64(8000000005))
	f.Add("VIP代理", "", "", "稳定上下分 @vip8888", "", "", "", int64(8000000006))

	f.Fuzz(func(t *testing.T, first, last, username, bio, pcTitle, pcUser, bizIntro string, uid int64) {
		if uid <= 0 {
			uid = 8000000001
		}
		ctx := &TriggerContext{
			IsNewUser: true,
			User: &db.User{
				UserID:     uid,
				FirstName:  first,
				LastName:   last,
				Username:   username,
				Reputation: 0,
			},
			UserBio:              bio,
			PersonalChatTitle:    pcTitle,
			PersonalChatUsername: pcUser,
			BusinessIntro:        bizIntro,
		}

		res, err := trig.Evaluate(ctx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		hasSecondary := strings.TrimSpace(bio) != "" ||
			strings.TrimSpace(pcTitle) != "" ||
			strings.TrimSpace(pcUser) != "" ||
			strings.TrimSpace(bizIntro) != ""
		displayName := strings.TrimSpace(ctx.DisplayName())

		if !hasSecondary && !hasDisplayNameSignal(displayName) && res != nil && res.Triggered {
			t.Fatalf("thin name-only profile triggered statistical_profile: name=%q username=%q reason=%q", displayName, username, res.Reason)
		}
	})
}

func FuzzAllTriggers_BenignThinProfiles(f *testing.F) {
	model := buildFuzzStatisticalModel()
	det := NewDetector(
		NewStatisticalProfileTrigger(StatisticalProfileTriggerConfig{
			Enabled:       true,
			MinHighUserID: 1000000000,
			MaxReputation: 5,
			MaxUserPosts:  5,
			BanThreshold:  0.98,
			FlagThreshold: 0.90,
			RepPenalty:    50,
		}, model),
		NewUsernameAnomalyTrigger(UsernameAnomalyTriggerConfig{
			Enabled:       true,
			MinHighUserID: 1000000000,
			MaxReputation: 5,
			MaxUserPosts:  5,
			RepPenalty:    50,
		}),
		NewNonsenseBioTrigger(NonsenseBioTriggerConfig{
			Enabled:       true,
			MinHighUserID: 1000000000,
			MaxReputation: 5,
			MaxUserPosts:  5,
			MinWords:      5,
			FlagOnly:      true,
			RepPenalty:    50,
		}),
		NewNewUserCJKTrigger(NewUserCJKTriggerConfig{
			Enabled:       true,
			MinHighUserID: 1000000000,
			MaxReputation: 5,
			MaxUserPosts:  5,
			RepPenalty:    50,
		}),
		NewNewUserRussianTrigger(NewUserRussianTriggerConfig{
			Enabled:       true,
			MinHighUserID: 1000000000,
			MaxReputation: 5,
			MaxUserPosts:  5,
			RepPenalty:    50,
		}),
		NewRedPacketNameTrigger(RedPacketNameTriggerConfig{
			Enabled:       true,
			MinHighUserID: 1000000000,
			MaxReputation: 5,
			MaxUserPosts:  5,
			RepPenalty:    50,
		}),
		NewProfileRiskTrigger(ProfileRiskTriggerConfig{
			Enabled:            true,
			MaxReputation:      5,
			MaxUserPosts:       5,
			BanScoreThreshold:  60,
			FlagScoreThreshold: 30,
			BanPenalty:         50,
		}),
	)

	f.Add("Jeffrey", "Shepherd", "", "", "", int64(8500000001))
	f.Add("Brian", "", "", "Video Editor", "", int64(8500000002))
	f.Add("Alice", "Tan", "alice_go", "Go developer", "hello", int64(8500000003))
	f.Add("A", "B", "", "", "", int64(8500000004))

	f.Fuzz(func(t *testing.T, first, last, username, bio, text string, uid int64) {
		if uid <= 0 {
			uid = 8500000001
		}
		ctx := &TriggerContext{
			IsNewUser: true,
			User: &db.User{
				UserID:     uid,
				FirstName:  first,
				LastName:   last,
				Username:   username,
				Reputation: 0,
			},
			UserBio: bio,
			Text:    text,
		}

		// Ensure no panics on arbitrary inputs.
		results, err := det.Evaluate(ctx)
		if err != nil {
			t.Fatalf("Evaluate error: %v", err)
		}

		// Invariant: a plain alphabetic name with empty bio/username/text must never trigger a ban or flag.
		if isPlainAlphaName(first) && (last == "" || isPlainAlphaName(last)) &&
			strings.TrimSpace(username) == "" &&
			strings.TrimSpace(bio) == "" &&
			strings.TrimSpace(text) == "" {
			for _, r := range results {
				if r != nil && r.Triggered {
					// Verify no non-ASCII or digit snuck in before failing.
					hasDigitOrSym := false
					for _, ch := range first + last {
						if !unicode.IsLetter(ch) && ch != ' ' {
							hasDigitOrSym = true
							break
						}
					}
					if !hasDigitOrSym {
						t.Fatalf("plain alphabetic thin profile triggered %q: first=%q last=%q reason=%q", r.TriggerID, first, last, r.Reason)
					}
				}
			}
		}
	})
}
