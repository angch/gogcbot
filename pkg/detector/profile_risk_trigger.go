package detector

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/angch/gogcbot/pkg/db"
)

// ProfileRiskTriggerConfig configures the fallback profile risk scoring trigger
// that runs when a user passes primary detection checks.
type ProfileRiskTriggerConfig struct {
	Enabled            bool `mapstructure:"enabled" yaml:"enabled"`
	MaxReputation      int  `mapstructure:"max_reputation" yaml:"max_reputation"`
	MaxUserPosts       int  `mapstructure:"max_user_posts" yaml:"max_user_posts"`
	BanScoreThreshold  int  `mapstructure:"ban_score_threshold" yaml:"ban_score_threshold"`
	FlagScoreThreshold int  `mapstructure:"flag_score_threshold" yaml:"flag_score_threshold"`
	BanPenalty         int  `mapstructure:"ban_penalty" yaml:"ban_penalty"`
	PremiumBiasScore   int  `mapstructure:"premium_bias_score" yaml:"premium_bias_score"`
	FetchPhoto         bool `mapstructure:"fetch_photo" yaml:"fetch_photo"`
}

// ProfileRiskTrigger scores new/low-rep users using profile bio signals
// (such as "https://wa.me/" and "order") combined with downloaded profile photo
// analysis, devaluing their estimated reputation enough to flag or ban them.
type ProfileRiskTrigger struct {
	cfg ProfileRiskTriggerConfig
}

// NewProfileRiskTrigger constructs a new ProfileRiskTrigger.
func NewProfileRiskTrigger(cfg ProfileRiskTriggerConfig) *ProfileRiskTrigger {
	return &ProfileRiskTrigger{cfg: cfg}
}

func (t *ProfileRiskTrigger) ID() string {
	return "profile_risk"
}

func (t *ProfileRiskTrigger) Name() string {
	return "Fallback Profile & Photo Risk Scoring"
}

func (t *ProfileRiskTrigger) IsEnabled() bool {
	return t.cfg.Enabled
}

// IsEligible checks whether the user in ctx is within the new/low-reputation cohort
// eligible for fallback profile/photo risk scoring.
func (t *ProfileRiskTrigger) IsEligible(ctx *TriggerContext) bool {
	if !t.IsEnabled() || ctx == nil || ctx.User == nil {
		return false
	}
	if ctx.User.IsAdmin || ctx.User.Reputation >= 100 {
		return false
	}
	maxRep := t.cfg.MaxReputation
	if maxRep <= 0 {
		maxRep = 5
	}
	if ctx.User.Reputation > maxRep {
		return false
	}
	maxPosts := t.cfg.MaxUserPosts
	if maxPosts <= 0 {
		maxPosts = 5
	}
	if ctx.UserMessageCount > maxPosts {
		return false
	}
	return true
}

