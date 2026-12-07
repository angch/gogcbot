package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/angch/gogcbot/pkg/config"
	"github.com/angch/gogcbot/pkg/db"
	"github.com/angch/gogcbot/pkg/detector"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func setupTestBot(t *testing.T) (*Bot, func()) {
	tmpDir, err := os.MkdirTemp("", "gogcbot_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	dbPath := filepath.Join(tmpDir, "test.db")
	database, err := db.OpenDB(dbPath)
	if err != nil {
		os.RemoveAll(tmpDir)
		t.Fatalf("failed to open test db: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.TelegramToken = "123456:dummy_token"

	b := &Bot{
		cfg:     &cfg,
		db:      database,
		botUser: tgbotapi.User{ID: 999, UserName: "testbot"},
	}

	cleanup := func() {
		database.Close()
		os.RemoveAll(tmpDir)
	}

	return b, cleanup
}

func TestScheduleBanRecheck_SkippedWhenUnbannedInDB(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(12345)
	chatID := int64(-1001)

	// User not marked as banned in DB
	_, _, _ = b.db.GetOrCreateUser(userID, "user1", "User", "One", 0)

	// Schedule recheck with tiny delay
	b.ScheduleBanRecheck(chatID, userID, 10*time.Millisecond)

	time.Sleep(50 * time.Millisecond)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to fetch user: %v", err)
	}
	if u.IsBanned {
		t.Errorf("expected user IsBanned to be false")
	}
}

func TestHandleChatMemberUpdate_DetectsBanChanged(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(54321)
	chatID := int64(-1001)

	_, _, _ = b.db.GetOrCreateUser(userID, "user2", "User", "Two", 0)
	_ = b.db.SetUserBanned(userID, true)

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{ID: chatID},
		OldChatMember: tgbotapi.ChatMember{
			Status: "kicked",
		},
		NewChatMember: tgbotapi.ChatMember{
			User:      &tgbotapi.User{ID: userID},
			Status:    "restricted",
			UntilDate: time.Now().Add(5 * time.Minute).Unix(),
		},
	}

	// Should not panic, logs detection and schedules re-ban recheck
	b.handleChatMemberUpdate(cmu)
}

func TestSendTriggerBanAlert(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	user, _, err := b.db.GetOrCreateUser(998877, "spammer", "Spam", "User", 0)
	if err != nil || user == nil {
		t.Fatalf("failed to create user: %v", err)
	}
	msg := &db.Message{
		ChatID:    -1001,
		MessageID: 42,
		UserID:    user.UserID,
		Text:      "Spam message content here",
		CreatedAt: time.Now(),
	}

	// Case 1: ModerationGroupID == 0 (Warning logged, no error)
	b.cfg.ModerationGroupID = 0
	if err := b.SendTriggerBanAlert(-1001, user, msg, "CJK spam trigger"); err != nil {
		t.Errorf("expected no error when mod group is 0, got %v", err)
	}

	// Case 2: ModerationGroupID set
	b.cfg.ModerationGroupID = -100998877
	if err := b.SendTriggerBanAlert(-1001, user, msg, "CJK spam trigger"); err != nil {
		t.Errorf("expected no error when sending trigger ban alert, got %v", err)
	}

	// Check flagged post audit record in DB
	fp, err := b.db.GetFlaggedPost(1)
	if err != nil {
		t.Fatalf("expected flagged post to be created in DB, got error: %v", err)
	}
	if fp.UserID != user.UserID || fp.Status != "banned" {
		t.Errorf("unexpected flagged post in DB: %+v", fp)
	}
}

func TestExecuteActions_BanUser(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	user, _, err := b.db.GetOrCreateUser(112233, "badactor", "Bad", "Actor", 0)
	if err != nil || user == nil {
		t.Fatalf("failed to create user: %v", err)
	}
	msg := &db.Message{
		ChatID:    -1001,
		MessageID: 101,
		UserID:    user.UserID,
		Text:      "Bad actor trigger message",
		CreatedAt: time.Now(),
	}

	b.ExecuteActions(-1001, user, msg, []detector.Action{
		{Type: detector.ActionBanUser, Reason: "Detection trigger: High-ID CJK Spam"},
	})

	u, err := b.db.GetUserByID(user.UserID)
	if err != nil {
		t.Fatalf("failed to fetch user: %v", err)
	}
	if !u.IsBanned {
		t.Errorf("expected user IsBanned to be true after ExecuteActions ActionBanUser")
	}
}

func TestSendFirstEmptyMessageInfo(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	user, _, err := b.db.GetOrCreateUser(334455, "emptyuser", "Empty", "User", 0)
	if err != nil || user == nil {
		t.Fatalf("failed to create user: %v", err)
	}
	msg := &db.Message{
		ChatID:    -1001,
		MessageID: 10,
		UserID:    user.UserID,
		Text:      "",
		CreatedAt: time.Now(),
	}

	// Case 1: ModerationGroupID == 0 (Warning logged, no error)
	b.cfg.ModerationGroupID = 0
	if err := b.SendFirstEmptyMessageInfo(-1001, msg, user, "Test Group"); err != nil {
		t.Errorf("expected no error when mod group is 0, got %v", err)
	}

	// Case 2: ModerationGroupID set
	b.cfg.ModerationGroupID = -100998877
	if err := b.SendFirstEmptyMessageInfo(-1001, msg, user, "Test Group"); err != nil {
		t.Errorf("expected no error when sending first empty message info, got %v", err)
	}
}

func TestHandleMessage_FirstEmptyMessageNotFlagged(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	b.cfg.Reputation.DefaultInitial = 0
	b.cfg.Reputation.FlagThreshold = 40

	chatID := int64(-100123)
	userID := int64(778899)

	// Message 1: First message from this user, and it is empty
	emptyMsg := &tgbotapi.Message{
		MessageID: 100,
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "firstempty",
			FirstName: "First",
			LastName:  "Empty",
		},
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Monitored Channel",
			Type:  "supergroup",
		},
		Text: "",
		Date: int(time.Now().Unix()),
	}

	b.handleMessage(emptyMsg)

	// Ensure no flagged posts were created in DB
	pendingFlags, err := b.db.GetPendingFlagsCount()
	if err != nil {
		t.Fatalf("failed to get pending flags count: %v", err)
	}
	if pendingFlags != 0 {
		t.Errorf("expected 0 pending flags for first empty message, got %d", pendingFlags)
	}

	// Message 2: Second message from this user, also empty - should be flagged by low reputation rule
	emptyMsg2 := &tgbotapi.Message{
		MessageID: 101,
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "firstempty",
			FirstName: "First",
			LastName:  "Empty",
		},
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Monitored Channel",
			Type:  "supergroup",
		},
		Text: "",
		Date: int(time.Now().Unix()),
	}

	b.handleMessage(emptyMsg2)

	pendingFlagsAfter, err := b.db.GetPendingFlagsCount()
	if err != nil {
		t.Fatalf("failed to get pending flags count: %v", err)
	}
	if pendingFlagsAfter != 1 {
		t.Errorf("expected 1 pending flag for second empty message from low-rep user, got %d", pendingFlagsAfter)
	}
}

func TestHandleMessage_FirstNonEmptyMessageFlagged(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	b.cfg.Reputation.DefaultInitial = 0
	b.cfg.Reputation.FlagThreshold = 40

	chatID := int64(-100123)
	userID := int64(889900)

	// Message: First message from this user, but has content and user has low rep (0 <= 40)
	nonEmptyMsg := &tgbotapi.Message{
		MessageID: 200,
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "nonempty",
			FirstName: "Non",
			LastName:  "Empty",
		},
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Monitored Channel",
			Type:  "supergroup",
		},
		Text: "Hello world",
		Date: int(time.Now().Unix()),
	}

	b.handleMessage(nonEmptyMsg)

	pendingFlags, err := b.db.GetPendingFlagsCount()
	if err != nil {
		t.Fatalf("failed to get pending flags count: %v", err)
	}
	if pendingFlags != 1 {
		t.Errorf("expected 1 pending flag for first non-empty message with low rep, got %d", pendingFlags)
	}
}

func TestHandleMessage_CJKSpamAfterFirstEmptyMessage_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	b.cfg.Reputation.DefaultInitial = 0
	b.cfg.Reputation.FlagThreshold = 40
	b.cfg.Detector.Enabled = true
	b.cfg.Detector.NewUserCJK.Enabled = true
	b.cfg.Detector.NewUserCJK.MinHighUserID = 1000000000
	b.cfg.Detector.NewUserCJK.MaxReputation = 5
	b.cfg.Detector.NewUserCJK.MaxUserPosts = 5
	b.cfg.Detector.NewUserCJK.RepPenalty = 20

	det := detector.NewDetector(detector.NewNewUserCJKTrigger(b.cfg.Detector.NewUserCJK))
	b.detector = det

	chatID := int64(-1001072966891)
	userID := int64(6170094611)

	// Save group so it's monitored
	_ = b.db.SaveGroup(chatID, "Test Monitored Group", "supergroup")

	// Message 1: Empty message from new user
	emptyMsg := &tgbotapi.Message{
		MessageID: 64839,
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "",
			FirstName: "Kamsa",
			LastName:  "Jangid",
		},
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Monitored Group",
			Type:  "supergroup",
		},
		Text: "",
		Date: int(time.Now().Unix()),
	}
	b.handleMessage(emptyMsg)

	userAfterFirst, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to get user: %v", err)
	}
	if userAfterFirst.IsBanned {
		t.Errorf("expected user not to be banned after first empty message")
	}
	if userAfterFirst.Reputation != 0 {
		t.Errorf("expected user rep to be 0 (no bump on empty message), got %d", userAfterFirst.Reputation)
	}

	// Message 2: Affiliate scam message with CJK characters
	spamMsg := &tgbotapi.Message{
		MessageID: 64841,
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "",
			FirstName: "Kamsa",
			LastName:  "Jangid",
		},
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Monitored Group",
			Type:  "supergroup",
		},
		Text: "油管联盟-fb联盟-外汇盘-币盘-商城盘-NFT盘-刷单盘-提供模特视频-可以挂自己地址和客服-联系; @ Ai16811",
		Date: int(time.Now().Unix()),
	}
	b.handleMessage(spamMsg)

	userAfterSpam, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to get user after spam: %v", err)
	}
	if !userAfterSpam.IsBanned {
		t.Errorf("expected user to be banned after sending CJK spam message, but was not banned")
	}
	if userAfterSpam.Reputation != -20 {
		t.Errorf("expected user reputation to be -20, got %d", userAfterSpam.Reputation)
	}

	// Verify the spam message is recorded in DB with its actual text
	msgs, err := b.db.GetRecentUserMessages(userID, 5)
	if err != nil {
		t.Fatalf("failed to get user messages: %v", err)
	}
	if len(msgs) == 0 {
		t.Fatalf("expected at least 1 message in DB for user")
	}
	foundSpam := false
	for _, m := range msgs {
		if m.MessageID == 64841 && strings.Contains(m.Text, "油管联盟") {
			foundSpam = true
		}
	}
	if !foundSpam {
		t.Errorf("expected spam message with content '油管联盟...' to be saved in DB messages table")
	}

	// Verify trigger ban audit entry in flagged_posts
	goodUsers, badUsers, err := b.db.GetUserDirectoryReport(b.cfg.SuperAdminID)
	if err != nil {
		t.Fatalf("failed to get user directory report: %v", err)
	}
	_ = goodUsers
	var foundBad *db.UserReportItem
	for i := range badUsers {
		if badUsers[i].UserID == userID {
			foundBad = &badUsers[i]
			break
		}
	}
	if foundBad == nil {
		t.Fatalf("expected user %d in bad users report", userID)
	}
	if !foundBad.IsTriggerBan {
		t.Errorf("expected IsTriggerBan to be true, got %+v", foundBad)
	}
}

func TestHandleMessage_RussianSpam_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	b.cfg.Reputation.DefaultInitial = 0
	b.cfg.Reputation.FlagThreshold = 40
	b.cfg.Detector.Enabled = true
	b.cfg.Detector.NewUserRussian.Enabled = true
	b.cfg.Detector.NewUserRussian.MinHighUserID = 1000000000
	b.cfg.Detector.NewUserRussian.MaxReputation = 5
	b.cfg.Detector.NewUserRussian.MaxUserPosts = 5
	b.cfg.Detector.NewUserRussian.RepPenalty = 20

	det := detector.NewDetector(detector.NewNewUserRussianTrigger(b.cfg.Detector.NewUserRussian))
	b.detector = det

	chatID := int64(-1001072966891)
	userID := int64(8760593389)

	// Save group so it's monitored
	_ = b.db.SaveGroup(chatID, "Test Monitored Group", "supergroup")

	// Message: Russian crypto spam (matching message id 67376)
	spamMsg := &tgbotapi.Message{
		MessageID: 67376,
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "kristina_aveeel",
			FirstName: "Evelina",
		},
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Monitored Group",
			Type:  "supergroup",
		},
		Text: "Буду покупать юсдт, пишите",
		Date: int(time.Now().Unix()),
	}
	b.handleMessage(spamMsg)

	userAfterSpam, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to get user after spam: %v", err)
	}
	if !userAfterSpam.IsBanned {
		t.Errorf("expected user to be automatically banned after sending Russian spam message, but was not banned")
	}
	if userAfterSpam.Reputation != -20 {
		t.Errorf("expected user reputation to be -20, got %d", userAfterSpam.Reputation)
	}

	// Verify trigger ban audit entry in flagged_posts
	goodUsers, badUsers, err := b.db.GetUserDirectoryReport(b.cfg.SuperAdminID)
	if err != nil {
		t.Fatalf("failed to get user directory report: %v", err)
	}
	_ = goodUsers
	var foundBad *db.UserReportItem
	for i := range badUsers {
		if badUsers[i].UserID == userID {
			foundBad = &badUsers[i]
			break
		}
	}
	if foundBad == nil {
		t.Fatalf("expected user %d in bad users report", userID)
	}
	if !foundBad.IsTriggerBan {
		t.Errorf("expected IsTriggerBan to be true, got %+v", foundBad)
	}
}

func TestExtractMessageText_MediaTypes(t *testing.T) {
	// Plain text
	m1 := &tgbotapi.Message{Text: "hello"}
	if extractMessageText(m1) != "hello" {
		t.Errorf("expected 'hello', got '%s'", extractMessageText(m1))
	}

	// Caption fallback
	m2 := &tgbotapi.Message{Caption: "photo caption"}
	if extractMessageText(m2) != "photo caption" {
		t.Errorf("expected 'photo caption', got '%s'", extractMessageText(m2))
	}

	// Photo without caption
	m3 := &tgbotapi.Message{Photo: []tgbotapi.PhotoSize{{FileID: "123"}}}
	if extractMessageText(m3) != "[Photo]" {
		t.Errorf("expected '[Photo]', got '%s'", extractMessageText(m3))
	}

	// Sticker with emoji
	m4 := &tgbotapi.Message{Sticker: &tgbotapi.Sticker{Emoji: "😀"}}
	if extractMessageText(m4) != "[Sticker 😀]" {
		t.Errorf("expected '[Sticker 😀]', got '%s'", extractMessageText(m4))
	}

	// Document with filename
	m5 := &tgbotapi.Message{Document: &tgbotapi.Document{FileName: "spam.pdf"}}
	if extractMessageText(m5) != "[Document: spam.pdf]" {
		t.Errorf("expected '[Document: spam.pdf]', got '%s'", extractMessageText(m5))
	}
}

func TestIsServiceMessage(t *testing.T) {
	joinMsg := &tgbotapi.Message{
		NewChatMembers: []tgbotapi.User{{ID: 12345}},
	}
	if !isServiceMessage(joinMsg) {
		t.Errorf("expected join message to be recognized as service message")
	}

	normalMsg := &tgbotapi.Message{
		Text: "regular message",
	}
	if isServiceMessage(normalMsg) {
		t.Errorf("expected normal text message not to be service message")
	}
}

func TestUTF8SanitizationAndTruncation(t *testing.T) {
	// 1. Truncating Chinese text should not split multi-byte characters
	cjkText := "锦鲤代发 @mmmmue 6折础油卡E卡、沃尔玛、永辉、携程。天猫、苹果礼品卡、Steam等"
	truncated := truncateText(cjkText, 10)
	if !strings.HasSuffix(truncated, "...") {
		t.Errorf("expected ellipsis suffix, got: %s", truncated)
	}
	if []rune(truncated)[10] != '.' {
		t.Errorf("expected truncation at exactly 10 runes, got %d runes", len([]rune(truncated)))
	}

	// 2. Escape Markdown on invalid UTF-8 byte sequences
	invalidByteString := "hello \xff\xfe world"
	escaped := escapeMarkdown(invalidByteString)
	if strings.Contains(escaped, "\xff") || strings.Contains(escaped, "\xfe") {
		t.Errorf("expected invalid UTF-8 bytes to be removed or replaced")
	}

	// 3. Chattable sanitization
	msgConfig := &tgbotapi.MessageConfig{
		Text: "Spam message with invalid \xed\xa0\x80 surrogate",
	}
	sanitizeChattable(msgConfig)
	if strings.Contains(msgConfig.Text, "\xed\xa0\x80") {
		t.Errorf("expected invalid surrogate sequence to be sanitized from message config")
	}
}

func TestHandleChatMemberUpdate_UserJoin_SpamBio(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(888111)
	chatID := int64(-100123)

	b.cfg.ModerationGroupID = -100998877

	// Pre-seed mock user profile with spam bio so FetchUserProfile returns it
	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:     userID,
		Username:   "spammer_join",
		FirstName:  "Spam",
		LastName:   "Joiner",
		Bio:        "锦鲤代发 @mmmmue 6折础油卡E卡、沃尔玛、永辉、携程。联系 @xgshenqing888",
		HasPhoto:   true,
		PhotoCount: 1,
		FetchedAt:  time.Now(),
	})

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Monitored Group",
			Type:  "supergroup",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: userID, UserName: "spammer_join", FirstName: "Spam", LastName: "Joiner"},
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "spammer_join", FirstName: "Spam", LastName: "Joiner"},
		},
	}

	b.handleChatMemberUpdate(cmu)

	// User should be banned in DB and reputation adjusted
	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if !u.IsBanned {
		t.Errorf("expected user %d to be banned after joining with spam bio", userID)
	}
	if u.Reputation >= 0 {
		t.Errorf("expected user %d reputation to be penalized (< 0), got %d", userID, u.Reputation)
	}
}

