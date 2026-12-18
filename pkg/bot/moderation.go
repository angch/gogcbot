package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/angch/gogcbot/pkg/db"
	"github.com/angch/gogcbot/pkg/detector"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

type BotPermissions struct {
	IsAdmin            bool
	CanDeleteMessages  bool
	CanRestrictMembers bool
	CanPinMessages     bool
	CanInviteUsers     bool
	CanPromoteMembers  bool
}

func (b *Bot) CheckBotPermissions(chatID int64) (*BotPermissions, error) {
	cm, err := b.GetChatMember(tgbotapi.GetChatMemberConfig{
		ChatConfigWithUser: tgbotapi.ChatConfigWithUser{
			ChatID: chatID,
			UserID: b.botUser.ID,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get bot chat member status: %w", err)
	}

	p := &BotPermissions{
		IsAdmin:            cm.Status == "administrator" || cm.Status == "creator",
		CanDeleteMessages:  cm.CanDeleteMessages,
		CanRestrictMembers: cm.CanRestrictMembers,
		CanPinMessages:     cm.CanPinMessages,
		CanInviteUsers:     cm.CanInviteUsers,
		CanPromoteMembers:  cm.CanPromoteMembers,
	}

	return p, nil
}

func (b *Bot) SendModAlert(flag *db.FlaggedPost, msg *db.Message, user *db.User, groupTitle string) error {
	modGroupID := b.cfg.ModerationGroupID
	if modGroupID == 0 {
		log.Printf("[Bot] Warning: ModerationGroupID not set. Cannot send flag alert for post ID %d in chat %d", msg.MessageID, msg.ChatID)
		return nil
	}

	totalUserMsgs, _ := b.db.GetUserMessageCount(user.UserID)

	header := "🚨 **FLAGGED POST REVIEW**"
	if strings.Contains(flag.Reason, "[Auto-Removed]") {
		header = "🚨 **FLAGGED & AUTO-REMOVED POST REVIEW**\n*(Message was removed from group chat)*"
	}

	stickerSection := ""
	if msg != nil && msg.Sticker != nil {
		stickerSection = FormatStickerDetailsMarkdown(msg.Sticker)
		log.Printf("[Flagged Post Sticker Signals] FlagID: %d | ChatID: %d | MsgID: %d | UserID: %d | Pack: %q | Emoji: %q | Dimensions: %dx%d (Width: %d, Height: %d) | FileID: %q | UniqueID: %q | Size: %d bytes | (Captured for LLM vision inspection)",
			flag.ID, msg.ChatID, msg.MessageID, user.UserID, msg.Sticker.SetName, msg.Sticker.Emoji, msg.Sticker.Width, msg.Sticker.Height, msg.Sticker.Width, msg.Sticker.Height, msg.Sticker.FileID, msg.Sticker.FileUniqueID, msg.Sticker.FileSize)
	}

	text := fmt.Sprintf(
		"%s\n\n"+
			"📌 **Reason**: `%s`\n\n"+
			"👤 **Poster**: %s (@%s)\n"+
			"🆔 **User ID**: `%d`\n"+
			"⭐ **Reputation**: `%d` | ⚠️ **Warns**: `%d` | 💬 **Logged Posts**: `%d`\n\n"+
			"👥 **Group**: %s (`%d`)\n"+
			"🆔 **Message ID**: `%d`\n"+
			"🕒 **Time**: `%s`\n\n"+
			"📝 **Message Snippet**:\n```\n%s\n```%s",
		header,
		escapeMarkdown(flag.Reason),
		escapeMarkdown(user.FirstName+" "+user.LastName),
		escapeMarkdown(user.Username),
		user.UserID,
		user.Reputation,
		user.WarnCount,
		totalUserMsgs,
		escapeMarkdown(groupTitle),
		msg.ChatID,
		msg.MessageID,
		flag.FlaggedAt.Format("2006-01-02 15:04:05 MST"),
		truncateText(msg.Text, 500),
		stickerSection,
	)

	keyboard := tgbotapi.NewInlineKeyboardMarkup(
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("✅ Approve (+5)", fmt.Sprintf("mod:approve:%d", flag.ID)),
			tgbotapi.NewInlineKeyboardButtonData("🗑️ Delete (-10)", fmt.Sprintf("mod:delete:%d", flag.ID)),
		),
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("⚠️ Delete & Warn (-20)", fmt.Sprintf("mod:warn:%d", flag.ID)),
			tgbotapi.NewInlineKeyboardButtonData("🔇 Mute 24h (-30)", fmt.Sprintf("mod:mute:%d", flag.ID)),
		),
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("🚫 Ban User (-50)", fmt.Sprintf("mod:ban:%d", flag.ID)),
			tgbotapi.NewInlineKeyboardButtonData("📜 History", fmt.Sprintf("mod:history:%d", flag.ID)),
		),
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("➕ Rep +10", fmt.Sprintf("mod:rep_plus:%d", flag.ID)),
			tgbotapi.NewInlineKeyboardButtonData("➖ Rep -10", fmt.Sprintf("mod:rep_minus:%d", flag.ID)),
			tgbotapi.NewInlineKeyboardButtonData("❌ Dismiss", fmt.Sprintf("mod:dismiss:%d", flag.ID)),
		),
	)

	msgConfig := tgbotapi.NewMessage(modGroupID, text)
	msgConfig.ParseMode = tgbotapi.ModeMarkdown
	msgConfig.ReplyMarkup = keyboard

	sentMsg, err := b.Send(msgConfig)
	if err != nil {
		// Fallback without markdown formatting if markdown parsing fails
		msgConfig.ParseMode = ""
		sentMsg, err = b.Send(msgConfig)
		if err != nil {
			return fmt.Errorf("failed to send mod alert: %w", err)
		}
	}

	// Record mod group message ID in flagged_posts table
	return b.db.UpdateFlagModMessageID(flag.ID, sentMsg.MessageID)
}

// FormatStickerDetailsMarkdown formats sticker metadata into a structured markdown block
// for moderation review alerts, capturing pack name, dimensions, format, and file IDs.
func FormatStickerDetailsMarkdown(s *db.StickerInfo) string {
	if s == nil {
		return ""
	}
	packName := s.SetName
	if packName == "" {
		packName = "(none / custom in-app editor)"
	}
	emojiStr := s.Emoji
	if emojiStr == "" {
		emojiStr = "(none)"
	}
	formatStr := "Static (WebP)"
	if s.IsAnimated {
		formatStr = "Animated (TGS/Lottie)"
	} else if s.IsVideo {
		formatStr = "Video (WebM)"
	}

	cleanPackName := strings.ReplaceAll(packName, "`", "'")
	cleanFileID := strings.ReplaceAll(s.FileID, "`", "'")
	cleanUniqueID := strings.ReplaceAll(s.FileUniqueID, "`", "'")

	var sb strings.Builder
	sb.WriteString("\n\n🎨 **Sticker Details**:\n")
	sb.WriteString(fmt.Sprintf("• **Pack Name**: `%s`\n", cleanPackName))
	sb.WriteString(fmt.Sprintf("• **Emoji**: %s\n", emojiStr))
	sb.WriteString(fmt.Sprintf("• **Dimensions**: `%dx%d` (Width: %d, Height: %d)\n", s.Width, s.Height, s.Width, s.Height))
	sb.WriteString(fmt.Sprintf("• **Format**: `%s`\n", formatStr))
	if cleanFileID != "" {
		sb.WriteString(fmt.Sprintf("• **File ID**: `%s`\n", cleanFileID))
	}
	if cleanUniqueID != "" {
		sb.WriteString(fmt.Sprintf("• **Unique ID**: `%s`\n", cleanUniqueID))
	}
	if s.FileSize > 0 {
		sb.WriteString(fmt.Sprintf("• **File Size**: `%d bytes`\n", s.FileSize))
	}
	sb.WriteString("*(Captured for moderation signals and future LLM vision inspection)*")
	return sb.String()
}

func (b *Bot) DeleteGroupMessage(chatID int64, messageID int) error {
	if chatID >= 0 || messageID <= 0 {
		return nil
	}
	deleteMsgConfig := tgbotapi.NewDeleteMessage(chatID, messageID)
	_, err := b.Request(deleteMsgConfig)
	if err != nil {
		if isNonFatalDeleteError(err) {
			log.Printf("[Bot] Message %d delete in chat %d reported non-fatal status (%v), treating as success", messageID, chatID, err)
			return nil
		}
		return fmt.Errorf("telegram delete error: %w", err)
	}
	return nil
}

func isNonFatalDeleteError(err error) bool {
	if err == nil {
		return false
	}
	errStr := strings.ToLower(err.Error())
	return strings.Contains(errStr, "message to delete not found") ||
		strings.Contains(errStr, "message can't be deleted") ||
		strings.Contains(errStr, "message_id_invalid") ||
		isNonFatalBanError(err)
}