func (t *ProfileRiskTrigger) Evaluate(ctx *TriggerContext) (*TriggerResult, error) {
	if !t.IsEligible(ctx) {
		return &TriggerResult{Triggered: false}, nil
	}

	score, signals := t.computePrePhotoScore(ctx)

	// 6. Profile photo analysis signal
	if ctx.PhotoAnalysis != nil && ctx.PhotoAnalysis.Analyzed {
		if ctx.PhotoAnalysis.MatchedBadHash {
			score += 50
			signals = append(signals, fmt.Sprintf("photo:bad_hash(%s,dist=%d)(+50)", ctx.PhotoAnalysis.MatchLabel, ctx.PhotoAnalysis.MatchDistance))
		}
		score += ctx.PhotoAnalysis.RiskScore
		sigSummary := strings.Join(ctx.PhotoAnalysis.Signals, ",")
		if sigSummary == "" {
			sigSummary = "analyzed"
		}
		signals = append(signals, fmt.Sprintf("photo:%s(+%d)", sigSummary, ctx.PhotoAnalysis.RiskScore))
	} else if ctx.HasPhoto && score > 0 {
		score += 5
		signals = append(signals, "photo:present(+5)")
	}

	banThreshold := t.cfg.BanScoreThreshold
	if banThreshold <= 0 {
		banThreshold = 50
	}
	flagThreshold := t.cfg.FlagScoreThreshold
	if flagThreshold <= 0 {
		flagThreshold = 30
	}
	banPenalty := t.cfg.BanPenalty
	if banPenalty <= 0 {
		banPenalty = 50
	}

	if score >= banThreshold {
		penalty := score
		if banPenalty > penalty {
			penalty = banPenalty
		}
		reason := fmt.Sprintf("Detection trigger (profile_risk): Risk score %d >= %d [%s]; devaluing reputation by -%d",
			score, banThreshold, strings.Join(signals, ", "), penalty)
		return &TriggerResult{
			Triggered: true,
			TriggerID: t.ID(),
			Reason:    reason,
			Actions: []Action{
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
					RepDelta: -penalty,
					Reason:   reason,
				},
			},
		}, nil
	}

	if score >= flagThreshold {
		reason := fmt.Sprintf("Detection trigger (profile_risk): Risk score %d >= %d [%s]; devaluing reputation by -%d",
			score, flagThreshold, strings.Join(signals, ", "), score)
		return &TriggerResult{
			Triggered: true,
			TriggerID: t.ID(),
			Reason:    reason,
			Actions: []Action{
				{
					Type:   ActionFlagMessage,
					Reason: reason,
				},
				{
					Type:     ActionAdjustReputation,
					RepDelta: -score,
					Reason:   reason,
				},
			},
		}, nil
	}

	return &TriggerResult{Triggered: false}, nil
}

// NeedsPhotoAnalysis returns true only if downloading and analyzing the user's
// profile photo could push the pre-photo score over FlagScoreThreshold or BanScoreThreshold.
// This avoids wasted Telegram API/CDN requests for zero-risk profiles.
func (t *ProfileRiskTrigger) NeedsPhotoAnalysis(ctx *TriggerContext) bool {
	if !t.IsEligible(ctx) {
		return false
	}
	preScore, _ := t.computePrePhotoScore(ctx)
	banThreshold := t.cfg.BanScoreThreshold
	if banThreshold <= 0 {
		banThreshold = 50
	}
	flagThreshold := t.cfg.FlagScoreThreshold
	if flagThreshold <= 0 {
		flagThreshold = 30
	}
	const maxPhotoScore = 25
	return preScore < banThreshold && preScore+maxPhotoScore >= flagThreshold
}

func (t *ProfileRiskTrigger) computePrePhotoScore(ctx *TriggerContext) (int, []string) {
	var profileTexts []string
	if s := strings.TrimSpace(ctx.UserBio); s != "" {
		profileTexts = append(profileTexts, s)
	}
	if s := strings.TrimSpace(ctx.PersonalChatTitle); s != "" {
		profileTexts = append(profileTexts, s)
	}
	if s := strings.TrimSpace(ctx.PersonalChatUsername); s != "" {
		profileTexts = append(profileTexts, s)
	}
	if s := strings.TrimSpace(ctx.BusinessIntro); s != "" {
		profileTexts = append(profileTexts, s)
	}
	combinedText := strings.Join(profileTexts, " | ")
	lowerText := strings.ToLower(combinedText)

	score := 0
	var signals []string

	// 1. WhatsApp short-link signal ("https://wa.me/" / "http://wa.me/" / "wa.me/")
	switch {
	case strings.Contains(lowerText, "https://wa.me/") || strings.Contains(lowerText, "http://wa.me/"):
		score += 30
		signals = append(signals, "bio:https://wa.me/(+30)")
	case containsDomainToken(lowerText, "wa.me/"):
		score += 25
		signals = append(signals, "bio:wa.me/(+25)")
	}

	// 2. Commercial / ordering intent signal ("order")
	if containsWord(lowerText, "order") {
		score += 15
		signals = append(signals, "bio:order(+15)")
	}

	// 3. Bio @handle / contact-solicitation signal
	if bioMentions := extractBioMentions(ctx.UserBio); len(bioMentions) > 0 {
		hasSpammyHandle := false
		for _, h := range bioMentions {
			if db.IsSpammyUsername(h) {
				hasSpammyHandle = true
				break
			}
		}
		lowerBio := strings.ToLower(ctx.UserBio)
		if hasSpammyHandle {
			score += 25
			signals = append(signals, "bio:spammy_handle(+25)")
		} else if hasBioSolicitationPhrase(lowerBio) {
			score += 20
			signals = append(signals, "bio:solicitation_handle(+20)")
		} else {
			score += 10
			signals = append(signals, "bio:handle(+10)")
		}
	}

	// 4. Display name structural anomalies (stuffed length, suggestive/dense emojis, mixed script without username)
	if displayName := strings.TrimSpace(ctx.DisplayName()); displayName != "" {
		ns := analyzeDisplayNameStructure(displayName)
		if ns.runeCount > 50 {
			score += 20
			signals = append(signals, "name:long_stuffed(+20)")
		}
		if ns.suggestiveEmojiCount >= 2 {
			score += 20
			signals = append(signals, "name:suggestive_emojis(+20)")
		} else if ns.emojiCount >= 4 {
			score += 15
			signals = append(signals, "name:emoji_stuffed(+15)")
		}
		if ns.hasCJK && ns.hasLatin && strings.TrimSpace(ctx.User.Username) == "" && ns.runeCount > 25 {
			score += 15
			signals = append(signals, "name:mixed_script_no_username(+15)")
		}
	}

	// 5. Telegram Star / Premium bias for new/low-rep users
	if ctx.IsPremium || ctx.User.IsPremium {
		premiumBias := t.cfg.PremiumBiasScore
		if premiumBias <= 0 {
			premiumBias = 15
		}
		score += premiumBias
		signals = append(signals, fmt.Sprintf("profile:telegram_star(+%d)", premiumBias))
	}

	return score, signals
}

