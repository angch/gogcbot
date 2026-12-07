package detector

import (
	"fmt"
	"strings"

	"github.com/angch/gogcbot/pkg/db"
)

// NewUserSpamBioTriggerConfig configures thresholds for the spam profile bio detection trigger.
type NewUserSpamBioTriggerConfig struct {
	Enabled        bool     `mapstructure:"enabled" yaml:"enabled"`
	MaxReputation  int      `mapstructure:"max_reputation" yaml:"max_reputation"`
	MaxUserPosts   int      `mapstructure:"max_user_posts" yaml:"max_user_posts"`
	RepPenalty     int      `mapstructure:"rep_penalty" yaml:"rep_penalty"`
	CustomKeywords []string `mapstructure:"custom_keywords" yaml:"custom_keywords"`
}

// NewUserSpamBioTrigger detects messages from new users whose profile bio contains known spam or syndicate marketing keywords.
type NewUserSpamBioTrigger struct {
	cfg            NewUserSpamBioTriggerConfig
	customKeywords []string
}

// NewNewUserSpamBioTrigger constructs a new NewUserSpamBioTrigger.
func NewNewUserSpamBioTrigger(cfg NewUserSpamBioTriggerConfig) *NewUserSpamBioTrigger {
	return &NewUserSpamBioTrigger{
		cfg:            cfg,
		customKeywords: cfg.CustomKeywords,
	}
}

// NewNewUserSpamBioTriggerWithKeywords constructs a new NewUserSpamBioTrigger with extra custom keywords.
func NewNewUserSpamBioTriggerWithKeywords(cfg NewUserSpamBioTriggerConfig, customKeywords ...string) *NewUserSpamBioTrigger {
	allKws := append([]string{}, cfg.CustomKeywords...)
	allKws = append(allKws, customKeywords...)
	return &NewUserSpamBioTrigger{
		cfg:            cfg,
		customKeywords: allKws,
	}
}

func (t *NewUserSpamBioTrigger) ID() string {
	return "new_user_spam_bio"
}

func (t *NewUserSpamBioTrigger) Name() string {
	return "New User Spam Profile Bio Detection"
}

func (t *NewUserSpamBioTrigger) IsEnabled() bool {
	return t.cfg.Enabled
}

func (t *NewUserSpamBioTrigger) Evaluate(ctx *TriggerContext) (*TriggerResult, error) {
	if !t.IsEnabled() || !MatchesLowRepCohort(ctx, t.cfg.MaxReputation, t.cfg.MaxUserPosts, true) {
		return &TriggerResult{Triggered: false}, nil
	}

	// Check each profile field independently so adjacent fields never glue across boundaries.
	profileTexts := ctx.ProfileTexts(true, true)
	var matched []string
	seenMatched := make(map[string]bool)
	hasKeywordMatch := false
	for _, pt := range profileTexts {
		_, matchedKws := db.MatchSpamBioAll(pt, t.customKeywords...)
		for _, kw := range matchedKws {
			hasKeywordMatch = true
			if !seenMatched[kw] {
				seenMatched[kw] = true
				matched = append(matched, kw)
			}
		}
	}

	hasChannelMatch := false
	if ctx.PersonalChatUsername != "" && db.IsSpammyUsername(ctx.PersonalChatUsername) {
		cleanHandle := strings.TrimPrefix(strings.TrimSpace(ctx.PersonalChatUsername), "@")
		matched = append(matched, fmt.Sprintf("spammy_channel_username:@%s", cleanHandle))
		hasChannelMatch = true
	}

	for _, handle := range extractBioMentions(ctx.UserBio + " " + ctx.BusinessIntro) {
		if db.IsSpammyUsername(handle) {
			matched = append(matched, fmt.Sprintf("spammy_bio_username:@%s", handle))
		}
	}

	if len(matched) == 0 {
		return &TriggerResult{Triggered: false}, nil
	}

	repPenalty := t.cfg.RepPenalty
	if repPenalty <= 0 {
		repPenalty = 20
	}

	matchedStr := strings.Join(matched, ", ")
	if matchedStr == "" {
		matchedStr = "spam keyword match"
	}
	reason := fmt.Sprintf("Detection trigger (new_user_spam_bio): New user profile signals matched spam keywords [%s]", matchedStr)

	// Err on the side of 0 false-positive bans: if only a <letters><digits> bio @handle matched
	// without an explicit spam keyword or linked spammy channel, flag for review rather than auto-banning.
	if !hasKeywordMatch && !hasChannelMatch {
		return &TriggerResult{
			Triggered: true,
			TriggerID: t.ID(),
			Reason:    reason,
			Actions: []Action{
				{Type: ActionFlagMessage, Reason: reason},
			},
		}, nil
	}

	actions := []Action{
		{
			Type:   ActionDeleteMessage,
			Reason: reason,
		},
		{
			Type:   ActionBanUser,
			Reason: reason,
		},
		{
			Type:     ActionAdjustReputation,
			RepDelta: -repPenalty,
			Reason:   reason,
		},
	}

	return &TriggerResult{
		Triggered: true,
		TriggerID: t.ID(),
		Reason:    reason,
		Actions:   actions,
	}, nil
}

// extractBioMentions extracts Telegram @username handles from text, ignoring email addresses.
func extractBioMentions(text string) []string {
	var handles []string
	seen := make(map[string]bool)
	for i := 0; i < len(text); i++ {
		if text[i] != '@' {
			continue
		}
		if i > 0 {
			prev := text[i-1]
			if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '_' || prev == '.' || prev == '-' || prev == '+' {
				continue
			}
		}
		j := i + 1
		for j < len(text) {
			c := text[j]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
				j++
			} else {
				break
			}
		}
		// Skip email domains like "@office365.com" where the handle is immediately followed by ".<letters>".
		if j+1 < len(text) && text[j] == '.' {
			next := text[j+1]
			if (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') {
				i = j
				continue
			}
		}
		if j-i-1 >= 4 {
			handle := text[i+1 : j]
			lower := strings.ToLower(handle)
			if !seen[lower] {
				seen[lower] = true
				handles = append(handles, handle)
			}
		}
		i = j - 1
	}
	return handles
}
