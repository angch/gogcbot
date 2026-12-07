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
	Mode          string  `mapstructure:"mode" yaml:"mode,omitempty"` // enforce (default), flag_only, shadow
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

// StatisticalProfileModel is a DB-trained L2-regularized Logistic Regression
// classifier over normalized character n-grams, ASCII word tokens, and structural/obfuscation signals.
type StatisticalProfileModel struct {
	weights   map[string]float64
	bias      float64
	vocab     map[string]bool
	totalBad  int
	totalGood int
}

// TrainStatisticalProfileModel trains a balanced L2-regularized Logistic Regression classifier
// from labeled good and bad profile samples. Returns nil if either class has 0 samples.
func TrainStatisticalProfileModel(samples []ProfileSample, minDF int, _ float64) *StatisticalProfileModel {
	if minDF <= 0 {
		minDF = 2
	}
	type doc struct {
		feats []string
		isBad bool
	}
	df := make(map[string]int)
	var docs []doc
	totalBad, totalGood := 0, 0
	for _, s := range samples {
		feats := extractProfileFeatures(s)
		if len(feats) == 0 {
			continue
		}
		for _, f := range feats {
			df[f]++
		}
		docs = append(docs, doc{feats: feats, isBad: s.IsBad})
		if s.IsBad {
			totalBad++
		} else {
			totalGood++
		}
	}
	if totalBad == 0 || totalGood == 0 {
		return nil
	}

	m := &StatisticalProfileModel{
		weights:   make(map[string]float64),
		vocab:     make(map[string]bool),
		totalBad:  totalBad,
		totalGood: totalGood,
	}
	for f, c := range df {
		if c >= minDF {
			m.vocab[f] = true
		}
	}

	// Balanced class weights so imbalanced datasets don't bias the intercept.
	nTotal := float64(totalBad + totalGood)
	wBad := nTotal / (2.0 * float64(totalBad))
	wGood := nTotal / (2.0 * float64(totalGood))

	const (
		epochs   = 25
		baseLR   = 0.15
		l2Lambda = 0.005
	)
	for epoch := 0; epoch < epochs; epoch++ {
		lr := baseLR / (1.0 + 0.1*float64(epoch))
		for _, d := range docs {
			z := m.bias
			activeCount := 0
			for _, f := range d.feats {
				if m.vocab[f] {
					z += m.weights[f]
					activeCount++
				}
			}
			if activeCount == 0 {
				continue
			}
			pred := sigmoid(z)
			y := 0.0
			cw := wGood
			if d.isBad {
				y = 1.0
				cw = wBad
			}
			errGrad := (pred - y) * cw
			m.bias -= lr * errGrad
			step := lr * errGrad
			for _, f := range d.feats {
				if m.vocab[f] {
					w := m.weights[f]
					m.weights[f] = w*(1.0-lr*l2Lambda) - step
				}
			}
		}
	}
	return m
}

func sigmoid(z float64) float64 {
	if z > 50 {
		return 1.0
	}
	if z < -50 {
		return 0.0
	}
	return 1.0 / (1.0 + math.Exp(-z))
}

// PredictBadProb returns the calibrated probability P(bad | features) in [0, 1].
func (m *StatisticalProfileModel) PredictBadProb(s ProfileSample) float64 {
	if m == nil || m.totalBad == 0 || m.totalGood == 0 {
		return 0.5
	}
	feats := extractProfileFeatures(s)
	if len(feats) == 0 {
		return 0.5
	}
	z := m.bias
	for _, f := range feats {
		if m.vocab[f] {
			z += m.weights[f]
		}
	}
	return sigmoid(z)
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

	// Obfuscation & solicitation signals
	lowerJoined := strings.ToLower(joined)
	if strings.Contains(lowerJoined, "t.me/") || strings.Contains(lowerJoined, "wa.me/") || strings.Contains(lowerJoined, "http") {
		featSet["st:has_url"] = true
	}
	if strings.Contains(lowerJoined, "@") {
		featSet["st:has_handle"] = true
	}
	sepCount, runeCount := 0, 0
	for _, r := range joined {
		runeCount++
		if r == '.' || r == '/' || r == '|' || r == '_' || r == '·' || r == '•' || r == '-' {
			sepCount++
		}
	}
	if runeCount >= 10 && float64(sepCount)/float64(runeCount) >= 0.15 {
		featSet["st:high_sep_density"] = true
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

	mode := strings.ToLower(strings.TrimSpace(t.cfg.Mode))
	if mode == "shadow" {
		if prob >= flagTh {
			return &TriggerResult{
				Triggered: false,
				TriggerID: t.ID(),
				Reason:    fmt.Sprintf("Shadow trigger (statistical_profile): P=%.3f", prob),
			}, nil
		}
		return &TriggerResult{Triggered: false}, nil
	}

	if prob >= banTh && mode != "flag_only" {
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