// DeleteRecentMessagesForUser retrieves all recent recorded messages for a user from the database
// and deletes them from Telegram across monitored groups and the specified chats.
// This ensures forwarded messages (which Telegram's server-side banChatMember revoke_messages=true often misses)
// and all historical posts by the banned user are explicitly purged.
// In addition, if a message was forwarded from a chat/channel, the original message is also deleted.
func (b *Bot) DeleteRecentMessagesForUser(userID int64, currentChatID ...int64) {
	msgs, err := b.db.GetRecentUserMessages(userID, 50)
	if err != nil {
		log.Printf("[Bot Error] Failed to retrieve recent messages for user %d: %v", userID, err)
		return
	}
	for _, m := range msgs {
		if m.ChatID < 0 && m.MessageID > 0 {
			log.Printf("[Bot Action] Deleting recent message %d in chat %d for banned user %d", m.MessageID, m.ChatID, userID)
			if err := b.DeleteGroupMessage(m.ChatID, m.MessageID); err != nil {
				log.Printf("[Bot Error] Failed to delete message %d in chat %d for banned user %d: %v", m.MessageID, m.ChatID, userID, err)
			}
		}
		// If this was a forwarded message, also delete the original message only if owned by the banned user
		if m.ForwardFromMsgID > 0 {
			b.deleteForwardedOriginalIfOwned(m.ChatID, m.ForwardFromChatID, m.ForwardFromMsgID, userID)
		}
	}
}

func (b *Bot) deleteForwardedOriginalIfOwned(chatID, fwdChatID int64, fwdMsgID int, userID int64) {
	if fwdMsgID <= 0 || b.db == nil {
		return
	}
	origChatID := fwdChatID
	if origChatID == 0 {
		origChatID = chatID
	}
	if origChatID >= 0 {
		return
	}
	origMsg, err := b.db.GetMessage(origChatID, fwdMsgID)
	if err != nil || origMsg == nil || origMsg.UserID != userID {
		return
	}
	log.Printf("[Bot Action] Deleting original message %d in chat %d that was forwarded by banned user %d", fwdMsgID, origChatID, userID)
	if err := b.DeleteGroupMessage(origChatID, fwdMsgID); err != nil {
		log.Printf("[Bot Error] Non-fatal: failed to delete original forwarded message %d in chat %d: %v", fwdMsgID, origChatID, err)
	}
}

// isProtectedUser checks if a user is an admin or whitelisted user exempt from recursive bans.
func (b *Bot) isProtectedUser(userID int64) bool {
	if b.cfg.SuperAdminID != 0 && userID == b.cfg.SuperAdminID {
		return true
	}
	user, err := b.db.GetUserByID(userID)
	if err == nil && user != nil {
		if user.IsAdmin || user.Reputation >= 100 {
			return true
		}
	}
	return false
}

func isNonFatalBanError(err error) bool {
	if err == nil {
		return false
	}
	errStr := strings.ToLower(err.Error())
	return strings.Contains(errStr, "user_not_participant") ||
		strings.Contains(errStr, "usernotparticipant") ||
		strings.Contains(errStr, "user not participant") ||
		strings.Contains(errStr, "can't ban members in private chats") ||
		strings.Contains(errStr, "cannot ban members in private chats") ||
		strings.Contains(errStr, "participant_id_invalid") ||
		strings.Contains(errStr, "user not found")
}

func (b *Bot) MuteUserInGroup(chatID int64, userID int64, duration time.Duration) error {
	if chatID >= 0 {
		return nil
	}
	untilDate := time.Now().Add(duration).Unix()
	// Restrict send messages
	restrictConfig := tgbotapi.RestrictChatMemberConfig{
		ChatMemberConfig: tgbotapi.ChatMemberConfig{
			ChatID: chatID,
			UserID: userID,
		},
		UntilDate: untilDate,
		Permissions: &tgbotapi.ChatPermissions{
			CanSendMessages:       false,
			CanSendMediaMessages:  false,
			CanSendPolls:          false,
			CanSendOtherMessages:  false,
			CanAddWebPagePreviews: false,
		},
	}

	_, err := b.Request(restrictConfig)
	if err != nil {
		if isNonFatalBanError(err) {
			log.Printf("[Bot] User %d mute in chat %d reported non-fatal status (%v), treating as success", userID, chatID, err)
			return nil
		}
		return err
	}
	return nil
}

func (b *Bot) BanUserInGroup(chatID int64, userID int64) error {
	if chatID >= 0 {
		return nil
	}
	banConfig := tgbotapi.BanChatMemberConfig{
		ChatMemberConfig: tgbotapi.ChatMemberConfig{
			ChatID: chatID,
			UserID: userID,
		},
		RevokeMessages: true,
	}

	_, err := b.Request(banConfig)
	if err != nil {
		if isNonFatalBanError(err) {
			log.Printf("[Bot] User %d ban in chat %d reported non-fatal status (%v), treating as success", userID, chatID, err)
			return nil
		}
		return fmt.Errorf("telegram ban error: %w", err)
	}
	return nil
}

func (b *Bot) BanUserAcrossAllGroups(userID int64, currentChatID ...int64) error {
	var errs []string

	// Recursively collect all associated users and invited bots
	associatedIDs, err := b.db.GetRecursiveAssociatedUserIDs(userID)
	if err != nil || len(associatedIDs) == 0 {
		associatedIDs = []int64{userID}
	}

	chatIDs := make(map[int64]bool)
	for _, cid := range currentChatID {
		if cid < 0 {
			chatIDs[cid] = true
		}
	}

	groups, err := b.db.GetMonitoredGroups()
	if err == nil {
		for _, g := range groups {
			if g.ChatID < 0 {
				chatIDs[g.ChatID] = true
			}
		}
	}

	for _, targetID := range associatedIDs {
		// Never ban SuperAdmin
		if b.cfg.SuperAdminID != 0 && targetID == b.cfg.SuperAdminID {
			log.Printf("[Bot] Skipping ban for SuperAdmin %d", targetID)
			continue
		}
		// For recursively associated accounts (other than the root target being explicitly banned),
		// do not ban protected/admin/whitelisted users or group admins.
		if targetID != userID {
			if b.isProtectedUser(targetID) {
				log.Printf("[Bot] Skipping recursive ban for protected user %d", targetID)
				continue
			}
			isGroupAdm := false
			for cid := range chatIDs {
				if cid < 0 && b.IsUserAdminInChat(cid, targetID) {
					isGroupAdm = true
					break
				}
			}
			if isGroupAdm {
				log.Printf("[Bot] Skipping recursive ban for group admin %d", targetID)
				continue
			}
		}

		log.Printf("[Bot] Recursively banning user/bot %d across all groups (triggered by user %d)", targetID, userID)

		// Explicitly delete all recent messages from this user/bot in DB across groups
		// This also purges forwarded messages and the original messages they forwarded
		b.DeleteRecentMessagesForUser(targetID, currentChatID...)

		_ = b.db.SetUserBanned(targetID, true)
		var banWg sync.WaitGroup
		var errsMu sync.Mutex
		delay := time.Duration(b.cfg.Shieldy.RecheckDelayMinutes) * time.Minute
		if delay <= 0 {
			delay = 6 * time.Minute
		}
		for cid := range chatIDs {
			chatID := cid
			banWg.Add(1)
			go func() {
				defer banWg.Done()
				b.DeleteShieldyMessagesForUser(chatID, targetID, "")
				if err := b.BanUserInGroup(chatID, targetID); err != nil {
					log.Printf("[Bot] Failed to ban user/bot %d in chat %d: %v", targetID, chatID, err)
					errsMu.Lock()
					errs = append(errs, fmt.Sprintf("chat %d (%v)", chatID, err))
					errsMu.Unlock()
				} else {
					b.ScheduleBanRecheck(chatID, targetID, delay)
				}
			}()
		}
		banWg.Wait()
		b.deleteJoinMessagesForBannedUser(targetID)
	}

	if len(errs) > 0 {
		return fmt.Errorf("failed to kick in some chats: %s", strings.Join(errs, "; "))
	}
	return nil
}

