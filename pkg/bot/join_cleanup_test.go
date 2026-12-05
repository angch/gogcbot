package bot

import (
	"context"
	"testing"
	"time"

	"github.com/angch/gogcbot/pkg/db"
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
