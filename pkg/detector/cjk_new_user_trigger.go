package detector

import (
	"strings"
	"unicode"
)

// NewUserCJKTriggerConfig configures thresholds for the CJK spam detection trigger.
type NewUserCJKTriggerConfig struct {
	Enabled         bool    `mapstructure:"enabled" yaml:"enabled"`
	MinHighUserID   int64   `mapstructure:"min_high_user_id" yaml:"min_high_user_id"`
	MaxReputation   int     `mapstructure:"max_reputation" yaml:"max_reputation"`
	MaxUserPosts    int     `mapstructure:"max_user_posts" yaml:"max_user_posts"`
	MinCJKChars     int     `mapstructure:"min_cjk_chars" yaml:"min_cjk_chars"`
	MinChineseChars int     `mapstructure:"min_chinese_chars" yaml:"min_chinese_chars"` // Backwards compatibility alias
	MinCJKRatio     float64 `mapstructure:"min_cjk_ratio" yaml:"min_cjk_ratio"`
	RepPenalty      int     `mapstructure:"rep_penalty" yaml:"rep_penalty"`
}

// NewUserChineseTriggerConfig is a type alias for backwards compatibility.
type NewUserChineseTriggerConfig = NewUserCJKTriggerConfig

// NewUserCJKTrigger detects messages from brand new, high-ID users with low/no rep containing CJK characters.
type NewUserCJKTrigger struct {
	cfg NewUserCJKTriggerConfig
}

// NewUserChineseTrigger is a type alias for backwards compatibility.
type NewUserChineseTrigger = NewUserCJKTrigger

// NewNewUserCJKTrigger constructs a new NewUserCJKTrigger.
func NewNewUserCJKTrigger(cfg NewUserCJKTriggerConfig) *NewUserCJKTrigger {
	return &NewUserCJKTrigger{
		cfg: cfg,
	}
}

// NewNewUserChineseTrigger is a backwards compatible constructor.
func NewNewUserChineseTrigger(cfg NewUserChineseTriggerConfig) *NewUserCJKTrigger {
	return NewNewUserCJKTrigger(cfg)
}

// NewNewUserCJKTriggerWithDetector is a backwards compatible constructor.
func NewNewUserCJKTriggerWithDetector(cfg NewUserCJKTriggerConfig, _ any) *NewUserCJKTrigger {
	return NewNewUserCJKTrigger(cfg)
}

// NewNewUserChineseTriggerWithDetector is a backwards compatible constructor.
func NewNewUserChineseTriggerWithDetector(cfg NewUserChineseTriggerConfig, ld any) *NewUserCJKTrigger {
	return NewNewUserCJKTriggerWithDetector(cfg, ld)
}

func (t *NewUserCJKTrigger) ID() string {
	return "new_user_cjk"
}

func (t *NewUserCJKTrigger) Name() string {
	return "New High-ID User CJK Message Detection"
}

func (t *NewUserCJKTrigger) IsEnabled() bool {
	return t.cfg.Enabled
}

func (t *NewUserCJKTrigger) Evaluate(ctx *TriggerContext) (*TriggerResult, error) {
	return evaluateScriptTrigger(
		ctx,
		t.IsEnabled(),
		t.cfg.MinHighUserID,
		t.cfg.MaxReputation,
		t.cfg.MaxUserPosts,
		t.cfg.RepPenalty,
		t.ID(),
		"Detection trigger (new_user_cjk): High-ID new user with low/no rep sent message containing CJK characters",
		t.ContainsCJK,
	)
}

func evaluateScriptTrigger(
	ctx *TriggerContext,
	enabled bool,
	minHighUserID int64,
	maxReputation, maxUserPosts, repPenalty int,
	triggerID, reason string,
	matchFn func(string) bool,
) (*TriggerResult, error) {
	if !enabled || !MatchesCohort(ctx, minHighUserID, maxReputation, maxUserPosts) {
		return &TriggerResult{Triggered: false}, nil
	}
	if IsShieldyVerificationText(ctx.Text) {
		return &TriggerResult{Triggered: false}, nil
	}
	text := strings.TrimSpace(ctx.Text)
	if text == "" || !matchFn(text) {
		return &TriggerResult{Triggered: false}, nil
	}
	if repPenalty <= 0 {
		repPenalty = 20
	}
	return &TriggerResult{
		Triggered: true,
		TriggerID: triggerID,
		Reason:    reason,
		Actions: []Action{
			{Type: ActionDeleteMessage, Reason: reason},
			{Type: ActionBanUser, Reason: reason},
			{Type: ActionAdjustReputation, RepDelta: -repPenalty, Reason: reason},
		},
	}, nil
}