// ScheduleBanRecheck schedules a delayed check (e.g. 6 minutes) to verify if Shieldy or Telegram
// modified a permanent ban into a timed ban. If so, it re-issues the permanent ban.
func (b *Bot) ScheduleBanRecheck(chatID int64, userID int64, delay time.Duration) {
	if chatID >= 0 {
		return
	}
	key := cacheKey{chatID: chatID, userID: userID}
	b.banRecheckMu.Lock()
	if b.pendingBanRecheck == nil {
		b.pendingBanRecheck = make(map[cacheKey]struct{})
	}
	if _, exists := b.pendingBanRecheck[key]; exists {
		b.banRecheckMu.Unlock()
		return
	}
	b.pendingBanRecheck[key] = struct{}{}
	b.banRecheckMu.Unlock()

	ctx := b.getLifecycleCtx()
	b.bgWg.Add(1)
	go func() {
		defer b.bgWg.Done()
		defer func() {
			b.banRecheckMu.Lock()
			delete(b.pendingBanRecheck, key)
			b.banRecheckMu.Unlock()
		}()
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		user, err := b.db.GetUserByID(userID)
		if err != nil || user == nil || !user.IsBanned {
			log.Printf("[Ban Recheck] User %d is no longer marked as banned in DB, skipping recheck", userID)
			return
		}

		cm, err := b.GetChatMember(tgbotapi.GetChatMemberConfig{
			ChatConfigWithUser: tgbotapi.ChatConfigWithUser{
				ChatID: chatID,
				UserID: userID,
			},
		})
		if err != nil {
			log.Printf("[Ban Recheck Error] Failed to get chat member status for user %d in chat %d: %v", userID, chatID, err)
			return
		}

		// Detect if ban was changed:
		// Permanent ban in Telegram has Status == "kicked" AND UntilDate == 0.
		// If Status != "kicked" OR UntilDate != 0, Shieldy or Telegram changed the ban to a timed ban or restriction.
		banChanged := cm.Status != "kicked" || cm.UntilDate != 0
		if banChanged {
			log.Printf("[Ban Recheck Alert] Ban for user %d in chat %d was changed by Shieldy/Telegram (Status: %s, UntilDate: %d). Reissuing permanent ban...",
				userID, chatID, cm.Status, cm.UntilDate)

			if err := b.BanUserInGroup(chatID, userID); err != nil {
				log.Printf("[Ban Recheck Error] Failed to reissue ban for user %d in chat %d: %v", userID, chatID, err)
			} else {
				log.Printf("[Ban Recheck Success] Reissued permanent ban for user %d in chat %d", userID, chatID)
			}
		} else {
			log.Printf("[Ban Recheck] User %d in chat %d remains permanently banned (Status: %s)", userID, chatID, cm.Status)
		}
	}()
}

func (b *Bot) UnbanUserInGroup(chatID int64, userID int64) error {
	if chatID >= 0 {
		_ = b.db.SetUserBanned(userID, false)
		return nil
	}
	unbanConfig := tgbotapi.UnbanChatMemberConfig{
		ChatMemberConfig: tgbotapi.ChatMemberConfig{
			ChatID: chatID,
			UserID: userID,
		},
		OnlyIfBanned: true,
	}

	_, err := b.Request(unbanConfig)
	if err != nil && isNonFatalBanError(err) {
		err = nil
	}
	// Unconditionally clear banned flag in DB even if Telegram reports user is already unbanned
	_ = b.db.SetUserBanned(userID, false)
	return err
}

func (b *Bot) UnbanUserAcrossAllGroups(userID int64, currentChatID ...int64) error {
	chatIDs := make(map[int64]bool)
	for _, cid := range currentChatID {
		if cid < 0 {
			chatIDs[cid] = true
		}
	}

	groups, err := b.db.GetMonitoredGroups()
	if err == nil {
		for _, g := range groups {
			if g.ChatID < 0 {
				chatIDs[g.ChatID] = true
			}
		}
	}

	for cid := range chatIDs {
		_ = b.UnbanUserInGroup(cid, userID)
	}

	_ = b.db.SetUserBanned(userID, false)

	// Restore user reputation to at least FlagThreshold + 10 (or 50) if currently low/negative
	user, err := b.db.GetUserByID(userID)
	if err == nil && user != nil && user.Reputation <= b.cfg.Reputation.FlagThreshold {
		targetRep := b.cfg.Reputation.FlagThreshold + 10
		if targetRep < 50 {
			targetRep = 50
		}
		_ = b.db.SetReputation(userID, targetRep, "Unbanned & reputation restored", userID)
	}

	return nil
}

func (b *Bot) PromoteUserInBot(userID int64) error {
	return b.db.SetUserAdmin(userID, true)
}

func (b *Bot) DemoteUserInBot(userID int64) error {
	return b.db.SetUserAdmin(userID, false)
}

func escapeMarkdown(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "_", "\\_")
	s = strings.ReplaceAll(s, "*", "\\*")
	s = strings.ReplaceAll(s, "`", "\\`")
	s = strings.ReplaceAll(s, "[", "\\[")
	return s
}

func truncateText(text string, maxLen int) string {
	text = strings.ToValidUTF8(text, "")
	runes := []rune(text)
	if maxLen <= 0 || len(runes) <= maxLen {
		return text
	}
	return string(runes[:maxLen]) + "..."
}

// SendTriggerBanAlert sends a notification message to the management monitoring channel (b.cfg.ModerationGroupID)
// whenever a user ban is triggered by an automated detection trigger.
func (b *Bot) SendTriggerBanAlert(chatID int64, user *db.User, msg *db.Message, reason string) error {
	if user == nil {
		return nil
	}
	return b.sendBanAlert(chatID, user, msg, reason, nil)
}

// An asynchronous rule may have already resolved a pending review.
func (b *Bot) sendBanAlert(chatID int64, user *db.User, msg *db.Message, reason string, flag *db.FlaggedPost) error {
	modGroupID := b.cfg.ModerationGroupID
	if modGroupID == 0 {
		log.Printf("[Bot] Warning: ModerationGroupID not set. Cannot send trigger ban alert for user %d in chat %d", user.UserID, chatID)
		return nil
	}

	groupTitle := fmt.Sprintf("Chat %d", chatID)
	if chatID == 0 {
		groupTitle = "All Monitored Groups"
	} else if group, err := b.db.GetGroup(chatID); err == nil && group != nil && group.Title != "" {
		groupTitle = group.Title
	}

	totalUserMsgs, _ := b.db.GetUserMessageCount(user.UserID)

	userDisplayName := strings.TrimSpace(user.FirstName + " " + user.LastName)
	if userDisplayName == "" {
		userDisplayName = fmt.Sprintf("User %d", user.UserID)
	}

	usernameStr := user.Username
	if usernameStr == "" {
		usernameStr = "none"
	}

	msgID := 0
	msgContent := ""
	if msg != nil {
		msgID = msg.MessageID
		msgContent = msg.Text
	}
	if strings.TrimSpace(msgContent) == "" {
		if msg != nil && msg.HasMedia {
			msgContent = "[Media message]"
		} else {
			msgContent = "(empty message)"
		}
	} else {
		msgContent = truncateText(msgContent, 1500)
	}

	stickerSection := ""
	if msg != nil && msg.Sticker != nil {
		stickerSection = FormatStickerDetailsMarkdown(msg.Sticker)
		log.Printf("[Trigger Ban Sticker Signals] ChatID: %d | MsgID: %d | UserID: %d | Pack: %q | Emoji: %q | Dimensions: %dx%d (Width: %d, Height: %d) | FileID: %q | UniqueID: %q | Size: %d bytes | (Captured for LLM vision inspection)",
			chatID, msgID, user.UserID, msg.Sticker.SetName, msg.Sticker.Emoji, msg.Sticker.Width, msg.Sticker.Height, msg.Sticker.Width, msg.Sticker.Height, msg.Sticker.FileID, msg.Sticker.FileUniqueID, msg.Sticker.FileSize)
	}

	text := fmt.Sprintf(
		"🚫 **TRIGGER BAN EXECUTED**\n\n"+
			"📌 **Reason**: `%s`\n\n"+
			"👤 **User**: %s (@%s)\n"+
			"🆔 **User ID**: `%d`\n"+
			"⭐ **Reputation**: `%d` | ⚠️ **Warns**: `%d` | 💬 **Logged Posts**: `%d`\n\n"+
			"👥 **Group**: %s (`%d`)\n"+
			"🆔 **Message ID**: `%d`\n"+
			"🕒 **Time**: `%s`\n\n"+
			"📝 **Message Snippet**:\n```\n%s\n```%s",
		escapeMarkdown(reason),
		escapeMarkdown(userDisplayName),
		escapeMarkdown(usernameStr),
		user.UserID,
		user.Reputation,
		user.WarnCount,
		totalUserMsgs,
		escapeMarkdown(groupTitle),
		chatID,
		msgID,
		time.Now().Format("2006-01-02 15:04:05 MST"),
		msgContent,
		stickerSection,
	)

	msgConfig := tgbotapi.NewMessage(modGroupID, text)
	msgConfig.ParseMode = tgbotapi.ModeMarkdown

	keyboard := tgbotapi.NewInlineKeyboardMarkup(
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("🏷️ Add to Known Bad", fmt.Sprintf("mod:add_bad:%d", user.UserID)),
		),
	)
	msgConfig.ReplyMarkup = keyboard

	sentMsg, err := b.Send(msgConfig)
	if err != nil {
		// Fallback without markdown formatting if markdown fails
		msgConfig.ParseMode = ""
		sentMsg, err = b.Send(msgConfig)
		if err != nil {
			log.Printf("[Bot Error] Failed to send trigger ban alert to mod group: %v", err)
			return fmt.Errorf("failed to send trigger ban alert: %w", err)
		}
	}

	// Also log into flagged_posts table as a resolved trigger ban for audit trail in DB
	if msg != nil {
		if flag == nil {
			flag, err = b.db.CreateResolvedFlaggedPost(chatID, msg.MessageID, user.UserID, reason, "banned", 0)
		}
		if err == nil && flag != nil && sentMsg.MessageID != 0 {
			_ = b.db.UpdateFlagModMessageID(flag.ID, sentMsg.MessageID)
		}
	}

	return nil
}

