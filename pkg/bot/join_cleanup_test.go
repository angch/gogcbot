package bot

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/angch/gogcbot/pkg/db"
	"github.com/angch/gogcbot/pkg/detector"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func TestRunJoinMessageCleanup(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	deletedMsgs := make(map[int]bool)
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if dm, ok := c.(tgbotapi.DeleteMessageConfig); ok {
			deletedMsgs[dm.MessageID] = true
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})

	chatID := int64(-1001072966891)
	now := time.Now()

	// 1. User 101 joined 7h ago, never posted -> should be DELETED
	_, _, _ = b.db.GetOrCreateUser(101, "lurker", "Lurker", "", 0)
	_ = b.db.LogUserJoinWithMessage(101, chatID, "Golang", "supergroup", 5001, now.Add(-7*time.Hour))

	// 2. User 102 joined 7h ago, posted and NOT flagged -> should be KEPT
	_, _, _ = b.db.GetOrCreateUser(102, "active", "Active", "", 0)
	_ = b.db.LogUserJoinWithMessage(102, chatID, "Golang", "supergroup", 5002, now.Add(-7*time.Hour))
	_ = b.db.SaveMessage(&db.Message{ChatID: chatID, MessageID: 6001, UserID: 102, Text: "Hello everyone!", CreatedAt: now.Add(-6 * time.Hour)})

	// 3. User 103 joined 7h ago, posted and WAS flagged -> should be DELETED
	_, _, _ = b.db.GetOrCreateUser(103, "flagged", "Flagged", "", 0)
	_ = b.db.LogUserJoinWithMessage(103, chatID, "Golang", "supergroup", 5003, now.Add(-7*time.Hour))
	_ = b.db.SaveMessage(&db.Message{ChatID: chatID, MessageID: 6002, UserID: 103, Text: "Spam link", HasLinks: true, CreatedAt: now.Add(-6 * time.Hour)})
	_, _ = b.db.CreateFlaggedPost(chatID, 6002, 103, "Blocked link")

	// 4. User 104 joined 2h ago (< 6h), never posted -> should be UNTOUCHED
	_, _, _ = b.db.GetOrCreateUser(104, "recent", "Recent", "", 0)
	_ = b.db.LogUserJoinWithMessage(104, chatID, "Golang", "supergroup", 5004, now.Add(-2*time.Hour))

	deleted, kept, err := b.RunJoinMessageCleanup(context.Background(), now)
	if err != nil {
		t.Fatalf("RunJoinMessageCleanup failed: %v", err)
	}
	if deleted != 2 || kept != 1 {
		t.Fatalf("expected deleted=2 kept=1, got deleted=%d kept=%d", deleted, kept)
	}
	if !deletedMsgs[5001] {
		t.Errorf("expected join msg 5001 (unposted >6h) to be deleted")
	}
	if deletedMsgs[5002] {
		t.Errorf("expected join msg 5002 (posted & unflagged) to be kept")
	}
	if !deletedMsgs[5003] {
		t.Errorf("expected join msg 5003 (flagged) to be deleted")
	}
	if deletedMsgs[5004] {
		t.Errorf("expected join msg 5004 (<6h) to be untouched")
	}

	// Re-running should find 0 remaining >6h pending items (5001, 5002, 5003 all marked cleaned)
	deleted2, kept2, err := b.RunJoinMessageCleanup(context.Background(), now)
	if err != nil {
		t.Fatalf("second RunJoinMessageCleanup failed: %v", err)
	}
	if deleted2 != 0 || kept2 != 0 {
		t.Errorf("expected second run deleted=0 kept=0, got deleted=%d kept=%d", deleted2, kept2)
	}
}