func TestHandleMessage_NewChatMembers_SpamBio(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(888222)
	chatID := int64(-100123)

	b.cfg.ModerationGroupID = -100998877

	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:     userID,
		Username:   "spammer_join_msg",
		FirstName:  "Spam",
		LastName:   "Joiner2",
		Bio:        "招兼职 日赚300-500 沃尔玛 永辉 礼品卡联系",
		HasPhoto:   false,
		PhotoCount: 0,
		FetchedAt:  time.Now(),
	})

	joinMsg := &tgbotapi.Message{
		MessageID: 555,
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Monitored Group",
			Type:  "supergroup",
		},
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "spammer_join_msg",
			FirstName: "Spam",
			LastName:  "Joiner2",
		},
		NewChatMembers: []tgbotapi.User{
			{
				ID:        userID,
				UserName:  "spammer_join_msg",
				FirstName: "Spam",
				LastName:  "Joiner2",
			},
		},
	}

	b.handleMessage(joinMsg)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if !u.IsBanned {
		t.Errorf("expected user %d to be banned after joining via NewChatMembers with spam bio", userID)
	}
}

func TestHandleChatMemberUpdate_UserJoin_CleanBio(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(777333)
	chatID := int64(-100123)

	b.cfg.ModerationGroupID = -100998877

	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:     userID,
		Username:   "clean_joiner",
		FirstName:  "Clean",
		LastName:   "User",
		Bio:        "Hello everyone! I'm a software developer from Singapore.",
		HasPhoto:   true,
		PhotoCount: 1,
		FetchedAt:  time.Now(),
	})

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Monitored Group",
			Type:  "supergroup",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: userID, UserName: "clean_joiner", FirstName: "Clean", LastName: "User"},
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "clean_joiner", FirstName: "Clean", LastName: "User"},
		},
	}

	b.handleChatMemberUpdate(cmu)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if u.IsBanned {
		t.Errorf("clean user %d should NOT be banned", userID)
	}
}

func TestHandleMessage_SpamBioMessage_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(888333)
	chatID := int64(-100123)

	b.cfg.ModerationGroupID = -100998877

	// Register detector triggers
	b.detector = detector.NewDetector(
		detector.NewNewUserSpamBioTrigger(b.cfg.Detector.NewUserSpamBio),
	)

	// Pre-seed profile with spam bio
	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:     userID,
		Username:   "spammer_msg",
		FirstName:  "Spam",
		LastName:   "Poster",
		Bio:        "油卡 礼品卡 沃尔玛 6折联系",
		HasPhoto:   true,
		PhotoCount: 1,
		FetchedAt:  time.Now(),
	})

	msg := &tgbotapi.Message{
		MessageID: 100,
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Monitored Group",
			Type:  "supergroup",
		},
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "spammer_msg",
			FirstName: "Spam",
			LastName:  "Poster",
		},
		Text: "Hello world this is my first message",
	}

	b.handleMessage(msg)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if !u.IsBanned {
		t.Errorf("expected user %d to be banned after sending message with spam bio", userID)
	}
}

func TestHandleUserJoined_PersonalChannelSpam_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(888444)
	chatID := int64(-100123)

	b.cfg.ModerationGroupID = -100998877

	// Pre-seed profile where Bio is innocent, but PersonalChatTitle contains spam keyword
	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:            userID,
		Username:          "channel_spammer",
		FirstName:         "Channel",
		LastName:          "Spam",
		Bio:               "Welcome to my channel!",
		PersonalChatTitle: "6折油卡代发专区",
		HasPhoto:          true,
		PhotoCount:        1,
		FetchedAt:         time.Now(),
	})

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Monitored Group",
			Type:  "supergroup",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: userID, UserName: "channel_spammer", FirstName: "Channel", LastName: "Spam", LanguageCode: "zh-hans"},
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "channel_spammer", FirstName: "Channel", LastName: "Spam", LanguageCode: "zh-hans"},
		},
	}

	b.handleChatMemberUpdate(cmu)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if !u.IsBanned {
		t.Errorf("expected user %d to be banned on join due to spam personal channel title", userID)
	}
	if u.LanguageCode != "zh-hans" {
		t.Errorf("expected user language code 'zh-hans', got %q", u.LanguageCode)
	}
}

func TestHandleMessage_UserLanguageMetadataRecorded(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(888555)
	chatID := int64(-100123)

	msg := &tgbotapi.Message{
		MessageID: 105,
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Monitored Group",
			Type:  "supergroup",
		},
		From: &tgbotapi.User{
			ID:           userID,
			UserName:     "lang_user",
			FirstName:    "Lang",
			LastName:     "User",
			LanguageCode: "zh-cn",
		},
		Text: "Hello general conversation",
	}

	b.handleMessage(msg)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if u.LanguageCode != "zh-cn" {
		t.Errorf("expected user language code 'zh-cn', got %q", u.LanguageCode)
	}
}

func TestNewBot_LoginRetry_Success(t *testing.T) {
	origFunc := newBotAPIFunc
	origDelay := loginRetryDelay
	origRetries := maxLoginRetries
	defer func() {
		newBotAPIFunc = origFunc
		loginRetryDelay = origDelay
		maxLoginRetries = origRetries
	}()

	loginRetryDelay = 1 * time.Millisecond
	maxLoginRetries = 4

	attempts := 0
	newBotAPIFunc = func(token string) (*tgbotapi.BotAPI, error) {
		attempts++
		if attempts < 3 {
			return nil, fmt.Errorf("HTTP 403 Forbidden: Telegram login denied (started up too soon)")
		}
		return &tgbotapi.BotAPI{
			Self: tgbotapi.User{ID: 123456, UserName: "testretrybot"},
		}, nil
	}

	cfg := config.DefaultConfig()
	cfg.TelegramToken = "mock_token"

	b, err := NewBot(&cfg, nil)
	if err != nil {
		t.Fatalf("expected NewBot to succeed after retry, got err: %v", err)
	}
	if attempts != 3 {
		t.Errorf("expected 3 attempts, got %d", attempts)
	}
	if b.BotUser().UserName != "testretrybot" {
		t.Errorf("expected bot username 'testretrybot', got %s", b.BotUser().UserName)
	}
}

func TestNewBot_LoginRetry_Exhausted(t *testing.T) {
	origFunc := newBotAPIFunc
	origDelay := loginRetryDelay
	origRetries := maxLoginRetries
	defer func() {
		newBotAPIFunc = origFunc
		loginRetryDelay = origDelay
		maxLoginRetries = origRetries
	}()

	loginRetryDelay = 1 * time.Millisecond
	maxLoginRetries = 3

	attempts := 0
	newBotAPIFunc = func(token string) (*tgbotapi.BotAPI, error) {
		attempts++
		return nil, fmt.Errorf("HTTP 401 Unauthorized: token denied")
	}

	cfg := config.DefaultConfig()
	cfg.TelegramToken = "mock_token"

	_, err := NewBot(&cfg, nil)
	if err == nil {
		t.Fatalf("expected NewBot to fail when all login attempts denied")
	}
	if attempts != 3 {
		t.Errorf("expected 3 attempts, got %d", attempts)
	}
	if !strings.Contains(err.Error(), "after 3 attempts") {
		t.Errorf("expected error message to mention 3 attempts, got: %v", err)
	}
}

func TestTelegramChatFullInfo_Unmarshal(t *testing.T) {
	rawJSON := `{
		"id": 99887766,
		"type": "private",
		"username": "spammer_showcase",
		"first_name": "Spam",
		"last_name": "ChannelOwner",
		"bio": "Check out my channel below",
		"has_private_forwards": true,
		"personal_chat": {
			"id": -1001999888,
			"title": "6折油卡代发专区",
			"username": "youkaspam_official",
			"type": "channel"
		},
		"business_intro": {
			"title": "Crypto Card Services",
			"message": "24/7 automated delivery"
		}
	}`

	var fullInfo TelegramChatFullInfo
	if err := json.Unmarshal([]byte(rawJSON), &fullInfo); err != nil {
		t.Fatalf("failed to unmarshal ChatFullInfo: %v", err)
	}

	if fullInfo.ID != 99887766 {
		t.Errorf("expected ID 99887766, got %d", fullInfo.ID)
	}
	if fullInfo.Bio != "Check out my channel below" {
		t.Errorf("expected bio 'Check out my channel below', got %q", fullInfo.Bio)
	}
	if !fullInfo.HasPrivateForwards {
		t.Errorf("expected has_private_forwards to be true")
	}
	if fullInfo.PersonalChat == nil {
		t.Fatalf("expected personal_chat to not be nil")
	}
	if fullInfo.PersonalChat.Title != "6折油卡代发专区" {
		t.Errorf("expected personal channel title '6折油卡代发专区', got %q", fullInfo.PersonalChat.Title)
	}
	if fullInfo.PersonalChat.Username != "youkaspam_official" {
		t.Errorf("expected personal channel username 'youkaspam_official', got %q", fullInfo.PersonalChat.Username)
	}
	if fullInfo.BusinessIntro == nil {
		t.Fatalf("expected business_intro to not be nil")
	}
	if fullInfo.BusinessIntro.Title != "Crypto Card Services" {
		t.Errorf("expected business intro title 'Crypto Card Services', got %q", fullInfo.BusinessIntro.Title)
	}
}

func TestHandleChatMemberUpdate_UserJoin_RedPacketCJKName_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(6890123456)
	chatID := int64(-100123)

	b.cfg.ModerationGroupID = -100998877

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Monitored Group",
			Type:  "supergroup",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: userID, UserName: "cbzbQFLOuHNkJZ", FirstName: "全网最高扶持🧧", LastName: ""},
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "cbzbQFLOuHNkJZ", FirstName: "全网最高扶持🧧", LastName: ""},
		},
	}

	b.handleChatMemberUpdate(cmu)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if !u.IsBanned {
		t.Errorf("expected user %d to be banned after joining with red packet CJK name and mixed caps username", userID)
	}
	if u.Reputation >= 0 {
		t.Errorf("expected user %d reputation to be penalized (< 0), got %d", userID, u.Reputation)
	}
}

func TestHandleMessage_NewChatMembers_RedPacketCJKName_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(7890123456)
	chatID := int64(-100123)

	b.cfg.ModerationGroupID = -100998877

	joinMsg := &tgbotapi.Message{
		MessageID: 777,
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Monitored Group",
			Type:  "supergroup",
		},
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "aBcDeF",
			FirstName: "兼职",
			LastName:  "日结🧧",
		},
		NewChatMembers: []tgbotapi.User{
			{
				ID:        userID,
				UserName:  "aBcDeF",
				FirstName: "兼职",
				LastName:  "日结🧧",
			},
		},
	}

	b.handleMessage(joinMsg)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if !u.IsBanned {
		t.Errorf("expected user %d to be banned after joining via NewChatMembers with red packet CJK name", userID)
	}
}

func TestHandleMessage_RedPacketCJKName_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(8890123456)
	chatID := int64(-100123)

	b.cfg.ModerationGroupID = -100998877
	b.detector = detector.NewDetector(
		detector.NewRedPacketNameTrigger(b.cfg.Detector.RedPacketName),
	)

	msg := &tgbotapi.Message{
		MessageID: 888,
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Monitored Group",
			Type:  "supergroup",
		},
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "cbzbQFLOuHNkJZ",
			FirstName: "兼职日结🧧",
		},
		Text: "Hello general conversation",
	}

	b.handleMessage(msg)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if !u.IsBanned {
		t.Errorf("expected user %d to be banned after message evaluation with red packet CJK name", userID)
	}
}

func TestHandleChatMemberUpdate_ChannelJoin_SpamBio_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(888222)
	channelID := int64(-100987654321)

	b.cfg.ModerationGroupID = -100998877

	// Pre-seed mock user profile with spam bio so FetchUserProfile returns it
	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:     userID,
		Username:   "channel_spammer_join",
		FirstName:  "ChannelSpam",
		LastName:   "Joiner",
		Bio:        "锦鲤代发 @mmmmue 6折础油卡E卡、沃尔玛、永辉、携程。联系 @xgshenqing888",
		HasPhoto:   true,
		PhotoCount: 1,
		FetchedAt:  time.Now(),
	})

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    channelID,
			Title: "Test Monitored Broadcast Channel",
			Type:  "channel",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: userID, UserName: "channel_spammer_join", FirstName: "ChannelSpam", LastName: "Joiner"},
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "channel_spammer_join", FirstName: "ChannelSpam", LastName: "Joiner"},
		},
	}

	b.handleUpdate(tgbotapi.Update{ChatMember: cmu})

	// Channel should be saved in DB
	grp, err := b.db.GetGroup(channelID)
	if err != nil || grp == nil {
		t.Errorf("expected channel %d to be saved in groups DB, got err: %v", channelID, err)
	} else if grp.Type != "channel" {
		t.Errorf("expected group type 'channel', got %q", grp.Type)
	}

	// User should be banned in DB and reputation adjusted
	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if !u.IsBanned {
		t.Errorf("expected user %d to be banned after joining channel with spam bio", userID)
	}
	if u.Reputation >= 0 {
		t.Errorf("expected user %d reputation to be penalized (< 0), got %d", userID, u.Reputation)
	}
}

func TestHandleChatMemberUpdate_ChannelJoin_RedPacketCJKName_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(8890998877)
	channelID := int64(-100987654322)

	b.cfg.ModerationGroupID = -100998877

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    channelID,
			Title: "Test Monitored Announcement Channel",
			Type:  "channel",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: userID, UserName: "cbzbQFLOuHNkJZ", FirstName: "全网首发🧧"},
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "cbzbQFLOuHNkJZ", FirstName: "全网首发🧧"},
		},
	}

	b.handleUpdate(tgbotapi.Update{ChatMember: cmu})

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if !u.IsBanned {
		t.Errorf("expected user %d to be banned after joining channel with red packet CJK name", userID)
	}
}

func TestHandleChatMemberUpdate_ChannelJoin_CleanUser_Allowed(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(334455)
	channelID := int64(-100987654323)

	b.cfg.ModerationGroupID = -100998877

	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:     userID,
		Username:   "normal_subscriber",
		FirstName:  "Normal",
		LastName:   "User",
		Bio:        "Just a regular tech enthusiast and developer.",
		HasPhoto:   true,
		PhotoCount: 1,
		FetchedAt:  time.Now(),
	})

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    channelID,
			Title: "Test Monitored Public Channel",
			Type:  "channel",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: userID, UserName: "normal_subscriber", FirstName: "Normal", LastName: "User"},
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "normal_subscriber", FirstName: "Normal", LastName: "User"},
		},
	}

	b.handleUpdate(tgbotapi.Update{ChatMember: cmu})

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if u.IsBanned {
		t.Errorf("expected normal user %d NOT to be banned after joining channel", userID)
	}
}

func TestHandleUpdate_MyChatMemberAndChatJoinRequest(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	channelID := int64(-10011223344)

	// Test MyChatMember update
	mcm := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    channelID,
			Title: "New Bot Channel",
			Type:  "channel",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "administrator",
		},
	}
	b.handleUpdate(tgbotapi.Update{MyChatMember: mcm})

	grp, err := b.db.GetGroup(channelID)
	if err != nil || grp == nil {
		t.Errorf("expected channel %d to be saved on MyChatMember update, got %v", channelID, err)
	}

	// Test ChatJoinRequest update
	joinReqChatID := int64(-10055667788)
	cjr := &tgbotapi.ChatJoinRequest{
		Chat: tgbotapi.Chat{
			ID:    joinReqChatID,
			Title: "Private Request Channel",
			Type:  "channel",
		},
		From: tgbotapi.User{
			ID:        999111,
			UserName:  "applicant",
			FirstName: "App",
			LastName:  "Licant",
		},
	}
	b.handleUpdate(tgbotapi.Update{ChatJoinRequest: cjr})

	grp2, err := b.db.GetGroup(joinReqChatID)
	if err != nil || grp2 == nil {
		t.Errorf("expected channel %d to be saved on ChatJoinRequest update, got %v", joinReqChatID, err)
	}
}

func TestRescanLowRepUsers_SpamBio_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(777111)
	b.cfg.ModerationGroupID = -100998877

	// Create low rep user with old profile scan (30 hours ago)
	_, _, err := b.db.GetOrCreateUser(userID, "rescan_spammer", "Rescan", "Spammer", 5)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:     userID,
		Username:   "rescan_spammer",
		FirstName:  "Rescan",
		LastName:   "Spammer",
		Bio:        "兼职代发 6折加油卡 沃尔玛卡，联系客服",
		HasPhoto:   true,
		PhotoCount: 1,
		FetchedAt:  time.Now().Add(-30 * time.Hour),
	})

	opts := RescanOptions{
		MaxReputation: 20,
		Hours:         24,
		Delay:         1 * time.Millisecond,
	}

	res, err := b.RescanLowRepUsers(context.Background(), opts, nil)
	if err != nil {
		t.Fatalf("rescan failed: %v", err)
	}

	if res.TotalCandidates != 1 || res.BannedCount != 1 {
		t.Errorf("expected 1 candidate and 1 ban, got %+v", res)
	}

	u, err := b.db.GetUserByID(userID)
	if err != nil || !u.IsBanned {
		t.Errorf("expected user %d to be banned after rescan matched spam bio, got u: %+v", userID, u)
	}
}

