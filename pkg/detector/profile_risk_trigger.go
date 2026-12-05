package detector

import (
	"fmt"
	"strings"
	"unicode"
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

	// 3. Telegram Star / Premium bias for new/low-rep users
	if ctx.IsPremium || ctx.User.IsPremium {
		premiumBias := t.cfg.PremiumBiasScore
		if premiumBias <= 0 {
			premiumBias = 15
		}
		score += premiumBias
		signals = append(signals, fmt.Sprintf("profile:telegram_star(+%d)", premiumBias))
	}

	// 4. Profile photo analysis signal
	if ctx.PhotoAnalysis != nil && ctx.PhotoAnalysis.Analyzed {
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
