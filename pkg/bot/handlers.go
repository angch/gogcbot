package bot

import (
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/angch/gogcbot/pkg/db"
	"github.com/angch/gogcbot/pkg/detector"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

var (
	shieldyUsernameRegex = regexp.MustCompile(`@([a-zA-Z0-9_]{4,})`)
	botMentionRegex      = regexp.MustCompile(`(?i)@([a-zA-Z0-9_]{3,32}bot)\b`)
	usernameMentionRegex = regexp.MustCompile(`(?i)@([a-zA-Z0-9_]{3,32})\b`)
	// webLinkRegex aggressively matches URLs with schemes, Telegram links, or common domain formats
	webLinkRegex = regexp.MustCompile(`(?i)(?:https?://|ftp://|tg://|t\.me/|telegram\.me/|telegram\.dog/|www\.)\S+|(?:[a-zA-Z0-9-]+\.)+(?:com|org|net|xyz|top|io|cc|co|info|site|online|vip|app|link|club|shop|live|dev|biz|pro|space|store|trade|click|fun|icu|work|tech|chat|news|tv|ru|cn|asia)\b(?:/[^\s]*)?|(?:[a-zA-Z0-9-]+\.)+me/[^\s]*`)
)

func (b *Bot) handleUpdate(update tgbotapi.Update) {
	b.handleTelegramUpdate(telegramUpdate{Update: update})
}

func (b *Bot) handleTelegramUpdate(update telegramUpdate) {
	if update.CallbackQuery != nil {
		b.handleCallbackQuery(update.CallbackQuery)
		return
	}

	if update.Message != nil {
		b.handleMessageUsers(update.Message, update.premium)
		return
	}

	if update.EditedMessage != nil {
		b.handleMessageUsers(update.EditedMessage, update.premium)
		return
	}

	if update.ChannelPost != nil {
		b.handleMessageUsers(update.ChannelPost, update.premium)
		return
	}

	if update.EditedChannelPost != nil {
		b.handleMessageUsers(update.EditedChannelPost, update.premium)
		return
	}

	if update.ChatMember != nil {
		b.handleMemberUpdate(update.ChatMember, update.premium)
		return
	}

	if update.MyChatMember != nil {
		mcm := update.MyChatMember
		log.Printf("[MyChatMemberUpdate] Bot status in chat %d (%s, type: %s) changed from %s to %s",
			mcm.Chat.ID, mcm.Chat.Title, mcm.Chat.Type, mcm.OldChatMember.Status, mcm.NewChatMember.Status)
		if mcm.Chat.IsGroup() || mcm.Chat.IsSuperGroup() || mcm.Chat.IsChannel() {
			_ = b.db.SaveGroup(mcm.Chat.ID, mcm.Chat.Title, mcm.Chat.Type)
		}
		return
	}

	if update.ChatJoinRequest != nil {
		b.handleJoinRequest(update.ChatJoinRequest, update.premium[update.ChatJoinRequest.From.ID])
		return
	}
}

func (b *Bot) handleJoinRequest(cjr *tgbotapi.ChatJoinRequest, premium bool) {
	if cjr == nil {
		return
	}
	log.Printf("[ChatJoinRequest] User %d (@%s - %s %s) requested to join chat %d (%s)",
		cjr.From.ID, cjr.From.UserName, cjr.From.FirstName, cjr.From.LastName, cjr.Chat.ID, cjr.Chat.Title)
	if cjr.Chat.IsGroup() || cjr.Chat.IsSuperGroup() || cjr.Chat.IsChannel() {
		_ = b.db.SaveGroup(cjr.Chat.ID, cjr.Chat.Title, cjr.Chat.Type)
	}
	if modGroupID := b.moderationGroupID(); modGroupID != 0 && cjr.Chat.ID == modGroupID {
		return
	}

	user, _, err := b.db.GetOrCreateUser(cjr.From.ID, cjr.From.UserName, cjr.From.FirstName, cjr.From.LastName, b.cfg.Reputation.DefaultInitial)
	if err != nil || user == nil {
		return
	}
	b.recordUserMetadata(user, cjr.From.LanguageCode, premium)
	if user.Reputation >= 100 || user.IsAdmin || (b.superAdminID() != 0 && user.UserID == b.superAdminID()) {
		return
	}
	if user.IsBanned {
		log.Printf("[ChatJoinRequest] Declining join request from banned user %d (@%s) in chat %d", cjr.From.ID, cjr.From.UserName, cjr.Chat.ID)
		_, _ = b.Request(tgbotapi.DeclineChatJoinRequest{
			ChatConfig: tgbotapi.ChatConfig{ChatID: cjr.Chat.ID},
			UserID:     cjr.From.ID,
		})
		return
	}
	if b.checkAndEnforceBanList(cjr.Chat.ID, &cjr.From, user, nil, "", true) {
		_, _ = b.Request(tgbotapi.DeclineChatJoinRequest{
			ChatConfig: tgbotapi.ChatConfig{ChatID: cjr.Chat.ID},
			UserID:     cjr.From.ID,
		})
		return
	}
	profile, pErr := b.FetchUserProfile(user.UserID)
	if pErr != nil || profile == nil || profile.NotFound {
		return
	}
	results, err := b.EvaluateUserContext(user, profile, cjr.Chat.ID, cjr.Chat.Title, true, 0)
	if err != nil {
		return
	}
	for _, res := range results {
		if res == nil || !res.Triggered {
			continue
		}
		hasBan := false
		for _, act := range res.Actions {
			if act.Type == detector.ActionBanUser {
				hasBan = true
				break
			}
		}
		if !hasBan {
			continue
		}
		log.Printf("[ChatJoinRequest] Declining & banning user %d (@%s) before entry (rule: %s)", user.UserID, user.Username, res.TriggerID)
		_, _ = b.Request(tgbotapi.DeclineChatJoinRequest{
			ChatConfig: tgbotapi.ChatConfig{ChatID: cjr.Chat.ID},
			UserID:     cjr.From.ID,
		})
		alertMsg := &db.Message{
			ChatID:    cjr.Chat.ID,
			UserID:    user.UserID,
			Text:      FormatUserTriggerAlertSnippet(res.TriggerID, user, profile),
			CreatedAt: time.Now(),
		}
		b.ExecuteActions(cjr.Chat.ID, user, alertMsg, res.Actions)
		return
	}
}

func (b *Bot) handleChatMemberUpdate(cmu *tgbotapi.ChatMemberUpdated) {
	b.handleMemberUpdate(cmu, nil)
}

func (b *Bot) handleMemberUpdate(cmu *tgbotapi.ChatMemberUpdated, premium map[int64]bool) {
	if cmu == nil {
		return
	}
	userID := cmu.NewChatMember.User.ID
	chatID := cmu.Chat.ID
	b.invalidateAdminCache(chatID, userID)
	b.invalidatePrimaryMemberCache(chatID, userID)
	b.modGroupCache.invalidate(chatID, userID)
	b.mentionMemberCache.invalidate(chatID, userID)

	if cmu.Chat.IsGroup() || cmu.Chat.IsSuperGroup() || cmu.Chat.IsChannel() {
		_ = b.db.SaveGroup(cmu.Chat.ID, cmu.Chat.Title, cmu.Chat.Type)
	}

	log.Printf("[ChatMemberUpdate] User %d (@%s - %s %s) in chat %d (%s, type: %s): Status changed from %s to %s",
		userID, cmu.NewChatMember.User.UserName, cmu.NewChatMember.User.FirstName, cmu.NewChatMember.User.LastName,
		chatID, cmu.Chat.Title, cmu.Chat.Type, cmu.OldChatMember.Status, cmu.NewChatMember.Status)

	// Check if this user is marked as banned in our DB
	user, err := b.db.GetUserByID(userID)
	if err == nil && user != nil && user.IsBanned {
		// Detect if ban was modified or converted into a timed ban by Shieldy or Telegram:
		// A permanent ban in Telegram has status "kicked" AND UntilDate == 0.
		newCM := cmu.NewChatMember
		banChanged := newCM.Status != "kicked" || newCM.UntilDate != 0
		if banChanged {
			log.Printf("[ChatMemberUpdate Alert] User %d in chat %d ban status was changed by Shieldy/Telegram (Old: %s, New: %s, UntilDate: %d). Scheduling re-ban...",
				userID, chatID, cmu.OldChatMember.Status, newCM.Status, newCM.UntilDate)

			delay := time.Duration(b.cfg.Shieldy.RecheckDelayMinutes) * time.Minute
			if delay <= 0 {
				delay = 6 * time.Minute
			}
			b.ScheduleBanRecheck(chatID, userID, delay)
		}
		return
	}

	// Check if username or user ID is in ban list, unless user is a group admin/creator/protected
	if cmu.NewChatMember.Status != "administrator" && cmu.NewChatMember.Status != "creator" && !b.isProtectedUser(userID) {
		if b.checkAndEnforceBanList(chatID, cmu.NewChatMember.User, nil, nil, "", false) {
			return
		}
	}

	// Detect if user joined the group / channel (exclude restricted->member unmute transitions)
	isJoin := (cmu.NewChatMember.Status == "member" || cmu.NewChatMember.Status == "restricted") &&
		(cmu.OldChatMember.Status != "member" && cmu.OldChatMember.Status != "administrator" && cmu.OldChatMember.Status != "creator" && cmu.OldChatMember.Status != "restricted")
	if isJoin {
		inviterID := int64(0)
		if cmu.From.ID != 0 && cmu.From.ID != cmu.NewChatMember.User.ID {
			inviterID = cmu.From.ID
			_ = b.db.RecordUserInvite(inviterID, cmu.NewChatMember.User.ID, cmu.Chat.ID)
		}
		b.handleUserJoined(cmu.Chat.ID, cmu.Chat.Title, cmu.Chat.Type, cmu.NewChatMember.User, nil, cmu.Date, inviterID, premium[userID])
	}
}

func (b *Bot) handleMessage(msg *tgbotapi.Message) {
	b.handleMessageUsers(msg, nil)
}

func (b *Bot) handleMessageUsers(msg *tgbotapi.Message, premium map[int64]bool) {
	if msg == nil || msg.Chat == nil {
		return
	}
	// Telegram may supply a placeholder sender for posts made as a chat.
	if len(msg.NewChatMembers) == 0 && (msg.From == nil || msg.SenderChat != nil) {
		b.handleSenderChatMessage(msg)
		return
	}
	chat := msg.Chat
	// If message is in a supergroup/group/channel, track the group
	if chat.IsGroup() || chat.IsSuperGroup() || chat.IsChannel() {
		_ = b.db.SaveGroup(chat.ID, chat.Title, chat.Type)
	}

	// Check for joining members in service messages
	if len(msg.NewChatMembers) > 0 {
		inviterID := int64(0)
		if msg.From != nil && msg.SenderChat == nil {
			inviterID = msg.From.ID
		}
		for _, newMember := range msg.NewChatMembers {
			nm := newMember
			if inviterID != 0 && inviterID != nm.ID {
				_ = b.db.RecordUserInvite(inviterID, nm.ID, chat.ID)
			}
			b.handleUserJoined(chat.ID, chat.Title, chat.Type, &nm, msg, msg.Date, inviterID, premium[nm.ID])
		}
		return
	}

	receivedAt := time.Now()
	var tgLagMs int64
	if msg.Date > 0 {
		if lag := receivedAt.Sub(msg.Time()).Milliseconds(); lag > 0 {
			tgLagMs = lag
		}
	}

	text := extractMessageText(msg)

	// Check if message is a Shieldy captcha challenge message (must originate from a bot)
	if msg.From != nil && msg.From.IsBot && detector.IsShieldyChallengeText(text) {
		b.handleShieldyChallengeMessage(msg, text)
		return
	}

	// Ignore service messages (user joined, left, pinned message, etc.) from being saved as user chat messages
	if isServiceMessage(msg) {
		return
	}

	// Ignore messages from our own bot
	if b.botUser.ID != 0 && msg.From.ID == b.botUser.ID {
		return
	}

	// Get or create user profile
	user, isNewUser, err := b.db.GetOrCreateUser(
		msg.From.ID,
		msg.From.UserName,
		msg.From.FirstName,
		msg.From.LastName,
		b.cfg.Reputation.DefaultInitial,
	)
	if err != nil {
		log.Printf("[Bot] Error getting/creating user %d: %v", msg.From.ID, err)
		return
	}

	b.recordUserMetadata(user, msg.From.LanguageCode, premium[user.UserID])
	if msg.From.IsBot {
		user.IsBot = true
		_ = b.db.UpdateUserIsBot(user.UserID, true)
	}

	// Track bot mentions only for already-banned users (do not infer invites from arbitrary mentions)
	botMentions := botMentionRegex.FindAllStringSubmatch(text, -1)

	// Ensure SuperAdmin, Group Admins, and Bot Admins have initial 100 reputation score
	isSuperAdmin := b.cfg.SuperAdminID != 0 && user.UserID == b.cfg.SuperAdminID
	isGroupAdmin := (chat.IsGroup() || chat.IsSuperGroup()) && b.IsUserAdminInChat(chat.ID, user.UserID)
	isBotAdmin := user.IsAdmin
	if (isSuperAdmin || isGroupAdmin || isBotAdmin) && user.Reputation < 100 {
		if err := b.db.SetReputation(user.UserID, 100, "Admin/SuperAdmin initial reputation setup", user.UserID); err == nil {
			user.Reputation = 100
		}
	}

	// Users with maximum reputation (>= 100) are whitelisted whether banned or not
	if user.Reputation >= 100 {
		if user.IsBanned {
			log.Printf("[Bot Whitelist] User %d (@%s) has maximum reputation (%d). Clearing DB ban flag.", user.UserID, user.Username, user.Reputation)
			_ = b.db.SetUserBanned(user.UserID, false)
			user.IsBanned = false
		}
	} else if chat.IsGroup() || chat.IsSuperGroup() {
		// Check if this user/bot is in ban list (pre-banned bot, spammer invitee, or banned username)
		if b.checkAndEnforceBanList(chat.ID, msg.From, user, msg, text, true) {
			return
		}

		if user.IsBanned {
			log.Printf("[Banned User Message] User %d is marked banned. Deleting message %d and purging recent posts in chat %d", user.UserID, msg.MessageID, chat.ID)
			_ = b.DeleteGroupMessage(chat.ID, msg.MessageID)
			if msg.ForwardFromMessageID > 0 {
				var fwdChatID int64
				if msg.ForwardFromChat != nil {
					fwdChatID = msg.ForwardFromChat.ID
				}
				b.deleteForwardedOriginalIfOwned(chat.ID, fwdChatID, msg.ForwardFromMessageID, user.UserID)
			}
			b.DeleteShieldyMessagesForUser(chat.ID, user.UserID, user.Username)
			b.DeleteRecentMessagesForUser(user.UserID, chat.ID)
			_ = b.BanUserAcrossAllGroups(user.UserID, chat.ID)
			return
		}
	}

	// Detect links & media
	hasMedia := msg.Photo != nil || msg.Video != nil || msg.Document != nil || msg.Audio != nil || msg.Animation != nil || msg.Sticker != nil || msg.Voice != nil || msg.VideoNote != nil
	hasLinks := containsLinks(msg)

	stickerInfo := extractStickerInfo(msg.Sticker)

	groupName := chat.Title
	if groupName == "" {
		if chat.IsPrivate() {
			groupName = "Private Chat"
		} else {
			groupName = fmt.Sprintf("Chat %d", chat.ID)
		}
	}

	fwdTag := ""
	if isForwardedMessage(msg) {
		if msg.ForwardFrom != nil {
			fwdTag = fmt.Sprintf(" [Forwarded from @%s (%d, bot: %t)]", msg.ForwardFrom.UserName, msg.ForwardFrom.ID, msg.ForwardFrom.IsBot)
		} else if msg.ForwardFromChat != nil {
			fwdTag = fmt.Sprintf(" [Forwarded from %s (%d)]", msg.ForwardFromChat.Title, msg.ForwardFromChat.ID)
		} else if msg.ForwardSenderName != "" {
			fwdTag = fmt.Sprintf(" [Forwarded from %s (Hidden)]", msg.ForwardSenderName)
		} else {
			fwdTag = " [Forwarded]"
		}
	}

	log.Printf("[Received Message] Sender ID: %d (@%s)%s | Group: '%s' (ID: %d) | Content: %q",
		msg.From.ID, msg.From.UserName, fwdTag, groupName, chat.ID, text)

	if msg.Sticker != nil {
		log.Printf("[Sticker Detected] Sender ID: %d (@%s) | Group: '%s' (%d) | MsgID: %d | Pack: %q | Emoji: %q | Dimensions: %dx%d (Width: %d, Height: %d) | FileID: %q | UniqueID: %q | Size: %d bytes | Animated: %t (Capturing metadata for LLM vision inspection)",
			msg.From.ID, msg.From.UserName, groupName, chat.ID, msg.MessageID,
			msg.Sticker.SetName, msg.Sticker.Emoji, msg.Sticker.Width, msg.Sticker.Height,
			msg.Sticker.Width, msg.Sticker.Height,
			msg.Sticker.FileID, msg.Sticker.FileUniqueID, msg.Sticker.FileSize,
			msg.Sticker.IsAnimated)
	}

	if chat.IsPrivate() {
		editTag := ""
		if msg.EditDate != 0 {
			editTag = " (Edited)"
		}
		log.Printf("[Private Message%s] Sender ID: %d (@%s - %s %s) | MessageID: %d | Content: %q",
			editTag, msg.From.ID, msg.From.UserName, msg.From.FirstName, msg.From.LastName, msg.MessageID, text)
	}

	isFwd := isForwardedMessage(msg)
	fwdChatID := int64(0)
	fwdMsgID := 0
	fwdUserID := int64(0)
	fwdSenderName := ""
	if isFwd {
		if msg.ForwardFromChat != nil {
			fwdChatID = msg.ForwardFromChat.ID
		}
		if msg.ForwardFromMessageID != 0 {
			fwdMsgID = msg.ForwardFromMessageID
		}
		if msg.ForwardFrom != nil {
			fwdUserID = msg.ForwardFrom.ID
		}
		if msg.ForwardSenderName != "" {
			fwdSenderName = msg.ForwardSenderName
		}
	}

	// Record message in DB for 7-day log & 50-posts history
	dbMsg := &db.Message{
		ChatID:            chat.ID,
		MessageID:         msg.MessageID,
		UserID:            user.UserID,
		Text:              text,
		HasMedia:          hasMedia,
		HasLinks:          hasLinks,
		CreatedAt:         msg.Time(),
		Sticker:           stickerInfo,
		IsForward:         isFwd,
		ForwardFromChatID: fwdChatID,
		ForwardFromMsgID:  fwdMsgID,
		ForwardFromUserID: fwdUserID,
		ForwardSenderName: fwdSenderName,
	}
	saveErr := b.db.SaveMessage(dbMsg)
	if saveErr != nil {
		log.Printf("[Bot] Error saving message: %v", saveErr)
	}

	// Mirror private messages directly to moderation channel unless sent by a known bot admin
	if chat.IsPrivate() {
		if b.IsBotAdminUser(user) {
			log.Printf("[Private Message] Sender %d (@%s) is a known bot admin. Skipping mirror to moderation channel.", user.UserID, user.Username)
		} else {
			if err := b.SendPrivateMessageMirror(msg, dbMsg, user); err != nil {
				log.Printf("[Bot] Error mirroring private message to moderation channel: %v", err)
			}
		}
	}

	// Handle command if message is a command; unrecognized/unauthorized '!' or '/' messages still undergo moderation.
	if (msg.IsCommand() || strings.HasPrefix(text, "!")) && b.handleCommand(msg, user) {
		return
	}

	// Moderation check only for monitored groups/channels (not private chats or moderation group)
	// Skip moderation for whitelisted users with maximum reputation (>= 100)
	if (chat.IsGroup() || chat.IsSuperGroup() || chat.IsChannel()) && chat.ID != b.cfg.ModerationGroupID && user.Reputation < 100 {
		userMsgCount, _ := b.db.GetUserMessageCount(user.UserID)

		hasVerified := false
		if b.cfg.Shieldy.Enabled {
			alreadyVerified, _ := b.db.HasReceivedRepBonus(user.UserID, "Shieldy verification")
			if alreadyVerified {
				hasVerified = true
			} else if detector.IsShieldyVerificationText(text) && userMsgCount <= b.cfg.Shieldy.MaxMessages {
				repBonus := b.cfg.Shieldy.RepBonus
				if repBonus <= 0 {
					repBonus = 5
				}
				newRep, err := b.db.AdjustReputation(user.UserID, repBonus, "Shieldy verification: I am not a bot", user.UserID)
				if err != nil {
					log.Printf("[Bot Rep] Error adjusting reputation for Shieldy verification for user %d: %v", user.UserID, err)
				} else {
					log.Printf("[Shieldy Verification] User %d (@%s) verified with 'I am not a bot'. Added +%d reputation (New Rep: %d)",
						user.UserID, user.Username, repBonus, newRep)
					user.Reputation = newRep
					hasVerified = true
				}
			}
		}

		var cachedProf *db.UserProfile
		if prof, err := b.db.GetUserProfile(user.UserID); err == nil && prof != nil {
			cachedProf = prof
		}

		tCtx := &detector.TriggerContext{
			Message:           dbMsg,
			RawMessage:        msg,
			Text:              text,
			User:              user,
			LanguageCode:      msg.From.LanguageCode,
			IsPremium:         user.IsPremium,
			IsNewUser:         isNewUser,
			UserMessageCount:  userMsgCount,
			ChatID:            chat.ID,
			GroupTitle:        chat.Title,
			HasVerifiedNotBot: hasVerified,
		}
		applyProfileToTriggerCtx := func(p *db.UserProfile) {
			if p == nil {
				return
			}
			tCtx.UserBio = p.Bio
			tCtx.HasPrivateForwards = p.HasPrivateForwards
			tCtx.PersonalChatTitle = p.PersonalChatTitle
			tCtx.PersonalChatUsername = p.PersonalChatUsername
			tCtx.BusinessIntro = p.BusinessIntro
			tCtx.HasPhoto = p.HasPhoto
			tCtx.PhotoCount = p.PhotoCount
		}
		applyProfileToTriggerCtx(cachedProf)

		if det := b.Detector(); det != nil {
			detectStart := time.Now()
			// Fast-path: evaluate zero-API triggers (CJK, Russian, custom_sticker, red_packet, cached bio) first.
			results, err := det.Evaluate(tCtx)
			if err == nil && len(results) == 0 {
				if cachedProf == nil && (isNewUser || userMsgCount <= 1) {
					if prof, pErr := b.FetchUserProfile(user.UserID); pErr == nil && prof != nil {
						cachedProf = prof
						applyProfileToTriggerCtx(cachedProf)
					}
				}
				isSec, isMember, pNames := b.CheckSecondaryGroupAndPrimaryMembership(chat.ID, user.UserID)
				tCtx.IsSecondaryGroup = isSec
				tCtx.IsMemberOfPrimaryGroup = isMember
				tCtx.PrimaryGroupNames = pNames
				tCtx.MentionedEntities = b.ExtractMentionedEntities(msg, text, chat.ID)

				results, err = det.Evaluate(tCtx)
				if err == nil && len(results) == 0 {
					results, err = b.EvaluateProfileRiskFallback(tCtx, cachedProf)
				}
			}
			detectMs := time.Since(detectStart).Milliseconds()
			if err != nil {
				log.Printf("[Bot] Error evaluating detection triggers: %v", err)
			} else if len(results) > 0 {
				actionStart := time.Now()
				actionTaken := false
				firstTriggerID := ""
				var mergedActions []detector.Action
				seenDelete, seenBan, seenFlag := false, false, false
				for _, res := range results {
					if firstTriggerID == "" {
						firstTriggerID = res.TriggerID
					}
					log.Printf("[Bot Trigger] Rule '%s' fired for user %d in chat %d: %s", res.TriggerID, user.UserID, chat.ID, res.Reason)
					for _, act := range res.Actions {
						switch act.Type {
						case detector.ActionDeleteMessage:
							if !seenDelete {
								seenDelete = true
								mergedActions = append(mergedActions, act)
							}
						case detector.ActionBanUser:
							if !seenBan {
								seenBan = true
								mergedActions = append(mergedActions, act)
							}
						case detector.ActionFlagMessage:
							if !seenFlag {
								seenFlag = true
								mergedActions = append(mergedActions, act)
							}
						default:
							mergedActions = append(mergedActions, act)
						}
						if act.Type == detector.ActionDeleteMessage || act.Type == detector.ActionBanUser || act.Type == detector.ActionFlagMessage {
							actionTaken = true
						}
					}
				}
				if len(mergedActions) > 0 {
					b.ExecuteActions(chat.ID, user, dbMsg, mergedActions)
				}
				if seenBan {
					seenBots := make(map[string]bool)
					for _, m := range botMentions {
						if len(m) > 1 {
							b.banMentionedBot(chat.ID, user, m[1], 0, seenBots)
						}
					}
					for _, m := range tCtx.MentionedEntities {
						if m.IsBot && m.Username != "" {
							b.banMentionedBot(chat.ID, user, m.Username, m.UserID, seenBots)
						}
					}
				}
				actionMs := time.Since(actionStart).Milliseconds()
				if actionTaken {
					b.recordLatency("message_trigger", firstTriggerID, chat.ID, user.UserID, true, detectMs, actionMs, time.Since(receivedAt).Milliseconds(), tgLagMs)
					return
				}
			}
		}

		if (chat.IsGroup() || chat.IsSuperGroup()) && chat.ID != b.moderationGroupID() &&
			saveErr == nil && msg.SenderChat == nil && !isSuperAdmin && !isGroupAdmin && !isBotAdmin && user.Reputation < 100 &&
			b.handleProxyHiring(user, dbMsg, msg.EditDate == 0 && !containsBlockquote(msg)) {
			return
		}

		// First message seen from user in monitored channel/group and message is empty:
		// Don't flag, just send a silent info message to the moderation channel.
		if (isNewUser || userMsgCount <= 1) && strings.TrimSpace(text) == "" && msg.EditDate == 0 {
			log.Printf("[Bot] First message from user %d in chat %d is empty. Sending silent info message to moderation channel.", user.UserID, chat.ID)
			if err := b.SendFirstEmptyMessageInfo(chat.ID, dbMsg, user, chat.Title); err != nil {
				log.Printf("[Bot] Error sending first empty message info: %v", err)
			}
			return
		}

		flagged := b.checkAutoFlagRules(msg, dbMsg, user, chat.Title)
		if flagged {
			b.recordLatency("auto_flag", "auto_flag", chat.ID, user.UserID, true, 0, 0, time.Since(receivedAt).Milliseconds(), tgLagMs)
		} else {
			b.recordLatency("clean_message", "", chat.ID, user.UserID, false, 0, 0, time.Since(receivedAt).Milliseconds(), tgLagMs)
			if strings.TrimSpace(text) != "" && msg.EditDate == 0 {
				b.bumpUnflaggedReputation(user)
			}
		}
	}
}

func (b *Bot) bumpUnflaggedReputation(user *db.User) {
	if user == nil || user.Reputation >= 100 {
		return
	}

	alreadyBumped, err := b.db.HasReceivedDailyRepBump(user.UserID, "Daily unflagged message")
	if err != nil {
		log.Printf("[Bot Rep] Error checking daily rep bump for user %d: %v", user.UserID, err)
		return
	}

	if !alreadyBumped {
		newRep, err := b.db.AdjustReputationWithCap(user.UserID, 1, 100, "Daily unflagged message activity", user.UserID)
		if err != nil {
			log.Printf("[Bot Rep] Error bumping reputation for user %d: %v", user.UserID, err)
		} else {
			log.Printf("[Bot Rep] User %d reputation bumped +1 for unflagged message activity (New Rep: %d)", user.UserID, newRep)
			user.Reputation = newRep
		}
	}
}

func (b *Bot) checkAutoFlagRules(msg *tgbotapi.Message, dbMsg *db.Message, user *db.User, groupTitle string) bool {
	if !b.cfg.AutoFlag.Enabled || msg == nil || msg.Chat == nil || dbMsg == nil || user == nil {
		return false
	}

	// If this original (non-edited) message already has an active pending flag, avoid duplicate processing/alerts.
	// Edited messages still undergo Rule 1 (DeleteOnLinks) & Rule 2 (BlockedKeywords) so newly edited-in links are removed.
	alreadyPending := false
	if msg.MessageID > 0 {
		if hasPending, err := b.db.HasPendingFlag(msg.Chat.ID, msg.MessageID); err == nil && hasPending {
			if msg.EditDate == 0 {
				log.Printf("[AutoFlag] Message %d in chat %d is already pending moderation review. Skipping duplicate check.", msg.MessageID, msg.Chat.ID)
				return true
			}
			alreadyPending = true
		}
	}

	var reasons []string
	deletedMessage := false

	userMsgCount, _ := b.db.GetUserMessageCount(user.UserID)

	// Rule 1: Untrusted User with Web Link (Aggressively removed and forwarded to moderation)
	if b.cfg.AutoFlag.FlagOnLinks && dbMsg.HasLinks {
		isNewUser := userMsgCount <= b.cfg.AutoFlag.NewUserMinPosts
		isLowRep := user.Reputation < b.cfg.AutoFlag.LowRepThreshold

		if isNewUser && isLowRep {
			reasons = append(reasons, fmt.Sprintf("Untrusted new user (%d <= %d posts) with low reputation (%d < %d) posted web link",
				userMsgCount, b.cfg.AutoFlag.NewUserMinPosts, user.Reputation, b.cfg.AutoFlag.LowRepThreshold))
		} else if isLowRep {
			reasons = append(reasons, fmt.Sprintf("Untrusted user with low reputation (%d < %d) posted web link",
				user.Reputation, b.cfg.AutoFlag.LowRepThreshold))
		}

		if len(reasons) > 0 && b.cfg.AutoFlag.DeleteOnLinks {
			log.Printf("[AutoFlag] Aggressively removing message %d in chat %d (%s) from untrusted user %d (@%s, rep=%d, posts=%d) containing web link",
				msg.MessageID, msg.Chat.ID, groupTitle, user.UserID, user.Username, user.Reputation, userMsgCount)
			deletedMessage = true
			if err := b.DeleteGroupMessage(msg.Chat.ID, msg.MessageID); err != nil {
				log.Printf("[AutoFlag Error] Failed to delete message %d in chat %d: %v", msg.MessageID, msg.Chat.ID, err)
			}
		}
	}
	_ = alreadyPending

	// Rule 2: Blocked Keywords & DB Spam Snippets
	lowerText := strings.ToLower(dbMsg.Text)
	matchedKw := false
	for _, kw := range b.cfg.AutoFlag.BlockedKeywords {
		if kw != "" && strings.Contains(lowerText, strings.ToLower(kw)) {
			reasons = append(reasons, fmt.Sprintf("Contains keyword: '%s'", kw))
			matchedKw = true
			break
		}
	}
	if !matchedKw {
		dbSnippets, _ := b.db.GetSpamSnippetStrings()
		for _, snip := range dbSnippets {
			if snip != "" && strings.Contains(lowerText, strings.ToLower(snip)) {
				reasons = append(reasons, fmt.Sprintf("Contains spam snippet: '%s'", snip))
				break
			}
		}
	}

	// Rule 3: Reputation below flag threshold
	// Only evaluate on original messages (not edits), and skip if already approved
	if msg.EditDate == 0 && user.Reputation <= b.cfg.Reputation.FlagThreshold {
		if hasApproved, err := b.db.HasApprovedFlag(msg.Chat.ID, msg.MessageID); err == nil && hasApproved {
			log.Printf("[AutoFlag] Message %d in chat %d was previously approved. Skipping low-reputation re-flag.", msg.MessageID, msg.Chat.ID)
		} else {
			reasons = append(reasons, fmt.Sprintf("Reputation at/below threshold (%d <= %d)", user.Reputation, b.cfg.Reputation.FlagThreshold))
		}
	}

	if len(reasons) > 0 {
		if deletedMessage {
			reasons[0] = "[Auto-Removed] " + reasons[0]
		}
		reasonStr := strings.Join(reasons, " | ")
		log.Printf("[AutoFlag] Triggered for user %d in chat %d (%s): %s", user.UserID, msg.Chat.ID, groupTitle, reasonStr)

		flag, err := b.db.CreateFlaggedPost(msg.Chat.ID, msg.MessageID, user.UserID, reasonStr)
		if err != nil {
			if errors.Is(err, db.ErrAlreadyFlagged) {
				log.Printf("[AutoFlag] Message %d in chat %d is already pending moderation review. Skipping duplicate alert.", msg.MessageID, msg.Chat.ID)
				return true
			}
			log.Printf("[AutoFlag] Error saving flagged post: %v", err)
			return true
		}

		if err := b.SendModAlert(flag, dbMsg, user, groupTitle); err != nil {
			log.Printf("[AutoFlag] Error sending mod alert: %v", err)
		}
		return true
	}
	return false
}

func containsBlockquote(msg *tgbotapi.Message) bool {
	isQuote := func(e tgbotapi.MessageEntity) bool {
		return e.Type == "blockquote" || e.Type == "expandable_blockquote"
	}
	return slices.ContainsFunc(msg.Entities, isQuote) || slices.ContainsFunc(msg.CaptionEntities, isQuote)
}

func containsLinks(msg *tgbotapi.Message) bool {
	if msg == nil {
		return false
	}

	for _, text := range []string{msg.Text, msg.Caption} {
		if text != "" && webLinkRegex.MatchString(text) {
			return true
		}
	}

	for _, entities := range [][]tgbotapi.MessageEntity{msg.Entities, msg.CaptionEntities} {
		for _, e := range entities {
			if e.Type == "url" || e.Type == "text_link" {
				return true
			}
		}
	}

	if msg.ReplyMarkup != nil {
		for _, row := range msg.ReplyMarkup.InlineKeyboard {
			for _, btn := range row {
				if btn.URL != nil && *btn.URL != "" {
					return true
				}
			}
		}
	}

	return false
}

func isServiceMessage(msg *tgbotapi.Message) bool {
	if msg == nil {
		return false
	}
	return len(msg.NewChatMembers) > 0 ||
		msg.LeftChatMember != nil ||
		msg.PinnedMessage != nil ||
		msg.GroupChatCreated ||
		msg.SuperGroupChatCreated ||
		msg.ChannelChatCreated ||
		msg.MigrateToChatID != 0 ||
		msg.MigrateFromChatID != 0
}

func extractMessageText(msg *tgbotapi.Message) string {
	if msg == nil {
		return ""
	}
	if msg.Text != "" {
		return msg.Text
	}
	if msg.Caption != "" {
		return msg.Caption
	}
	if msg.Photo != nil {
		return "[Photo]"
	}
	if msg.Sticker != nil {
		if msg.Sticker.Emoji != "" {
			return fmt.Sprintf("[Sticker %s]", msg.Sticker.Emoji)
		}
		return "[Sticker]"
	}
	if msg.Document != nil {
		if msg.Document.FileName != "" {
			return fmt.Sprintf("[Document: %s]", msg.Document.FileName)
		}
		return "[Document]"
	}
	if msg.Video != nil {
		return "[Video]"
	}
	if msg.Voice != nil {
		return "[Voice Message]"
	}
	if msg.Audio != nil {
		return "[Audio]"
	}
	if msg.Animation != nil {
		return "[Animation/GIF]"
	}
	if msg.Poll != nil {
		return fmt.Sprintf("[Poll: %s]", msg.Poll.Question)
	}
	if msg.Contact != nil {
		name := strings.TrimSpace(msg.Contact.FirstName + " " + msg.Contact.LastName)
		if name != "" {
			return fmt.Sprintf("[Contact: %s (%s)]", name, msg.Contact.PhoneNumber)
		}
		return fmt.Sprintf("[Contact: %s]", msg.Contact.PhoneNumber)
	}
	if msg.Location != nil {
		return "[Location]"
	}
	if msg.Venue != nil {
		if msg.Venue.Title != "" {
			return fmt.Sprintf("[Venue: %s (%s)]", msg.Venue.Title, msg.Venue.Address)
		}
		return "[Venue]"
	}
	if isForwardedMessage(msg) {
		if msg.ForwardFrom != nil {
			botTag := ""
			if msg.ForwardFrom.IsBot {
				botTag = " bot"
			}
			if msg.ForwardFrom.UserName != "" {
				return fmt.Sprintf("[Forwarded from%s @%s]", botTag, msg.ForwardFrom.UserName)
			}
			fName := strings.TrimSpace(msg.ForwardFrom.FirstName + " " + msg.ForwardFrom.LastName)
			if fName != "" {
				return fmt.Sprintf("[Forwarded from%s %s (%d)]", botTag, fName, msg.ForwardFrom.ID)
			}
			return fmt.Sprintf("[Forwarded from%s ID %d]", botTag, msg.ForwardFrom.ID)
		}
		if msg.ForwardFromChat != nil {
			return fmt.Sprintf("[Forwarded from %s (`%d`)]", msg.ForwardFromChat.Title, msg.ForwardFromChat.ID)
		}
		if msg.ForwardSenderName != "" {
			return fmt.Sprintf("[Forwarded from %s]", msg.ForwardSenderName)
		}
		return "[Forwarded Message]"
	}
	return ""
}

func isForwardedMessage(msg *tgbotapi.Message) bool {
	if msg == nil {
		return false
	}
	return msg.IsAutomaticForward || msg.ForwardFrom != nil || msg.ForwardFromChat != nil || msg.ForwardSenderName != "" || msg.ForwardDate != 0 || msg.ForwardFromMessageID != 0
}

// handleUserJoined handles a user joining a group, supergroup, or channel.
// It logs their join event, retrieves their profile and bio, checks against spam bio filters, and bans/kicks them if matched.
func (b *Bot) handleUserJoined(chatID int64, groupTitle, chatType string, tgUser *tgbotapi.User, joinMsg *tgbotapi.Message, date int, inviterID int64, premium bool) {
	if tgUser == nil || tgUser.ID == 0 || (b.botUser.ID != 0 && tgUser.ID == b.botUser.ID) {
		return
	}

	// Don't run moderation in private moderation channel
	if b.cfg.ModerationGroupID != 0 && chatID == b.cfg.ModerationGroupID {
		return
	}
	receivedAt := time.Now()
	joinedAt := receivedAt
	var tgLagMs int64
	if date > 0 {
		joinedAt = time.Unix(int64(date), 0)
		if lag := receivedAt.Sub(joinedAt).Milliseconds(); lag > 0 {
			tgLagMs = lag
		}
	}

	if groupTitle == "" {
		groupTitle = fmt.Sprintf("Chat %d", chatID)
		if group, err := b.db.GetGroup(chatID); err == nil && group != nil && group.Title != "" {
			groupTitle = group.Title
		}
	}
	if chatType == "" {
		if group, err := b.db.GetGroup(chatID); err == nil && group != nil && group.Type != "" {
			chatType = group.Type
		}
	}

	log.Printf("[User Joined] User/Bot %d (@%s - %s %s, bot: %t) joined chat %d (%s, type: %s)",
		tgUser.ID, tgUser.UserName, tgUser.FirstName, tgUser.LastName, tgUser.IsBot, chatID, groupTitle, chatType)

	// Get or create user record in DB
	user, _, err := b.db.GetOrCreateUser(
		tgUser.ID,
		tgUser.UserName,
		tgUser.FirstName,
		tgUser.LastName,
		b.cfg.Reputation.DefaultInitial,
	)
	if err != nil {
		log.Printf("[Bot] Error getting/creating user %d on join: %v", tgUser.ID, err)
		return
	}

	if tgUser.IsBot {
		user.IsBot = true
		_ = b.db.UpdateUserIsBot(user.UserID, true)
	}

	b.recordUserMetadata(user, tgUser.LanguageCode, premium)
	// Whitelist: users with reputation >= 100, SuperAdmin, or BotAdmin are exempt
	if user.Reputation >= 100 || (b.superAdminID() != 0 && user.UserID == b.superAdminID()) || user.IsAdmin {
		log.Printf("[User Joined] User %d (@%s) is exempt/whitelisted (reputation: %d, admin: %v). Skipping join triggers.",
			user.UserID, user.Username, user.Reputation, user.IsAdmin)
		return
	}

	// Record the service message before any ban so a failed deletion can be retried.
	joinMsgID := int64(0)
	if joinMsg != nil {
		joinMsgID = int64(joinMsg.MessageID)
	}
	logJoin := b.db.LogUserJoinWithMessage
	if date > 0 {
		logJoin = b.db.LogTelegramJoin
	}
	if err := logJoin(user.UserID, chatID, groupTitle, chatType, joinMsgID, joinedAt); err != nil {
		log.Printf("[Bot] Error logging channel/group join for user %d in chat %d: %v", user.UserID, chatID, err)
	}

	if inviterID != 0 {
		inviter, err := b.db.GetUserByID(inviterID)
		if err == nil && inviter != nil && inviter.IsBanned {
			log.Printf("[Bot] User/Bot %d joined chat %d invited by banned user %d (@%s). Enforcing recursive ban...",
				tgUser.ID, chatID, inviter.UserID, inviter.Username)
			if joinMsg != nil {
				_ = b.deleteJoinMessage(chatID, joinMsg.MessageID)
			}
			b.DeleteShieldyMessagesForUser(chatID, user.UserID, user.Username)
			_ = b.BanUserAcrossAllGroups(user.UserID, chatID)
			return
		}
	}

	// Check if this username or user ID is in the ban list, or invited by a banned user
	if b.checkAndEnforceBanList(chatID, tgUser, user, joinMsg, "", true) {
		return
	}

	// If user is already marked banned in DB, enforce ban in this chat
	if user.IsBanned {
		log.Printf("[Bot] User %d joining chat %d is already banned in DB. Enforcing ban...", user.UserID, chatID)
		if joinMsg != nil {
			_ = b.deleteJoinMessage(chatID, joinMsg.MessageID)
		}
		b.DeleteShieldyMessagesForUser(chatID, user.UserID, user.Username)
		_ = b.BanUserAcrossAllGroups(user.UserID, chatID)
		return
	}

	// 1. Fetch user profile and bio
	profile, err := b.FetchUserProfile(user.UserID)
	if err != nil {
		log.Printf("[User Joined] Could not fetch profile for user %d (@%s): %v", user.UserID, user.Username, err)
	}
	if profile == nil {
		if cachedProf, err := b.db.GetUserProfile(user.UserID); err == nil && cachedProf != nil {
			profile = cachedProf
		}
	}

	// 2. Evaluate join triggers through unified detector pipeline
	detectStart := time.Now()
	results, err := b.EvaluateUserContext(user, profile, chatID, groupTitle, true, 0)
	detectMs := time.Since(detectStart).Milliseconds()
	if err != nil {
		log.Printf("[User Joined] Error evaluating triggers for user %d: %v", user.UserID, err)
	}

	for _, res := range results {
		if res != nil && res.Triggered {
			actionStart := time.Now()
			log.Printf("[Bot Trigger] Rule '%s' fired on join for user %d (@%s) in chat %d: %s",
				res.TriggerID, user.UserID, user.Username, chatID, res.Reason)

			msgID := 0
			if joinMsg != nil {
				msgID = joinMsg.MessageID
			}
			alertMsg := &db.Message{
				ChatID:    chatID,
				MessageID: msgID,
				UserID:    user.UserID,
				Text:      FormatUserTriggerAlertSnippet(res.TriggerID, user, profile),
				CreatedAt: time.Now(),
			}

			b.executeActions(chatID, user, alertMsg, res.Actions, joinMsg != nil)
			actionMs := time.Since(actionStart).Milliseconds()
			b.recordLatency("join_trigger", res.TriggerID, chatID, user.UserID, true, detectMs, actionMs, time.Since(receivedAt).Milliseconds(), tgLagMs)
			return
		}
	}
}

func (b *Bot) handleShieldyChallengeMessage(msg *tgbotapi.Message, text string) {
	if msg == nil || msg.Chat == nil {
		return
	}

	targetUserID, targetUsername := b.ExtractTargetUserFromShieldyMessage(msg)
	log.Printf("[Shieldy] Remembered Shieldy challenge message ID %d in chat %d (%s) (Target: User %d, @%s): %q",
		msg.MessageID, msg.Chat.ID, msg.Chat.Title, targetUserID, targetUsername, text)

	_ = b.db.SaveShieldyMessage(msg.Chat.ID, msg.MessageID, targetUserID, targetUsername, text, msg.Time())

	// If the target user was already banned (e.g. banned on join due to profile triggers),
	// immediately delete the redundant Shieldy challenge message.
	if targetUserID != 0 {
		if u, err := b.db.GetUserByID(targetUserID); err == nil && u != nil && u.IsBanned {
			log.Printf("[Shieldy] Target user %d is already banned (profile kick/ban). Immediately deleting Shieldy message %d in chat %d...",
				targetUserID, msg.MessageID, msg.Chat.ID)
			_ = b.DeleteGroupMessage(msg.Chat.ID, msg.MessageID)
			_ = b.db.DeleteShieldyMessage(msg.Chat.ID, msg.MessageID)
			return
		}
	}
	if targetUsername != "" {
		if u, err := b.db.GetUserByUsername(targetUsername); err == nil && u != nil && u.IsBanned {
			log.Printf("[Shieldy] Target user @%s (ID %d) is already banned (profile kick/ban). Immediately deleting Shieldy message %d in chat %d...",
				targetUsername, u.UserID, msg.MessageID, msg.Chat.ID)
			_ = b.DeleteGroupMessage(msg.Chat.ID, msg.MessageID)
			_ = b.db.DeleteShieldyMessage(msg.Chat.ID, msg.MessageID)
			return
		}
	}
}

// ExtractTargetUserFromShieldyMessage extracts target user details (ID, username) from a Shieldy challenge message.
func (b *Bot) ExtractTargetUserFromShieldyMessage(msg *tgbotapi.Message) (targetUserID int64, targetUsername string) {
	if msg == nil {
		return 0, ""
	}

	// 1. Check message entities for text mentions or username mentions
	for _, ent := range msg.Entities {
		if ent.Type == "text_mention" && ent.User != nil {
			targetUserID = ent.User.ID
			targetUsername = ent.User.UserName
			return targetUserID, targetUsername
		}
		if ent.Type == "mention" {
			if mentionText, ok := extractUTF16EntityText(msg.Text, ent.Offset, ent.Length); ok {
				targetUsername = strings.TrimPrefix(mentionText, "@")
				if u, err := b.db.GetUserByUsername(targetUsername); err == nil && u != nil {
					targetUserID = u.UserID
					return targetUserID, targetUsername
				}
			}
		}
	}

	// 2. Check reply to message
	if msg.ReplyToMessage != nil && msg.ReplyToMessage.From != nil && !msg.ReplyToMessage.From.IsBot {
		targetUserID = msg.ReplyToMessage.From.ID
		targetUsername = msg.ReplyToMessage.From.UserName
		return targetUserID, targetUsername
	}

	// 3. Regex match for @username in text
	text := msg.Text
	if text == "" && msg.Caption != "" {
		text = msg.Caption
	}
	if matches := shieldyUsernameRegex.FindStringSubmatch(text); len(matches) > 1 {
		targetUsername = matches[1]
		if u, err := b.db.GetUserByUsername(targetUsername); err == nil && u != nil {
			targetUserID = u.UserID
			return targetUserID, targetUsername
		}
	}

	// 4. Fallback: Check recent user join in this chat (within last 3 minutes)
	if msg.Chat != nil && msg.Chat.ID != 0 {
		if recentJoins, err := b.db.GetRecentChatJoins(msg.Chat.ID, 3*time.Minute); err == nil && len(recentJoins) > 0 {
			targetUserID = recentJoins[0].UserID
			if u, err := b.db.GetUserByID(targetUserID); err == nil && u != nil {
				targetUsername = u.Username
			}
		}
	}

	return targetUserID, targetUsername
}

// ExtractMentionedEntities extracts all users/bots mentioned in a message and determines whether
// each is already an active member of the specified chat.
func (b *Bot) ExtractMentionedEntities(msg *tgbotapi.Message, text string, chatID int64) []detector.MentionedEntity {
	if msg == nil {
		return nil
	}

	candidates := make(map[string]detector.MentionedEntity)

	// Helper to add candidate by username
	addUsername := func(username string, isBot bool, userID int64) {
		clean := db.CleanUsername(username)
		if clean == "" {
			return
		}
		if _, exists := candidates[clean]; !exists {
			candidates[clean] = detector.MentionedEntity{
				Username: clean,
				UserID:   userID,
				IsBot:    isBot || strings.HasSuffix(clean, "bot"),
			}
		} else if userID != 0 {
			ent := candidates[clean]
			ent.UserID = userID
			if isBot {
				ent.IsBot = true
			}
			candidates[clean] = ent
		}
	}

	// 1. Scan message entities
	for _, entities := range [][]tgbotapi.MessageEntity{msg.Entities, msg.CaptionEntities} {
		for _, e := range entities {
			if e.Type == "mention" {
				if mentionStr, ok := extractUTF16EntityText(text, e.Offset, e.Length); ok {
					addUsername(mentionStr, false, 0)
				}
			} else if e.Type == "text_mention" && e.User != nil {
				if e.User.UserName != "" {
					addUsername(e.User.UserName, e.User.IsBot, e.User.ID)
				} else {
					key := fmt.Sprintf("id:%d", e.User.ID)
					candidates[key] = detector.MentionedEntity{
						Username: "",
						UserID:   e.User.ID,
						IsBot:    e.User.IsBot,
					}
				}
			}
		}
	}

	// 2. Scan plain text for @username regex
	matches := usernameMentionRegex.FindAllStringSubmatch(text, -1)
	for _, m := range matches {
		if len(m) > 1 {
			addUsername(m[1], false, 0)
		}
	}

	if len(candidates) == 0 {
		return nil
	}

	const maxResolvedMentions = 15
	// Build a deterministic slice prioritizing IsBot / text_mention entities so
	// dummy mentions cannot probabilistically push bot targets past the cap.
	ordered := make([]detector.MentionedEntity, 0, len(candidates))
	for _, ent := range candidates {
		if ent.IsBot || ent.UserID != 0 {
			ordered = append(ordered, ent)
		}
	}
	for _, ent := range candidates {
		if !ent.IsBot && ent.UserID == 0 {
			ordered = append(ordered, ent)
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].IsBot != ordered[j].IsBot {
			return ordered[i].IsBot
		}
		if (ordered[i].UserID != 0) != (ordered[j].UserID != 0) {
			return ordered[i].UserID != 0
		}
		return ordered[i].Username < ordered[j].Username
	})

	var results []detector.MentionedEntity
	seenUIDs := make(map[int64]bool)
	for _, ent := range ordered {
		if len(results) >= maxResolvedMentions {
			break
		}
		// Filter out our own bot
		if b.botUser.ID != 0 && ent.UserID == b.botUser.ID {
			continue
		}
		if b.botUser.UserName != "" && strings.EqualFold(ent.Username, b.botUser.UserName) {
			continue
		}

		// Filter out the sender
		if msg.From != nil {
			if ent.UserID != 0 && ent.UserID == msg.From.ID {
				continue
			}
			if msg.From.UserName != "" && strings.EqualFold(ent.Username, msg.From.UserName) {
				continue
			}
		}

		// Determine if entity is currently in the group (using bounded cache to prevent API amplification)
		inGroup := false
		if chatID < 0 { // Monitored group or supergroup
			if ent.UserID == 0 && ent.Username != "" {
				if u, err := b.db.GetUserByUsername(ent.Username); err == nil && u != nil {
					ent.UserID = u.UserID
					if u.IsBot {
						ent.IsBot = true
					}
				}
			}
			if ent.UserID != 0 {
				if seenUIDs[ent.UserID] {
					continue
				}
				seenUIDs[ent.UserID] = true
				if cached, ok := b.mentionMemberCache.get(chatID, ent.UserID); ok {
					inGroup = cached
				} else {
					cm, err := b.GetChatMember(tgbotapi.GetChatMemberConfig{
						ChatConfigWithUser: tgbotapi.ChatConfigWithUser{
							ChatID: chatID,
							UserID: ent.UserID,
						},
					})
					if err == nil && (cm.Status == "member" || cm.Status == "administrator" || cm.Status == "creator" || cm.Status == "restricted") {
						inGroup = true
					}
					b.mentionMemberCache.set(chatID, ent.UserID, inGroup)
				}
			}
		}

		ent.IsInGroup = inGroup
		results = append(results, ent)
	}

	return results
}

