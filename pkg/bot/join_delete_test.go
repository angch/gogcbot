package bot

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/angch/gogcbot/pkg/db"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/gotd/td/tg"
)

func TestPremiumUpdates(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()
	for _, raw := range []string{
		`{"message":{"from":{"id":31,"is_premium":true},"chat":{"type":"group","id":-12},"text":"hello","message_id":11}}`,
		`{"message":{"from":{"id":32},"chat":{"type":"supergroup","id":-12},"new_chat_members":[{"id":32},{"id":33,"is_premium":true}],"message_id":12}}`,
		`{"chat_member":{"chat":{"type":"supergroup","id":-12},"date":1000,"old_chat_member":{"user":{"id":35},"status":"left"},"new_chat_member":{"user":{"id":35,"is_premium":true},"status":"member"}}}`,
	} {
		var update telegramUpdate
		if err := json.Unmarshal([]byte(raw), &update); err != nil {
			t.Fatal(err)
		}
		b.handleTelegramUpdate(update)
	}
	for id, want := range map[int64]bool{31: true, 32: false, 33: true, 35: true} {
		user, err := b.db.GetUserByID(id)
		if err != nil || user.IsPremium != want {
			t.Errorf("id=%d premium want %t, got %+v err=%v", id, want, user, err)
		}
	}
	joins, err := b.db.GetUserJoins(35, 1)
	if err != nil || len(joins) != 1 || joins[0].JoinedAt.Unix() != 1000 {
		t.Fatalf("wrong join timestamp: %+v %v", joins, err)
	}
}

func TestJoinDeleteEvidence(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()
	const uid, chat, word = 1234, -channelOffset - 123, "synthetic fixture"
	const edge = 17
	const window = edge * time.Second
	now := time.Now().Truncate(time.Second)
	if err := b.db.AddSpamSnippet(word, db.JoinReviewCategory); err != nil {
		t.Fatal(err)
	}
	if words, err := b.db.GetSpamSnippetStrings(); err != nil || len(words) != 0 {
		t.Fatal("ack leaked into spam rules")
	}
	if _, _, err := b.db.GetOrCreateUser(uid, "", "", "", 0); err != nil {
		t.Fatal(err)
	}
	if err := b.db.SaveGroup(chat, "", "supergroup"); err != nil {
		t.Fatal(err)
	}
	if err := b.db.SaveGroup(chat-1, "", "supergroup"); err != nil {
		t.Fatal(err)
	}
	if err := b.db.LogUserJoinWithTime(uid, chat-1, "", "supergroup", now); err != nil {
		t.Fatal(err)
	}
	if err := b.db.LogTelegramJoin(uid, chat, "", "supergroup", 44, now); err != nil {
		t.Fatal(err)
	}
	for i, delta := range []int{-1, 0, edge, edge + 1, 3, 2, 4} {
		m := db.Message{ChatID: chat, MessageID: i + 50, UserID: uid, CreatedAt: now.Add(time.Duration(delta) * time.Second), Text: word}
		switch i {
		case 4:
			m.Text += " extra"
		case 5:
			m.ChatID--
		case 6:
			m.IsForward = true
		}
		if err := b.db.SaveMessage(&m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.db.CreateFlaggedPost(chat, 52, uid, "pending"); err != nil {
		t.Fatal(err)
	}
	if rows, err := b.db.JoinReviewCandidates(now.Add(-time.Hour), uid, 0); err != nil || len(rows) > 0 {
		t.Fatal("missing policy must disable matching")
	}
	if rows, err := b.db.JoinReviewCandidates(now.Add(-time.Hour), uid+1, window); err != nil || len(rows) > 0 {
		t.Fatal("below threshold")
	}
	rows, err := b.db.JoinReviewCandidates(now.Add(-time.Hour), uid, window)
	if err != nil || len(rows) != 2 {
		t.Fatalf("candidates %+v %v", rows, err)
	}
	messages := map[int]db.Message{}
	for _, m := range rows {
		messages[m.MessageID] = m
	}
	if messages[51].UserID != uid || messages[52].UserID != uid {
		t.Fatal("wrong boundaries")
	}
	bans, notices := 0, 0
	b.SetMockRequestFunc(func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
		switch x := c.(type) {
		case tgbotapi.BanChatMemberConfig:
			if x.ChatID != chat || x.UserID != uid || !x.RevokeMessages || x.UntilDate != 0 {
				t.Errorf("bad ban %+v", x)
			}
			bans++
		case tgbotapi.DeleteMessageConfig:
			if x.ChatID != chat || x.MessageID != 44 {
				t.Errorf("wrong notice %+v", x)
			}
			notices++
		}
		return &tgbotapi.APIResponse{Ok: true}, nil
	})
	sender := &tg.User{ID: uid}
	deleted := &tg.Message{ID: 52, Date: int(now.Unix()) + edge, FromID: &tg.PeerUser{UserID: uid}, PeerID: &tg.PeerChannel{ChannelID: 123}, Message: word}
	event := tg.ChannelAdminLogEvent{UserID: uid, Date: deleted.Date + 30, Action: &tg.ChannelAdminLogEventActionDeleteMessage{Message: deleted}}
	page := &tg.ChannelsAdminLogResults{Users: []tg.UserClass{sender, &tg.User{ID: uid + 1, Premium: true}}, Events: []tg.ChannelAdminLogEvent{event}}
	b.checkJoinDeletes(messages, page)
	sender.Premium = true
	page.Events[0].UserID++
	b.checkJoinDeletes(messages, page)
	page.Events[0].UserID = uid
	deleted.EditDate = deleted.Date + 1
	b.checkJoinDeletes(messages, page)
	deleted.EditDate = 0
	deleted.ID = 55
	b.checkJoinDeletes(messages, page)
	deleted.ID = 52
	if bans+notices != 0 {
		t.Fatal("acted on insufficient evidence")
	}
	b.checkJoinDeletes(messages, page)
	b.checkJoinDeletes(messages, page)
	if bans != 1 || notices != 1 {
		t.Fatalf("bans=%d notices=%d", bans, notices)
	}
	flag, err := b.db.GetLatestFlaggedPost(chat, 52)
	if err != nil || flag == nil || flag.Status != "banned" {
		t.Fatalf("flag %+v %v", flag, err)
	}
}

func TestJoinDeleteUpgradeFromVersionFour(t *testing.T) {
	b, cleanup := setupTestBot(t)
	defer cleanup()
	if _, err := b.db.Exec("ALTER TABLE user_joins DROP COLUMN telegram_join; PRAGMA user_version = 4;"); err != nil {
		t.Fatal(err)
	}
	if err := b.db.AutoMigrate(); err != nil {
		t.Fatal(err)
	}
	if err := b.db.LogTelegramJoin(42, -123, "", "supergroup", 0, time.Now()); err != nil {
		t.Fatal(err)
	}
}
