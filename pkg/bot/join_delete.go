package bot

import (
	"context"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/angch/gogcbot/pkg/db"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/query"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const channelOffset int64 = 1000000000000

// Bot API updates don't identify who deleted a group message. Only use an
// explicitly configured administrator session to read Telegram's recent actions.
func (b *Bot) watchJoinDeletes(ctx context.Context) {
	path := os.Getenv("TG_ADMIN_LOG_SESSION")
	policy := b.cfg.Detector
	if path == "" || !policy.Enabled {
		return
	}
	if policy.JoinReviewMinID <= 0 || policy.JoinReviewSeconds <= 0 || policy.JoinReviewSeconds > int(joinMessageDeleteWindow/time.Second) {
		log.Print("[Join review] missing or invalid local policy, worker disabled")
		return
	}
	window := time.Duration(policy.JoinReviewSeconds) * time.Second
	id, err := strconv.Atoi(os.Getenv("TG_API_ID"))
	hash := os.Getenv("TG_API_HASH")
	if err != nil || id <= 0 || hash == "" {
		log.Print("[Join review] missing TG_API_ID or TG_API_HASH")
		return
	}
	if _, err := os.Stat(path); err != nil {
		log.Print("[Join review] session unavailable")
		return
	}
	client := telegram.NewClient(id, hash, telegram.Options{NoUpdates: true, SessionStorage: &session.FileStorage{Path: path}})
	err = client.Run(ctx, func(ctx context.Context) error {
		api := client.API()
		channels := map[int64]*tg.InputChannel{}
		it := query.GetDialogs(api).Iter()
		for it.Next(ctx) {
			if p, ok := it.Value().Peer.(*tg.InputPeerChannel); ok {
				channels[-channelOffset-p.ChannelID] = &tg.InputChannel{ChannelID: p.ChannelID, AccessHash: p.AccessHash}
			}
		}
		if err := it.Err(); err != nil {
			return err
		}
		next := map[int64]time.Time{}
		for ctx.Err() == nil {
			now := time.Now()
			candidates, err := b.db.JoinReviewCandidates(now.Add(-joinMessageDeleteWindow), policy.JoinReviewMinID, window)
			if err != nil {
				log.Printf("[Join review] %v", err)
			}
			byChat := map[int64]map[int]db.Message{}
			for _, m := range candidates {
				if m.ChatID == b.cfg.ModerationGroupID || channels[m.ChatID] == nil {
					continue
				}
				if byChat[m.ChatID] == nil {
					byChat[m.ChatID] = map[int]db.Message{}
				}
				byChat[m.ChatID][m.MessageID] = m
			}
			delay := 5 * time.Second
			for chatID, messages := range byChat {
				// Poll promptly for fresh joins, then less frequently for delayed deletions.
				fresh := false
				for _, m := range messages {
					if now.Sub(m.CreatedAt) < time.Minute {
						fresh = true
						break
					}
				}
				if !fresh && now.Before(next[chatID]) {
					continue
				}
				next[chatID] = now.Add(5 * time.Minute)
				req := &tg.ChannelsGetAdminLogRequest{Channel: channels[chatID], Limit: 100}
				req.SetEventsFilter(tg.ChannelAdminLogEventsFilter{Delete: true})
				page, err := api.ChannelsGetAdminLog(ctx, req)
				if err != nil {
					log.Printf("[Join review] admin log unavailable for chat %d: %v", chatID, err)
					if wait, ok := tgerr.AsFloodWait(err); ok {
						delay = wait + time.Second
						break
					}
					continue
				}
				b.checkJoinDeletes(messages, page)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		return ctx.Err()
	})
	if err != nil && ctx.Err() == nil {
		log.Printf("[Join review] watcher stopped: %v", err)
	}
}

func (b *Bot) checkJoinDeletes(messages map[int]db.Message, page *tg.ChannelsAdminLogResults) {
	premium := map[int64]bool{}
	for _, entry := range page.Users {
		if user, ok := entry.(*tg.User); ok && !user.Bot && !user.Deleted {
			premium[user.ID] = user.Premium
		}
	}
	for _, event := range page.Events {
		action, ok := event.Action.(*tg.ChannelAdminLogEventActionDeleteMessage)
		if !ok || !premium[event.UserID] {
			continue
		}
		deleted, ok := action.Message.(*tg.Message)
		if !ok || deleted.EditDate != 0 || deleted.FwdFrom.Date != 0 || deleted.Media != nil {
			continue
		}
		m, ok := messages[deleted.ID]
		author, isUser := deleted.FromID.(*tg.PeerUser)
		peer, isChannel := deleted.PeerID.(*tg.PeerChannel)
		if !ok || !isUser || !isChannel || -channelOffset-peer.ChannelID != m.ChatID ||
			author.UserID != m.UserID || event.UserID != m.UserID || deleted.Message != m.Text ||
			int64(deleted.Date) != m.CreatedAt.Unix() || event.Date < deleted.Date {
			continue
		}
		user, err := b.db.GetUserByID(m.UserID)
		if err != nil || user == nil || user.IsBanned || user.IsBot || user.IsAdmin || user.Reputation >= 100 || user.UserID == b.superAdminID() {
			continue
		}
		b.enforceJoinDelete(user, &m)
	}
}

// Keep this action local to the supergroup whose admin log supplied evidence.
// A resolved flag prevents replay after restart or a moderator's later unban.
func (b *Bot) enforceJoinDelete(user *db.User, m *db.Message) {
	flag, err := b.db.GetLatestFlaggedPost(m.ChatID, m.MessageID)
	if err != nil || (flag != nil && (flag.Status != "pending" || flag.UserID != user.UserID)) {
		return
	}
	member, err := b.GetChatMember(tgbotapi.GetChatMemberConfig{ChatConfigWithUser: tgbotapi.ChatConfigWithUser{ChatID: m.ChatID, UserID: m.UserID}})
	if err != nil || (member.Status != "member" && member.Status != "restricted" && member.Status != "left") {
		return
	}
	b.recordUserMetadata(user, "", true)
	const reason = "join_review: suspected automated verification bypass"
	// BanChatMember with revoke_messages removes all their posts in this supergroup.
	if _, err := b.Request(tgbotapi.BanChatMemberConfig{
		ChatMemberConfig: tgbotapi.ChatMemberConfig{ChatID: m.ChatID, UserID: m.UserID},
		RevokeMessages:   true,
	}); err != nil {
		log.Printf("[Join review] ban failed: %v", err)
		return
	}
	b.DeleteShieldyMessagesForUser(m.ChatID, m.UserID, user.Username)
	notices, err := b.db.GetUserJoinMessageCleanups(time.Now(), joinMessageDeleteWindow, m.UserID)
	if err != nil {
		log.Printf("[Join review] fetching join notices: %v", err)
	}
	for _, notice := range notices {
		if notice.ChatID == m.ChatID {
			if err := b.deleteJoinMessage(m.ChatID, int(notice.JoinMessageID)); err != nil {
				log.Printf("[Join review] deleting notice: %v", err)
			}
		}
	}
	if flag == nil {
		flag, err = b.db.CreateResolvedFlaggedPost(m.ChatID, m.MessageID, m.UserID, reason, "banned", 0)
	} else {
		_, err = b.db.Exec(`UPDATE flagged_posts SET status='banned',reason=?,resolved_at=?,resolved_by=0 WHERE id=? AND status='pending'`, reason, time.Now(), flag.ID)
	}
	if err != nil {
		log.Printf("[Join review] saving moderation record: %v", err)
	}
	if err := b.sendBanAlert(m.ChatID, user, m, reason, flag); err != nil {
		log.Printf("[Join review] alert: %v", err)
	}
}