func (b *Bot) handleSenderChatMessage(msg *tgbotapi.Message) {
	if msg == nil || msg.Chat == nil || msg.SenderChat == nil {
		return
	}
	// Ignore posts sent by the group/channel itself or automatic linked-channel forwards.
	if msg.SenderChat.ID == msg.Chat.ID || msg.IsAutomaticForward {
		return
	}
	if modID := b.moderationGroupID(); modID != 0 && msg.Chat.ID == modID {
		return
	}
	text := extractMessageText(msg)
	hasLink := b.cfg.AutoFlag.Enabled && b.cfg.AutoFlag.FlagOnLinks && b.cfg.AutoFlag.DeleteOnLinks && containsLinks(msg)
	if strings.TrimSpace(text) == "" && !hasLink {
		return
	}
	hasBlockedKW := false
	if strings.TrimSpace(text) != "" {
		if len(b.cfg.AutoFlag.BlockedKeywords) > 0 {
			if matched, _ := db.MatchSpamBio(text, b.cfg.AutoFlag.BlockedKeywords...); matched {
				hasBlockedKW = true
			}
		}
		if !hasBlockedKW && b.db != nil {
			if dbSnippets, err := b.db.GetSpamSnippetStrings(); err == nil && len(dbSnippets) > 0 {
				if matched, _ := db.MatchSpamBio(text, dbSnippets...); matched {
					hasBlockedKW = true
				}
			}
		}
	}
	if hasBlockedKW || hasLink {
		log.Printf("[Bot SenderChat] Deleting/banning sender chat %d (@%s) in chat %d (blockedKW=%v link=%v)",
			msg.SenderChat.ID, msg.SenderChat.UserName, msg.Chat.ID, hasBlockedKW, hasLink)
		_ = b.DeleteGroupMessage(msg.Chat.ID, msg.MessageID)
		_, _ = b.Request(tgbotapi.BanChatSenderChatConfig{
			ChatID:       msg.Chat.ID,
			SenderChatID: msg.SenderChat.ID,
		})
	}
}