func TestRescanLowRepUsers_RedPacketCJKName_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(8890554433)
	b.cfg.ModerationGroupID = -100998877

	// User originally had clean name, but recently changed to red packet CJK name
	_, _, err := b.db.GetOrCreateUser(userID, "cbzbQFLOuHNkJZ", "NormalFirst", "NormalLast", 5)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:     userID,
		Username:   "cbzbQFLOuHNkJZ",
		FirstName:  "每日首发🧧",
		LastName:   "",
		Bio:        "General bio",
		HasPhoto:   true,
		PhotoCount: 1,
		FetchedAt:  time.Now().Add(-48 * time.Hour),
	})

	opts := RescanOptions{
		MaxReputation: 20,
		Hours:         24,
		Delay:         1 * time.Millisecond,
	}

	res, err := b.RescanLowRepUsers(context.Background(), opts, nil)
	if err != nil {
		t.Fatalf("rescan failed: %v", err)
	}

	if res.TotalCandidates != 1 || res.BannedCount != 1 {
		t.Errorf("expected 1 candidate and 1 ban, got %+v", res)
	}

	u, err := b.db.GetUserByID(userID)
	if err != nil || !u.IsBanned {
		t.Errorf("expected user %d to be banned after rescan matched red packet CJK name", userID)
	}
}

func TestRescanLowRepUsers_CleanUser_NotBanned(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(665544)
	b.cfg.ModerationGroupID = -100998877

	_, _, err := b.db.GetOrCreateUser(userID, "clean_dev", "Clean", "Developer", 10)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:     userID,
		Username:   "clean_dev",
		FirstName:  "Clean",
		LastName:   "Developer",
		Bio:        "Just writing Go and Python code.",
		HasPhoto:   true,
		PhotoCount: 1,
		FetchedAt:  time.Now().Add(-50 * time.Hour),
	})

	opts := RescanOptions{
		MaxReputation: 20,
		Hours:         24,
		Delay:         1 * time.Millisecond,
	}

	res, err := b.RescanLowRepUsers(context.Background(), opts, nil)
	if err != nil {
		t.Fatalf("rescan failed: %v", err)
	}

	if res.TotalCandidates != 1 || res.CleanCount != 1 || res.BannedCount != 0 {
		t.Errorf("expected 1 clean user and 0 bans, got %+v", res)
	}

	u, err := b.db.GetUserByID(userID)
	if err != nil || u.IsBanned {
		t.Errorf("expected user %d NOT to be banned, got u: %+v", userID, u)
	}
}

func TestRescanLowRepUsers_TimeFilter_And_Force(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(112233)
	b.cfg.ModerationGroupID = -100998877

	_, _, err := b.db.GetOrCreateUser(userID, "recent_scanned", "Recent", "User", 5)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	// Scanned only 2 hours ago
	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:    userID,
		Username:  "recent_scanned",
		FirstName: "Recent",
		LastName:  "User",
		Bio:       "Clean bio",
		FetchedAt: time.Now().Add(-2 * time.Hour),
	})

	// 1. Without force (Hours: 24) -> 0 candidates
	opts := RescanOptions{
		MaxReputation: 20,
		Hours:         24,
		Delay:         1 * time.Millisecond,
	}
	res, err := b.RescanLowRepUsers(context.Background(), opts, nil)
	if err != nil {
		t.Fatalf("rescan failed: %v", err)
	}
	if res.TotalCandidates != 0 {
		t.Errorf("expected 0 candidates because scan is only 2h old, got %d", res.TotalCandidates)
	}

	// 2. With force -> 1 candidate
	optsForce := RescanOptions{
		MaxReputation: 20,
		Force:         true,
		Delay:         1 * time.Millisecond,
	}
	resForce, err := b.RescanLowRepUsers(context.Background(), optsForce, nil)
	if err != nil {
		t.Fatalf("rescan force failed: %v", err)
	}
	if resForce.TotalCandidates != 1 || resForce.CleanCount != 1 {
		t.Errorf("expected 1 candidate with force, got %+v", resForce)
	}
}

func TestRescanLowRepUsers_DryRun(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(998877)
	b.cfg.ModerationGroupID = -100998877

	_, _, err := b.db.GetOrCreateUser(userID, "dryrun_spammer", "DryRun", "Spam", 5)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:    userID,
		Username:  "dryrun_spammer",
		FirstName: "DryRun",
		LastName:  "Spam",
		Bio:       "兼职代发 6折加油卡 沃尔玛卡",
		FetchedAt: time.Now().Add(-30 * time.Hour),
	})

	opts := RescanOptions{
		MaxReputation: 20,
		Hours:         24,
		DryRun:        true,
		Delay:         1 * time.Millisecond,
	}

	res, err := b.RescanLowRepUsers(context.Background(), opts, nil)
	if err != nil {
		t.Fatalf("rescan dry run failed: %v", err)
	}

	if res.BannedCount != 1 {
		t.Errorf("expected BannedCount metric 1 in dry run, got %d", res.BannedCount)
	}

	// DB should NOT have banned the user because of dry-run
	u, err := b.db.GetUserByID(userID)
	if err != nil || u.IsBanned {
		t.Errorf("expected user %d NOT to be banned in DB during dry run, got u: %+v", userID, u)
	}
}

func TestCmdRescanUsers_TelegramCommand(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	adminID := int64(12345)
	b.cfg.SuperAdminID = adminID
	b.cfg.ModerationGroupID = -100998877

	adminUser, _, _ := b.db.GetOrCreateUser(adminID, "admin", "Admin", "User", 100)

	spammerID := int64(888111222)
	_, _, _ = b.db.GetOrCreateUser(spammerID, "rescan_target", "Spammer", "", 0)
	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:    spammerID,
		Username:  "rescan_target",
		FirstName: "Spammer",
		Bio:       "兼职代发 6折加油卡 沃尔玛卡",
		FetchedAt: time.Now().Add(-30 * time.Hour),
	})

	t.Run("Default /rescan is dry-run", func(t *testing.T) {
		msg := &tgbotapi.Message{
			MessageID: 101,
			Chat: &tgbotapi.Chat{
				ID:    b.cfg.ModerationGroupID,
				Title: "Mod Group",
				Type:  "supergroup",
			},
			From: &tgbotapi.User{
				ID:       adminID,
				UserName: "admin",
			},
			Text: "/rescan force",
		}

		b.handleCommand(msg, adminUser)

		// Wait briefly for background goroutine
		time.Sleep(150 * time.Millisecond)

		// Verify user is NOT banned in DB (dry-run by default)
		u, err := b.db.GetUserByID(spammerID)
		if err != nil || u.IsBanned {
			t.Errorf("expected user %d NOT to be banned during default /rescan dry-run", spammerID)
		}
	})

	t.Run("/rescan live executes bans", func(t *testing.T) {
		msg := &tgbotapi.Message{
			MessageID: 102,
			Chat: &tgbotapi.Chat{
				ID:    b.cfg.ModerationGroupID,
				Title: "Mod Group",
				Type:  "supergroup",
			},
			From: &tgbotapi.User{
				ID:       adminID,
				UserName: "admin",
			},
			Text: "/rescan force live",
		}

		b.handleCommand(msg, adminUser)

		// Wait briefly for background goroutine
		time.Sleep(150 * time.Millisecond)

		// Verify user is banned in DB in live mode
		u, err := b.db.GetUserByID(spammerID)
		if err != nil || !u.IsBanned {
			t.Errorf("expected user %d to be banned after /rescan live", spammerID)
		}
	})
}

func TestSendPrivateMessageMirror_ModGroupIDZero(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = 0
	user, _, err := b.db.GetOrCreateUser(123456, "pmuser", "PM", "User", 0)
	if err != nil || user == nil {
		t.Fatalf("failed to create user: %v", err)
	}

	msg := &tgbotapi.Message{
		MessageID: 55,
		Chat: &tgbotapi.Chat{
			ID:   123456,
			Type: "private",
		},
		From: &tgbotapi.User{
			ID:        123456,
			UserName:  "pmuser",
			FirstName: "PM",
			LastName:  "User",
		},
		Text: "Hello bot in private",
		Date: int(time.Now().Unix()),
	}
	dbMsg := &db.Message{
		ChatID:    123456,
		MessageID: 55,
		UserID:    user.UserID,
		Text:      "Hello bot in private",
		CreatedAt: time.Now(),
	}

	// Should return nil without error when ModerationGroupID is 0
	if err := b.SendPrivateMessageMirror(msg, dbMsg, user); err != nil {
		t.Errorf("expected no error when ModerationGroupID is 0, got %v", err)
	}

	// Should return error if user is nil
	if err := b.SendPrivateMessageMirror(msg, dbMsg, nil); err == nil {
		t.Errorf("expected error when user is nil, got nil")
	}
}

func TestSendPrivateMessageMirror_Success(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{Status: "left"}, nil
	})
	user, _, err := b.db.GetOrCreateUser(234567, "tester", "Test", "User", 10)
	if err != nil || user == nil {
		t.Fatalf("failed to create user: %v", err)
	}

	// Sub-test 1: Regular text message
	msg1 := &tgbotapi.Message{
		MessageID: 101,
		Chat: &tgbotapi.Chat{
			ID:   234567,
			Type: "private",
		},
		From: &tgbotapi.User{
			ID:        234567,
			UserName:  "tester",
			FirstName: "Test",
			LastName:  "User",
		},
		Text: "Can you help unban my account?",
		Date: int(time.Now().Unix()),
	}
	dbMsg1 := &db.Message{
		ChatID:    234567,
		MessageID: 101,
		UserID:    user.UserID,
		Text:      "Can you help unban my account?",
		CreatedAt: time.Now(),
	}
	if err := b.SendPrivateMessageMirror(msg1, dbMsg1, user); err != nil {
		t.Errorf("expected successful mirror for regular text, got %v", err)
	}

	// Sub-test 2: Edited message
	msg2 := &tgbotapi.Message{
		MessageID: 102,
		Chat: &tgbotapi.Chat{
			ID:   234567,
			Type: "private",
		},
		From: &tgbotapi.User{
			ID:        234567,
			UserName:  "tester",
			FirstName: "Test",
			LastName:  "User",
		},
		Text:     "Edited message content",
		Date:     int(time.Now().Unix()),
		EditDate: int(time.Now().Unix()),
	}
	dbMsg2 := &db.Message{
		ChatID:    234567,
		MessageID: 102,
		UserID:    user.UserID,
		Text:      "Edited message content",
		CreatedAt: time.Now(),
	}
	if err := b.SendPrivateMessageMirror(msg2, dbMsg2, user); err != nil {
		t.Errorf("expected successful mirror for edited message, got %v", err)
	}

	// Sub-test 3: Forwarded from user
	msg3 := &tgbotapi.Message{
		MessageID: 103,
		Chat: &tgbotapi.Chat{
			ID:   234567,
			Type: "private",
		},
		From: &tgbotapi.User{
			ID:        234567,
			UserName:  "tester",
			FirstName: "Test",
			LastName:  "User",
		},
		ForwardFrom: &tgbotapi.User{
			ID:        345678,
			UserName:  "origuser",
			FirstName: "Original",
			LastName:  "Author",
		},
		Text: "Forwarded scam message",
		Date: int(time.Now().Unix()),
	}
	if err := b.SendPrivateMessageMirror(msg3, nil, user); err != nil {
		t.Errorf("expected successful mirror for forwarded message from user, got %v", err)
	}

	// Sub-test 4: Forwarded from channel
	msg4 := &tgbotapi.Message{
		MessageID: 104,
		Chat: &tgbotapi.Chat{
			ID:   234567,
			Type: "private",
		},
		From: &tgbotapi.User{
			ID:        234567,
			UserName:  "tester",
			FirstName: "Test",
			LastName:  "User",
		},
		ForwardFromChat: &tgbotapi.Chat{
			ID:    -100223344,
			Title: "Crypto Signals Channel",
			Type:  "channel",
		},
		Text: "Join our signal channel now!",
		Date: int(time.Now().Unix()),
	}
	if err := b.SendPrivateMessageMirror(msg4, nil, user); err != nil {
		t.Errorf("expected successful mirror for forwarded message from channel, got %v", err)
	}

	// Sub-test 5: Forwarded with hidden sender name
	msg5 := &tgbotapi.Message{
		MessageID: 105,
		Chat: &tgbotapi.Chat{
			ID:   234567,
			Type: "private",
		},
		From: &tgbotapi.User{
			ID:        234567,
			UserName:  "tester",
			FirstName: "Test",
			LastName:  "User",
		},
		ForwardSenderName: "Anonymous Trader",
		Text:              "Secret tips inside",
		Date:              int(time.Now().Unix()),
	}
	if err := b.SendPrivateMessageMirror(msg5, nil, user); err != nil {
		t.Errorf("expected successful mirror for hidden sender forward, got %v", err)
	}

	// Sub-test 6: Media message (photo with no text)
	msg6 := &tgbotapi.Message{
		MessageID: 106,
		Chat: &tgbotapi.Chat{
			ID:   234567,
			Type: "private",
		},
		From: &tgbotapi.User{
			ID:        234567,
			UserName:  "tester",
			FirstName: "Test",
			LastName:  "User",
		},
		Photo: []tgbotapi.PhotoSize{
			{FileID: "photo123", Width: 100, Height: 100},
		},
		Date: int(time.Now().Unix()),
	}
	if err := b.SendPrivateMessageMirror(msg6, nil, user); err != nil {
		t.Errorf("expected successful mirror for photo message, got %v", err)
	}
}

func TestHandleMessage_PrivateMessage_LoggedAndMirrored(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{Status: "left"}, nil
	})
	userID := int64(789012)

	msg := &tgbotapi.Message{
		MessageID: 201,
		Chat: &tgbotapi.Chat{
			ID:   userID,
			Type: "private",
		},
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "pm_sender",
			FirstName: "Private",
			LastName:  "Sender",
		},
		Text: "Hello bot, this is a private direct message.",
		Date: int(time.Now().Unix()),
	}

	// Execute message handler
	b.handleMessage(msg)

	// Verify user is created in database
	u, err := b.db.GetUserByID(userID)
	if err != nil || u == nil {
		t.Fatalf("expected user to be created in DB, got err: %v, u: %+v", err, u)
	}
	if u.Username != "pm_sender" {
		t.Errorf("expected username 'pm_sender', got %s", u.Username)
	}

	// Verify message is saved to database
	count, err := b.db.GetUserMessageCount(userID)
	if err != nil || count != 1 {
		t.Errorf("expected 1 logged message in DB, got count=%d, err=%v", count, err)
	}

	recent, err := b.db.GetRecentUserMessages(userID, 5)
	if err != nil || len(recent) != 1 {
		t.Fatalf("expected 1 recent message in DB, got %d, err=%v", len(recent), err)
	}
	if recent[0].Text != "Hello bot, this is a private direct message." {
		t.Errorf("unexpected message text in DB: %s", recent[0].Text)
	}
}

func TestHandleMessage_PrivateMessage_Command(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{Status: "left"}, nil
	})
	userID := int64(654321)

	msg := &tgbotapi.Message{
		MessageID: 202,
		Chat: &tgbotapi.Chat{
			ID:   userID,
			Type: "private",
		},
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "cmd_sender",
			FirstName: "Cmd",
			LastName:  "Sender",
		},
		Text: "/help",
		Date: int(time.Now().Unix()),
		Entities: []tgbotapi.MessageEntity{
			{Type: "bot_command", Offset: 0, Length: 5},
		},
	}

	// Execute message handler with command in private chat
	b.handleMessage(msg)

	// Verify message was still logged into DB
	count, err := b.db.GetUserMessageCount(userID)
	if err != nil || count != 1 {
		t.Errorf("expected 1 logged command message in DB, got count=%d, err=%v", count, err)
	}
}

func TestHandleMessage_PrivateMessage_Edited(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{Status: "left"}, nil
	})
	userID := int64(876543)

	msg := &tgbotapi.Message{
		MessageID: 203,
		Chat: &tgbotapi.Chat{
			ID:   userID,
			Type: "private",
		},
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "edit_sender",
			FirstName: "Edit",
			LastName:  "Sender",
		},
		Text:     "Edited PM text",
		Date:     int(time.Now().Unix()),
		EditDate: int(time.Now().Unix()),
	}

	b.handleUpdate(tgbotapi.Update{
		UpdateID:      99,
		EditedMessage: msg,
	})

	// Verify message was logged into DB
	count, err := b.db.GetUserMessageCount(userID)
	if err != nil || count != 1 {
		t.Errorf("expected 1 logged edited message in DB, got count=%d, err=%v", count, err)
	}
}

func TestHandleMessage_PrivateMessage_Media(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{Status: "left"}, nil
	})
	userID := int64(987654)

	msg := &tgbotapi.Message{
		MessageID: 204,
		Chat: &tgbotapi.Chat{
			ID:   userID,
			Type: "private",
		},
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "media_sender",
			FirstName: "Media",
			LastName:  "Sender",
		},
		Voice: &tgbotapi.Voice{
			FileID:   "voice_file_123",
			Duration: 5,
		},
		Date: int(time.Now().Unix()),
	}

	b.handleMessage(msg)

	recent, err := b.db.GetRecentUserMessages(userID, 1)
	if err != nil || len(recent) != 1 {
		t.Fatalf("expected 1 recent message in DB, got %d, err=%v", len(recent), err)
	}
	if !recent[0].HasMedia {
		t.Errorf("expected HasMedia to be true for voice message")
	}
	if recent[0].Text != "[Voice Message]" {
		t.Errorf("expected text '[Voice Message]', got %q", recent[0].Text)
	}
}

