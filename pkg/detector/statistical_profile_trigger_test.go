package detector

import (
	"testing"

	"github.com/angch/gogcbot/pkg/db"
)

func TestStatisticalProfileTrigger_Evaluate(t *testing.T) {
	samples := []ProfileSample{
		// Good developer profiles
		{Username: "alice_go", DisplayName: "Alice Tan", Bio: "Backend Go & Rust engineer in KL", IsBad: false},
		{Username: "bob_dev", DisplayName: "Bob Lee", Bio: "Haskell and Erlang systems developer", IsBad: false},
		{Username: "charlie_ops", DisplayName: "Charlie Lim", Bio: "Kubernetes and Linux infrastructure engineer", IsBad: false},
		{Username: "david_kl", DisplayName: "David Wong", Bio: "Open source contributor, Go programmer", IsBad: false},
		// Bad spam profiles with rotated wordings
		{Username: "", DisplayName: "VIP代理专员", Bio: "稳定上下分 官网联系 @vip8888", IsBad: true},
		{Username: "", DisplayName: "官方代理渠道", Bio: "秒到账上下分 欢迎咨询 @pay9999", IsBad: true},
		{Username: "", DisplayName: "高薪兼职代理", Bio: "日结佣金 稳定渠道 @job7777", IsBad: true},
		{Username: "", DisplayName: "专业代理团队", Bio: "稳定渠道 秒到账联系 @team6666", IsBad: true},
	}

	model := TrainStatisticalProfileModel(samples, 2)
	if model == nil {
		t.Fatal("expected non-nil trained model")
	}

	trig := NewStatisticalProfileTrigger(StatisticalProfileTriggerConfig{
		Enabled:       true,
		MinHighUserID: 1000000000,
		MaxReputation: 5,
		MaxUserPosts:  5,
		BanThreshold:  0.90,
		FlagThreshold: 0.75,
		RepPenalty:    50,
	}, model)

	if trig.ID() != "statistical_profile" {
		t.Errorf("expected ID statistical_profile, got %q", trig.ID())
	}

	// Unseen rotated spam wording sharing n-grams/structure
	badRes, err := trig.Evaluate(&TriggerContext{
		IsNewUser: true,
		User:      &db.User{UserID: 8000000001, FirstName: "官方稳定代理", Reputation: 0},
		UserBio:   "渠道秒到账 上下分咨询 @agent1234",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !badRes.Triggered {
		t.Fatalf("expected statistical_profile to trigger on unseen rotated spam wording")
	}
	hasBan := false
	for _, a := range badRes.Actions {
		if a.Type == ActionBanUser {
			hasBan = true
		}
	}
	if !hasBan {
		t.Errorf("expected ActionBanUser, got %+v", badRes.Actions)
	}

	// Clean developer profile should not trigger
	goodRes, err := trig.Evaluate(&TriggerContext{
		IsNewUser: true,
		User:      &db.User{UserID: 8000000002, Username: "eve_rust", FirstName: "Eve Chen", Reputation: 0},
		UserBio:   "Systems engineer writing Go and Rust",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if goodRes.Triggered {
		t.Errorf("expected clean developer profile not to trigger, got %+v", goodRes)
	}

	// Sparse name-only profiles (even >15 runes, no bio/channel/intro or solicitation signal) must be skipped
	for _, tc := range []struct {
		first string
		last  string
	}{
		{first: "Jordyn", last: "Zieme"},
		{first: "Christopher", last: "Anderson"},
	} {
		sparseRes, err := trig.Evaluate(&TriggerContext{
			IsNewUser: true,
			User:      &db.User{UserID: 8000000003, FirstName: tc.first, LastName: tc.last, Reputation: 0},
		})
		if err != nil {
			t.Fatalf("unexpected error for %s %s: %v", tc.first, tc.last, err)
		}
		if sparseRes.Triggered {
			t.Errorf("expected plain name-only profile %q %q to be skipped by minimum-evidence gate, got %+v", tc.first, tc.last, sparseRes)
		}
	}
}