func (b *Bot) checkAndEnforceBanList(chatID int64, tgUser *tgbotapi.User, dbUser *db.User, msg *tgbotapi.Message, text string, sendAlert bool) bool {
	if tgUser == nil || b.isProtectedUser(tgUser.ID) {
		return false
	}
	start := time.Now()
	var bannedUsername bool
	var bRec *db.BannedUsernameRecord
	if tgUser.UserName != "" {
		var err error
		bannedUsername, bRec, err = b.db.IsUsernameBanned(tgUser.UserName)
		if err != nil {
			log.Printf("[Bot Autoban] IsUsernameBanned failed for @%s: %v", tgUser.UserName, err)
		}
	}
	bannedUserID, bRecID, err := b.db.IsUserIDBannedInBanList(tgUser.ID)
	if err != nil {
		log.Printf("[Bot Autoban] IsUserIDBannedInBanList failed for %d: %v", tgUser.ID, err)
	}
	invitedByBanned, inviterID, err := b.db.IsInvitedByBannedUser(tgUser.ID)
	if err != nil {
		log.Printf("[Bot Autoban] IsInvitedByBannedUser failed for %d: %v", tgUser.ID, err)
	}

	if !bannedUsername && !bannedUserID && !invitedByBanned {
		return false
	}

	reasonStr := "matches ban list"
	inviterRef := int64(0)
	if bRec != nil && bRec.Reason != "" {
		reasonStr = bRec.Reason
		inviterRef = bRec.BannedByUserID
	} else if bRecID != nil && bRecID.Reason != "" {
		reasonStr = bRecID.Reason
		inviterRef = bRecID.BannedByUserID
	} else if invitedByBanned {
		reasonStr = fmt.Sprintf("Invited by banned user %d", inviterID)
		inviterRef = inviterID
	}

	log.Printf("[Bot Autoban] User/Bot %d (@%s) matches ban list (%s). Enforcing autoban in chat %d...",
		tgUser.ID, tgUser.UserName, reasonStr, chatID)

	if err := b.db.SetUserBanned(tgUser.ID, true); err != nil {
		log.Printf("[Bot Autoban] SetUserBanned failed for %d: %v", tgUser.ID, err)
	}
	if tgUser.UserName != "" {
		if err := b.db.UpdateBannedUsernameUserID(tgUser.UserName, tgUser.ID); err != nil {
			log.Printf("[Bot Autoban] UpdateBannedUsernameUserID failed for @%s: %v", tgUser.UserName, err)
		}
	}
	if inviterRef != 0 {
		if err := b.db.RecordUserInvite(inviterRef, tgUser.ID, chatID); err != nil {
			log.Printf("[Bot Autoban] RecordUserInvite failed (%d -> %d): %v", inviterRef, tgUser.ID, err)
		}
	}
	if dbUser != nil {
		dbUser.IsBanned = true
		dbUser.Reputation = -50
	}

	if msg != nil {
		if len(msg.NewChatMembers) > 0 {
			_ = b.deleteJoinMessage(chatID, msg.MessageID)
		} else {
			_ = b.DeleteGroupMessage(chatID, msg.MessageID)
		}
		if msg.ForwardFromMessageID > 0 {
			var fwdChatID int64
			if msg.ForwardFromChat != nil {
				fwdChatID = msg.ForwardFromChat.ID
			}
			b.deleteForwardedOriginalIfOwned(chatID, fwdChatID, msg.ForwardFromMessageID, tgUser.ID)
		}
	}
	b.DeleteShieldyMessagesForUser(chatID, tgUser.ID, tgUser.UserName)
	if sendAlert {
		b.DeleteRecentMessagesForUser(tgUser.ID, chatID)
	}
	if err := b.BanUserAcrossAllGroups(tgUser.ID, chatID); err != nil {
		log.Printf("[Bot Autoban] BanUserAcrossAllGroups failed for %d: %v", tgUser.ID, err)
	}
	if err := b.db.SetReputation(tgUser.ID, -50, fmt.Sprintf("Autoban: in ban list (%s)", reasonStr), 0); err != nil {
		log.Printf("[Bot Autoban] SetReputation failed for %d: %v", tgUser.ID, err)
	}

	if sendAlert {
		alertUser := dbUser
		if alertUser == nil {
			alertUser = &db.User{
				UserID:     tgUser.ID,
				Username:   tgUser.UserName,
				FirstName:  tgUser.FirstName,
				LastName:   tgUser.LastName,
				IsBanned:   true,
				Reputation: -50,
			}
		}
		alertText := fmt.Sprintf("[Autoban]: Joining user/bot @%s matched ban list (%s)", tgUser.UserName, reasonStr)
		msgID := 0
		if msg != nil && text != "" {
			msgID = msg.MessageID
			alertText = fmt.Sprintf("[Autoban]: Banned user/bot @%s sent message %d: %q (%s)", tgUser.UserName, msg.MessageID, text, reasonStr)
		}
		alertMsg := &db.Message{
			ChatID:    chatID,
			MessageID: msgID,
			UserID:    tgUser.ID,
			Text:      alertText,
			CreatedAt: time.Now(),
		}
		_ = b.SendTriggerBanAlert(chatID, alertUser, alertMsg, fmt.Sprintf("Autoban: in ban list (%s)", reasonStr))
	}
	var tgLagMs int64
	if msg != nil && msg.Date > 0 {
		if lag := start.Sub(msg.Time()).Milliseconds(); lag > 0 {
			tgLagMs = lag
		}
	}
	evType := "banlist_join"
	if msg != nil && text != "" {
		evType = "banlist_message"
	} else if !sendAlert {
		evType = "banlist_chat_member"
	}
	totalMs := time.Since(start).Milliseconds()
	b.recordLatency(evType, "ban_list", chatID, tgUser.ID, true, 0, totalMs, totalMs, tgLagMs)
	return true
}

