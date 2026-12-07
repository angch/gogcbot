package detector

import (
	"strings"

	"github.com/angch/gogcbot/pkg/db"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// TriggerContext encapsulates incoming message context and user information passed to detection triggers.
type TriggerContext struct {
	Message                *db.Message
	RawMessage             *tgbotapi.Message
	Text                   string
	User                   *db.User
	UserBio                string         // Profile bio if available
	LanguageCode           string         // User client language tag (e.g., zh-hans, en)
	IsPremium              bool           // Telegram Premium status
	HasPrivateForwards     bool           // Restricted forward privacy setting
	PersonalChatTitle      string         // Linked personal channel title
	PersonalChatUsername   string         // Linked personal channel @username
	BusinessIntro          string         // Telegram business intro message/title
	HasPhoto               bool           // Whether user has profile avatar
	PhotoCount             int            // Number of profile photos
	PhotoAnalysis          *PhotoAnalysis // Optional visual analysis of downloaded profile photo
	IsNewUser              bool           // True if user was newly created in DB for this message
	UserMessageCount       int            // Total posts by user in DB
	ChatID                 int64
	GroupTitle             string
	HasVerifiedNotBot      bool              // True if user verified with "I am not a bot"
	IsSecondaryGroup       bool              // True if the current chat is a secondary group
	IsMemberOfPrimaryGroup bool              // True if user is verified to be a member of the primary group(s)
	PrimaryGroupNames      string            // Descriptive titles/IDs of primary group(s) checked
	MentionedEntities      []MentionedEntity // Users and bots mentioned in the message
}

// MentionedEntity represents a user or bot mentioned in a message and whether they belong to the chat.
type MentionedEntity struct {
	Username  string // Username without '@'
	UserID    int64  // Telegram User ID (0 if unresolved)
	IsBot     bool   // True if username ends with 'bot' or confirmed bot
	IsInGroup bool   // True if currently verified as member/admin in the group
}

// DisplayName returns the trimmed combined display name of the context user, or empty string.
func (ctx *TriggerContext) DisplayName() string {
	if ctx == nil || ctx.User == nil {
		return ""
	}
	return ctx.User.DisplayName()
}

// ProfileTexts returns non-empty trimmed profile text fields in a consistent order.
func (ctx *TriggerContext) ProfileTexts(includeName, includeChannelHandle bool) []string {
	if ctx == nil {
		return nil
	}
	var out []string
	if includeName {
		if s := strings.TrimSpace(ctx.DisplayName()); s != "" {
			out = append(out, s)
		}
	}
	for _, field := range []string{ctx.UserBio, ctx.PersonalChatTitle} {
		if s := strings.TrimSpace(field); s != "" {
			out = append(out, s)
		}
	}
	if includeChannelHandle {
		if s := strings.TrimSpace(ctx.PersonalChatUsername); s != "" {
			out = append(out, s)
		}
	}
	if s := strings.TrimSpace(ctx.BusinessIntro); s != "" {
		out = append(out, s)
	}
	return out
}

// TriggerResult contains the outcome of evaluating a Trigger.
type TriggerResult struct {
	Triggered bool     `json:"triggered" yaml:"triggered"`
	TriggerID string   `json:"trigger_id" yaml:"trigger_id"`
	Reason    string   `json:"reason" yaml:"reason"`
	Actions   []Action `json:"actions" yaml:"actions"`
}