func TestBanDeletesJoinMessagesAndRetriesFailures(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	const (
		userID          = int64(201)
		chatID          = int64(-1001)
		previousChatID  = int64(-1002)
		recentNotice    = 5011
		keptNotice      = 5012
		otherUserNotice = 5013
	)
	now := time.Now()
	if _, _, err := b.db.GetOrCreateUser(userID, "test-user", "Test", "", 0); err != nil {
		t.Fatal(err)
	}
	for _, join := range []struct {
		userID, chatID, messageID int64
		age                       time.Duration
	}{
		{userID, chatID, recentNotice, time.Hour},
		{userID, previousChatID, keptNotice, 7 * time.Hour},
		{202, chatID, otherUserNotice, time.Hour},
		{userID, chatID, 0, time.Hour},
		{userID, chatID, 5014, 49 * time.Hour},
	} {
		if err := b.db.LogUserJoinWithMessage(join.userID, join.chatID, "", "supergroup", join.messageID, now.Add(-join.age)); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.db.SaveMessage(&db.Message{ChatID: previousChatID, MessageID: 6011, UserID: userID, Text: "Hello", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if deleted, kept, err := b.RunJoinMessageCleanup(context.Background(), now); err != nil || deleted != 0 || kept != 1 {
		t.Fatalf("initial cleanup got deleted=%d kept=%d err=%v", deleted, kept, err)
	}

	attempts := make(map[tgbotapi.DeleteMessageConfig]int)
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if dm, ok := c.(tgbotapi.DeleteMessageConfig); ok {
			attempts[dm]++
			if dm.MessageID == recentNotice && attempts[dm] == 1 {
				return nil, errors.New("Bad Request: message can't be deleted")
			}
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})
	if err := b.BanUserAcrossAllGroups(userID, chatID); err != nil {
		t.Fatal(err)
	}

	recent := tgbotapi.NewDeleteMessage(chatID, recentNotice)
	kept := tgbotapi.NewDeleteMessage(previousChatID, keptNotice)
	if attempts[recent] != 1 || attempts[kept] != 1 || len(attempts) != 3 {
		t.Fatalf("unexpected delete attempts after ban: %v", attempts)
	}
	if deleted, kept, err := b.RunJoinMessageCleanup(context.Background(), now); err != nil || deleted != 1 || kept != 0 {
		t.Fatalf("retry cleanup got deleted=%d kept=%d err=%v", deleted, kept, err)
	}
	if deleted, kept, err := b.RunJoinMessageCleanup(context.Background(), now); err != nil || deleted != 0 || kept != 0 {
		t.Fatalf("final cleanup got deleted=%d kept=%d err=%v", deleted, kept, err)
	}
	if attempts[recent] != 2 || attempts[kept] != 1 || len(attempts) != 3 {
		t.Fatalf("unexpected delete attempts after cleanup: %v", attempts)
	}
}

type flagOnlyJoinTrigger struct{}

func (flagOnlyJoinTrigger) ID() string      { return "test_flag_only" }
func (flagOnlyJoinTrigger) Name() string    { return "Test flag-only join rule" }
func (flagOnlyJoinTrigger) IsEnabled() bool { return true }

func (flagOnlyJoinTrigger) Evaluate(*detector.TriggerContext) (*detector.TriggerResult, error) {
	return &detector.TriggerResult{
		Triggered: true,
		TriggerID: "test_flag_only",
		Actions:   []detector.Action{{Type: detector.ActionFlagMessage}},
	}, nil
}

func TestSenderlessJoinPreservesNoticeForFlagOnlyRule(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()
	b.detector = detector.NewDetector(flagOnlyJoinTrigger{})

	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if _, ok := c.(tgbotapi.DeleteMessageConfig); ok {
			t.Errorf("flag-only rule requested deletion: %v", c)
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})
	const chatID, userID, noticeID = -1001, 701, 501
	sentAt := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	b.handleMessage(&tgbotapi.Message{
		MessageID:      noticeID,
		Date:           int(sentAt.Unix()),
		Chat:           &tgbotapi.Chat{ID: chatID, Type: "supergroup"},
		NewChatMembers: []tgbotapi.User{{ID: userID, FirstName: "Test"}},
	})

	joins, err := b.db.GetUserJoinMessageCleanups(time.Now(), joinMessageDeleteWindow, userID)
	if err != nil || len(joins) != 1 || joins[0].JoinMessageID != noticeID || !joins[0].JoinedAt.Equal(sentAt) {
		t.Fatalf("join notice and Telegram timestamp were not recorded: joins=%v err=%v", joins, err)
	}
	pending, err := b.db.HasPendingFlag(chatID, noticeID)
	if err != nil || !pending {
		t.Fatalf("expected pending review for join notice, got pending=%t err=%v", pending, err)
	}
}

func TestJoinMessageCleanupUsesActivityFromCurrentJoin(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()
	const chatID, inactiveUser, activeUser = -1001, 801, 802
	now := time.Now()
	for _, userID := range []int64{inactiveUser, activeUser} {
		if err := b.db.LogUserJoinWithMessage(userID, chatID, "", "supergroup", userID, now.Add(-7*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	for _, post := range []db.Message{
		{ChatID: chatID, MessageID: 701, UserID: inactiveUser, CreatedAt: now.Add(-8 * time.Hour)},
		{ChatID: chatID, MessageID: 901, UserID: activeUser, CreatedAt: now.Add(-time.Hour)},
	} {
		if err := b.db.SaveMessage(&post); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.db.CreateFlaggedPost(chatID, 702, activeUser, "test prior flag"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.db.CreateFlaggedPost(chatID, 901, activeUser, "test approved flag"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.db.Exec("UPDATE flagged_posts SET status = 'approved' WHERE group_chat_id = ? AND group_message_id = ?", chatID, 901); err != nil {
		t.Fatal(err)
	}

	var deletedIDs []int
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if dm, ok := c.(tgbotapi.DeleteMessageConfig); ok {
			deletedIDs = append(deletedIDs, dm.MessageID)
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})
	deleted, kept, err := b.RunJoinMessageCleanup(context.Background(), now)
	if err != nil || deleted != 1 || kept != 1 || len(deletedIDs) != 1 || deletedIDs[0] != inactiveUser {
		t.Fatalf("expected to delete only the inactive rejoin, got deleted=%d kept=%d ids=%v err=%v", deleted, kept, deletedIDs, err)
	}
}

func TestJoinMessageCleanupPreservesSharedNoticeForActiveMember(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()

	const chatID, activeUser, inactiveUser, noticeID = -1001, 901, 902, 601
	now := time.Now()
	for _, userID := range []int64{activeUser, inactiveUser} {
		if _, _, err := b.db.GetOrCreateUser(userID, "", "Test", "", 0); err != nil {
			t.Fatal(err)
		}
		if err := b.db.LogUserJoinWithMessage(userID, chatID, "", "supergroup", noticeID, now.Add(-7*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.db.SaveMessage(&db.Message{ChatID: chatID, MessageID: 602, UserID: activeUser, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	var deleteCalls int
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		if dm, ok := c.(tgbotapi.DeleteMessageConfig); ok && dm.ChatID == chatID && dm.MessageID == noticeID {
			deleteCalls++
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})
	if deleted, _, err := b.RunJoinMessageCleanup(context.Background(), now); err != nil || deleted != 0 || deleteCalls != 0 {
		t.Fatalf("activity from either member should preserve the notice: deleted=%d calls=%d err=%v", deleted, deleteCalls, err)
	}
	if err := b.db.SetUserBanned(inactiveUser, true); err != nil {
		t.Fatal(err)
	}
	if deleted, _, err := b.RunJoinMessageCleanup(context.Background(), now); err != nil || deleted != 1 || deleteCalls != 1 {
		t.Fatalf("a banned member should cause one deletion: deleted=%d calls=%d err=%v", deleted, deleteCalls, err)
	}
}