func TestSendPrivateMessageMirror_KnownBotAdminSkipped(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	b.cfg.SuperAdminID = 11111

	// Case 1: Super Admin
	superAdmin, _, _ := b.db.GetOrCreateUser(11111, "superadmin", "Super", "Admin", 100)
	msg1 := &tgbotapi.Message{
		MessageID: 301,
		Chat:      &tgbotapi.Chat{ID: 11111, Type: "private"},
		From:      &tgbotapi.User{ID: 11111, UserName: "superadmin"},
		Text:      "Super admin private message",
		Date:      int(time.Now().Unix()),
	}
	if err := b.SendPrivateMessageMirror(msg1, nil, superAdmin); err != nil {
		t.Errorf("expected no error for super admin, got %v", err)
	}

	// Case 2: Promoted Bot Admin (IsAdmin == true)
	botAdmin, _, err := b.db.GetOrCreateUser(22222, "botadmin", "Bot", "Admin", 100)
	if err != nil || botAdmin == nil {
		t.Fatalf("failed to create bot admin: %v", err)
	}
	_ = b.db.SetUserAdmin(22222, true)
	botAdmin.IsAdmin = true
	msg2 := &tgbotapi.Message{
		MessageID: 302,
		Chat:      &tgbotapi.Chat{ID: 22222, Type: "private"},
		From:      &tgbotapi.User{ID: 22222, UserName: "botadmin"},
		Text:      "Bot admin private message",
		Date:      int(time.Now().Unix()),
	}
	if err := b.SendPrivateMessageMirror(msg2, nil, botAdmin); err != nil {
		t.Errorf("expected no error for bot admin, got %v", err)
	}

	// Case 3: Mod Group Member
	modMember, _, err := b.db.GetOrCreateUser(33333, "modmember", "Mod", "Member", 50)
	if err != nil || modMember == nil {
		t.Fatalf("failed to create mod member: %v", err)
	}
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		if config.UserID == 33333 {
			return tgbotapi.ChatMember{Status: "member"}, nil
		}
		return tgbotapi.ChatMember{Status: "left"}, nil
	})
	msg3 := &tgbotapi.Message{
		MessageID: 303,
		Chat:      &tgbotapi.Chat{ID: 33333, Type: "private"},
		From:      &tgbotapi.User{ID: 33333, UserName: "modmember"},
		Text:      "Mod member private message",
		Date:      int(time.Now().Unix()),
	}
	if err := b.SendPrivateMessageMirror(msg3, nil, modMember); err != nil {
		t.Errorf("expected no error for mod member, got %v", err)
	}

	// Case 4: Regular non-admin user (should be mirrored)
	regularUser, _, err := b.db.GetOrCreateUser(44444, "regular", "Regular", "User", 10)
	if err != nil || regularUser == nil {
		t.Fatalf("failed to create regular user: %v", err)
	}
	msg4 := &tgbotapi.Message{
		MessageID: 304,
		Chat:      &tgbotapi.Chat{ID: 44444, Type: "private"},
		From:      &tgbotapi.User{ID: 44444, UserName: "regular"},
		Text:      "Regular user private message",
		Date:      int(time.Now().Unix()),
	}
	if err := b.SendPrivateMessageMirror(msg4, nil, regularUser); err != nil {
		t.Errorf("expected no error for regular user, got %v", err)
	}
}

func TestHandleMessage_PrivateMessage_BotAdmin_SkippedFromMirroring(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	b.cfg.SuperAdminID = 55555

	adminUser, _, err := b.db.GetOrCreateUser(55555, "superadmin", "Super", "Admin", 100)
	if err != nil || adminUser == nil {
		t.Fatalf("failed to create admin user: %v", err)
	}

	msg := &tgbotapi.Message{
		MessageID: 401,
		Chat: &tgbotapi.Chat{
			ID:   55555,
			Type: "private",
		},
		From: &tgbotapi.User{
			ID:        55555,
			UserName:  "superadmin",
			FirstName: "Super",
			LastName:  "Admin",
		},
		Text: "Admin private note",
		Date: int(time.Now().Unix()),
	}

	b.handleMessage(msg)

	// Verify the message was still logged into DB
	count, err := b.db.GetUserMessageCount(adminUser.UserID)
	if err != nil || count != 1 {
		t.Errorf("expected admin message to be logged in DB, got count=%d, err=%v", count, err)
	}
}

func TestCheckBannedUsersAcrossGroups_AlreadyBanned(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	_ = b.db.SaveGroup(-100111222, "Test Group", "supergroup")
	userID := int64(99001)
	_, _, _ = b.db.GetOrCreateUser(userID, "banned_guy", "Banned", "Guy", -50)
	_ = b.db.SetUserBanned(userID, true)

	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{
			Status:    "kicked",
			UntilDate: 0,
			User:      &tgbotapi.User{ID: userID, UserName: "banned_guy"},
		}, nil
	})

	opts := BanCheckOptions{
		Delay: 10 * time.Millisecond,
	}

	res, err := b.CheckBannedUsersAcrossGroups(context.Background(), opts, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.TotalBannedUsers != 1 || res.TotalGroups != 1 || res.TotalChecks != 1 {
		t.Errorf("unexpected counts: %+v", res)
	}
	if res.AlreadyBanned != 1 {
		t.Errorf("expected 1 already banned, got %d", res.AlreadyBanned)
	}
	if res.RebannedCount != 0 {
		t.Errorf("expected 0 rebanned, got %d", res.RebannedCount)
	}
}

func TestCheckBannedUsersAcrossGroups_MissingBan_Rebanned(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	_ = b.db.SaveGroup(-100111222, "Test Group", "supergroup")
	userID := int64(99002)
	_, _, _ = b.db.GetOrCreateUser(userID, "unbanned_guy", "Unbanned", "Guy", -50)
	_ = b.db.SetUserBanned(userID, true)

	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: userID, UserName: "unbanned_guy"},
		}, nil
	})

	opts := BanCheckOptions{
		Delay: 10 * time.Millisecond,
	}

	res, err := b.CheckBannedUsersAcrossGroups(context.Background(), opts, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.AlreadyBanned != 0 {
		t.Errorf("expected 0 already banned, got %d", res.AlreadyBanned)
	}
	if res.RebannedCount != 1 {
		t.Errorf("expected 1 rebanned, got %d", res.RebannedCount)
	}
}

func TestCheckBannedUsersAcrossGroups_DryRun(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	_ = b.db.SaveGroup(-100111222, "Test Group", "supergroup")
	userID := int64(99003)
	_, _, _ = b.db.GetOrCreateUser(userID, "dry_guy", "Dry", "Guy", -50)
	_ = b.db.SetUserBanned(userID, true)

	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "dry_guy"},
		}, nil
	})

	opts := BanCheckOptions{
		Delay:  10 * time.Millisecond,
		DryRun: true,
	}

	res, err := b.CheckBannedUsersAcrossGroups(context.Background(), opts, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.RebannedCount != 1 {
		t.Errorf("expected 1 reported missing ban in dry run, got %d", res.RebannedCount)
	}
	if res.AlreadyBanned != 0 {
		t.Errorf("expected 0 already banned, got %d", res.AlreadyBanned)
	}
}

func TestCheckBannedUsersAcrossGroups_SafetySkipAdmin(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	_ = b.db.SaveGroup(-100111222, "Test Group", "supergroup")
	superAdminID := int64(99004)
	b.cfg.SuperAdminID = superAdminID
	_, _, _ = b.db.GetOrCreateUser(superAdminID, "admin_guy", "Admin", "Guy", 100)
	_ = b.db.SetUserBanned(superAdminID, true)

	opts := BanCheckOptions{
		Delay: 10 * time.Millisecond,
	}

	res, err := b.CheckBannedUsersAcrossGroups(context.Background(), opts, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.SkippedCount != 1 {
		t.Errorf("expected 1 skipped admin user, got %d", res.SkippedCount)
	}
	if res.TotalChecks != 0 {
		t.Errorf("expected 0 checks performed on admin, got %d", res.TotalChecks)
	}
}

func TestCheckBannedUsersAcrossGroups_ErrorHandling(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	_ = b.db.SaveGroup(-100111222, "Test Group", "supergroup")
	userID := int64(99005)
	_, _, _ = b.db.GetOrCreateUser(userID, "err_guy", "Err", "Guy", -50)
	_ = b.db.SetUserBanned(userID, true)

	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{}, fmt.Errorf("Bad Request: chat not found")
	})

	opts := BanCheckOptions{
		Delay: 10 * time.Millisecond,
	}

	res, err := b.CheckBannedUsersAcrossGroups(context.Background(), opts, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.ErrorCount != 1 {
		t.Errorf("expected 1 error count, got %d", res.ErrorCount)
	}
}

func TestTryStartBanCheck_Concurrency(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	if !b.TryStartBanCheck() {
		t.Fatalf("expected TryStartBanCheck to succeed first time")
	}

	// Second attempt should fail
	if b.TryStartBanCheck() {
		t.Fatalf("expected TryStartBanCheck to fail while already running")
	}

	b.FinishBanCheck()

	// Should succeed after finish
	if !b.TryStartBanCheck() {
		t.Fatalf("expected TryStartBanCheck to succeed after FinishBanCheck")
	}
	b.FinishBanCheck()
}

func TestCmdBanCheck_TelegramCommand(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	adminID := int64(12345)
	b.cfg.SuperAdminID = adminID
	_ = b.db.SaveGroup(-100111222, "Test Group", "supergroup")

	userID := int64(99006)
	_, _, _ = b.db.GetOrCreateUser(userID, "banned_check_user", "Banned", "User", -50)
	_ = b.db.SetUserBanned(userID, true)

	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{
			Status: "kicked",
			User:   &tgbotapi.User{ID: userID, UserName: "banned_check_user"},
		}, nil
	})

	msg := &tgbotapi.Message{
		MessageID: 501,
		Chat:      &tgbotapi.Chat{ID: adminID, Type: "private"},
		From:      &tgbotapi.User{ID: adminID, UserName: "admin"},
		Text:      "/bancheck dryrun delay 5",
		Date:      int(time.Now().Unix()),
	}

	// Execute command
	b.cmdBanCheck(msg, "dryrun delay 5", true)

	// Wait briefly for background goroutine to execute
	time.Sleep(100 * time.Millisecond)

	// Verify ban check completed and reset running flag
	if !b.TryStartBanCheck() {
		t.Errorf("expected ban check to have finished and released lock")
	}
	b.FinishBanCheck()
}

func TestCmdBanCheck_PermissionDenied(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	msg := &tgbotapi.Message{
		MessageID: 502,
		Chat:      &tgbotapi.Chat{ID: 99999, Type: "private"},
		From:      &tgbotapi.User{ID: 99999, UserName: "normal_user"},
		Text:      "/bancheck",
		Date:      int(time.Now().Unix()),
	}

	b.cmdBanCheck(msg, "", false)

	// Should not have acquired lock
	if !b.TryStartBanCheck() {
		t.Errorf("expected lock not to be held")
	}
	b.FinishBanCheck()
}

func TestHandleChatMemberUpdate_LogsUserJoin(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(777111)
	chatID := int64(-100999888)

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Channel",
			Type:  "channel",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: userID, UserName: "new_channel_joiner", FirstName: "Channel", LastName: "User"},
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "new_channel_joiner", FirstName: "Channel", LastName: "User"},
		},
	}

	b.handleChatMemberUpdate(cmu)

	joins, err := b.db.GetUserJoins(userID, 10)
	if err != nil {
		t.Fatalf("failed to get user joins: %v", err)
	}
	if len(joins) != 1 {
		t.Fatalf("expected 1 join logged, got %d", len(joins))
	}
	if joins[0].ChatID != chatID || joins[0].ChatTitle != "Test Channel" || joins[0].ChatType != "channel" {
		t.Errorf("unexpected join record: %+v", joins[0])
	}
}

func TestHandleMessage_NewChatMembers_LogsUserJoin(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(777222)
	chatID := int64(-100555444)

	msg := &tgbotapi.Message{
		MessageID: 50,
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Super Community Group",
			Type:  "supergroup",
		},
		From: &tgbotapi.User{ID: userID, UserName: "group_joiner", FirstName: "Group", LastName: "User"},
		NewChatMembers: []tgbotapi.User{
			{ID: userID, UserName: "group_joiner", FirstName: "Group", LastName: "User"},
		},
		Date: int(time.Now().Unix()),
	}

	b.handleMessage(msg)

	joins, err := b.db.GetUserJoins(userID, 10)
	if err != nil {
		t.Fatalf("failed to get user joins: %v", err)
	}
	if len(joins) != 1 {
		t.Fatalf("expected 1 join logged, got %d", len(joins))
	}
	if joins[0].ChatID != chatID || joins[0].ChatTitle != "Super Community Group" || joins[0].ChatType != "supergroup" {
		t.Errorf("unexpected join record: %+v", joins[0])
	}
}

func TestOnChatMemberJoin_ProfileNameKeywordBan_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	// High ID new user with spam keyword in display name (e.g. 0壹天)
	userID := int64(9988776655)
	chatID := int64(-100998877)
	b.cfg.ModerationGroupID = -100112233
	b.cfg.Detector.ProfileNameKeywordBan.FlagOnly = false

	joinMsg := &tgbotapi.Message{
		MessageID: 100,
		Chat: &tgbotapi.Chat{
			ID:    chatID,
			Title: "Test Group",
			Type:  "supergroup",
		},
		From: &tgbotapi.User{ID: userID, UserName: "daily_ad", FirstName: "六o0壹天"},
		NewChatMembers: []tgbotapi.User{
			{ID: userID, UserName: "daily_ad", FirstName: "六o0壹天"},
		},
		Date: int(time.Now().Unix()),
	}

	b.handleMessage(joinMsg)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to get user: %v", err)
	}
	if !u.IsBanned {
		t.Errorf("expected user with profile name '六o0壹天' to be banned on join, got user: %+v", u)
	}
}

func TestRescanLowRepUsers_ProfileNameKeywordBan_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	userID := int64(8811223344)
	b.cfg.ModerationGroupID = -100998877
	b.cfg.Detector.ProfileNameKeywordBan.FlagOnly = false

	_, _, err := b.db.GetOrCreateUser(userID, "some_handle", "NormalFirst", "NormalLast", 5)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:     userID,
		Username:   "some_handle",
		FirstName:  "每日2000吴压",
		LastName:   "",
		Bio:        "Clean bio",
		HasPhoto:   true,
		PhotoCount: 1,
		FetchedAt:  time.Now().Add(-48 * time.Hour),
	})

	opts := RescanOptions{
		MaxReputation: 20,
		Hours:         24,
		Delay:         1 * time.Millisecond,
	}

	res, err := b.RescanLowRepUsers(context.Background(), opts, nil)
	if err != nil {
		t.Fatalf("rescan failed: %v", err)
	}

	if res.TotalCandidates != 1 || res.BannedCount != 1 {
		t.Errorf("expected 1 candidate and 1 ban, got %+v", res)
	}

	u, err := b.db.GetUserByID(userID)
	if err != nil || !u.IsBanned {
		t.Errorf("expected user %d to be banned after rescan matched profile name keyword", userID)
	}
}

func TestFormatUserTriggerAlertSnippet(t *testing.T) {
	u := &db.User{
		UserID:    1234567890,
		Username:  "spammer_bot",
		FirstName: "Alice",
		LastName:  "Smith",
	}
	prof := &db.UserProfile{
		Bio:                  "Check out my shop",
		PersonalChatTitle:    "Vip Channel",
		PersonalChatUsername: "vipchannel",
		BusinessIntro:        "Open 24/7",
	}

	snippet := FormatUserTriggerAlertSnippet("test_rule", u, prof)
	if !strings.Contains(snippet, "[Trigger]: test_rule") {
		t.Errorf("missing trigger ID in snippet: %s", snippet)
	}
	if !strings.Contains(snippet, "[Name]: Alice Smith") {
		t.Errorf("missing name in snippet: %s", snippet)
	}
	if !strings.Contains(snippet, "[Username]: @spammer_bot") {
		t.Errorf("missing username in snippet: %s", snippet)
	}
	if !strings.Contains(snippet, "[Bio]: Check out my shop") {
		t.Errorf("missing bio in snippet: %s", snippet)
	}
	if !strings.Contains(snippet, "[Personal Channel]: Vip Channel (@vipchannel)") {
		t.Errorf("missing channel in snippet: %s", snippet)
	}
	if !strings.Contains(snippet, "[Business Intro]: Open 24/7") {
		t.Errorf("missing intro in snippet: %s", snippet)
	}

	// Verify statistical_profile includes safely encoded JSON profile without backticks
	statUser := &db.User{
		UserID:       9000000002,
		FirstName:    "Test```inject",
		LanguageCode: "en",
		Reputation:   0,
	}
	statProf := &db.UserProfile{
		Bio:        "line1\nline2 ```code```",
		HasPhoto:   true,
		PhotoCount: 1,
	}
	statSnippet := FormatUserTriggerAlertSnippet("statistical_profile", statUser, statProf)
	if strings.Contains(statSnippet, "`") {
		t.Errorf("statistical_profile snippet must not contain raw backticks: %s", statSnippet)
	}
	if !strings.Contains(statSnippet, "[Profile]: {") || !strings.Contains(statSnippet, `"has_photo":true`) {
		t.Errorf("expected safely encoded [Profile] JSON in statistical_profile snippet, got: %s", statSnippet)
	}
}

func TestBot_ValidateRulesAgainstHighRepUsers(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	// Insert high rep users (rep > 40)
	u1, _, err := b.db.GetOrCreateUser(10104269, "angch", "Ang", "ChinHan", 100)
	if err != nil {
		t.Fatalf("failed to create user u1: %v", err)
	}
	_ = b.db.SetReputation(u1.UserID, 100, "Admin setup", 0)
	_ = b.db.SaveMessage(&db.Message{
		ChatID:    -100123,
		MessageID: 1,
		UserID:    u1.UserID,
		Text:      "Hello world, testing bot rules",
		CreatedAt: time.Now(),
	})

	u2, _, err := b.db.GetOrCreateUser(5000000001, "cbzbQFLOuHNkJZ", "每日首发🧧", "", 50)
	if err != nil {
		t.Fatalf("failed to create user u2: %v", err)
	}
	_ = b.db.SetReputation(u2.UserID, 50, "Setup", 0)
	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:    u2.UserID,
		Username:  "cbzbQFLOuHNkJZ",
		FirstName: "每日首发🧧",
		Bio:       "Good member bio",
		FetchedAt: time.Now(),
	})

	violations, err := b.ValidateRulesAgainstHighRepUsers(40)
	if err != nil {
		t.Fatalf("unexpected error validating rules: %v", err)
	}

	if len(violations) > 0 {
		t.Fatalf("expected 0 violations for high-rep users, got %d: %s",
			len(violations), detector.FormatRuleMatchViolations(violations))
	}
}

