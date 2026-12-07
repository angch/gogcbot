package detector

import (
	"fmt"
	"math"
	"strings"
	"unicode"
)

// StatisticalProfileTriggerConfig configures the database-trained Naive Bayes
// profile classifier that detects rotated/unseen spam wordings.
type StatisticalProfileTriggerConfig struct {
	Enabled       bool    `mapstructure:"enabled" yaml:"enabled"`
	MinHighUserID int64   `mapstructure:"min_high_user_id" yaml:"min_high_user_id"`
	MaxReputation int     `mapstructure:"max_reputation" yaml:"max_reputation"`
	MaxUserPosts  int     `mapstructure:"max_user_posts" yaml:"max_user_posts"`
	BanThreshold  float64 `mapstructure:"ban_threshold" yaml:"ban_threshold"`
	FlagThreshold float64 `mapstructure:"flag_threshold" yaml:"flag_threshold"`
	MinDF         int     `mapstructure:"min_df" yaml:"min_df"`
	RepPenalty    int     `mapstructure:"rep_penalty" yaml:"rep_penalty"`
}

// ProfileSample represents a labeled or unlabeled user profile for the statistical classifier.
type ProfileSample struct {
	Username             string
	DisplayName          string
	Bio                  string
	PersonalChatTitle    string
	PersonalChatUsername string
	BusinessIntro        string
	IsBad                bool
}

// StatisticalProfileModel is a balanced-prior Multinomial Naive Bayes classifier
// over normalized character n-grams, ASCII word tokens, and structural profile signals.
type StatisticalProfileModel struct {
	badCounts  map[string]int
	goodCounts map[string]int
	totalBad   int
	totalGood  int
	vocab      map[string]bool
	alpha      float64
}

// TrainStatisticalProfileModel trains a balanced-prior Naive Bayes classifier from
// labeled good and bad profile samples. Returns nil if either class has 0 samples.
func TrainStatisticalProfileModel(samples []ProfileSample, minDF int, alpha float64) *StatisticalProfileModel {
	if minDF <= 0 {
		minDF = 2
	}
	if alpha <= 0 {
		alpha = 1.0
	}
	m := &StatisticalProfileModel{
		badCounts:  make(map[string]int),
		goodCounts: make(map[string]int),
		vocab:      make(map[string]bool),
		alpha:      alpha,
	}
	df := make(map[string]int)
	for _, s := range samples {
		feats := extractProfileFeatures(s)
		if len(feats) == 0 {
			continue
		}
		for _, f := range feats {
			df[f]++
			if s.IsBad {
				m.badCounts[f]++
			} else {
				m.goodCounts[f]++
			}
		}
		if s.IsBad {
			m.totalBad++
		} else {
			m.totalGood++
		}
	}
	if m.totalBad == 0 || m.totalGood == 0 {
		return nil
	}
	for f, c := range df {
		if c >= minDF {
			m.vocab[f] = true
		} else {
			delete(m.badCounts, f)
			delete(m.goodCounts, f)
		}
	}
	return m
}

// PredictBadProb returns the balanced-prior probability P(bad | features) in [0, 1].
func (m *StatisticalProfileModel) PredictBadProb(s ProfileSample) float64 {
	if m == nil || m.totalBad == 0 || m.totalGood == 0 {
		return 0.5
	}
	feats := extractProfileFeatures(s)
	if len(feats) == 0 {
		return 0.5
	}
	logOdds := 0.0
	badDenom := float64(m.totalBad) + 2.0*m.alpha
	goodDenom := float64(m.totalGood) + 2.0*m.alpha
	for _, f := range feats {
		if !m.vocab[f] {
			continue
		}
		pBad := (float64(m.badCounts[f]) + m.alpha) / badDenom
		pGood := (float64(m.goodCounts[f]) + m.alpha) / goodDenom
		logOdds += math.Log(pBad / pGood)
	}
	if logOdds > 50 {
		return 1.0
	}
	if logOdds < -50 {
		return 0.0
	}
	return 1.0 / (1.0 + math.Exp(-logOdds))
}

