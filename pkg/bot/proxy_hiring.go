package bot

import (
	"log"
	"slices"
	"time"

	"github.com/angch/gogcbot/pkg/db"
	"github.com/angch/gogcbot/pkg/detector"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

const proxyHiringReason = "Detection trigger (proxy_hiring): recruiting, candidate substitution, and corroborating terms"

func (b *Bot) handleProxyHiring(user *db.User, msg *db.Message, original bool) bool {
	if !b.cfg.Detector.ProxyHiring.Enabled || user.IsBot {
		return false
	}
	matcher := b.Detector().ProxyHiringMatcher()
	if matcher == nil {
		return false
	}
	group, err := b.db.GetGroup(msg.ChatID)
	if err != nil || group == nil || !group.IsMonitored {
		return false
	}

	history, err := b.db.GetRecentUserMessages(user.UserID, detector.ProxyHiringMaxBurstPosts+1)
	if err != nil {
		log.Printf("[Proxy Hiring] Could not load posting history: %v", err)
		return false
	}
	burst := matcher.EvaluateBurst(*msg, history)
	ids := burst.MatchingMessageIDs()
	if !burst.Evidence.Matched() || !slices.Contains(ids, msg.MessageID) {
		return false
	}
	reason := proxyHiringReason
	if burst.Evidence.RemoteHiringBait {
		if msg.HasLinks {
			return false
		}
		reason = "Detection trigger (remote_hiring_bait): low-barrier remote offer with short hours, monthly pay, and conflicting location claims"
	}
	latestFlag, err := b.db.GetLatestFlaggedPost(msg.ChatID, msg.MessageID)
	if err != nil {
		return false
	}
	if latestFlag != nil && latestFlag.Status == "banned" {
		return true
	}
	for _, id := range ids {
		approved, err := b.db.HasApprovedFlag(msg.ChatID, id)
		if err != nil || approved {
			return false
		}
	}

	joins, err := b.db.GetUserJoins(user.UserID, 0)
	var firstJoin time.Time
	if err == nil {
		for _, join := range joins {
			if join.ChatID == msg.ChatID && !join.JoinedAt.IsZero() &&
				(firstJoin.IsZero() || join.JoinedAt.Before(firstJoin)) {
				firstJoin = join.JoinedAt
			}
		}
	}
	now := time.Now()
	// Require a recent first sighting as well as a recent join, so a rejoin after
	// retention has expired cannot make an established account look new.
	historyComplete := original && err == nil && len(history) <= detector.ProxyHiringMaxBurstPosts &&
		!user.CreatedAt.IsZero() && !user.CreatedAt.After(now) && now.Sub(user.CreatedAt) <= detector.ProxyHiringMaxJoinAge
	if !burst.KickEligible(detector.ProxyHiringKickContext{
		FirstJoinAt: firstJoin, EvaluatedAt: now, HistoryComplete: historyComplete,
		MinRecentUserID: b.cfg.Detector.ProxyHiring.MinRecentUserID,
	}) || !b.kickProxyHiringPoster(msg.ChatID, user.UserID) {
		b.ExecuteActions(msg.ChatID, user, msg, []detector.Action{
			{Type: detector.ActionFlagMessage, Reason: reason},
		})
		return true
	}

	for _, id := range ids {
		if err := b.DeleteGroupMessage(msg.ChatID, id); err != nil {
			log.Printf("[Proxy Hiring] Could not delete offer post %d in chat %d: %v", id, msg.ChatID, err)
		}
	}
	b.deleteProxyHiringJoinNotices(user.UserID, msg.ChatID)
	for _, id := range ids {
		flag, err := b.db.GetLatestFlaggedPost(msg.ChatID, id)
		if err == nil && flag != nil && flag.Status == "pending" {
			err = b.db.ResolveFlaggedPost(flag.ID, "banned", 0)
		}
		if err != nil {
			log.Printf("[Proxy Hiring] Could not resolve the offer review: %v", err)
		}
	}
	flag, err := b.db.CreateResolvedFlaggedPost(msg.ChatID, msg.MessageID, user.UserID, reason, "banned", 0)
	if err != nil {
		log.Printf("[Proxy Hiring] Could not record the kick-ban: %v", err)
	}
	if err := b.sendBanAlert(msg.ChatID, user, msg, reason, flag); err != nil {
		log.Printf("[Proxy Hiring] Could not send ban alert: %v", err)
	}
	return true
}

func (b *Bot) kickProxyHiringPoster(chatID, userID int64) bool {
	memberConfig := tgbotapi.ChatMemberConfig{ChatID: chatID, UserID: userID}
	member, err := b.GetChatMember(tgbotapi.GetChatMemberConfig{
		ChatConfigWithUser: tgbotapi.ChatConfigWithUser{ChatID: chatID, UserID: userID},
	})
	if err != nil || (member.Status != "member" && member.Status != "restricted") {
		return false
	}
	response, err := b.Request(tgbotapi.BanChatMemberConfig{ChatMemberConfig: memberConfig})
	if err != nil || response == nil || !response.Ok {
		log.Printf("[Proxy Hiring] Kick-ban was not confirmed in chat %d: %v", chatID, err)
		return false
	}
	return true
}

func (b *Bot) deleteProxyHiringJoinNotices(userID, chatID int64) {
	notices, err := b.db.GetUserJoinMessageCleanups(time.Now(), joinMessageDeleteWindow, userID)
	if err != nil {
		log.Printf("[Proxy Hiring] Could not load join notices: %v", err)
		return
	}
	for _, notice := range notices {
		if notice.ChatID == chatID {
			if err := b.deleteJoinMessage(chatID, int(notice.JoinMessageID)); err != nil {
				log.Printf("[Proxy Hiring] Could not delete join notice %d in chat %d: %v", notice.JoinMessageID, chatID, err)
			}
		}
	}
}