func TestHandleMessage_ShieldyChallengeMessage_Remembered(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	chatID := int64(-10012345)
	targetUserID := int64(6000000001)
	targetUsername := "newbie_joiner"

	_, _, _ = b.db.GetOrCreateUser(targetUserID, targetUsername, "Newbie", "Joiner", 0)

	// Simulate Shieldy bot sending captcha challenge message with text mention
	msg := &tgbotapi.Message{
		MessageID: 555,
		Date:      int(time.Now().Unix()),
		Chat:      &tgbotapi.Chat{ID: chatID, Type: "supergroup", Title: "Test Group"},
		From:      &tgbotapi.User{ID: 111222, UserName: "shieldy_bot", IsBot: true},
		Text:      fmt.Sprintf("Hello, @%s! Please, press the button below within the time amount specified, otherwise you will be kicked.", targetUsername),
		Entities: []tgbotapi.MessageEntity{
			{
				Type:   "mention",
				Offset: 7,
				Length: len(targetUsername) + 1,
			},
		},
	}

	b.handleMessage(msg)

	// Verify Shieldy message was remembered in SQLite
	msgs, err := b.db.GetShieldyMessagesForUser(chatID, targetUserID, targetUsername)
	if err != nil {
		t.Fatalf("failed to retrieve Shieldy messages: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected 1 remembered Shieldy message, got %d", len(msgs))
	}
	if msgs[0].MessageID != 555 || msgs[0].TargetUserID != targetUserID {
		t.Errorf("unexpected remembered Shieldy message: %+v", msgs[0])
	}
}

func TestHandleMessage_ShieldyChallengeMessage_DeletedIfUserAlreadyBanned(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	chatID := int64(-10012345)
	targetUserID := int64(6000000002)
	targetUsername := "banned_spammer"

	_, _, _ = b.db.GetOrCreateUser(targetUserID, targetUsername, "Banned", "Spammer", 0)
	_ = b.db.SetUserBanned(targetUserID, true)

	// Shieldy message arrives AFTER user was already banned
	msg := &tgbotapi.Message{
		MessageID: 556,
		Date:      int(time.Now().Unix()),
		Chat:      &tgbotapi.Chat{ID: chatID, Type: "supergroup", Title: "Test Group"},
		From:      &tgbotapi.User{ID: 111222, UserName: "shieldy_bot", IsBot: true},
		Text:      fmt.Sprintf("Hello, @%s! Please, press the button below within the time amount specified, otherwise you will be kicked.", targetUsername),
		Entities: []tgbotapi.MessageEntity{
			{
				Type:   "mention",
				Offset: 7,
				Length: len(targetUsername) + 1,
			},
		},
	}

	b.handleMessage(msg)

	// Since user is already banned, message should be immediately deleted and NOT kept in DB
	msgs, _ := b.db.GetShieldyMessagesForUser(chatID, targetUserID, targetUsername)
	if len(msgs) != 0 {
		t.Errorf("expected 0 Shieldy messages for already banned user, got %d", len(msgs))
	}
}

func TestDeleteShieldyMessage_OnProfileKickBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	chatID := int64(-10012345)
	targetUserID := int64(6000000003)
	targetUsername := "bio_spammer"

	user, _, _ := b.db.GetOrCreateUser(targetUserID, targetUsername, "Bio", "Spammer", 0)

	// Remember Shieldy message
	shieldyText := fmt.Sprintf("Hello, @%s! Please, press the button below within the time amount specified, otherwise you will be kicked.", targetUsername)
	_ = b.db.SaveShieldyMessage(chatID, 557, targetUserID, targetUsername, shieldyText, time.Now())

	// Execute ActionBanUser with profile reason
	actions := []detector.Action{
		{
			Type:   detector.ActionBanUser,
			Reason: "Detection trigger (new_user_spam_bio): matched spam bio keyword",
		},
	}

	alertMsg := &db.Message{
		ChatID:    chatID,
		MessageID: 0,
		UserID:    targetUserID,
		Text:      "[Trigger]: new_user_spam_bio",
		CreatedAt: time.Now(),
	}

	b.ExecuteActions(chatID, user, alertMsg, actions)

	// Verify Shieldy message was deleted from DB
	msgs, _ := b.db.GetShieldyMessagesForUser(chatID, targetUserID, targetUsername)
	if len(msgs) != 0 {
		t.Errorf("expected Shieldy message to be deleted after profile kick/ban, got %d", len(msgs))
	}
}

func TestHandleUserJoined_SecondaryGroup_UserNotInPrimaryGroup_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	primaryChatID := int64(-1001072966891)
	secondaryChatID := int64(-1001783678483)
	userID := int64(888999111)

	b.cfg.ModerationGroupID = -100998877

	// Setup primary group and secondary group in DB
	_ = b.db.SaveGroupWithPrimary(primaryChatID, "Golang Malaysia Main", "supergroup", true)
	_ = b.db.SaveGroupWithPrimary(secondaryChatID, "Golang Malaysia Overflow", "supergroup", false)

	// Mock GetChatMember: user is NOT in primary group (status "left")
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		if config.ChatID == primaryChatID && config.UserID == userID {
			return tgbotapi.ChatMember{
				Status: "left",
				User:   &tgbotapi.User{ID: userID, UserName: "intruder_user"},
			}, nil
		}
		return tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "intruder_user"},
		}, nil
	})

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    secondaryChatID,
			Title: "Golang Malaysia Overflow",
			Type:  "supergroup",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: userID, UserName: "intruder_user", FirstName: "Intruder", LastName: "User"},
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "intruder_user", FirstName: "Intruder", LastName: "User"},
		},
	}

	b.handleChatMemberUpdate(cmu)

	// User should be banned in DB and penalized
	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if !u.IsBanned {
		t.Errorf("expected user %d to be banned after joining secondary group without primary group membership", userID)
	}
	if u.Reputation >= 0 {
		t.Errorf("expected user %d reputation to be penalized (< 0), got %d", userID, u.Reputation)
	}
}

func TestHandleUserJoined_SecondaryGroup_UserInPrimaryGroup_Allowed(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	primaryChatID := int64(-1001072966891)
	secondaryChatID := int64(-1001783678483)
	userID := int64(888999222)

	b.cfg.ModerationGroupID = -100998877

	// Setup primary group and secondary group in DB
	_ = b.db.SaveGroupWithPrimary(primaryChatID, "Golang Malaysia Main", "supergroup", true)
	_ = b.db.SaveGroupWithPrimary(secondaryChatID, "Golang Malaysia Overflow", "supergroup", false)

	// Mock GetChatMember: user IS in primary group (status "member")
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		if config.ChatID == primaryChatID && config.UserID == userID {
			return tgbotapi.ChatMember{
				Status: "member",
				User:   &tgbotapi.User{ID: userID, UserName: "legit_user"},
			}, nil
		}
		return tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "legit_user"},
		}, nil
	})

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    secondaryChatID,
			Title: "Golang Malaysia Overflow",
			Type:  "supergroup",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: userID, UserName: "legit_user", FirstName: "Legit", LastName: "User"},
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "legit_user", FirstName: "Legit", LastName: "User"},
		},
	}

	b.handleChatMemberUpdate(cmu)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if u.IsBanned {
		t.Errorf("expected legit user %d (member of primary group) NOT to be banned in secondary group", userID)
	}
}

func TestHandleUserJoined_PrimaryGroup_Allowed(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	primaryChatID := int64(-1001072966891)
	secondaryChatID := int64(-1001783678483)
	userID := int64(888999333)

	b.cfg.ModerationGroupID = -100998877

	// Setup primary group and secondary group in DB
	_ = b.db.SaveGroupWithPrimary(primaryChatID, "Golang Malaysia Main", "supergroup", true)
	_ = b.db.SaveGroupWithPrimary(secondaryChatID, "Golang Malaysia Overflow", "supergroup", false)

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    primaryChatID,
			Title: "Golang Malaysia Main",
			Type:  "supergroup",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: userID, UserName: "new_primary_joiner", FirstName: "New", LastName: "Member"},
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: userID, UserName: "new_primary_joiner", FirstName: "New", LastName: "Member"},
		},
	}

	b.handleChatMemberUpdate(cmu)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if u.IsBanned {
		t.Errorf("expected new user %d joining primary group NOT to be banned", userID)
	}
}

func TestHandleUserJoined_SecondaryGroup_AdminExempt(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	primaryChatID := int64(-1001072966891)
	secondaryChatID := int64(-1001783678483)
	adminUserID := int64(888999444)

	b.cfg.ModerationGroupID = -100998877

	_ = b.db.SaveGroupWithPrimary(primaryChatID, "Golang Malaysia Main", "supergroup", true)
	_ = b.db.SaveGroupWithPrimary(secondaryChatID, "Golang Malaysia Overflow", "supergroup", false)

	// Admin user with reputation 100
	_, _, _ = b.db.GetOrCreateUser(adminUserID, "admin_user", "Admin", "User", 100)
	_ = b.db.SetUserAdmin(adminUserID, true)

	cmu := &tgbotapi.ChatMemberUpdated{
		Chat: tgbotapi.Chat{
			ID:    secondaryChatID,
			Title: "Golang Malaysia Overflow",
			Type:  "supergroup",
		},
		OldChatMember: tgbotapi.ChatMember{
			Status: "left",
			User:   &tgbotapi.User{ID: adminUserID, UserName: "admin_user", FirstName: "Admin", LastName: "User"},
		},
		NewChatMember: tgbotapi.ChatMember{
			Status: "member",
			User:   &tgbotapi.User{ID: adminUserID, UserName: "admin_user", FirstName: "Admin", LastName: "User"},
		},
	}

	b.handleChatMemberUpdate(cmu)

	u, err := b.db.GetUserByID(adminUserID)
	if err != nil {
		t.Fatalf("failed to query admin user: %v", err)
	}
	if u.IsBanned {
		t.Errorf("expected admin user NOT to be banned")
	}
}

func TestCmdSetPrimaryGroup_And_CmdSetSecondaryGroup(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	adminUser := &db.User{UserID: 10104269, Username: "superadmin", IsAdmin: true}
	b.cfg.SuperAdminID = 10104269

	chat1 := int64(-1001072966891)
	chat2 := int64(-1001783678483)

	_ = b.db.SaveGroup(chat1, "Golang Malaysia", "supergroup")
	_ = b.db.SaveGroup(chat2, "Golang Overflow", "supergroup")

	// 1. /setprimarygroup in chat1
	msg1 := &tgbotapi.Message{
		MessageID: 1,
		Chat:      &tgbotapi.Chat{ID: chat1, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: adminUser.UserID, UserName: adminUser.Username},
		Text:      "/setprimarygroup",
	}
	b.handleCommand(msg1, adminUser)

	isPrim1, _ := b.db.IsPrimaryGroup(chat1)
	if !isPrim1 {
		t.Errorf("expected chat1 to be primary group after /setprimarygroup")
	}

	// 2. /setsecondarygroup in chat2
	msg2 := &tgbotapi.Message{
		MessageID: 2,
		Chat:      &tgbotapi.Chat{ID: chat2, Title: "Golang Overflow", Type: "supergroup"},
		From:      &tgbotapi.User{ID: adminUser.UserID, UserName: adminUser.Username},
		Text:      "/setsecondarygroup",
	}
	b.handleCommand(msg2, adminUser)

	isPrim2, _ := b.db.IsPrimaryGroup(chat2)
	if isPrim2 {
		t.Errorf("expected chat2 to be secondary group after /setsecondarygroup")
	}

	// 3. /setprimarygroup with explicit argument ID
	msg3 := &tgbotapi.Message{
		MessageID: 3,
		Chat:      &tgbotapi.Chat{ID: -5576645586, Title: "Mod Group", Type: "group"},
		From:      &tgbotapi.User{ID: adminUser.UserID, UserName: adminUser.Username},
		Text:      fmt.Sprintf("/setprimarygroup %d", chat2),
	}
	b.handleCommand(msg3, adminUser)

	isPrim2After, _ := b.db.IsPrimaryGroup(chat2)
	if !isPrim2After {
		t.Errorf("expected chat2 to become primary group after /setprimarygroup <id>")
	}

	// 4. /listgroups command
	msgList := &tgbotapi.Message{
		MessageID: 4,
		Chat:      &tgbotapi.Chat{ID: -5576645586, Title: "Mod Group", Type: "group"},
		From:      &tgbotapi.User{ID: adminUser.UserID, UserName: adminUser.Username},
		Text:      "/listgroups",
	}
	b.handleCommand(msgList, adminUser)
}

func TestRescanLowRepUsers_SecondaryGroup_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	primaryChatID := int64(-1001072966891)
	secondaryChatID := int64(-1001783678483)
	userID := int64(888999555)

	b.cfg.ModerationGroupID = -100998877

	_ = b.db.SaveGroupWithPrimary(primaryChatID, "Golang Malaysia Main", "supergroup", true)
	_ = b.db.SaveGroupWithPrimary(secondaryChatID, "Golang Malaysia Overflow", "supergroup", false)

	// User joined secondary group in the past
	_, _, _ = b.db.GetOrCreateUser(userID, "past_joiner", "Past", "Joiner", 0)
	_ = b.db.LogUserJoin(userID, secondaryChatID, "Golang Malaysia Overflow", "supergroup")

	// Pre-seed profile fetched 30h ago so rescan picks them up
	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:    userID,
		Username:  "past_joiner",
		FetchedAt: time.Now().Add(-30 * time.Hour),
	})

	// Mock GetChatMember: user is NOT in primary group
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		if config.ChatID == primaryChatID {
			return tgbotapi.ChatMember{Status: "left"}, nil
		}
		return tgbotapi.ChatMember{Status: "member"}, nil
	})

	opts := RescanOptions{
		MaxReputation: 20,
		Hours:         24,
		Delay:         1 * time.Millisecond,
	}

	res, err := b.RescanLowRepUsers(context.Background(), opts, nil)
	if err != nil {
		t.Fatalf("rescan failed: %v", err)
	}

	if res.BannedCount != 1 {
		t.Errorf("expected 1 user banned via rescan secondary group rule, got %d", res.BannedCount)
	}

	u, err := b.db.GetUserByID(userID)
	if err != nil || !u.IsBanned {
		t.Errorf("expected user %d to be banned after rescan evaluated secondary group join history", userID)
	}
}

func TestHandleMessage_SecondaryGroup_UserNotInPrimaryGroup_TriggersBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	primaryChatID := int64(-1001072966891)
	secondaryChatID := int64(-1001783678483)
	userID := int64(888999666)

	b.cfg.ModerationGroupID = -100998877

	_ = b.db.SaveGroupWithPrimary(primaryChatID, "Golang Malaysia Main", "supergroup", true)
	_ = b.db.SaveGroupWithPrimary(secondaryChatID, "Golang Malaysia Overflow", "supergroup", false)

	// Mock GetChatMember: user is NOT in primary group
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		if config.ChatID == primaryChatID {
			return tgbotapi.ChatMember{Status: "left"}, nil
		}
		return tgbotapi.ChatMember{Status: "member"}, nil
	})

	msg := &tgbotapi.Message{
		MessageID: 201,
		Chat: &tgbotapi.Chat{
			ID:    secondaryChatID,
			Title: "Golang Malaysia Overflow",
			Type:  "supergroup",
		},
		From: &tgbotapi.User{
			ID:        userID,
			UserName:  "msg_spammer",
			FirstName: "Msg",
			LastName:  "Spammer",
		},
		Text: "Hello in secondary group",
	}

	b.handleMessage(msg)

	u, err := b.db.GetUserByID(userID)
	if err != nil {
		t.Fatalf("failed to query user %d: %v", userID, err)
	}
	if !u.IsBanned {
		t.Errorf("expected user %d to be banned after posting in secondary group without primary group membership", userID)
	}
}

func TestCallback_AddKnownBadUser(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877
	b.cfg.SuperAdminID = 10104269

	userID := int64(99887766)
	_, _, _ = b.db.GetOrCreateUser(userID, "badactor", "Spam", "Bot", 0)
	_ = b.db.SaveUserProfile(&db.UserProfile{
		UserID:    userID,
		Username:  "badactor",
		FirstName: "Spam",
		LastName:  "Bot",
		Bio:       "Free crypto tokens t.me/spam",
		FetchedAt: time.Now(),
	})
	_ = b.db.SaveMessage(&db.Message{
		ChatID:    -1001,
		MessageID: 10,
		UserID:    userID,
		Text:      "Join crypto spam now",
		CreatedAt: time.Now(),
	})

	cb := &tgbotapi.CallbackQuery{
		ID:   "cb123",
		Data: fmt.Sprintf("mod:add_bad:%d", userID),
		From: &tgbotapi.User{
			ID:       10104269,
			UserName: "angch",
		},
		Message: &tgbotapi.Message{
			MessageID: 55,
			Chat: &tgbotapi.Chat{
				ID: -100998877,
			},
			Text: "🚫 TRIGGER BAN EXECUTED",
		},
	}

	b.handleCallbackQuery(cb)

	// Verify user is saved to known_bad_data
	kb, err := b.db.GetKnownBadUserByUserID(userID)
	if err != nil || kb == nil {
		t.Fatalf("expected user %d to be in known_bad_data, err: %v", userID, err)
	}
	if kb.Username != "badactor" || kb.Bio != "Free crypto tokens t.me/spam" {
		t.Errorf("unexpected known bad user data: %+v", kb)
	}
	if kb.Source != "telegram_button" {
		t.Errorf("expected source to be 'telegram_button', got %q", kb.Source)
	}
	if len(kb.SampleMessages) != 1 || kb.SampleMessages[0] != "Join crypto spam now" {
		t.Errorf("expected sample messages to be populated, got %+v", kb.SampleMessages)
	}
}