// SendFirstEmptyMessageInfo sends a silent informational message to the moderation channel
// when a brand new user's first recorded message is empty.
func (b *Bot) SendFirstEmptyMessageInfo(chatID int64, msg *db.Message, user *db.User, groupTitle string) error {
	if user == nil || msg == nil {
		return nil
	}
	modGroupID := b.cfg.ModerationGroupID
	if modGroupID == 0 {
		return nil
	}

	userDisplayName := strings.TrimSpace(user.FirstName + " " + user.LastName)
	if userDisplayName == "" {
		userDisplayName = fmt.Sprintf("User %d", user.UserID)
	}

	usernameStr := user.Username
	if usernameStr == "" {
		usernameStr = "none"
	}

	text := fmt.Sprintf(
		"ℹ️ **FIRST MESSAGE SEEN (EMPTY)**\n\n"+
			"👤 **User**: %s (@%s)\n"+
			"🆔 **User ID**: `%d`\n"+
			"⭐ **Reputation**: `%d` | ⚠️ **Warns**: `%d`\n\n"+
			"👥 **Group**: %s (`%d`)\n"+
			"🆔 **Message ID**: `%d`\n"+
			"🕒 **Time**: `%s`\n\n"+
			"ℹ️ *User sent an initial empty message. No moderation penalty applied.*",
		escapeMarkdown(userDisplayName),
		escapeMarkdown(usernameStr),
		user.UserID,
		user.Reputation,
		user.WarnCount,
		escapeMarkdown(groupTitle),
		chatID,
		msg.MessageID,
		msg.CreatedAt.Format("2006-01-02 15:04:05 MST"),
	)

	msgConfig := tgbotapi.NewMessage(modGroupID, text)
	msgConfig.ParseMode = tgbotapi.ModeMarkdown
	msgConfig.DisableNotification = true

	_, err := b.Send(msgConfig)
	if err != nil {
		// Fallback without markdown formatting if markdown fails
		msgConfig.ParseMode = ""
		_, err = b.Send(msgConfig)
		if err != nil {
			log.Printf("[Bot Error] Failed to send first empty message info to mod group: %v", err)
			return fmt.Errorf("failed to send first empty message info: %w", err)
		}
	}
	return nil
}

// ExecuteActions executes a set of actions returned by detection triggers against a chat message and user.
func (b *Bot) ExecuteActions(chatID int64, user *db.User, msg *db.Message, actions []detector.Action) {
	b.executeActions(chatID, user, msg, actions, false)
}

func (b *Bot) executeActions(chatID int64, user *db.User, msg *db.Message, actions []detector.Action, joinMessage bool) {
	if msg == nil || user == nil {
		return
	}
	messageID := msg.MessageID
	hasBanAction := false
	for _, act := range actions {
		if act.Type == detector.ActionBanUser {
			hasBanAction = true
			break
		}
	}
	var strikeWg sync.WaitGroup
	var repActions []detector.Action
	for _, act := range actions {
		switch act.Type {
		case detector.ActionDeleteMessage:
			if joinMessage {
				// The ban path deletes recorded join notices and leaves failures eligible for retry.
				if !hasBanAction && messageID > 0 {
					if err := b.deleteJoinMessage(chatID, messageID); err != nil {
						log.Printf("[Join Cleanup Error] Failed to delete join message %d in chat %d: %v", messageID, chatID, err)
					}
				}
				continue
			}
			strikeWg.Add(1)
			go func(reason string) {
				defer strikeWg.Done()
				if messageID > 0 {
					log.Printf("[Bot Action] Deleting message %d in chat %d (reason: %s)", messageID, chatID, reason)
					if err := b.DeleteGroupMessage(chatID, messageID); err != nil {
						log.Printf("[Bot Action Error] Failed to delete message %d in chat %d: %v", messageID, chatID, err)
					}
				}
				if msg.ForwardFromMsgID > 0 {
					origChat := msg.ForwardFromChatID
					if origChat == 0 {
						origChat = chatID
					}
					if origChat < 0 {
						if origMsg, err := b.db.GetMessage(origChat, msg.ForwardFromMsgID); err == nil && origMsg != nil && origMsg.UserID == user.UserID {
							log.Printf("[Bot Action] Deleting original message %d in chat %d that was forwarded", msg.ForwardFromMsgID, origChat)
							_ = b.DeleteGroupMessage(origChat, msg.ForwardFromMsgID)
						}
					}
				}
			}(act.Reason)

		case detector.ActionBanUser:
			userSnapshot := *user
			strikeWg.Add(1)
			go func(reason string, uCopy db.User) {
				defer strikeWg.Done()
				log.Printf("[Bot Action] Banning user %d across groups (reason: %s)", uCopy.UserID, reason)
				if err := b.BanUserAcrossAllGroups(uCopy.UserID, chatID); err != nil {
					log.Printf("[Bot Action Error] Failed to ban user %d across groups: %v", uCopy.UserID, err)
				}
				b.PurgeUserCachedPhoto(uCopy.UserID, "banned", reason)
				if err := b.SendTriggerBanAlert(chatID, &uCopy, msg, reason); err != nil {
					log.Printf("[Bot Action Error] Failed to send trigger ban alert: %v", err)
				}
				// If kick-ban is due to user profile (not message), delete any Shieldy captcha challenge message
				if detector.IsProfileBanReason(reason) || strings.HasPrefix(msg.Text, "[Trigger]:") {
					b.DeleteShieldyMessagesForUser(chatID, uCopy.UserID, uCopy.Username)
				}
			}(act.Reason, userSnapshot)

		case detector.ActionAdjustReputation:
			repActions = append(repActions, act)

		case detector.ActionFlagMessage:
			if hasBanAction {
				// ActionBanUser already sends a trigger ban alert and logs a resolved entry;
				// skip sending a duplicate pending moderation review card for the same user.
				continue
			}
			if messageID > 0 {
				if hasPending, err := b.db.HasPendingFlag(chatID, messageID); err == nil && hasPending {
					log.Printf("[Bot Action] Message %d in chat %d is already pending moderation review. Skipping duplicate flag.", messageID, chatID)
					continue
				}
			}
			log.Printf("[Bot Action] Flagging message %d in chat %d for moderation review (reason: %s)", messageID, chatID, act.Reason)
			flag, err := b.db.CreateFlaggedPost(chatID, messageID, user.UserID, act.Reason)
			if err != nil {
				if errors.Is(err, db.ErrAlreadyFlagged) {
					log.Printf("[Bot Action] User %d / message %d in chat %d is already pending moderation review. Skipping duplicate alert.", user.UserID, messageID, chatID)
				} else {
					log.Printf("[Bot Action Error] Failed to create flagged post for message %d in chat %d: %v", messageID, chatID, err)
				}
				continue
			}
			if b.moderationGroupID() != 0 {
				groupTitle := fmt.Sprintf("Chat %d", chatID)
				if group, err := b.db.GetGroup(chatID); err == nil && group != nil && group.Title != "" {
					groupTitle = group.Title
				}
				_ = b.SendModAlert(flag, msg, user, groupTitle)
			}
		}
	}
	strikeWg.Wait()
	for _, act := range repActions {
		log.Printf("[Bot Action] Adjusting reputation for user %d by %d (reason: %s)", user.UserID, act.RepDelta, act.Reason)
		newRep, err := b.db.AdjustReputation(user.UserID, act.RepDelta, act.Reason, 0)
		if err != nil {
			log.Printf("[Bot Action Error] Failed to adjust reputation for user %d: %v", user.UserID, err)
		} else {
			user.Reputation = newRep
		}
	}
}