// IsCJK returns true if the rune is part of CJK scripts (Han, Hiragana, Katakana, Hangul, Bopomofo) or CJK Unicode ranges.
// It returns false for whitespace, punctuation, and symbols.
func IsCJK(r rune) bool {
	if unicode.IsSpace(r) || unicode.IsPunct(r) {
		return false
	}

	if unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r) ||
		unicode.Is(unicode.Bopomofo, r) {
		return true
	}

	// Additional CJK Unicode ranges (excluding punctuation and symbol blocks like 0x3000-0x303F and 0xFE30-0xFE4F)
	switch {
	case r >= 0x31C0 && r <= 0x31EF: // CJK Strokes
		return true
	case r >= 0x3200 && r <= 0x32FF: // Enclosed CJK Letters and Months
		return true
	case r >= 0x3300 && r <= 0x33FF: // CJK Compatibility
		return true
	case r >= 0x2E80 && r <= 0x2EFF: // CJK Radicals Supplement
		return true
	case r >= 0x2F00 && r <= 0x2FDF: // Kangxi Radicals
		return true
	case r >= 0x2FF0 && r <= 0x2FFF: // Ideographic Description Characters
		return true
	}
	return false
}

// ContainsCJK returns true if text contains enough CJK script characters to be considered CJK spam.
// It applies progressive thresholding that is forgiving for longer messages containing incidental CJK characters:
//   - Short messages (<= 50 non-space runes): requires at least MinCJKChars (default 2) and CJK ratio >= 0.10 (or >= 5 CJK chars).
//   - Medium messages (51-150 non-space runes): requires at least 5 CJK chars and CJK ratio >= MinCJKRatio (default 0.15).
//   - Long messages (> 150 non-space runes): requires at least 10 CJK chars and CJK ratio >= MinCJKRatio (default 0.15),
//     or at least 25 CJK chars (substantial CJK block).
func (t *NewUserCJKTrigger) ContainsCJK(text string) bool {
	minChars := t.cfg.MinCJKChars
	if minChars <= 0 {
		minChars = t.cfg.MinChineseChars
	}
	return containsScript(text, IsCJK, minChars, t.cfg.MinCJKRatio)
}

// containsScript applies progressive length-based thresholding to detect spam in a target script:
//   - Short messages (<= 50 non-space runes): >= minChars (default 2) and ratio >= 0.10 (or >= 5 script chars).
//   - Medium messages (51-150 non-space runes): >= 5 script chars and ratio >= minRatio (default 0.15).
//   - Long messages (> 150 non-space runes): (>= 10 script chars and ratio >= minRatio) or >= 25 script chars.
func containsScript(text string, matchRune func(rune) bool, minChars int, minRatio float64) bool {
	if minChars <= 0 {
		minChars = 2
	}
	if minRatio <= 0 {
		minRatio = 0.15
	}

	scriptCount := 0
	totalRunes := 0
	for _, r := range text {
		if unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		totalRunes++
		if matchRune(r) {
			scriptCount++
		}
	}

	if totalRunes == 0 || scriptCount < minChars {
		return false
	}

	ratio := float64(scriptCount) / float64(totalRunes)
	if totalRunes <= 50 {
		return scriptCount >= 5 || ratio >= 0.10
	}
	if totalRunes <= 150 {
		return scriptCount >= 5 && ratio >= minRatio
	}
	return (scriptCount >= 10 && ratio >= minRatio) || scriptCount >= 25
}

// ContainsChinese is a backwards-compatible alias for ContainsCJK.
func (t *NewUserCJKTrigger) ContainsChinese(text string) bool {
	return t.ContainsCJK(text)
}

// IsOnlyChinese is a backwards-compatible alias for ContainsCJK.
func (t *NewUserCJKTrigger) IsOnlyChinese(text string) bool {
	return t.ContainsCJK(text)
}

// IsOnlyCJK returns true if text contains CJK characters.
func (t *NewUserCJKTrigger) IsOnlyCJK(text string) bool {
	return t.ContainsCJK(text)
}

// IsShieldyVerificationText returns true if text matches Shieldy captcha verification phrase ("I am not a bot").
func IsShieldyVerificationText(text string) bool {
	cleaned := strings.ToLower(strings.TrimSpace(text))
	cleaned = strings.Trim(cleaned, ".,!?'\"`")
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	return cleaned == "i am not a bot" || cleaned == "i'm not a bot" || cleaned == "im not a bot"
}
