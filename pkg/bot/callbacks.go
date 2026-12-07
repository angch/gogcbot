package bot

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/angch/gogcbot/pkg/db"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func (b *Bot) handleCallbackQuery(cb *tgbotapi.CallbackQuery) {
	if cb == nil || cb.Message == nil {
		return
	}

	data := cb.Data
	if !strings.HasPrefix(data, "mod:") {
		return
	}

	// Verify callback originated in moderation group or from super admin
	modGroupID := b.moderationGroupID()
	saID := b.superAdminID()
	if (modGroupID == 0 && cb.From.ID != saID) || (modGroupID != 0 && cb.Message.Chat.ID != modGroupID && cb.From.ID != saID) {
		b.answerCallback(cb.ID, "⚠️ You are not authorized to perform moderation actions.", true)
		return
	}

	parts := strings.Split(data, ":")
	if len(parts) < 3 {
		b.answerCallback(cb.ID, "Invalid action data", true)
		return
	}

	modUser := cb.From
	modIdentifier := fmt.Sprintf("@%s", modUser.UserName)
	if modUser.UserName == "" {
		modIdentifier = modUser.FirstName
	}

	action := parts[1]
	if action == "add_bad" || action == "add_known_bad" {
		targetUserID, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			b.answerCallback(cb.ID, "Invalid user ID", true)
			return
		}
		targetUser, err := b.db.GetUserByID(targetUserID)
		if err != nil || targetUser == nil {
			b.answerCallback(cb.ID, "User not found in DB", true)
			return
		}

		profile, _ := b.db.GetUserProfile(targetUserID)
		msgs, _ := b.db.GetRecentUserMessages(targetUserID, 10)
		var sampleMsgs []string
		for _, m := range msgs {
			if strings.TrimSpace(m.Text) != "" {
				sampleMsgs = append(sampleMsgs, m.Text)
			}
		}

		pattern := targetUser.DisplayName()
		if profile != nil && profile.Bio != "" {
			if pattern != "" {
				pattern += " | Bio: " + profile.Bio
			} else {
				pattern = "Bio: " + profile.Bio
			}
		}

		kb := &db.KnownBadUser{
			UserID:         targetUser.UserID,
			Username:       targetUser.Username,
			FirstName:      targetUser.FirstName,
			LastName:       targetUser.LastName,
			LanguageCode:   targetUser.LanguageCode,
			IsPremium:      targetUser.IsPremium,
			Reputation:     targetUser.Reputation,
			Pattern:        pattern,
			BanReason:      "Trigger kickban confirmed by moderator",
			SampleMessages: sampleMsgs,
			Source:         "telegram_button",
			AddedAt:        time.Now(),
			UpdatedAt:      time.Now(),
		}
		if profile != nil {
			kb.Bio = profile.Bio
			kb.HasPrivateForwards = profile.HasPrivateForwards
			kb.PersonalChatTitle = profile.PersonalChatTitle
			kb.PersonalChatUsername = profile.PersonalChatUsername
			kb.BusinessIntro = profile.BusinessIntro
			kb.PhotoCount = profile.PhotoCount
			kb.HasPhoto = profile.HasPhoto
		}

		if err := b.db.SaveKnownBadUser(kb); err != nil {
			b.answerCallback(cb.ID, fmt.Sprintf("Error adding to known bad: %v", err), true)
			return
		}
		b.RefreshDetector()

		b.answerCallback(cb.ID, fmt.Sprintf("✅ Added user %d (@%s) to Known Bad dataset!", targetUser.UserID, targetUser.Username), false)
		b.updateModCardText(cb.Message, "🏷️ Added to Known Bad", modIdentifier, fmt.Sprintf("Patterns added to Known Bad dataset by %s.", modIdentifier))
		return
	}

	flagID, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		b.answerCallback(cb.ID, "Invalid flag ID", true)
		return
	}

	flag, err := b.db.GetFlaggedPost(flagID)
	if err != nil {
		b.answerCallback(cb.ID, "Flagged post record not found", true)
		return
	}

	user, err := b.db.GetUserByID(flag.UserID)
	if err != nil {
		b.answerCallback(cb.ID, "Poster user record not found", true)
		return
	}

	switch action {
	case "approve":
		if flag.Status != "pending" {
			b.answerCallback(cb.ID, fmt.Sprintf("Already resolved as: %s", flag.Status), true)
			return
		}

		newRep, err := b.db.AdjustReputation(user.UserID, b.cfg.Reputation.ApproveBonus, "Approved by moderator", modUser.ID)
		if err != nil {
			b.answerCallback(cb.ID, fmt.Sprintf("Failed to adjust reputation: %v", err), true)
			return
		}
		if err := b.db.ResolveFlaggedPost(flagID, "approved", modUser.ID); err != nil {
			b.answerCallback(cb.ID, fmt.Sprintf("Failed to resolve flag: %v", err), true)
			return
		}

		b.answerCallback(cb.ID, fmt.Sprintf("✅ Approved post & rewarded user +%d Rep!", b.cfg.Reputation.ApproveBonus), false)
		b.updateModCardText(cb.Message, "✅ Approved", modIdentifier, fmt.Sprintf("Approved by %s. Bonus +%d Rep awarded (New Rep: %d).", modIdentifier, b.cfg.Reputation.ApproveBonus, newRep))

	case "delete":
		if flag.Status != "pending" {
			b.answerCallback(cb.ID, fmt.Sprintf("Already resolved as: %s", flag.Status), true)
			return
		}
		if err := b.DeleteGroupMessage(flag.GroupChatID, flag.GroupMessageID); err != nil {
			log.Printf("[Callback] Error deleting message %d in chat %d: %v", flag.GroupMessageID, flag.GroupChatID, err)
		}

		newRep, err := b.db.AdjustReputation(user.UserID, -b.cfg.Reputation.DeletePenalty, "Post deleted by moderator", modUser.ID)
		if err != nil {
			b.answerCallback(cb.ID, fmt.Sprintf("Failed to adjust reputation: %v", err), true)
			return
		}
		if err := b.db.ResolveFlaggedPost(flagID, "deleted", modUser.ID); err != nil {
			b.answerCallback(cb.ID, fmt.Sprintf("Failed to resolve flag: %v", err), true)
			return
		}

		b.answerCallback(cb.ID, fmt.Sprintf("🗑️ Post deleted & -%d Rep deducted.", b.cfg.Reputation.DeletePenalty), false)
		b.updateModCardText(cb.Message, "🗑️ Deleted", modIdentifier, fmt.Sprintf("Post deleted by %s. Deducted -%d Rep (New Rep: %d).", modIdentifier, b.cfg.Reputation.DeletePenalty, newRep))

	case "warn":
		if flag.Status != "pending" {
			b.answerCallback(cb.ID, fmt.Sprintf("Already resolved as: %s", flag.Status), true)
			return
		}
		if err := b.DeleteGroupMessage(flag.GroupChatID, flag.GroupMessageID); err != nil {
			log.Printf("[Callback] Failed to delete message %d in chat %d: %v", flag.GroupMessageID, flag.GroupChatID, err)
		}
		warns, err := b.db.IncrementWarning(user.UserID)
		if err != nil {
			log.Printf("[Callback] Failed to increment warning for user %d: %v", user.UserID, err)
		}
		newRep, err := b.db.AdjustReputation(user.UserID, -b.cfg.Reputation.WarnPenalty, "Warned by moderator", modUser.ID)
		if err != nil {
			log.Printf("[Callback] Failed to adjust reputation for user %d: %v", user.UserID, err)
		}
		if err := b.db.ResolveFlaggedPost(flagID, "warned", modUser.ID); err != nil {
			log.Printf("[Callback] Failed to resolve flag %d: %v", flagID, err)
		}

		b.answerCallback(cb.ID, fmt.Sprintf("⚠️ User warned, post deleted & -%d Rep deducted.", b.cfg.Reputation.WarnPenalty), false)
		b.updateModCardText(cb.Message, "⚠️ Warned", modIdentifier, fmt.Sprintf("Warned by %s. Total Warnings: %d. Deducted -%d Rep (New Rep: %d).", modIdentifier, warns, b.cfg.Reputation.WarnPenalty, newRep))

	case "mute":
		if flag.Status != "pending" {
			b.answerCallback(cb.ID, fmt.Sprintf("Already resolved as: %s", flag.Status), true)
			return
		}
		if err := b.DeleteGroupMessage(flag.GroupChatID, flag.GroupMessageID); err != nil {
			log.Printf("[Callback] Failed to delete message %d in chat %d: %v", flag.GroupMessageID, flag.GroupChatID, err)
		}
		err := b.MuteUserInGroup(flag.GroupChatID, user.UserID, 24*time.Hour)
		muteResult := "Muted user for 24 hours in group."
		if err != nil {
			muteResult = fmt.Sprintf("Mute failed: %v", err)
		}
		newRep, err := b.db.AdjustReputation(user.UserID, -b.cfg.Reputation.MutePenalty, "Muted 24h by moderator", modUser.ID)
		if err != nil {
			log.Printf("[Callback] Failed to adjust reputation for user %d: %v", user.UserID, err)
		}
		if err := b.db.ResolveFlaggedPost(flagID, "muted", modUser.ID); err != nil {
			log.Printf("[Callback] Failed to resolve flag %d: %v", flagID, err)
		}

		b.answerCallback(cb.ID, fmt.Sprintf("🔇 User muted 24h, post deleted & -%d Rep.", b.cfg.Reputation.MutePenalty), false)
		b.updateModCardText(cb.Message, "🔇 Muted 24h", modIdentifier, fmt.Sprintf("Muted 24h by %s (%s). Deducted -%d Rep (New Rep: %d).", modIdentifier, muteResult, b.cfg.Reputation.MutePenalty, newRep))

	case "ban":
		if flag.Status != "pending" {
			b.answerCallback(cb.ID, fmt.Sprintf("Already resolved as: %s", flag.Status), true)
			return
		}
		if err := b.DeleteGroupMessage(flag.GroupChatID, flag.GroupMessageID); err != nil {
			log.Printf("[Callback] Failed to delete message %d in chat %d: %v", flag.GroupMessageID, flag.GroupChatID, err)
		}
		b.DeleteRecentMessagesForUser(user.UserID, flag.GroupChatID)
		err := b.BanUserAcrossAllGroups(user.UserID, flag.GroupChatID)
		banResult := "Banned across all monitored groups."
		if err != nil {
			banResult = fmt.Sprintf("Ban error: %v", err)
		}
		newRep, err := b.db.AdjustReputation(user.UserID, -b.cfg.Reputation.BanPenalty, "Banned by moderator", modUser.ID)
		if err != nil {
			log.Printf("[Callback] Failed to adjust reputation for user %d: %v", user.UserID, err)
		}
		if err := b.db.ResolveFlaggedPost(flagID, "banned", modUser.ID); err != nil {
			log.Printf("[Callback] Failed to resolve flag %d: %v", flagID, err)
		}

		b.answerCallback(cb.ID, "🚫 User banned across all monitored groups!", false)
		b.updateModCardText(cb.Message, "🚫 Banned User", modIdentifier, fmt.Sprintf("Banned by %s (%s). Deducted -%d Rep (New Rep: %d).", modIdentifier, banResult, b.cfg.Reputation.BanPenalty, newRep))

	case "rep_plus":
		newRep, err := b.db.AdjustReputation(user.UserID, 10, "Manual mod adjustment (+10)", modUser.ID)
		if err != nil {
			log.Printf("[Callback] Failed to adjust reputation for user %d: %v", user.UserID, err)
			b.answerCallback(cb.ID, "❌ Failed to update reputation.", true)
			return
		}
		b.answerCallback(cb.ID, fmt.Sprintf("➕ Increased Rep by 10 (New: %d)", newRep), false)

	case "rep_minus":
		newRep, err := b.db.AdjustReputation(user.UserID, -10, "Manual mod adjustment (-10)", modUser.ID)
		if err != nil {
			log.Printf("[Callback] Failed to adjust reputation for user %d: %v", user.UserID, err)
			b.answerCallback(cb.ID, "❌ Failed to update reputation.", true)
			return
		}
		b.answerCallback(cb.ID, fmt.Sprintf("➖ Decreased Rep by 10 (New: %d)", newRep), false)

	case "history":
		msgs, err := b.db.GetRecentUserMessages(user.UserID, 5)
		if err != nil {
			log.Printf("[Callback] Failed to load recent messages for user %d: %v", user.UserID, err)
			b.answerCallback(cb.ID, "❌ Failed to load message history.", true)
			return
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("📜 **Recent Posts for User %s (ID: %d)**:\n", user.FirstName, user.UserID))
		if len(msgs) == 0 {
			sb.WriteString("No recorded messages in database.")
		} else {
			for i, m := range msgs {
				sb.WriteString(fmt.Sprintf("%d. [`%s`] %s\n", i+1, m.CreatedAt.Format("01-02 15:04"), truncateText(m.Text, 80)))
			}
		}
		b.answerCallback(cb.ID, "Showing history in mod group message...", false)

		histMsg := tgbotapi.NewMessage(cb.Message.Chat.ID, sb.String())
		histMsg.ReplyToMessageID = cb.Message.MessageID
		histMsg.ParseMode = tgbotapi.ModeMarkdown
		_, _ = b.Send(histMsg)

	case "dismiss":
		if flag.Status != "pending" {
			b.answerCallback(cb.ID, fmt.Sprintf("Already resolved as: %s", flag.Status), true)
			return
		}
		if err := b.db.ResolveFlaggedPost(flagID, "dismissed", modUser.ID); err != nil {
			log.Printf("[Callback] Failed to dismiss flag %d: %v", flagID, err)
			b.answerCallback(cb.ID, "❌ Failed to dismiss flag.", true)
			return
		}
		b.answerCallback(cb.ID, "❌ Flag dismissed.", false)
		b.updateModCardText(cb.Message, "❌ Dismissed", modIdentifier, fmt.Sprintf("Dismissed by %s without action.", modIdentifier))
	}
}

func (b *Bot) answerCallback(callbackID string, text string, showAlert bool) {
	cbConfig := tgbotapi.NewCallback(callbackID, text)
	cbConfig.ShowAlert = showAlert
	_, _ = b.Request(cbConfig)
}

func (b *Bot) updateModCardText(modMsg *tgbotapi.Message, statusLabel, modIdentifier, detail string) {
	updatedText := fmt.Sprintf(
		"%s\n\n"+
			"━━━━━━━━━━━━━━━━━━━━━━\n"+
			"⚙️ **RESOLUTION STATUS**: `%s`\n"+
			"👨‍⚖️ **Moderator**: %s\n"+
			"💬 **Details**: %s",
		modMsg.Text,
		statusLabel,
		escapeMarkdown(modIdentifier),
		escapeMarkdown(detail),
	)

	editMsg := tgbotapi.NewEditMessageText(modMsg.Chat.ID, modMsg.MessageID, updatedText)
	editMsg.ParseMode = tgbotapi.ModeMarkdown
	// Remove keyboard once resolved
	editMsg.ReplyMarkup = nil
	if _, err := b.Send(editMsg); err != nil {
		editMsg.ParseMode = ""
		_, _ = b.Send(editMsg)
	}
}