func containsDomainToken(lowerText, token string) bool {
	start := 0
	for {
		idx := strings.Index(lowerText[start:], token)
		if idx < 0 {
			return false
		}
		actual := start + idx
		if actual == 0 || !unicode.IsLetter(rune(lowerText[actual-1])) {
			return true
		}
		start = actual + len(token)
	}
}

func containsWord(lowerText, word string) bool {
	start := 0
	for {
		idx := strings.Index(lowerText[start:], word)
		if idx < 0 {
			return false
		}
		actual := start + idx
		leftOK := actual == 0 || !unicode.IsLetter(rune(lowerText[actual-1]))
		end := actual + len(word)
		rightOK := end >= len(lowerText) || !unicode.IsLetter(rune(lowerText[end]))
		if leftOK && rightOK {
			return true
		}
		start = actual + len(word)
	}
}

func hasBioSolicitationPhrase(lowerBio string) bool {
	phrases := []string{
		"contact @",
		"pm @",
		"dm @",
		"message @",
		"need a video",
		"私聊",
		"联系",
		"聯繫",
		"资源",
		"資源",
	}
	for _, p := range phrases {
		if strings.Contains(lowerBio, p) {
			return true
		}
	}
	return false
}

type displayNameStats struct {
	runeCount            int
	emojiCount           int
	suggestiveEmojiCount int
	hasCJK               bool
	hasLatin             bool
}

func analyzeDisplayNameStructure(name string) displayNameStats {
	var st displayNameStats
	for _, r := range name {
		st.runeCount++
		if IsCJK(r) {
			st.hasCJK = true
		} else if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			st.hasLatin = true
		}
		if isSuggestiveEmoji(r) {
			st.suggestiveEmojiCount++
			st.emojiCount++
		} else if isEmojiRune(r) {
			st.emojiCount++
		}
	}
	return st
}

func isSuggestiveEmoji(r rune) bool {
	switch r {
	case '👙', '👅', '💋', '👄', '🔞', '💦', '🍑', '🍆', '🍒', '🍌':
		return true
	}
	return false
}

func isEmojiRune(r rune) bool {
	// Exclude Fitzpatrick skin-tone modifiers (U+1F3FB..U+1F3FF) so a single
	// modified emoji like "💪🏼" is not counted twice.
	if r >= 0x1F3FB && r <= 0x1F3FF {
		return false
	}
	return (r >= 0x1F300 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF)
}