// EvaluateUserContext evaluates registered triggers against user and profile metadata.
func (b *Bot) EvaluateUserContext(user *db.User, profile *db.UserProfile, chatID int64, groupTitle string, isNewUser bool, messageCount int) ([]*detector.TriggerResult, error) {
	if b.Detector() == nil {
		return nil, nil
	}
	tCtx := &detector.TriggerContext{
		User:             user,
		IsPremium:        user.IsPremium || (profile != nil && profile.IsPremium),
		ChatID:           chatID,
		GroupTitle:       groupTitle,
		IsNewUser:        isNewUser,
		UserMessageCount: messageCount,
	}
	if profile != nil {
		tCtx.UserBio = profile.Bio
		tCtx.PersonalChatTitle = profile.PersonalChatTitle
		tCtx.PersonalChatUsername = profile.PersonalChatUsername
		tCtx.BusinessIntro = profile.BusinessIntro
		tCtx.HasPhoto = profile.HasPhoto
		tCtx.PhotoCount = profile.PhotoCount
	}
	if chatID != 0 && user != nil {
		isSec, isMember, pNames := b.CheckSecondaryGroupAndPrimaryMembership(chatID, user.UserID)
		tCtx.IsSecondaryGroup = isSec
		tCtx.IsMemberOfPrimaryGroup = isMember
		tCtx.PrimaryGroupNames = pNames
	}
	results, err := b.Detector().Evaluate(tCtx)
	if err != nil || len(results) > 0 {
		return results, err
	}
	return b.EvaluateProfileRiskFallback(tCtx, profile)
}

// EvaluateProfileRiskFallback runs secondary profile and photo analysis checks
// when a new/low-rep user passed all primary detection triggers.
func (b *Bot) EvaluateProfileRiskFallback(tCtx *detector.TriggerContext, profile *db.UserProfile) ([]*detector.TriggerResult, error) {
	if b.cfg == nil || !b.cfg.Detector.Enabled || !b.cfg.Detector.ProfileRisk.Enabled || tCtx == nil {
		return nil, nil
	}

	trig := detector.NewProfileRiskTrigger(b.cfg.Detector.ProfileRisk)
	if !trig.IsEligible(tCtx) {
		return nil, nil
	}

	if b.cfg.Detector.ProfileRisk.FetchPhoto && tCtx.PhotoAnalysis == nil && profile != nil && (profile.PhotoFileID != "" || profile.PhotoSmallFileID != "") && trig.NeedsPhotoAnalysis(tCtx) {
		isBanned := tCtx.User != nil && tCtx.User.IsBanned
		if analysis := b.analyzeProfilePhotoWithCache(profile, isBanned); analysis != nil {
			tCtx.PhotoAnalysis = analysis
		} else {
			log.Printf("[Profile Risk] Could not download profile photo for user %d", profile.UserID)
		}
	}

	res, err := trig.Evaluate(tCtx)
	if err != nil {
		return nil, err
	}
	if res != nil && res.Triggered {
		return []*detector.TriggerResult{res}, nil
	}
	return nil, nil
}

// DeleteShieldyMessagesForUser retrieves remembered Shieldy challenge messages for a user and deletes them from Telegram.
func (b *Bot) DeleteShieldyMessagesForUser(chatID int64, userID int64, username string) {
	if userID == 0 && username == "" {
		return
	}

	msgs, err := b.db.GetShieldyMessagesForUser(chatID, userID, username)
	if err != nil {
		log.Printf("[Shieldy Error] Failed to retrieve Shieldy messages for user %d in chat %d: %v", userID, chatID, err)
	}

	// Only fall back to unassigned Shieldy messages if there is a single unassigned challenge
	// and at most one recent join in the window, avoiding deleting another user's captcha.
	if len(msgs) == 0 && chatID != 0 {
		if recent, err := b.db.GetRecentShieldyMessages(chatID, 2*time.Minute); err == nil {
			var unassigned []db.ShieldyMessage
			for _, rm := range recent {
				if rm.TargetUserID == 0 && rm.TargetUsername == "" {
					unassigned = append(unassigned, rm)
				}
			}
			if len(unassigned) == 1 {
				if joins, jErr := b.db.GetRecentChatJoins(chatID, 2*time.Minute); jErr == nil && len(joins) <= 1 {
					msgs = append(msgs, unassigned[0])
				}
			}
		}
	}

	for _, sm := range msgs {
		log.Printf("[Shieldy] Deleting Shieldy challenge message %d in chat %d for banned user %d (@%s) (Reason: user profile kick/ban)",
			sm.MessageID, sm.ChatID, userID, username)
		if err := b.DeleteGroupMessage(sm.ChatID, sm.MessageID); err != nil {
			log.Printf("[Shieldy Error] Failed to delete Shieldy message %d in chat %d: %v", sm.MessageID, sm.ChatID, err)
		}
		_ = b.db.DeleteShieldyMessage(sm.ChatID, sm.MessageID)
	}
}

// FormatUserTriggerAlertSnippet constructs a descriptive snippet for trigger alerts
// and moderation review, sanitizing code-block delimiters and including a safely
// encoded JSON profile summary for statistical_profile detections.
func FormatUserTriggerAlertSnippet(triggerID string, user *db.User, profile *db.UserProfile) string {
	var parts []string
	if triggerID != "" {
		parts = append(parts, fmt.Sprintf("[Trigger]: %s", sanitizeCodeBlockText(triggerID)))
	}
	if user != nil {
		displayName := user.DisplayName()
		if displayName == "" {
			displayName = fmt.Sprintf("User %d", user.UserID)
		}
		parts = append(parts, fmt.Sprintf("[Name]: %s", sanitizeCodeBlockText(displayName)))
		if user.Username != "" {
			parts = append(parts, fmt.Sprintf("[Username]: @%s", sanitizeCodeBlockText(user.Username)))
		}
	}
	if profile != nil {
		if profile.Bio != "" {
			parts = append(parts, fmt.Sprintf("[Bio]: %s", sanitizeCodeBlockText(profile.Bio)))
		}
		if profile.PersonalChatTitle != "" || profile.PersonalChatUsername != "" {
			parts = append(parts, fmt.Sprintf("[Personal Channel]: %s (@%s)",
				sanitizeCodeBlockText(profile.PersonalChatTitle),
				sanitizeCodeBlockText(profile.PersonalChatUsername)))
		}
		if profile.BusinessIntro != "" {
			parts = append(parts, fmt.Sprintf("[Business Intro]: %s", sanitizeCodeBlockText(profile.BusinessIntro)))
		}
	}
	if triggerID == "statistical_profile" {
		if encoded := encodeSafeProfileJSON(user, profile); encoded != "" {
			parts = append(parts, fmt.Sprintf("[Profile]: %s", encoded))
		}
	}
	return strings.Join(parts, "\n")
}