func TestAutomatedKickban_DoesNotAutoAddToKnownData(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	b.cfg.ModerationGroupID = -100998877

	initialBadCount, _ := b.db.GetKnownBadCount()
	initialGoodCount, _ := b.db.GetKnownGoodCount()

	user, _, err := b.db.GetOrCreateUser(776655, "autospam", "Auto", "Spam", 0)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	msg := &db.Message{
		ChatID:    -1001,
		MessageID: 99,
		UserID:    user.UserID,
		Text:      "Spam message for automated trigger",
		CreatedAt: time.Now(),
	}

	// Trigger automated ban alert
	_ = b.SendTriggerBanAlert(-1001, user, msg, "Automated test trigger")

	badCountAfter, _ := b.db.GetKnownBadCount()
	goodCountAfter, _ := b.db.GetKnownGoodCount()

	if badCountAfter != initialBadCount {
		t.Errorf("expected known bad count to remain %d, got %d (automated match should NOT auto-add to known bad)", initialBadCount, badCountAfter)
	}
	if goodCountAfter != initialGoodCount {
		t.Errorf("expected known good count to remain %d, got %d", initialGoodCount, goodCountAfter)
	}
}

func TestBot_ValidateRulesAgainstKnownData(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	// Seed known good and known bad
	_ = b.db.SaveKnownGoodUser(&db.KnownGoodUser{
		UserID:     10101,
		Username:   "good_member",
		FirstName:  "Good",
		Reputation: 100,
		Bio:        "Gopher",
		Source:     "auto_reputation",
	})
	_ = b.db.SaveKnownBadUser(&db.KnownBadUser{
		UserID:    90909,
		Username:  "bad_actor",
		FirstName: "每日首发🧧",
		Pattern:   "每日首发🧧",
		BanReason: "Red packet name spam",
		Source:    "telegram_button",
	})

	report, err := b.ValidateRulesAgainstKnownData()
	if err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	if !report.Passed {
		t.Errorf("expected report to pass, got violations: %s", report.Summary)
	}
	if report.KnownGoodTotal != 1 || report.KnownBadTotal != 1 {
		t.Errorf("expected 1 known good and 1 known bad, got %d and %d", report.KnownGoodTotal, report.KnownBadTotal)
	}
}

func TestIsNonFatalBanError(t *testing.T) {
	nonFatalErrors := []string{
		"Bad Request: USER_NOT_PARTICIPANT",
		"Bad Request: USERNOTPARTICIPANT",
		"Bad Request: user not participant",
		"telegram ban error: Bad Request: can't ban members in private chats",
		"cannot ban members in private chats",
		"Bad Request: PARTICIPANT_ID_INVALID",
		"Bad Request: user not found",
	}

	for _, msg := range nonFatalErrors {
		if !isNonFatalBanError(fmt.Errorf("%s", msg)) {
			t.Errorf("expected '%s' to be identified as non-fatal, got false", msg)
		}
	}

	fatalErrors := []string{
		"Bad Request: not enough rights to restrict/ban chat member",
		"Bad Request: CHAT_ADMIN_REQUIRED",
		"Unauthorized",
		"network timeout",
	}

	for _, msg := range fatalErrors {
		if isNonFatalBanError(fmt.Errorf("%s", msg)) {
			t.Errorf("expected '%s' to be identified as fatal, got true", msg)
		}
	}

	if isNonFatalBanError(nil) {
		t.Errorf("expected nil to return false")
	}
}

func TestBanUserInGroup_SkipsPrivateChat(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	// Positive chat ID represents private 1-on-1 chat in Telegram
	err := b.BanUserInGroup(79896072, 12345)
	if err != nil {
		t.Errorf("expected BanUserInGroup on private chat to return nil, got %v", err)
	}

	err = b.MuteUserInGroup(79896072, 12345, time.Hour)
	if err != nil {
		t.Errorf("expected MuteUserInGroup on private chat to return nil, got %v", err)
	}

	err = b.UnbanUserInGroup(79896072, 12345)
	if err != nil {
		t.Errorf("expected UnbanUserInGroup on private chat to return nil, got %v", err)
	}
}

func TestBanUserAcrossAllGroups_IgnoresPrivateChats(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	targetUserID := int64(8587706050)
	_, _, _ = b.db.GetOrCreateUser(targetUserID, "spammer", "Spam", "User", 0)

	// Save a private chat as monitored by mistake (e.g. chatID > 0)
	_ = b.db.SaveGroup(79896072, "Private DM", "private")
	_ = b.db.SetGroupMonitored(79896072, true)

	// When banning across all groups with currentChatID being private chat ID (79896072)
	// It should skip private chats and successfully mark user as banned in DB without errors.
	err := b.BanUserAcrossAllGroups(targetUserID, 79896072)
	if err != nil {
		t.Errorf("expected BanUserAcrossAllGroups to succeed and skip private chats, got error: %v", err)
	}

	u, err := b.db.GetUserByID(targetUserID)
	if err != nil {
		t.Fatalf("failed to query user: %v", err)
	}
	if !u.IsBanned {
		t.Errorf("expected user to be marked as banned in DB")
	}

	// Unban across groups should also skip private chats
	err = b.UnbanUserAcrossAllGroups(targetUserID, 79896072)
	if err != nil {
		t.Errorf("expected UnbanUserAcrossAllGroups to succeed, got error: %v", err)
	}

	u, err = b.db.GetUserByID(targetUserID)
	if err != nil {
		t.Fatalf("failed to query user: %v", err)
	}
	if u.IsBanned {
		t.Errorf("expected user to be unbanned in DB")
	}
}

func TestContainsLinks_AggressiveWebLinkDetection(t *testing.T) {
	testCases := []struct {
		name     string
		msg      *tgbotapi.Message
		expected bool
	}{
		{"nil message", nil, false},
		{"plain text without link", &tgbotapi.Message{Text: "Hello everyone, nice to meet you!"}, false},
		{"text with decimal numbers", &tgbotapi.Message{Text: "The score was 3.14 and 1.27.2 is Go version."}, false},
		{"text with period at sentence end", &tgbotapi.Message{Text: "Good morning. I am ready."}, false},
		{"standard http link", &tgbotapi.Message{Text: "Visit http://example.com for info"}, true},
		{"standard https link", &tgbotapi.Message{Text: "Secure link at https://secure.org/path?q=1"}, true},
		{"mixed case HTTPS", &tgbotapi.Message{Text: "HTTPS://SPAM.COM/AIRDROP"}, true},
		{"ftp scheme", &tgbotapi.Message{Text: "ftp://files.example.com/download"}, true},
		{"tg scheme", &tgbotapi.Message{Text: "tg://join?invite=12345"}, true},
		{"t.me short link", &tgbotapi.Message{Text: "Join my channel t.me/freecrypto"}, true},
		{"telegram.me link", &tgbotapi.Message{Text: "Join at telegram.me/coolgroup"}, true},
		{"telegram.dog link", &tgbotapi.Message{Text: "Join at telegram.dog/spamchannel"}, true},
		{"www prefix without scheme", &tgbotapi.Message{Text: "Check out www.google.com right now"}, true},
		{"raw domain with .xyz", &tgbotapi.Message{Text: "Claim airdrop at free-airdrop.xyz immediately"}, true},
		{"raw domain with .vip", &tgbotapi.Message{Text: "VIP access at vip-casino.vip/login"}, true},
		{"raw domain with .top", &tgbotapi.Message{Text: "Big bonus at cryptobonus.top"}, true},
		{"raw domain with .site", &tgbotapi.Message{Text: "Check this out at myscam.site/index"}, true},
		{"raw domain with .online", &tgbotapi.Message{Text: "Visit shop.online today"}, true},
		{"raw domain with .me and path", &tgbotapi.Message{Text: "Profile at linktr.me/user123"}, true},
		{"caption with link", &tgbotapi.Message{Caption: "Photo caption with https://t.me/invite"}, true},
		{"caption with .xyz domain", &tgbotapi.Message{Caption: "Photo caption with bonus.xyz"}, true},
		{"message entity url", &tgbotapi.Message{
			Text: "Check this link",
			Entities: []tgbotapi.MessageEntity{
				{Type: "url", Offset: 11, Length: 4},
			},
		}, true},
		{"message entity text_link", &tgbotapi.Message{
			Text: "Click here to win",
			Entities: []tgbotapi.MessageEntity{
				{Type: "text_link", Offset: 0, Length: 10, URL: "https://phishing.site"},
			},
		}, true},
		{"caption entity url", &tgbotapi.Message{
			Caption: "Look here",
			CaptionEntities: []tgbotapi.MessageEntity{
				{Type: "url", Offset: 0, Length: 9},
			},
		}, true},
		{"inline keyboard button with url", &tgbotapi.Message{
			Text: "A message with button",
			ReplyMarkup: &tgbotapi.InlineKeyboardMarkup{
				InlineKeyboard: [][]tgbotapi.InlineKeyboardButton{
					{
						{Text: "Claim", URL: func() *string { s := "https://scam.org"; return &s }()},
					},
				},
			},
		}, true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			actual := containsLinks(tc.msg)
			if actual != tc.expected {
				t.Errorf("expected containsLinks to be %t, got %t", tc.expected, actual)
			}
		})
	}
}

func TestCheckAutoFlagRules_AggressiveLinkRemoval(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	chatID := int64(-1001234567890)
	modGroupID := int64(-1009988776655)
	untrustedUserID := int64(777666555)

	b.cfg.ModerationGroupID = modGroupID
	b.cfg.AutoFlag.Enabled = true
	b.cfg.AutoFlag.FlagOnLinks = true
	b.cfg.AutoFlag.DeleteOnLinks = true
	b.cfg.AutoFlag.LowRepThreshold = 50
	b.cfg.AutoFlag.NewUserMinPosts = 3

	// User has 0 reputation and 0 posts (untrusted new user)
	user, _, err := b.db.GetOrCreateUser(untrustedUserID, "spammer_link", "Spam", "Link", 0)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	deletedMessageID := 0
	deletedChatID := int64(0)
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if del, ok := c.(tgbotapi.DeleteMessageConfig); ok {
			deletedChatID = del.ChatID
			deletedMessageID = del.MessageID
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})

	var sentModAlert tgbotapi.MessageConfig
	b.SetMockSendFunc(func(c tgbotapi.Chattable) (tgbotapi.Message, error) {
		if msgConfig, ok := c.(tgbotapi.MessageConfig); ok {
			sentModAlert = msgConfig
		}
		return tgbotapi.Message{MessageID: 999111}, nil
	})

	testMsg := &tgbotapi.Message{
		MessageID: 1042,
		Chat:      &tgbotapi.Chat{ID: chatID, Title: "Golang Group", Type: "supergroup"},
		From:      &tgbotapi.User{ID: untrustedUserID, UserName: "spammer_link"},
		Text:      "Claim free rewards at https://airdrop-token.xyz/claim now!",
	}
	dbMsg := &db.Message{
		ChatID:    chatID,
		MessageID: testMsg.MessageID,
		UserID:    untrustedUserID,
		Text:      testMsg.Text,
		HasLinks:  true,
		CreatedAt: time.Now(),
	}

	flagged := b.checkAutoFlagRules(testMsg, dbMsg, user, "Golang Group")
	if !flagged {
		t.Fatalf("expected checkAutoFlagRules to return true (flagged)")
	}

	// 1. Message MUST be deleted from group
	if deletedChatID != chatID || deletedMessageID != testMsg.MessageID {
		t.Errorf("expected DeleteGroupMessage to delete message %d in chat %d, got chat %d msg %d",
			testMsg.MessageID, chatID, deletedChatID, deletedMessageID)
	}

	// 2. Mod alert MUST be sent to moderation group
	if sentModAlert.ChatID != modGroupID {
		t.Errorf("expected mod alert sent to mod group %d, got %d", modGroupID, sentModAlert.ChatID)
	}

	// 3. Mod alert text MUST indicate auto-removal
	if !strings.Contains(sentModAlert.Text, "AUTO-REMOVED") {
		t.Errorf("expected mod alert text to mention AUTO-REMOVED, got:\n%s", sentModAlert.Text)
	}

	// 4. DB flagged post MUST be recorded with [Auto-Removed] in reason
	flags, err := b.db.GetUserFlaggedPosts(untrustedUserID, 10)
	if err != nil || len(flags) == 0 {
		t.Fatalf("expected flagged post in DB, err=%v, count=%d", err, len(flags))
	}
	flag := flags[0]
	if !strings.Contains(flag.Reason, "[Auto-Removed]") {
		t.Errorf("expected flagged post reason to include '[Auto-Removed]', got %q", flag.Reason)
	}
}

func TestCheckAutoFlagRules_TrustedUserLinkNotDeleted(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	chatID := int64(-1001234567890)
	modGroupID := int64(-1009988776655)
	trustedUserID := int64(111222333)

	b.cfg.ModerationGroupID = modGroupID
	b.cfg.AutoFlag.Enabled = true
	b.cfg.AutoFlag.FlagOnLinks = true
	b.cfg.AutoFlag.DeleteOnLinks = true
	b.cfg.AutoFlag.LowRepThreshold = 50

	// User has 50 reputation (established/trusted member)
	user, _, err := b.db.GetOrCreateUser(trustedUserID, "trusted_dev", "Trusted", "Dev", 50)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	user.Reputation = 50

	deletedCalled := false
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if _, ok := c.(tgbotapi.DeleteMessageConfig); ok {
			deletedCalled = true
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})

	testMsg := &tgbotapi.Message{
		MessageID: 2001,
		Chat:      &tgbotapi.Chat{ID: chatID, Title: "Golang Group", Type: "supergroup"},
		From:      &tgbotapi.User{ID: trustedUserID, UserName: "trusted_dev"},
		Text:      "Check out the release notes at https://go.dev/doc/go1.27",
	}
	dbMsg := &db.Message{
		ChatID:    chatID,
		MessageID: testMsg.MessageID,
		UserID:    trustedUserID,
		Text:      testMsg.Text,
		HasLinks:  true,
		CreatedAt: time.Now(),
	}

	flagged := b.checkAutoFlagRules(testMsg, dbMsg, user, "Golang Group")
	if flagged {
		t.Errorf("expected trusted user with rep=50 posting legitimate link NOT to be flagged")
	}
	if deletedCalled {
		t.Errorf("expected trusted user message NOT to be deleted")
	}
}

func TestCheckAutoFlagRules_DeleteOnLinksDisabled(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	chatID := int64(-1001234567890)
	modGroupID := int64(-1009988776655)
	untrustedUserID := int64(444555666)

	b.cfg.ModerationGroupID = modGroupID
	b.cfg.AutoFlag.Enabled = true
	b.cfg.AutoFlag.FlagOnLinks = true
	b.cfg.AutoFlag.DeleteOnLinks = false // Disabling auto deletion
	b.cfg.AutoFlag.LowRepThreshold = 50

	user, _, err := b.db.GetOrCreateUser(untrustedUserID, "lowrep_user", "Low", "Rep", 10)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	user.Reputation = 10

	deletedCalled := false
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if _, ok := c.(tgbotapi.DeleteMessageConfig); ok {
			deletedCalled = true
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})

	testMsg := &tgbotapi.Message{
		MessageID: 3001,
		Chat:      &tgbotapi.Chat{ID: chatID, Title: "Golang Group", Type: "supergroup"},
		From:      &tgbotapi.User{ID: untrustedUserID, UserName: "lowrep_user"},
		Text:      "See this link: https://somewhere.com",
	}
	dbMsg := &db.Message{
		ChatID:    chatID,
		MessageID: testMsg.MessageID,
		UserID:    untrustedUserID,
		Text:      testMsg.Text,
		HasLinks:  true,
		CreatedAt: time.Now(),
	}

	flagged := b.checkAutoFlagRules(testMsg, dbMsg, user, "Golang Group")
	if !flagged {
		t.Fatalf("expected message to be flagged")
	}
	if deletedCalled {
		t.Errorf("expected message NOT to be deleted when DeleteOnLinks is false")
	}
}