func extractProfileFeatures(s ProfileSample) []string {
	joined := strings.TrimSpace(strings.Join([]string{
		s.DisplayName,
		s.Bio,
		s.PersonalChatTitle,
		s.PersonalChatUsername,
		s.BusinessIntro,
	}, " "))
	if joined == "" {
		return nil
	}
	norm := NormalizeProfileName(joined)
	compact := stripStatisticalSeparators(norm)

	featSet := make(map[string]bool)
	var cur strings.Builder
	for _, r := range norm {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cur.WriteRune(r)
		} else if cur.Len() > 0 {
			if cur.Len() >= 2 {
				featSet["w:"+cur.String()] = true
			}
			cur.Reset()
		}
	}
	if cur.Len() >= 2 {
		featSet["w:"+cur.String()] = true
	}

	runes := []rune(compact)
	for i := 0; i < len(runes); i++ {
		if i+2 <= len(runes) {
			featSet["g2:"+string(runes[i:i+2])] = true
		}
		if i+3 <= len(runes) {
			featSet["g3:"+string(runes[i:i+3])] = true
		}
	}

	if strings.Contains(s.Bio, "@") {
		featSet["st:bio_at"] = true
	}
	if strings.TrimSpace(s.Username) == "" {
		featSet["st:empty_username"] = true
	}
	hasCJK, hasLat := false, false
	for _, r := range s.DisplayName {
		if IsCJK(r) {
			hasCJK = true
		} else if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			hasLat = true
		}
	}
	if hasCJK && hasLat {
		featSet["st:mixed_cjk_latin"] = true
	}

	feats := make([]string, 0, len(featSet))
	for f := range featSet {
		feats = append(feats, f)
	}
	return feats
}

func stripStatisticalSeparators(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// StatisticalProfileTrigger evaluates new/low-rep users using a DB-trained Naive Bayes classifier.
type StatisticalProfileTrigger struct {
	cfg   StatisticalProfileTriggerConfig
	model *StatisticalProfileModel
}

// NewStatisticalProfileTrigger constructs a new StatisticalProfileTrigger.
func NewStatisticalProfileTrigger(cfg StatisticalProfileTriggerConfig, model *StatisticalProfileModel) *StatisticalProfileTrigger {
	return &StatisticalProfileTrigger{cfg: cfg, model: model}
}

func (t *StatisticalProfileTrigger) ID() string {
	return "statistical_profile"
}

func (t *StatisticalProfileTrigger) Name() string {
	return "Statistical Profile Classifier"
}

func (t *StatisticalProfileTrigger) IsEnabled() bool {
	return t.cfg.Enabled && t.model != nil
}

func (t *StatisticalProfileTrigger) Evaluate(ctx *TriggerContext) (*TriggerResult, error) {
	if !t.IsEnabled() || !MatchesCohort(ctx, t.cfg.MinHighUserID, t.cfg.MaxReputation, t.cfg.MaxUserPosts) {
		return &TriggerResult{Triggered: false}, nil
	}

	// Minimum-evidence gate: skip sparse name-only profiles (no bio, channel,
	// or business intro, and short display name <= 15 runes) so structural
	// priors like empty_username do not dominate on minimal text.
	hasSecondaryText := strings.TrimSpace(ctx.UserBio) != "" ||
		strings.TrimSpace(ctx.PersonalChatTitle) != "" ||
		strings.TrimSpace(ctx.PersonalChatUsername) != "" ||
		strings.TrimSpace(ctx.BusinessIntro) != ""
	if !hasSecondaryText && len([]rune(strings.TrimSpace(ctx.DisplayName()))) <= 15 {
		return &TriggerResult{Triggered: false}, nil
	}

	sample := ProfileSample{
		Username:             ctx.User.Username,
		DisplayName:          ctx.DisplayName(),
		Bio:                  ctx.UserBio,
		PersonalChatTitle:    ctx.PersonalChatTitle,
		PersonalChatUsername: ctx.PersonalChatUsername,
		BusinessIntro:        ctx.BusinessIntro,
	}
	prob := t.model.PredictBadProb(sample)

	banTh := t.cfg.BanThreshold
	if banTh <= 0 {
		banTh = 0.98
	}
	flagTh := t.cfg.FlagThreshold
	if flagTh <= 0 {
		flagTh = 0.90
	}

	if prob >= banTh {
		penalty := t.cfg.RepPenalty
		if penalty < 50 {
			penalty = 50
		}
		reason := fmt.Sprintf("Detection trigger (statistical_profile): High-ID new user profile classified as spam (P=%.3f >= %.2f)", prob, banTh)
		return &TriggerResult{
			Triggered: true,
			TriggerID: t.ID(),
			Reason:    reason,
			Actions: []Action{
				{Type: ActionFlagMessage, Reason: reason},
				{Type: ActionDeleteMessage, Reason: reason},
				{Type: ActionBanUser, Reason: reason},
				{Type: ActionAdjustReputation, RepDelta: -penalty, Reason: reason},
			},
		}, nil
	}

	if prob >= flagTh {
		reason := fmt.Sprintf("Detection trigger (statistical_profile): High-ID new user profile flagged as suspicious (P=%.3f >= %.2f)", prob, flagTh)
		return &TriggerResult{
			Triggered: true,
			TriggerID: t.ID(),
			Reason:    reason,
			Actions: []Action{
				{Type: ActionFlagMessage, Reason: reason},
			},
		}, nil
	}

	return &TriggerResult{Triggered: false}, nil
}