// sanitizeCodeBlockText prevents user-controlled strings from breaking out of
// Telegram Markdown ``` code blocks or injecting control characters.
func sanitizeCodeBlockText(s string) string {
	s = strings.ReplaceAll(s, "`", "'")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteRune(' ')
		} else if r < 0x20 || r == 0x7f {
			continue
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func encodeSafeProfileJSON(user *db.User, profile *db.UserProfile) string {
	payload := map[string]any{}
	if user != nil {
		payload["user_id"] = user.UserID
		payload["username"] = user.Username
		payload["name"] = user.DisplayName()
		payload["lang"] = user.LanguageCode
		payload["premium"] = user.IsPremium
		payload["rep"] = user.Reputation
	}
	if profile != nil {
		if profile.Bio != "" {
			payload["bio"] = profile.Bio
		}
		if profile.LanguageCode != "" {
			payload["lang"] = profile.LanguageCode
		}
		if profile.IsPremium {
			payload["premium"] = true
		}
		payload["has_photo"] = profile.HasPhoto
		payload["photo_count"] = profile.PhotoCount
		if profile.PersonalChatTitle != "" {
			payload["channel_title"] = profile.PersonalChatTitle
		}
		if profile.PersonalChatUsername != "" {
			payload["channel_username"] = profile.PersonalChatUsername
		}
		if profile.BusinessIntro != "" {
			payload["business_intro"] = profile.BusinessIntro
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return sanitizeCodeBlockText(string(raw))
}

// RescanMatch records details of a rule match detected during a rescan.
type RescanMatch struct {
	User          db.User           `json:"user"`
	Profile       *db.UserProfile   `json:"profile,omitempty"`
	TriggeredRule string            `json:"triggered_rule"`
	Reason        string            `json:"reason"`
	Actions       []detector.Action `json:"actions,omitempty"`
	ActionSummary string            `json:"action_summary"`
}

// RescanOptions configures parameters for manual or scheduled rescanning of low reputation users.
type RescanOptions struct {
	MaxReputation int           `json:"max_reputation"`
	Hours         int           `json:"hours"`
	Force         bool          `json:"force"`
	Delay         time.Duration `json:"delay"`
	DryRun        bool          `json:"dry_run"`
	CachedOnly    bool          `json:"cached_only"`
	Limit         int           `json:"limit"`
}

// RescanResult contains summary metrics of a rescan run.
type RescanResult struct {
	TotalCandidates int           `json:"total_candidates"`
	ScannedCount    int           `json:"scanned_count"`
	BannedCount     int           `json:"banned_count"`
	CleanCount      int           `json:"clean_count"`
	ErrorCount      int           `json:"error_count"`
	Matches         []RescanMatch `json:"matches,omitempty"`
}

// FormatActionsSummary returns a concise, human-readable summary of detector actions.
func FormatActionsSummary(actions []detector.Action) string {
	var parts []string
	hasBan := false
	hasFlag := false
	hasDelete := false
	var repDelta int

	for _, a := range actions {
		switch a.Type {
		case detector.ActionBanUser:
			hasBan = true
		case detector.ActionFlagMessage:
			hasFlag = true
		case detector.ActionDeleteMessage:
			hasDelete = true
		case detector.ActionAdjustReputation:
			repDelta = a.RepDelta
		}
	}

	if hasBan {
		parts = append(parts, "🔨 Ban User Across Monitored Groups")
	}
	if hasFlag {
		parts = append(parts, "🛡️ Flag for Moderator Review")
	}
	if hasDelete {
		parts = append(parts, "🗑️ Delete Message")
	}
	if repDelta != 0 {
		parts = append(parts, fmt.Sprintf("Rep: %+d", repDelta))
	}
	if len(parts) == 0 {
		return "No action"
	}
	return strings.Join(parts, ", ")
}

// RescanProgressFunc is called as each user is evaluated during a rescan.
type RescanProgressFunc func(curr, total int, user *db.User, profile *db.UserProfile, triggeredRule string, reason string, err error)

// RescanLowRepUsers rescans low-reputation users whose names or profiles were fetched more than N hours ago (or never fetched).
// It re-evaluates all join rules (e.g. red_packet_cjk_name, new_user_spam_bio) and triggers bans if matched.
func (b *Bot) RescanLowRepUsers(ctx context.Context, opts RescanOptions, progressCb RescanProgressFunc) (*RescanResult, error) {
	maxRep := opts.MaxReputation
	if maxRep <= 0 {
		maxRep = 20
	}
	hours := opts.Hours
	if hours <= 0 && !opts.Force {
		hours = 24
	}
	var cutoff time.Time
	if !opts.Force && hours > 0 {
		cutoff = time.Now().Add(-time.Duration(hours) * time.Hour)
	}
	delay := opts.Delay
	if delay <= 0 {
		delay = 100 * time.Millisecond
	}

	users, err := b.db.GetLowRepUsersForRescan(maxRep, cutoff, opts.Limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query users for rescan: %w", err)
	}

	// Deduplicate candidate users by UserID while preserving order.
	deduped := make([]db.User, 0, len(users))
	seenUID := make(map[int64]bool, len(users))
	for _, u := range users {
		if !seenUID[u.UserID] {
			seenUID[u.UserID] = true
			deduped = append(deduped, u)
		}
	}
	users = deduped

	res := &RescanResult{
		TotalCandidates: len(users),
	}

	for i, u := range users {
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		default:
		}

		userCopy, profile, triggeredRes, triggeredChatID, errFetch := b.evaluateRescanCandidate(u, opts.CachedOnly, 50)
		if errFetch != nil {
			res.ErrorCount++
			if progressCb != nil {
				progressCb(i+1, len(users), userCopy, nil, "", "", errFetch)
			}
			continue
		}

		res.ScannedCount++
		triggeredRule, reason := "", ""
		if triggeredRes != nil {
			triggeredRule = triggeredRes.TriggerID
			reason = triggeredRes.Reason
			res.BannedCount++
			log.Printf("[Rescan Trigger] Rule '%s' fired for user %d (@%s): %s", triggeredRule, userCopy.UserID, userCopy.Username, reason)

			res.Matches = append(res.Matches, RescanMatch{
				User:          *userCopy,
				Profile:       profile,
				TriggeredRule: triggeredRule,
				Reason:        reason,
				Actions:       triggeredRes.Actions,
				ActionSummary: FormatActionsSummary(triggeredRes.Actions),
			})

			if !opts.DryRun {
				alertMsg := &db.Message{
					ChatID:    triggeredChatID,
					MessageID: 0,
					UserID:    userCopy.UserID,
					Text:      FormatUserTriggerAlertSnippet(triggeredRule, userCopy, profile),
					CreatedAt: time.Now(),
				}
				b.ExecuteActions(triggeredChatID, userCopy, alertMsg, triggeredRes.Actions)
			}
		} else {
			res.CleanCount++
			log.Printf("[Rescan Clean] User %d (@%s) evaluated clean.", userCopy.UserID, userCopy.Username)
		}

		if progressCb != nil {
			progressCb(i+1, len(users), userCopy, profile, triggeredRule, reason, nil)
		}

		if !opts.CachedOnly && i < len(users)-1 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return res, ctx.Err()
			case <-timer.C:
			}
		}
	}

	return res, nil
}

// StartSleeperRescanLoop runs a periodic background rescan of recently joined low-rep users
// (every 5m for 1h, then every 1h for 24h) to catch sleeper / delayed-profile-edit spammers.
func (b *Bot) StartSleeperRescanLoop(ctx context.Context) {
	if b.cfg == nil || !b.cfg.SleeperRescan.Enabled {
		return
	}
	tickInterval := time.Duration(b.cfg.SleeperRescan.FastIntervalMinutes) * time.Minute
	if tickInterval <= 0 {
		tickInterval = 5 * time.Minute
	}
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()

	log.Printf("[Sleeper Rescan] Started background sleeper rescan loop (fast: %dm for %dh, slow: %dm for %dh)",
		b.cfg.SleeperRescan.FastIntervalMinutes, b.cfg.SleeperRescan.FastWindowHours,
		b.cfg.SleeperRescan.SlowIntervalMinutes, b.cfg.SleeperRescan.SlowWindowHours)

	for {
		select {
		case <-ctx.Done():
			log.Println("[Sleeper Rescan] Stopping background sleeper rescan loop...")
			return
		case <-ticker.C:
			if _, err := b.RunSleeperProfileRescan(ctx, time.Now()); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("[Sleeper Rescan Error] %v", err)
			}
		}
	}
}