func TestMessage66607_CustomThumbsUpSticker_AutoKickbanned(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	groupChatID := int64(-1001072966891)
	modGroupID := int64(-5576645586)
	spammerUserID := int64(8927451894)
	targetMessageID := 66607

	// Enable detector and custom sticker rule
	b.cfg.ModerationGroupID = modGroupID
	b.cfg.Detector.Enabled = true
	b.cfg.Detector.CustomSticker.Enabled = true
	b.cfg.Detector.CustomSticker.MaxReputation = 5
	b.cfg.Detector.CustomSticker.RepPenalty = 50
	b.detector = BuildDetector(b.cfg, b.db)

	_ = b.db.SaveGroup(groupChatID, "Golang Malaysia", "supergroup")

	// User initially created with rep 0 (matching message 66607)
	user, _, err := b.db.GetOrCreateUser(spammerUserID, "", "Matthew", "Schultz", 0)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	user.Reputation = 0

	var deletedMessageIDs []int
	var bannedUserIDs []int64
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		switch v := c.(type) {
		case tgbotapi.DeleteMessageConfig:
			deletedMessageIDs = append(deletedMessageIDs, v.MessageID)
		case tgbotapi.BanChatMemberConfig:
			bannedUserIDs = append(bannedUserIDs, v.UserID)
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})

	var sentMessages []tgbotapi.MessageConfig
	b.SetMockSendFunc(func(c tgbotapi.Chattable) (tgbotapi.Message, error) {
		if mc, ok := c.(tgbotapi.MessageConfig); ok {
			sentMessages = append(sentMessages, mc)
		}
		return tgbotapi.Message{MessageID: 1075}, nil
	})

	// Message 66607: Custom thumbs up sticker from low reputation user
	msg := &tgbotapi.Message{
		MessageID: targetMessageID,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: spammerUserID, FirstName: "Matthew", LastName: "Schultz"},
		Sticker: &tgbotapi.Sticker{
			FileID:   "sticker_custom_thumbs_up",
			Emoji:    "👍",
			SetName:  "custom_pack_spam",
			Width:    512,
			Height:   512,
			FileSize: 10240,
		},
	}

	b.handleMessage(msg)

	// 1. Offending sticker message MUST be deleted
	deletedFound := false
	for _, id := range deletedMessageIDs {
		if id == targetMessageID {
			deletedFound = true
			break
		}
	}
	if !deletedFound {
		t.Errorf("expected message %d to be deleted, got deleted list: %v", targetMessageID, deletedMessageIDs)
	}

	// 2. Spammer MUST be kickbanned across groups
	bannedFound := false
	for _, uid := range bannedUserIDs {
		if uid == spammerUserID {
			bannedFound = true
			break
		}
	}
	if !bannedFound {
		t.Errorf("expected user %d to be banned, got banned list: %v", spammerUserID, bannedUserIDs)
	}

	// 3. User in DB MUST be marked banned with reputation deducted
	updatedUser, err := b.db.GetUserByID(spammerUserID)
	if err != nil || updatedUser == nil {
		t.Fatalf("failed to fetch updated user: %v", err)
	}
	if !updatedUser.IsBanned {
		t.Errorf("expected user IsBanned to be true")
	}
	if updatedUser.Reputation > -50 {
		t.Errorf("expected reputation <= -50, got %d", updatedUser.Reputation)
	}

	// 4. Trigger ban alert MUST be sent to moderation channel and MUST show sticker details
	modAlertFound := false
	for _, sm := range sentMessages {
		if sm.ChatID == modGroupID && strings.Contains(sm.Text, "TRIGGER BAN EXECUTED") && (strings.Contains(sm.Text, "custom_sticker") || strings.Contains(sm.Text, "custom\\_sticker")) {
			modAlertFound = true
			if !strings.Contains(sm.Text, "custom_pack_spam") {
				t.Errorf("expected sticker pack name 'custom_pack_spam' in alert text, got:\n%s", sm.Text)
			}
			if !strings.Contains(sm.Text, "512x512") {
				t.Errorf("expected sticker dimensions '512x512' in alert text, got:\n%s", sm.Text)
			}
			if !strings.Contains(sm.Text, "sticker_custom_thumbs_up") {
				t.Errorf("expected sticker file ID 'sticker_custom_thumbs_up' in alert text, got:\n%s", sm.Text)
			}
			break
		}
	}
	if !modAlertFound {
		t.Errorf("expected trigger ban alert in mod group %d, sent messages: %+v", modGroupID, sentMessages)
	}
}

func TestSendModAlert_ShowsStickerDetails(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	modGroupID := int64(-100998877)
	b.cfg.ModerationGroupID = modGroupID

	user, _, err := b.db.GetOrCreateUser(888111, "poster", "Sticker", "Poster", 10)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	flag, err := b.db.CreateFlaggedPost(-100123, 501, user.UserID, "Low reputation user activity")
	if err != nil {
		t.Fatalf("failed to create flagged post: %v", err)
	}

	dbMsg := &db.Message{
		ChatID:    -100123,
		MessageID: 501,
		UserID:    user.UserID,
		Text:      "[Sticker 🚀]",
		HasMedia:  true,
		CreatedAt: time.Now(),
		Sticker: &db.StickerInfo{
			SetName:      "crypto_rocket_pack",
			FileID:       "file_rocket_999",
			FileUniqueID: "unique_rocket_999",
			Emoji:        "🚀",
			Width:        512,
			Height:       256,
			FileSize:     20480,
			IsAnimated:   false,
		},
	}

	var sentAlert tgbotapi.MessageConfig
	b.SetMockSendFunc(func(c tgbotapi.Chattable) (tgbotapi.Message, error) {
		if mc, ok := c.(tgbotapi.MessageConfig); ok {
			sentAlert = mc
		}
		return tgbotapi.Message{MessageID: 7001}, nil
	})

	if err := b.SendModAlert(flag, dbMsg, user, "Golang Group"); err != nil {
		t.Fatalf("unexpected error calling SendModAlert: %v", err)
	}

	// Verify all required sticker signals are present in the mod alert text
	if !strings.Contains(sentAlert.Text, "crypto_rocket_pack") {
		t.Errorf("expected pack name 'crypto_rocket_pack' in mod alert text, got:\n%s", sentAlert.Text)
	}
	if !strings.Contains(sentAlert.Text, "512x256") || !strings.Contains(sentAlert.Text, "Width: 512, Height: 256") {
		t.Errorf("expected dimensions '512x256' in mod alert text, got:\n%s", sentAlert.Text)
	}
	if !strings.Contains(sentAlert.Text, "file_rocket_999") {
		t.Errorf("expected file ID 'file_rocket_999' in mod alert text, got:\n%s", sentAlert.Text)
	}
}

func TestCustomSticker_TrustedUserNotKickbanned(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	groupChatID := int64(-1001072966891)
	trustedUserID := int64(12345678)
	targetMessageID := 77701

	b.cfg.Detector.Enabled = true
	b.cfg.Detector.CustomSticker.Enabled = true
	b.cfg.Detector.CustomSticker.MaxReputation = 5
	b.detector = BuildDetector(b.cfg, b.db)

	_ = b.db.SaveGroup(groupChatID, "Golang Malaysia", "supergroup")

	// Trusted user with reputation 50
	user, _, err := b.db.GetOrCreateUser(trustedUserID, "good_dev", "Good", "Dev", 50)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	user.Reputation = 50
	_ = b.db.SetReputation(trustedUserID, 50, "Established member", trustedUserID)

	deletedCalled := false
	bannedCalled := false
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if _, ok := c.(tgbotapi.DeleteMessageConfig); ok {
			deletedCalled = true
		}
		if _, ok := c.(tgbotapi.BanChatMemberConfig); ok {
			bannedCalled = true
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})

	msg := &tgbotapi.Message{
		MessageID: targetMessageID,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: trustedUserID, UserName: "good_dev", FirstName: "Good", LastName: "Dev"},
		Sticker: &tgbotapi.Sticker{
			FileID:  "sticker_custom_thumbs_up",
			Emoji:   "👍",
			SetName: "fun_dev_pack",
		},
	}

	b.handleMessage(msg)

	if deletedCalled {
		t.Errorf("expected trusted member sticker message NOT to be deleted")
	}
	if bannedCalled {
		t.Errorf("expected trusted member NOT to be banned")
	}
}

func TestMessageEdit_NoDuplicateModerationAlert(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	modGroupID := int64(-5576645586)
	b.cfg.ModerationGroupID = modGroupID
	b.cfg.Reputation.FlagThreshold = 40
	b.cfg.AutoFlag.Enabled = true
	b.cfg.AutoFlag.BlockedKeywords = []string{"crypto giveaway"}

	groupChatID := int64(-1001072966891)
	userID := int64(6626612315)
	msgID := 66953

	user, _, err := b.db.GetOrCreateUser(userID, "mxltosa", "Mal", "", 15)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	var modAlertCount int
	b.SetMockSendFunc(func(c tgbotapi.Chattable) (tgbotapi.Message, error) {
		if mc, ok := c.(tgbotapi.MessageConfig); ok && mc.ChatID == modGroupID {
			modAlertCount++
		}
		return tgbotapi.Message{MessageID: 1188 + modAlertCount}, nil
	})

	// Step 1: User sends message 66953 (initial post, EditDate == 0)
	initialMsg := &tgbotapi.Message{
		MessageID: msgID,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Group", Type: "supergroup"},
		From:      &tgbotapi.User{ID: userID, UserName: "mxltosa", FirstName: "Mal"},
		Text:      "I just learned php. Be nice to me. What could possibly go wrong",
		Date:      int(time.Now().Unix()),
		EditDate:  0,
	}

	b.handleMessage(initialMsg)

	if modAlertCount != 1 {
		t.Fatalf("expected exactly 1 moderation alert on initial message, got %d", modAlertCount)
	}

	pendingFlag, err := b.db.GetPendingFlaggedPost(groupChatID, msgID)
	if err != nil || pendingFlag == nil {
		t.Fatalf("expected 1 pending flag in db, got %v, err: %v", pendingFlag, err)
	}

	// Step 2: User edits message 66953 while flag is still pending
	editedMsg := &tgbotapi.Message{
		MessageID: msgID,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Group", Type: "supergroup"},
		From:      &tgbotapi.User{ID: userID, UserName: "mxltosa", FirstName: "Mal"},
		Text:      "I just learned php. Be nice to me. What could possibly go wrong 🫪",
		Date:      int(time.Now().Unix()),
		EditDate:  int(time.Now().Unix()) + 60,
	}

	b.handleUpdate(tgbotapi.Update{
		UpdateID:      1001,
		EditedMessage: editedMsg,
	})

	// modAlertCount should STILL be 1 (no duplicate popup!)
	if modAlertCount != 1 {
		t.Fatalf("expected modAlertCount to remain 1 after editing pending message, got %d", modAlertCount)
	}

	// Step 3: Moderator approves the message (+5 reputation)
	if err := b.db.ResolveFlaggedPost(pendingFlag.ID, "approved", 10104269); err != nil {
		t.Fatalf("failed to resolve flag: %v", err)
	}
	_, _ = b.db.AdjustReputation(userID, 5, "Approved by moderator", 10104269)
	user.Reputation = 20

	// Step 4: User edits message again after approval (rep 20 is still <= FlagThreshold 40)
	secondEditMsg := &tgbotapi.Message{
		MessageID: msgID,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Group", Type: "supergroup"},
		From:      &tgbotapi.User{ID: userID, UserName: "mxltosa", FirstName: "Mal"},
		Text:      "I just learned php. Be nice to me. What could possibly go wrong 🫪 (fixed typo)",
		Date:      int(time.Now().Unix()),
		EditDate:  int(time.Now().Unix()) + 120,
	}

	b.handleUpdate(tgbotapi.Update{
		UpdateID:      1002,
		EditedMessage: secondEditMsg,
	})

	// modAlertCount should STILL be 1 (already approved post must not re-trigger low reputation flag)
	if modAlertCount != 1 {
		t.Fatalf("expected modAlertCount to remain 1 after editing approved message, got %d", modAlertCount)
	}

	// Step 5: User edits message to add a blocked keyword (content spam)
	spamEditMsg := &tgbotapi.Message{
		MessageID: msgID,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Group", Type: "supergroup"},
		From:      &tgbotapi.User{ID: userID, UserName: "mxltosa", FirstName: "Mal"},
		Text:      "Join crypto giveaway now at https://t.me/scam",
		Date:      int(time.Now().Unix()),
		EditDate:  int(time.Now().Unix()) + 180,
	}

	b.handleUpdate(tgbotapi.Update{
		UpdateID:      1003,
		EditedMessage: spamEditMsg,
	})

	// A new flag for keyword spam should trigger
	if modAlertCount != 2 {
		t.Fatalf("expected modAlertCount = 2 after editing message to add spam keyword, got %d", modAlertCount)
	}
}

func TestDeleteRecentMessagesOnBan(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	targetUserID := int64(5093929737)
	groupChatID := int64(-1001072966891)
	_ = b.db.SaveGroup(groupChatID, "Main Group", "supergroup")
	_ = b.db.SetGroupMonitored(groupChatID, true)
	_, _, _ = b.db.GetOrCreateUser(targetUserID, "spammer", "Robin", "", 0)

	// Save multiple messages for the user (including forwarded posts)
	msgIDs := []int{67040, 67041, 67042, 67043}
	for _, mid := range msgIDs {
		_ = b.db.SaveMessage(&db.Message{
			ChatID:    groupChatID,
			MessageID: mid,
			UserID:    targetUserID,
			Text:      fmt.Sprintf("Message %d", mid),
			CreatedAt: time.Now(),
		})
	}

	var deletedMessageIDs []int
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if del, ok := c.(tgbotapi.DeleteMessageConfig); ok {
			deletedMessageIDs = append(deletedMessageIDs, del.MessageID)
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})

	// When user is banned across all groups, DeleteRecentMessagesForUser must purge all messages
	err := b.BanUserAcrossAllGroups(targetUserID, groupChatID)
	if err != nil {
		t.Fatalf("unexpected error calling BanUserAcrossAllGroups: %v", err)
	}

	// Verify all messages were deleted
	for _, expectedID := range msgIDs {
		found := false
		for _, delID := range deletedMessageIDs {
			if delID == expectedID {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected message %d to be deleted, got deleted list: %v", expectedID, deletedMessageIDs)
		}
	}
}

func TestCallbackBan_DeletesAllRecentMessages(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	targetUserID := int64(8812345678)
	groupChatID := int64(-1001072966891)
	modGroupID := int64(-5576645586)
	b.cfg.ModerationGroupID = modGroupID

	_ = b.db.SaveGroup(groupChatID, "Main Group", "supergroup")
	_ = b.db.SetGroupMonitored(groupChatID, true)
	_, _, _ = b.db.GetOrCreateUser(targetUserID, "spammer", "Bob", "", 0)

	// User posted 3 messages
	msgIDs := []int{101, 102, 103}
	for _, mid := range msgIDs {
		_ = b.db.SaveMessage(&db.Message{
			ChatID:    groupChatID,
			MessageID: mid,
			UserID:    targetUserID,
			Text:      fmt.Sprintf("Spam %d", mid),
			CreatedAt: time.Now(),
		})
	}

	// Flag post 103
	flag, err := b.db.CreateFlaggedPost(groupChatID, 103, targetUserID, "Spam detected")
	if err != nil {
		t.Fatalf("failed to create flag: %v", err)
	}

	var deletedMessageIDs []int
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if del, ok := c.(tgbotapi.DeleteMessageConfig); ok {
			deletedMessageIDs = append(deletedMessageIDs, del.MessageID)
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})

	cb := &tgbotapi.CallbackQuery{
		ID:   "cb_ban_test",
		From: &tgbotapi.User{ID: 10104269, UserName: "mod_admin"},
		Data: fmt.Sprintf("mod:ban:%d", flag.ID),
		Message: &tgbotapi.Message{
			MessageID: 555,
			Chat:      &tgbotapi.Chat{ID: modGroupID, Type: "group"},
			Text:      "Mod card review",
		},
	}

	b.handleCallbackQuery(cb)

	// Verify all 3 user messages were deleted
	for _, expectedID := range msgIDs {
		found := false
		for _, delID := range deletedMessageIDs {
			if delID == expectedID {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected message %d to be deleted on callback ban, got deleted list: %v", expectedID, deletedMessageIDs)
		}
	}
}

func TestIsNonFatalDeleteError(t *testing.T) {
	tests := []struct {
		err      error
		expected bool
	}{
		{nil, false},
		{errors.New("Bad Request: message to delete not found"), true},
		{errors.New("Bad Request: message can't be deleted"), true},
		{errors.New("Bad Request: message_id_invalid"), true},
		{errors.New("Bad Request: USER_NOT_PARTICIPANT"), true},
		{errors.New("Fatal network error: connection reset"), false},
	}

	for _, tt := range tests {
		got := isNonFatalDeleteError(tt.err)
		if got != tt.expected {
			t.Errorf("isNonFatalDeleteError(%v) = %t, want %t", tt.err, got, tt.expected)
		}
	}
}

func TestExtractMessageText_ForwardedMessages(t *testing.T) {
	// 1. Forwarded from bot
	msgFromBot := &tgbotapi.Message{
		ForwardFrom: &tgbotapi.User{
			ID:       123456,
			UserName: "some_bot",
			IsBot:    true,
		},
		ForwardDate: int(time.Now().Unix()),
	}
	text1 := extractMessageText(msgFromBot)
	if text1 != "[Forwarded from bot @some_bot]" {
		t.Errorf("unexpected extracted text: %q", text1)
	}

	// 2. Forwarded from user with name
	msgFromUser := &tgbotapi.Message{
		ForwardFrom: &tgbotapi.User{
			ID:        654321,
			FirstName: "Alice",
			LastName:  "Smith",
			IsBot:     false,
		},
		ForwardDate: int(time.Now().Unix()),
	}
	text2 := extractMessageText(msgFromUser)
	if text2 != "[Forwarded from Alice Smith (654321)]" {
		t.Errorf("unexpected extracted text: %q", text2)
	}

	// 3. Forwarded from channel
	msgFromChannel := &tgbotapi.Message{
		ForwardFromChat: &tgbotapi.Chat{
			ID:    -100999888,
			Title: "Crypto Signals",
		},
		ForwardDate: int(time.Now().Unix()),
	}
	text3 := extractMessageText(msgFromChannel)
	if text3 != "[Forwarded from Crypto Signals (`-100999888`)]" {
		t.Errorf("unexpected extracted text: %q", text3)
	}

	// 4. Forwarded from hidden account
	msgHidden := &tgbotapi.Message{
		ForwardSenderName: "Anonymous Trader",
		ForwardDate:       int(time.Now().Unix()),
	}
	text4 := extractMessageText(msgHidden)
	if text4 != "[Forwarded from Anonymous Trader]" {
		t.Errorf("unexpected extracted text: %q", text4)
	}

	// 5. Forwarded message with explicit text retains original text
	msgWithText := &tgbotapi.Message{
		Text:              "Buy tokens now",
		ForwardSenderName: "Spammer",
		ForwardDate:       int(time.Now().Unix()),
	}
	text5 := extractMessageText(msgWithText)
	if text5 != "Buy tokens now" {
		t.Errorf("expected original text, got %q", text5)
	}
}

