package bot

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/angch/gogcbot/pkg/config"
	"github.com/angch/gogcbot/pkg/db"
	"github.com/angch/gogcbot/pkg/detector"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func TestProxyHiringLiveModeration(t *testing.T) {
	for _, tc := range []struct {
		name       string
		member     string
		rejectBan  bool
		olderPost  bool
		approved   bool
		remote     bool
		quote      bool
		forward    bool
		wantStatus string
	}{
		{name: "eligible poster", member: "member", wantStatus: "banned"},
		{name: "older activity", member: "member", olderPost: true, wantStatus: "pending"},
		{name: "role unavailable", wantStatus: "pending"},
		{name: "Telegram rejection", member: "member", rejectBan: true, wantStatus: "pending"},
		{name: "prior approval", member: "member", approved: true, wantStatus: "approved"},
		{name: "remote bait eligible poster", member: "member", remote: true, wantStatus: "banned"},
		{name: "remote bait with quote entity", member: "member", remote: true, quote: true, wantStatus: "pending"},
		{name: "remote bait with forward origin", member: "member", remote: true, forward: true, wantStatus: "pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, cleanup := setupTestBot(t)
			defer cleanup()
			const chatID, userID, messageID, joinNotice = -1001, 301, 20, 18
			b.cfg.Detector = config.DetectorConfig{
				Enabled: true, ProxyHiring: config.ProxyHiringConfig{Enabled: true, MinRecentUserID: userID},
			}
			b.cfg.AutoFlag.Enabled = false
			b.cfg.ModerationGroupID = -1002
			snippets := []db.SpamSnippet{
				{Category: detector.ProxyHiringRecruitmentCategory, Snippet: "looking for painters"},
				{Category: detector.ProxyHiringCandidateStepCategory, Snippet: "you attend the screening"},
				{Category: detector.ProxyHiringCandidateIdentityCategory, Snippet: "the client sees your name as the painter"},
				{Category: detector.ProxyHiringProxyWorkCategory, Snippet: "our studio completes the work assigned to you"},
				{Category: detector.ProxyHiringCompensationCategory, Snippet: "divide the painting commission"},
			}
			text := "Looking for painters. You attend the screening. " +
				"The client sees your name as the painter. Our studio completes the work assigned to you. " +
				"We divide the painting commission."
			if tc.remote {
				snippets = []db.SpamSnippet{
					{Category: detector.RemoteHiringPitchCategory, Snippet: "virtual gardening helpers"},
					{Category: detector.RemoteHiringEntryCategory, Snippet: "first time gardeners qualify"},
					{Category: detector.RemoteHiringRegionCategory, Snippet: "atlantis"},
					{Category: detector.RemoteHiringRegionCategory, Snippet: "avalon"},
					{Category: detector.RemoteHiringWorldwideCategory, Snippet: "every other territory"},
				}
				text = "Virtual gardening helpers. First-time gardeners qualify.\n\n" +
					"Open to Atlantis, Avalon, and every other territory.\n\n" +
					"Work 2–3 hours daily for $750 per month."
			}
			for _, snippet := range snippets {
				if err := b.db.AddSpamSnippet(snippet.Snippet, snippet.Category); err != nil {
					t.Fatal(err)
				}
			}
			if general, err := b.db.GetSpamSnippetStrings(); err != nil || len(general) != 0 {
				t.Fatalf("private detector data leaked to general filtering: %v, %v", general, err)
			}
			now := time.Now()
			if err := b.db.LogUserJoinWithMessage(userID, chatID, "", "supergroup", joinNotice, now.Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
			if tc.olderPost {
				if err := b.db.SaveMessage(&db.Message{ChatID: chatID, MessageID: 17, UserID: userID, CreatedAt: now.Add(-time.Hour)}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.approved {
				if _, err := b.db.CreateResolvedFlaggedPost(chatID, messageID, userID, "test", "approved", 1); err != nil {
					t.Fatal(err)
				}
			}

			b.SetMockChatMemberFunc(func(tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
				if tc.member == "" {
					return tgbotapi.ChatMember{}, fmt.Errorf("role unavailable")
				}
				return tgbotapi.ChatMember{Status: tc.member}, nil
			})
			var bans []tgbotapi.BanChatMemberConfig
			var deleted []int
			b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
				switch request := c.(type) {
				case tgbotapi.BanChatMemberConfig:
					bans = append(bans, request)
					if tc.rejectBan {
						return nil, fmt.Errorf("ban rejected")
					}
				case tgbotapi.DeleteMessageConfig:
					deleted = append(deleted, request.MessageID)
				}
				return &tgbotapi.APIResponse{Ok: true}, nil
			})
			message := &tgbotapi.Message{
				MessageID: messageID, Date: int(now.Unix()),
				Chat: &tgbotapi.Chat{ID: chatID, Type: "supergroup"},
				From: &tgbotapi.User{ID: userID},
				Text: text,
			}
			if tc.quote {
				message.Entities = []tgbotapi.MessageEntity{{Type: "blockquote", Length: len(text)}}
			}
			if tc.forward {
				type forwardedMessage struct {
					*tgbotapi.Message
					ForwardOrigin map[string]any `json:"forward_origin"`
				}
				payload, err := json.Marshal(map[string]forwardedMessage{"message": {
					Message: message,
					ForwardOrigin: map[string]any{
						"date": now.Add(-time.Hour).Unix(), "type": "hidden_user", "sender_user_name": "Workshop Organizer",
					},
				}})
				if err != nil {
					t.Fatal(err)
				}
				var update telegramUpdate
				if err := json.Unmarshal(payload, &update); err != nil {
					t.Fatal(err)
				}
				b.handleTelegramUpdate(update)
			} else {
				b.handleMessage(message)
			}
			flag, err := b.db.GetLatestFlaggedPost(chatID, messageID)
			if err != nil || flag == nil || flag.Status != tc.wantStatus {
				t.Fatalf("expected %s, got flag=%+v err=%v", tc.wantStatus, flag, err)
			}
			if tc.wantStatus == "banned" {
				if len(bans) != 1 || bans[0].ChatID != chatID || bans[0].UserID != userID ||
					!slices.Equal(deleted, []int{messageID, joinNotice}) {
					t.Fatalf("unexpected scoped moderation: bans=%v deleted=%v", bans, deleted)
				}
			} else if len(deleted) != 0 || (!tc.rejectBan && len(bans) != 0) {
				t.Fatalf("review case requested enforcement: bans=%v deleted=%v", bans, deleted)
			}
			user, err := b.db.GetUserByID(userID)
			if err != nil || user == nil || user.IsBanned {
				t.Fatalf("local moderation must preserve the global ban state: user=%v err=%v", user, err)
			}
		})
	}
}