// RunSleeperProfileRescan fetches fresh Telegram profiles for recently joined low-rep users
// due under the 5m/1h -> 1h/24h schedule and applies all profile/bio detection rules.
func (b *Bot) RunSleeperProfileRescan(ctx context.Context, now time.Time) (*RescanResult, error) {
	if b.cfg == nil || !b.cfg.SleeperRescan.Enabled {
		return &RescanResult{}, nil
	}
	sr := b.cfg.SleeperRescan
	maxRep := sr.MaxReputation
	if maxRep <= 0 {
		maxRep = 5
	}
	fastInterval := time.Duration(sr.FastIntervalMinutes) * time.Minute
	fastWindow := time.Duration(sr.FastWindowHours) * time.Hour
	slowInterval := time.Duration(sr.SlowIntervalMinutes) * time.Minute
	slowWindow := time.Duration(sr.SlowWindowHours) * time.Hour

	candidates, err := b.db.GetSleeperRescanCandidates(maxRep, now, fastInterval, fastWindow, slowInterval, slowWindow)
	if err != nil {
		return nil, fmt.Errorf("failed to query sleeper rescan candidates: %w", err)
	}

	res := &RescanResult{TotalCandidates: len(candidates)}
	for i, u := range candidates {
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		default:
		}

		userCopy, profile, triggeredRes, triggeredChatID, errFetch := b.evaluateRescanCandidate(u, false, 20)
		if errFetch != nil {
			res.ErrorCount++
			continue
		}
		res.ScannedCount++

		if triggeredRes != nil {
			res.BannedCount++
			log.Printf("[Sleeper Rescan Trigger] Rule '%s' fired for user %d (@%s): %s",
				triggeredRes.TriggerID, userCopy.UserID, userCopy.Username, triggeredRes.Reason)
			res.Matches = append(res.Matches, RescanMatch{
				User:          *userCopy,
				Profile:       profile,
				TriggeredRule: triggeredRes.TriggerID,
				Reason:        triggeredRes.Reason,
				Actions:       triggeredRes.Actions,
				ActionSummary: FormatActionsSummary(triggeredRes.Actions),
			})
			alertMsg := &db.Message{
				ChatID:    triggeredChatID,
				MessageID: 0,
				UserID:    userCopy.UserID,
				Text:      FormatUserTriggerAlertSnippet(triggeredRes.TriggerID, userCopy, profile),
				CreatedAt: time.Now(),
			}
			b.ExecuteActions(triggeredChatID, userCopy, alertMsg, triggeredRes.Actions)
		} else {
			res.CleanCount++
		}

		if i < len(candidates)-1 {
			timer := time.NewTimer(200 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return res, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return res, nil
}

func (b *Bot) evaluateRescanCandidate(u db.User, cachedOnly bool, maxJoins int) (*db.User, *db.UserProfile, *detector.TriggerResult, int64, error) {
	userCopy := u
	var profile *db.UserProfile
	var errFetch error
	if cachedOnly {
		profile, _ = b.db.GetUserProfile(userCopy.UserID)
	} else {
		profile, errFetch = b.FetchUserProfile(userCopy.UserID)
		if errFetch != nil && profile == nil {
			return &userCopy, nil, nil, 0, errFetch
		}
	}

	if profile != nil {
		userCopy.Username = profile.Username
		userCopy.FirstName = profile.FirstName
		userCopy.LastName = profile.LastName
		_ = b.db.UpdateUserName(userCopy.UserID, userCopy.Username, userCopy.FirstName, userCopy.LastName)
	}

	msgCount, _ := b.db.GetUserMessageCount(userCopy.UserID)
	userJoins, _ := b.db.GetUserJoins(userCopy.UserID, maxJoins)
	checkedChats := make(map[int64]string)
	for _, uj := range userJoins {
		if uj.ChatID != 0 {
			checkedChats[uj.ChatID] = uj.ChatTitle
		}
	}
	if len(checkedChats) == 0 {
		checkedChats[0] = ""
	}

	for cID, cTitle := range checkedChats {
		results, _ := b.EvaluateUserContext(&userCopy, profile, cID, cTitle, true, msgCount)
		for _, r := range results {
			if r != nil && r.Triggered {
				return &userCopy, profile, r, cID, nil
			}
		}
	}
	return &userCopy, profile, nil, 0, nil
}

// Telegram only allows bots to delete messages sent less than 48 hours ago.
const joinMessageDeleteWindow = 48 * time.Hour

func (b *Bot) deleteJoinMessage(chatID int64, messageID int) error {
	if chatID >= 0 || messageID <= 0 {
		return nil
	}
	_, err := b.Request(tgbotapi.NewDeleteMessage(chatID, messageID))
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "message to delete not found") {
		return fmt.Errorf("telegram delete error: %w", err)
	}
	return b.db.MarkJoinMessageDeleted(chatID, messageID)
}

func (b *Bot) deleteJoinMessagesForBannedUser(userID int64) {
	candidates, err := b.db.GetUserJoinMessageCleanups(time.Now(), joinMessageDeleteWindow, userID)
	if err != nil {
		log.Printf("[Join Cleanup Error] Failed to query join messages for banned user %d: %v", userID, err)
		return
	}
	for _, c := range candidates {
		if err := b.deleteJoinMessage(c.ChatID, int(c.JoinMessageID)); err != nil {
			log.Printf("[Join Cleanup Error] Failed to delete join message %d for banned user %d in chat %d: %v", c.JoinMessageID, userID, c.ChatID, err)
		}
	}
}

// StartJoinMessageCleanupLoop checks for pending join messages at startup and every 15 minutes.
func (b *Bot) StartJoinMessageCleanupLoop(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()

	log.Println("[Join Cleanup] Started background join message cleanup loop (interval: 15m)")

	for ctx.Err() == nil {
		if deleted, kept, err := b.RunJoinMessageCleanup(ctx, time.Now()); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("[Join Cleanup Error] %v", err)
		} else if deleted > 0 || kept > 0 {
			log.Printf("[Join Cleanup] Processed join messages: deleted=%d kept=%d", deleted, kept)
		}

		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

// RunJoinMessageCleanup deletes join messages for banned users immediately and checks other
// users for inactivity or flagged posts after six hours.
func (b *Bot) RunJoinMessageCleanup(ctx context.Context, now time.Time) (deleted int, kept int, err error) {
	candidates, err := b.db.GetPendingJoinMessageCleanups(now, 6*time.Hour, joinMessageDeleteWindow)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to query pending join message cleanups: %w", err)
	}

	type noticeKey struct{ chatID, messageID int64 }
	deletedNotices := make(map[noticeKey]struct{})
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return deleted, kept, err
		}

		key := noticeKey{c.ChatID, c.JoinMessageID}
		if _, deleted := deletedNotices[key]; deleted {
			continue
		}

		if c.HasCleanActivity && c.FlaggedCount == 0 && !c.IsBanned {
			if err := b.db.MarkJoinMessageCleaned(c.ID); err != nil {
				log.Printf("[Join Cleanup Error] Failed to mark join message %d as kept in chat %d: %v", c.JoinMessageID, c.ChatID, err)
			} else {
				kept++
			}
			continue
		}

		log.Printf("[Join Cleanup] Deleting join message %d for user %d in chat %d (msgs=%d, flagged=%d, banned=%t)",
			c.JoinMessageID, c.UserID, c.ChatID, c.MsgCount, c.FlaggedCount, c.IsBanned)
		if err := b.deleteJoinMessage(c.ChatID, int(c.JoinMessageID)); err != nil {
			log.Printf("[Join Cleanup Error] Failed to delete join message %d in chat %d: %v", c.JoinMessageID, c.ChatID, err)
		} else {
			deletedNotices[key] = struct{}{}
			deleted++
		}
	}

	return deleted, kept, nil
}

// SendPrivateMessageMirror mirrors any private message sent directly to the bot to the moderation channel (b.cfg.ModerationGroupID),
// unless the sender is a known bot admin.
func (b *Bot) SendPrivateMessageMirror(msg *tgbotapi.Message, dbMsg *db.Message, user *db.User) error {
	if user == nil {
		return fmt.Errorf("user cannot be nil")
	}

	if b.IsBotAdminUser(user) {
		log.Printf("[Bot] User %d (@%s) is a known bot admin. Skipping mirror to moderation channel.", user.UserID, user.Username)
		return nil
	}

	modGroupID := b.cfg.ModerationGroupID
	if modGroupID == 0 {
		log.Printf("[Bot] Warning: ModerationGroupID not set. Cannot mirror private message from user %d", user.UserID)
		return nil
	}

	totalUserMsgs, _ := b.db.GetUserMessageCount(user.UserID)

	userDisplayName := strings.TrimSpace(user.FirstName + " " + user.LastName)
	if userDisplayName == "" {
		userDisplayName = fmt.Sprintf("User %d", user.UserID)
	}

	usernameStr := user.Username
	if usernameStr == "" {
		usernameStr = "none"
	}

	msgContent := ""
	if dbMsg != nil && dbMsg.Text != "" {
		msgContent = dbMsg.Text
	} else if msg != nil {
		msgContent = extractMessageText(msg)
	}
	if strings.TrimSpace(msgContent) == "" {
		if (msg != nil && (msg.Photo != nil || msg.Video != nil || msg.Document != nil || msg.Audio != nil || msg.Animation != nil || msg.Sticker != nil || msg.Voice != nil || msg.VideoNote != nil)) || (dbMsg != nil && dbMsg.HasMedia) {
			msgContent = "[Media message]"
		} else {
			msgContent = "(empty message)"
		}
	}

	headerTitle := "📩 **PRIVATE MESSAGE RECEIVED**"
	if msg != nil && msg.EditDate != 0 {
		headerTitle = "📩 **PRIVATE MESSAGE RECEIVED (EDITED)**"
	}

	var extraInfo strings.Builder
	if msg != nil {
		if msg.ForwardFrom != nil {
			fwdName := strings.TrimSpace(msg.ForwardFrom.FirstName + " " + msg.ForwardFrom.LastName)
			fwdUser := msg.ForwardFrom.UserName
			if fwdUser != "" {
				fwdUser = "@" + fwdUser
			} else {
				fwdUser = fmt.Sprintf("ID: %d", msg.ForwardFrom.ID)
			}
			extraInfo.WriteString(fmt.Sprintf("\n↪️ **Forwarded From**: %s (%s)", escapeMarkdown(fwdName), escapeMarkdown(fwdUser)))
		} else if msg.ForwardFromChat != nil {
			extraInfo.WriteString(fmt.Sprintf("\n↪️ **Forwarded From Channel/Chat**: %s (`%d`)", escapeMarkdown(msg.ForwardFromChat.Title), msg.ForwardFromChat.ID))
		} else if msg.ForwardSenderName != "" {
			extraInfo.WriteString(fmt.Sprintf("\n↪️ **Forwarded From**: %s (Hidden Account)", escapeMarkdown(msg.ForwardSenderName)))
		}
	}

	msgTime := time.Now()
	msgID := 0
	if msg != nil {
		msgTime = msg.Time()
		msgID = msg.MessageID
	} else if dbMsg != nil {
		msgTime = dbMsg.CreatedAt
		msgID = dbMsg.MessageID
	}

	text := fmt.Sprintf(
		"%s\n\n"+
			"👤 **Sender**: %s (@%s)\n"+
			"🆔 **User ID**: `%d`\n"+
			"⭐ **Reputation**: `%d` | ⚠️ **Warns**: `%d` | 💬 **Logged Posts**: `%d`%s\n"+
			"🆔 **Message ID**: `%d`\n"+
			"🕒 **Time**: `%s`\n\n"+
			"📝 **Content**:\n```\n%s\n```",
		headerTitle,
		escapeMarkdown(userDisplayName),
		escapeMarkdown(usernameStr),
		user.UserID,
		user.Reputation,
		user.WarnCount,
		totalUserMsgs,
		extraInfo.String(),
		msgID,
		msgTime.Format("2006-01-02 15:04:05 MST"),
		truncateText(msgContent, 2000),
	)

	msgConfig := tgbotapi.NewMessage(modGroupID, text)
	msgConfig.ParseMode = tgbotapi.ModeMarkdown

	sentMsg, err := b.Send(msgConfig)
	if err != nil {
		// Fallback without markdown formatting
		msgConfig.ParseMode = ""
		sentMsg, err = b.Send(msgConfig)
		if err != nil {
			log.Printf("[Bot Error] Failed to send private message mirror alert to mod group: %v", err)
		}
	}

	// Attempt to forward the original message to mod group so media/attachments are visible
	if msg != nil && msg.Chat != nil && msg.MessageID != 0 {
		forward := tgbotapi.NewForward(modGroupID, msg.Chat.ID, msg.MessageID)
		if _, fwdErr := b.Send(forward); fwdErr != nil {
			log.Printf("[Bot] Notice: Could not forward original private message %d to mod group: %v", msg.MessageID, fwdErr)
		}
	}

	_ = sentMsg
	return err
}