func TestRecursiveBan_UserAndInvitedBotsWithForwardedMessage(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	groupChatID := int64(-1001072966891)
	channelChatID := int64(-100999888)
	_ = b.db.SaveGroup(groupChatID, "Golang Malaysia", "supergroup")

	userElizabethID := int64(1923826166)
	bot1ID := int64(888111001)
	bot2ID := int64(888111002)

	// Elizabeth joins
	joinMsg := &tgbotapi.Message{
		MessageID: 67069,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: userElizabethID, UserName: "wcsud6im", FirstName: "Elizabeth"},
		NewChatMembers: []tgbotapi.User{
			{ID: bot1ID, UserName: "e7w8h_a2bot", FirstName: "Bot1", IsBot: true},
			{ID: bot2ID, UserName: "foiwmcl_bot", FirstName: "Bot2", IsBot: true},
		},
	}
	b.handleMessage(joinMsg)

	// Verify invites recorded in DB
	invitees, err := b.db.GetInvitedUserIDs(userElizabethID)
	if err != nil {
		t.Fatalf("failed to query invited user IDs: %v", err)
	}
	if len(invitees) != 2 {
		t.Fatalf("expected 2 invited bots for Elizabeth, got %d (%v)", len(invitees), invitees)
	}

	// Elizabeth sent a message tagging them
	msgTag := &tgbotapi.Message{
		MessageID: 67070,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: userElizabethID, UserName: "wcsud6im", FirstName: "Elizabeth"},
		Text:      "@e7w8h_a2bot @foiwmcl_bot",
		Date:      int(time.Now().Unix()),
	}
	b.handleMessage(msgTag)

	var (
		deletedGroupMsg67071  bool
		deletedGroupMsg67070  bool
		deletedOriginalFwdMsg bool
	)
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if del, ok := c.(tgbotapi.DeleteMessageConfig); ok {
			if del.ChatID == groupChatID && del.MessageID == 67071 {
				deletedGroupMsg67071 = true
			}
			if del.ChatID == groupChatID && del.MessageID == 67070 {
				deletedGroupMsg67070 = true
			}
			if del.ChatID == channelChatID && del.MessageID == 12345 {
				deletedOriginalFwdMsg = true
			}
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})

	// Bot 1 posts a forwarded spam message
	spamText := `🔥🔥🔥2026最牛逼项目💥💥💥

💠💠有一台手机能拍照就可做🏐🏐

💠有执行力的来，稳定赚钱包不按头

📣📣📣拍商家收歀码照片  80/张，

具体了解： @kbnk5mswa`

	fwdMsg := &tgbotapi.Message{
		MessageID: 67071,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: bot1ID, UserName: "e7w8h_a2bot", FirstName: "Bot1", IsBot: true},
		Text:      spamText,
		Date:      int(time.Now().Unix()),
		ForwardFromChat: &tgbotapi.Chat{
			ID:    channelChatID,
			Title: "Spam Channel",
		},
		ForwardFromMessageID: 12345,
		ForwardDate:          int(time.Now().Unix()),
	}
	b.handleMessage(fwdMsg)

	// 1. Verify Bot 1 was banned by CJK spam trigger
	bot1User, err := b.db.GetUserByID(bot1ID)
	if err != nil || bot1User == nil || !bot1User.IsBanned {
		t.Fatalf("expected Bot 1 (%d) to be banned, got user=%+v, err=%v", bot1ID, bot1User, err)
	}

	// 2. Verify Elizabeth (inviter) was recursively banned!
	elizabethUser, err := b.db.GetUserByID(userElizabethID)
	if err != nil || elizabethUser == nil || !elizabethUser.IsBanned {
		t.Fatalf("expected Elizabeth (%d) to be recursively banned, got user=%+v, err=%v", userElizabethID, elizabethUser, err)
	}

	// 3. Verify Bot 2 (sibling invitee) was recursively banned!
	bot2User, err := b.db.GetUserByID(bot2ID)
	if err != nil || bot2User == nil || !bot2User.IsBanned {
		t.Fatalf("expected Bot 2 (%d) to be recursively banned, got user=%+v, err=%v", bot2ID, bot2User, err)
	}

	// 4. Verify API calls made:
	// - Message 67071 (forwarded spam) was deleted
	// - Message 67070 (tag message) was deleted
	// - Unowned original message 12345 in external channel -100999888 was NOT deleted

	if !deletedGroupMsg67071 {
		t.Errorf("expected forwarded spam message 67071 to be deleted in group %d", groupChatID)
	}
	if !deletedGroupMsg67070 {
		t.Errorf("expected inviter message 67070 to be deleted in group %d", groupChatID)
	}
	if deletedOriginalFwdMsg {
		t.Errorf("expected unowned original message 12345 in external channel %d NOT to be deleted", channelChatID)
	}
}

func TestRecursiveBan_AdminProtected(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	groupChatID := int64(-1001072966891)
	_ = b.db.SaveGroup(groupChatID, "Golang Malaysia", "supergroup")

	adminUserID := int64(10104269) // SuperAdmin
	b.cfg.SuperAdminID = adminUserID
	botID := int64(888111999)

	// Admin invites a bot
	joinMsg := &tgbotapi.Message{
		MessageID: 100,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: adminUserID, UserName: "angch", FirstName: "Admin"},
		NewChatMembers: []tgbotapi.User{
			{ID: botID, UserName: "helper_bot", FirstName: "Helper", IsBot: true},
		},
	}
	b.handleMessage(joinMsg)

	// Explicitly ban the bot
	err := b.BanUserAcrossAllGroups(botID, groupChatID)
	if err != nil {
		t.Fatalf("unexpected error banning bot: %v", err)
	}

	// Bot is banned
	botUser, _ := b.db.GetUserByID(botID)
	if botUser == nil || !botUser.IsBanned {
		t.Fatalf("expected bot %d to be banned", botID)
	}

	// Admin user must NOT be banned!
	adminUser, _ := b.db.GetUserByID(adminUserID)
	if adminUser != nil && adminUser.IsBanned {
		t.Fatalf("superadmin user %d was erroneously banned by recursive ban", adminUserID)
	}

	// Also test a regular group admin / whitelisted user (reputation = 100)
	groupAdminID := int64(777111222)
	botID2 := int64(888111998)
	_, _, _ = b.db.GetOrCreateUser(groupAdminID, "group_admin", "Group", "Admin", 100)

	joinMsg2 := &tgbotapi.Message{
		MessageID: 101,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: groupAdminID, UserName: "group_admin", FirstName: "GroupAdmin"},
		NewChatMembers: []tgbotapi.User{
			{ID: botID2, UserName: "helper_bot2", FirstName: "Helper2", IsBot: true},
		},
	}
	b.handleMessage(joinMsg2)

	_ = b.BanUserAcrossAllGroups(botID2, groupChatID)

	botUser2, _ := b.db.GetUserByID(botID2)
	if botUser2 == nil || !botUser2.IsBanned {
		t.Fatalf("expected bot2 %d to be banned", botID2)
	}

	groupAdminUser, _ := b.db.GetUserByID(groupAdminID)
	if groupAdminUser != nil && groupAdminUser.IsBanned {
		t.Fatalf("group admin user %d was erroneously banned by recursive ban", groupAdminID)
	}
}

func TestInvitedBot_ImmediatelyBannedIfInviterAlreadyBanned(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	groupChatID := int64(-1001072966891)
	_ = b.db.SaveGroup(groupChatID, "Golang Malaysia", "supergroup")

	bannedUserID := int64(999888111)
	_, _, _ = b.db.GetOrCreateUser(bannedUserID, "bad_spammer", "Bad", "Spammer", 0)
	_ = b.db.SetUserBanned(bannedUserID, true)

	botID := int64(777666555)

	// Banned user invites a new bot
	joinMsg := &tgbotapi.Message{
		MessageID: 200,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: bannedUserID, UserName: "bad_spammer", FirstName: "Bad"},
		NewChatMembers: []tgbotapi.User{
			{ID: botID, UserName: "spam_bot", FirstName: "SpamBot", IsBot: true},
		},
	}
	b.handleMessage(joinMsg)

	// The bot should be immediately banned
	botUser, err := b.db.GetUserByID(botID)
	if err != nil || botUser == nil || !botUser.IsBanned {
		t.Fatalf("expected invited bot %d to be immediately banned upon join by banned user %d", botID, bannedUserID)
	}
}

func TestNewUser_MentionsNonMemberBots_BansSenderAndPreBansBotsAndAutobansOnJoin(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	groupChatID := int64(-1001072966891)
	_ = b.db.SaveGroup(groupChatID, "Golang Malaysia", "supergroup")

	// Mock GetChatMember:
	// The mentioned bots and non-members return error (not in chat)
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{Status: "left"}, errors.New("user not found")
	})

	newUserID := int64(1079944493)
	msgText := "@kc15_cghbot @jjskh_o5bot @w_7fnotwbot"

	msg := &tgbotapi.Message{
		MessageID: 67139,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: newUserID, UserName: "dfgh1566z", FirstName: "Timothy"},
		Text:      msgText,
		Entities: []tgbotapi.MessageEntity{
			{Type: "mention", Offset: 0, Length: 12},
			{Type: "mention", Offset: 13, Length: 13},
			{Type: "mention", Offset: 27, Length: 13},
		},
	}

	b.handleMessage(msg)

	// 1. Verify sender 1079944493 is automatically banned
	sender, err := b.db.GetUserByID(newUserID)
	if err != nil || sender == nil {
		t.Fatalf("failed to query sender: %v", err)
	}
	if !sender.IsBanned {
		t.Errorf("expected sender 1079944493 to be banned, got is_banned=%v", sender.IsBanned)
	}
	if sender.Reputation > -50 {
		t.Errorf("expected sender reputation to be penalized <= -50, got %d", sender.Reputation)
	}

	// 2. Verify mentioned bots are in the ban list
	for _, botName := range []string{"kc15_cghbot", "jjskh_o5bot", "w_7fnotwbot"} {
		isBanned, rec, err := b.db.IsUsernameBanned(botName)
		if err != nil || !isBanned || rec == nil {
			t.Errorf("expected bot %s to be listed in ban list, got banned=%v, rec=%+v, err=%v", botName, isBanned, rec, err)
		}
	}

	// 3. Verify that when one of the bots joins later, it is immediately autobanned
	botUID := int64(987654321)
	joinMsg := &tgbotapi.Message{
		MessageID: 67140,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: botUID, UserName: "kc15_cghbot", FirstName: "KC Bot", IsBot: true},
		NewChatMembers: []tgbotapi.User{
			{ID: botUID, UserName: "kc15_cghbot", FirstName: "KC Bot", IsBot: true},
		},
	}
	b.handleMessage(joinMsg)

	joiningBot, err := b.db.GetUserByID(botUID)
	if err != nil || joiningBot == nil {
		t.Fatalf("failed to query joining bot: %v", err)
	}
	if !joiningBot.IsBanned {
		t.Errorf("expected joining bot kc15_cghbot to be immediately autobanned on join, got is_banned=%v", joiningBot.IsBanned)
	}
}

func TestNewUser_MentionsExistingGroupMember_NotBanned(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	groupChatID := int64(-1001072966891)
	_ = b.db.SaveGroup(groupChatID, "Golang Malaysia", "supergroup")

	existingMemberID := int64(12345678)
	_, _, _ = b.db.GetOrCreateUser(existingMemberID, "active_member", "Active", "Member", 50)

	// Mock GetChatMember: active_member is an active member
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		if config.UserID == existingMemberID {
			return tgbotapi.ChatMember{Status: "member"}, nil
		}
		return tgbotapi.ChatMember{Status: "left"}, errors.New("not found")
	})

	newUserID := int64(222333444)
	msg := &tgbotapi.Message{
		MessageID: 501,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: newUserID, UserName: "friendly_newbie", FirstName: "Friendly"},
		Text:      "Hello @active_member, nice to meet you!",
		Entities: []tgbotapi.MessageEntity{
			{Type: "mention", Offset: 6, Length: 14},
		},
	}

	b.handleMessage(msg)

	sender, err := b.db.GetUserByID(newUserID)
	if err != nil || sender == nil {
		t.Fatalf("failed to query sender: %v", err)
	}
	if sender.IsBanned {
		t.Errorf("expected friendly newbie mentioning existing member to NOT be banned")
	}
}

func TestEstablishedUser_MentionsNonMemberBot_NotBanned(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	groupChatID := int64(-1001072966891)
	_ = b.db.SaveGroup(groupChatID, "Golang Malaysia", "supergroup")

	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{Status: "left"}, errors.New("not found")
	})

	establishedUserID := int64(888777666)
	u, _, err := b.db.GetOrCreateUser(establishedUserID, "veteran", "Vet", "Eran", 50)
	if err != nil || u == nil {
		t.Fatalf("expected user to be created, err=%v", err)
	}
	u.Reputation = 50
	_ = b.db.SetReputation(establishedUserID, 50, "Established member", establishedUserID)

	msg := &tgbotapi.Message{
		MessageID: 502,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: establishedUserID, UserName: "veteran", FirstName: "Vet"},
		Text:      "Check out @some_cool_bot for formatting code",
		Entities: []tgbotapi.MessageEntity{
			{Type: "mention", Offset: 10, Length: 14},
		},
	}

	b.handleMessage(msg)

	sender, err := b.db.GetUserByID(establishedUserID)
	if err != nil || sender == nil {
		t.Fatalf("failed to query sender: %v", err)
	}
	if sender.IsBanned {
		t.Errorf("expected established user with rep 50 to NOT be banned")
	}
}

func TestPreBannedBot_SendsMessage_DeletedAndBannedImmediately_NotUnbannedBySelfHealing(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	groupChatID := int64(-1001072966891)
	_ = b.db.SaveGroup(groupChatID, "Golang Malaysia", "supergroup")

	var deletedMsgIDs []int
	var bannedUserIDs []int64
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if del, ok := c.(tgbotapi.DeleteMessageConfig); ok {
			deletedMsgIDs = append(deletedMsgIDs, del.MessageID)
		}
		if ban, ok := c.(tgbotapi.BanChatMemberConfig); ok {
			bannedUserIDs = append(bannedUserIDs, ban.UserID)
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})

	// Telegram returns status: "left" for non-members without error
	b.SetMockChatMemberFunc(func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
		return tgbotapi.ChatMember{Status: "left"}, nil
	})

	// 1. Spammer 1385216194 posts bot mentions
	spammerID := int64(1385216194)
	spammerMsg := &tgbotapi.Message{
		MessageID: 67219,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: spammerID, UserName: "agg18ca3", FirstName: "Catherine"},
		Text:      "@atu9x_53bot  @w4nqwqw_bot  @u_dvsyo3bot",
		Entities: []tgbotapi.MessageEntity{
			{Type: "mention", Offset: 0, Length: 12},
			{Type: "mention", Offset: 14, Length: 12},
			{Type: "mention", Offset: 28, Length: 12},
		},
	}
	b.handleMessage(spammerMsg)

	// Verify spammer is banned
	spammer, err := b.db.GetUserByID(spammerID)
	if err != nil || spammer == nil || !spammer.IsBanned {
		t.Fatalf("expected spammer %d to be banned", spammerID)
	}

	// Verify bots are in ban list
	for _, botName := range []string{"atu9x_53bot", "w4nqwqw_bot", "u_dvsyo3bot"} {
		isBanned, rec, err := b.db.IsUsernameBanned(botName)
		if err != nil || !isBanned || rec == nil {
			t.Fatalf("expected bot %s to be in ban list", botName)
		}
	}

	// 2. Bot 8984501989 sends message (even empty string as in actual incident)
	bot1ID := int64(8984501989)
	bot1Msg := &tgbotapi.Message{
		MessageID: 67220,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: bot1ID, UserName: "atu9x_53bot", FirstName: "ZOU76", IsBot: true},
		Text:      "",
	}
	b.handleMessage(bot1Msg)

	// Verify bot 8984501989 is banned and NOT self-healed
	bot1, err := b.db.GetUserByID(bot1ID)
	if err != nil || bot1 == nil {
		t.Fatalf("failed to query bot1: %v", err)
	}
	if !bot1.IsBanned {
		t.Errorf("expected bot 8984501989 to be banned, got is_banned=false")
	}
	if bot1.Reputation > -50 {
		t.Errorf("expected bot 8984501989 reputation to be <= -50, got %d", bot1.Reputation)
	}

	// Verify message 67220 was deleted
	foundDel := false
	for _, mid := range deletedMsgIDs {
		if mid == 67220 {
			foundDel = true
			break
		}
	}
	if !foundDel {
		t.Errorf("expected message 67220 to be deleted, got deletes: %v", deletedMsgIDs)
	}

	// 3. Bot 8709029843 sends message
	bot2ID := int64(8709029843)
	bot2Msg := &tgbotapi.Message{
		MessageID: 67221,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: bot2ID, UserName: "w4nqwqw_bot", FirstName: "TRM02", IsBot: true},
		Text:      "",
	}
	b.handleMessage(bot2Msg)

	bot2, err := b.db.GetUserByID(bot2ID)
	if err != nil || bot2 == nil || !bot2.IsBanned {
		t.Fatalf("expected bot 8709029843 to be banned, got %+v", bot2)
	}
	if bot2.Reputation > -50 {
		t.Errorf("expected bot 8709029843 reputation to be <= -50, got %d", bot2.Reputation)
	}

	// 4. Bot 8672347542 sends message
	bot3ID := int64(8672347542)
	bot3Msg := &tgbotapi.Message{
		MessageID: 67222,
		Chat:      &tgbotapi.Chat{ID: groupChatID, Title: "Golang Malaysia", Type: "supergroup"},
		From:      &tgbotapi.User{ID: bot3ID, UserName: "u_dvsyo3bot", FirstName: "VEL73", IsBot: true},
		Text:      "",
	}
	b.handleMessage(bot3Msg)

	bot3, err := b.db.GetUserByID(bot3ID)
	if err != nil || bot3 == nil || !bot3.IsBanned {
		t.Fatalf("expected bot 8672347542 to be banned, got %+v", bot3)
	}
	if bot3.Reputation > -50 {
		t.Errorf("expected bot 8672347542 reputation to be <= -50, got %d", bot3.Reputation)
	}
}