func (b *Bot) recordLatency(eventType, triggerID string, chatID, userID int64, actionTaken bool, detectMs, actionMs, totalMs, tgLagMs int64) {
	if actionTaken {
		log.Printf("[Latency] Event: %s | Trigger: %s | Total: %dms | Detect: %dms | Action: %dms | TG-Lag: %dms | Chat: %d | User: %d",
			eventType, triggerID, totalMs, detectMs, actionMs, tgLagMs, chatID, userID)
	}
	if b.db != nil {
		_ = b.db.RecordLatencyEvent(&db.LatencyEvent{
			EventType:     eventType,
			TriggerID:     triggerID,
			ChatID:        chatID,
			UserID:        userID,
			IsActionTaken: actionTaken,
			DetectMs:      detectMs,
			ActionMs:      actionMs,
			TotalMs:       totalMs,
			TGLagMs:       tgLagMs,
			CreatedAt:     time.Now(),
		})
	}
}

func (b *Bot) banMentionedBot(chatID int64, sender *db.User, botName string, botUID int64, seen map[string]bool) {
	key := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(botName), "@"))
	if key == "" || seen[key] {
		return
	}
	seen[key] = true

	if b.botUser.UserName != "" && strings.EqualFold(key, b.botUser.UserName) {
		return
	}
	isVerifiedBot := false
	if botUID == 0 {
		if u, err := b.db.GetUserByUsername(botName); err == nil && u != nil && u.UserID != sender.UserID {
			botUID = u.UserID
			isVerifiedBot = u.IsBot
		}
	} else if u, err := b.db.GetUserByID(botUID); err == nil && u != nil {
		isVerifiedBot = u.IsBot
	}
	// If resolved to an existing DB account, never ban unless it is a verified non-admin bot.
	if botUID != 0 && (!isVerifiedBot || (b.botUser.ID != 0 && botUID == b.botUser.ID) || b.isProtectedUser(botUID) || (chatID < 0 && b.IsUserAdminInChat(chatID, botUID))) {
		return
	}
	reason := fmt.Sprintf("Mentioned by banned user %d (@%s)", sender.UserID, sender.Username)
	_ = b.db.AddBannedUsername(botName, botUID, sender.UserID, chatID, reason, true)
	log.Printf("[Bot BanList] Listed mentioned bot @%s in ban list (invited by user %d in chat %d)", botName, sender.UserID, chatID)
	if botUID != 0 {
		_ = b.db.SetUserBanned(botUID, true)
		_ = b.BanUserAcrossAllGroups(botUID, chatID)
		b.DeleteRecentMessagesForUser(botUID, chatID)
		b.DeleteShieldyMessagesForUser(chatID, botUID, botName)
	}
}

func extractStickerInfo(s *tgbotapi.Sticker) *db.StickerInfo {
	if s == nil {
		return nil
	}
	return &db.StickerInfo{
		SetName:      s.SetName,
		FileID:       s.FileID,
		FileUniqueID: s.FileUniqueID,
		Emoji:        s.Emoji,
		Width:        s.Width,
		Height:       s.Height,
		FileSize:     s.FileSize,
		IsAnimated:   s.IsAnimated,
	}
}

func extractUTF16EntityText(text string, offset, length int) (string, bool) {
	if text == "" || offset < 0 || length <= 0 {
		return "", false
	}
	encoded := utf16.Encode([]rune(text))
	if offset+length > len(encoded) {
		return "", false
	}
	return string(utf16.Decode(encoded[offset : offset+length])), true
}

func (b *Bot) recordUserMetadata(user *db.User, language string, premium bool) {
	if language == "" && !premium {
		return
	}
	if language != "" {
		user.LanguageCode = language
	}
	user.IsPremium = user.IsPremium || premium
	if err := b.db.UpdateUserMetadata(user.UserID, language, premium); err != nil {
		log.Printf("[Bot] saving user metadata: %v", err)
	}
}