// BanCheckOptions configures parameters for verifying banned users across monitored channels/groups.
type BanCheckOptions struct {
	Delay  time.Duration // Delay between Telegram API calls (enforced to be at least 1s, ensuring <= 1 req/sec)
	DryRun bool          // If true, evaluate without issuing new kick bans
}

// BanCheckResult contains summary metrics of a ban check audit run.
type BanCheckResult struct {
	TotalBannedUsers int           `json:"total_banned_users"`
	TotalGroups      int           `json:"total_groups"`
	TotalChecks      int           `json:"total_checks"`
	AlreadyBanned    int           `json:"already_banned"`
	RebannedCount    int           `json:"rebanned_count"`
	ErrorCount       int           `json:"error_count"`
	SkippedCount     int           `json:"skipped_count"`
	Duration         time.Duration `json:"duration"`
}

// BanCheckProgressFunc is invoked after each user/group check.
type BanCheckProgressFunc func(currUser, totalUsers, currGroup, totalGroups int, user *db.User, group *db.Group, status string, rebanned bool, err error)

// CheckBannedUsersAcrossGroups scans all users marked as banned in the database against all monitored channels/groups.
// It verifies that each banned user has status "kicked" (and UntilDate == 0 for permanent bans).
// If a user is not banned in a channel/group, it issues a kick-ban.
// Every Telegram API call (queries and kick bans) is throttled to ensure no more than 1 request per second.
func (b *Bot) CheckBannedUsersAcrossGroups(ctx context.Context, opts BanCheckOptions, progressCb BanCheckProgressFunc) (*BanCheckResult, error) {
	if opts.Delay <= 0 {
		opts.Delay = time.Second
	}

	bannedUsers, err := b.db.GetBannedUsers()
	if err != nil {
		return nil, fmt.Errorf("failed to query banned users: %w", err)
	}

	groups, err := b.db.GetMonitoredGroups()
	if err != nil {
		return nil, fmt.Errorf("failed to query monitored groups: %w", err)
	}

	res := &BanCheckResult{
		TotalBannedUsers: len(bannedUsers),
		TotalGroups:      len(groups),
	}

	if len(bannedUsers) == 0 || len(groups) == 0 {
		return res, nil
	}

	startTime := time.Now()

	waitDelay := func() error {
		timer := time.NewTimer(opts.Delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}

	for uIdx, u := range bannedUsers {
		userCopy := u

		// Safety check: Never kick super admin, bot admins, or whitelisted rep >= 100 users
		if (b.superAdminID() != 0 && userCopy.UserID == b.superAdminID()) || userCopy.IsAdmin || userCopy.Reputation >= 100 {
			res.SkippedCount++
			log.Printf("[BanCheck Safety] User %d (@%s) is an admin/super-admin. Skipping.", userCopy.UserID, userCopy.Username)
			continue
		}

		for gIdx, g := range groups {
			if g.ChatID >= 0 {
				continue
			}
			groupCopy := g
			res.TotalChecks++

			// 1. Query chat member status from Telegram API
			cm, getErr := b.GetChatMember(tgbotapi.GetChatMemberConfig{
				ChatConfigWithUser: tgbotapi.ChatConfigWithUser{
					ChatID: groupCopy.ChatID,
					UserID: userCopy.UserID,
				},
			})

			// Throttle after GetChatMember
			if wErr := waitDelay(); wErr != nil {
				res.Duration = time.Since(startTime)
				return res, wErr
			}

			if getErr != nil {
				if isNonFatalBanError(getErr) {
					log.Printf("[BanCheck Notice] User %d in %s (`%d`) is not a participant (%v)",
						userCopy.UserID, groupCopy.Title, groupCopy.ChatID, getErr)
					if progressCb != nil {
						progressCb(uIdx+1, len(bannedUsers), gIdx+1, len(groups), &userCopy, &groupCopy, "not_participant", false, nil)
					}
					continue
				}
				log.Printf("[BanCheck Error] GetChatMember failed for user %d in %s (`%d`): %v",
					userCopy.UserID, groupCopy.Title, groupCopy.ChatID, getErr)
				res.ErrorCount++
				if progressCb != nil {
					progressCb(uIdx+1, len(bannedUsers), gIdx+1, len(groups), &userCopy, &groupCopy, "error", false, getErr)
				}
				continue
			}

			// In Telegram, a permanent ban has Status == "kicked" and UntilDate == 0.
			isPermanentlyBanned := (cm.Status == "kicked" && cm.UntilDate == 0)

			if isPermanentlyBanned {
				res.AlreadyBanned++
				log.Printf("[BanCheck OK] User %d (@%s) is already permanently banned in %s (`%d`)",
					userCopy.UserID, userCopy.Username, groupCopy.Title, groupCopy.ChatID)
				if progressCb != nil {
					progressCb(uIdx+1, len(bannedUsers), gIdx+1, len(groups), &userCopy, &groupCopy, cm.Status, false, nil)
				}
			} else {
				log.Printf("[BanCheck Missing] User %d (@%s) is NOT permanently banned in %s (`%d`) (Status: %s, UntilDate: %d).",
					userCopy.UserID, userCopy.Username, groupCopy.Title, groupCopy.ChatID, cm.Status, cm.UntilDate)

				if !opts.DryRun {
					// Issue kick ban
					banErr := b.BanUserInGroup(groupCopy.ChatID, userCopy.UserID)

					// Throttle after BanUserInGroup (ensures <= 1 kick-ban per second)
					if wErr := waitDelay(); wErr != nil {
						res.Duration = time.Since(startTime)
						return res, wErr
					}

					if banErr != nil {
						log.Printf("[BanCheck Action Error] Failed to ban user %d in %s (`%d`): %v",
							userCopy.UserID, groupCopy.Title, groupCopy.ChatID, banErr)
						res.ErrorCount++
						if progressCb != nil {
							progressCb(uIdx+1, len(bannedUsers), gIdx+1, len(groups), &userCopy, &groupCopy, cm.Status, false, banErr)
						}
					} else {
						log.Printf("[BanCheck Success] Enforced permanent ban for user %d in %s (`%d`)",
							userCopy.UserID, groupCopy.Title, groupCopy.ChatID)
						res.RebannedCount++
						if progressCb != nil {
							progressCb(uIdx+1, len(bannedUsers), gIdx+1, len(groups), &userCopy, &groupCopy, cm.Status, true, nil)
						}
					}
				} else {
					// Dry run
					res.RebannedCount++
					if progressCb != nil {
						progressCb(uIdx+1, len(bannedUsers), gIdx+1, len(groups), &userCopy, &groupCopy, cm.Status, false, nil)
					}
				}
			}
		}
	}

	res.Duration = time.Since(startTime)
	return res, nil
}
