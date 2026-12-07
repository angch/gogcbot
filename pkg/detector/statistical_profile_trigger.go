package detector

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
	"unicode"
)

// StatisticalProfileTriggerConfig configures the database-trained L2-regularized Logistic Regression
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
	HasPhoto             bool
	PhotoCount           int
	Photo                *PhotoAnalysis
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

// TrainStatisticalProfileModel trains a balanced, L2-normalized, L2-regularized
// Logistic Regression classifier from in-scope labeled good and bad profile samples.
// Returns nil if either class has 0 in-scope samples.
func TrainStatisticalProfileModel(samples []ProfileSample, minDF int) *StatisticalProfileModel {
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
		if !hasSubstantiveProfileEvidence(s) {
			continue
		}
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

	// Balanced class weights with capped ratio (<= 4.0) to prevent small-class SGD overshooting.
	nTotal := float64(totalBad + totalGood)
	wBad := nTotal / (2.0 * float64(totalBad))
	wGood := nTotal / (2.0 * float64(totalGood))
	if wGood > 4.0*wBad {
		wGood = 4.0 * wBad
	}
	if wBad > 4.0*wGood {
		wBad = 4.0 * wGood
	}

	const (
		epochs   = 40
		baseLR   = 0.25
		l2Lambda = 0.002
	)
	for epoch := 0; epoch < epochs; epoch++ {
		lr := baseLR / (1.0 + 0.05*float64(epoch))
		rng := rand.New(rand.NewSource(int64(epoch) + 1))
		rng.Shuffle(len(docs), func(i, j int) {
			docs[i], docs[j] = docs[j], docs[i]
		})
		for _, d := range docs {
			sumW := 0.0
			activeCount := 0
			for _, f := range d.feats {
				if m.vocab[f] {
					sumW += m.weights[f]
					activeCount++
				}
			}
			if activeCount == 0 {
				continue
			}
			scale := 1.0 / math.Sqrt(float64(activeCount))
			z := m.bias + scale*sumW
			pred := sigmoid(z)
			y := 0.0
			cw := wGood
			if d.isBad {
				y = 1.0
				cw = wBad
			}
			errGrad := (pred - y) * cw
			m.bias -= lr * errGrad
			step := lr * errGrad * scale
			for _, f := range d.feats {
				if m.vocab[f] {
					m.weights[f] -= step
				}
			}
		}
		// Apply L2 regularization decay uniformly across all weights once per epoch.
		decay := 1.0 - lr*l2Lambda
		for f, w := range m.weights {
			m.weights[f] = w * decay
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

// PredictBadProb returns the L2-normalized probability P(bad | features) in [0, 1].
func (m *StatisticalProfileModel) PredictBadProb(s ProfileSample) float64 {
	prob, _ := m.PredictBadProbWithReasons(s, 0)
	return prob
}

// PredictBadProbWithReasons returns the L2-normalized probability P(bad | features)
// and up to topK highest positive-weight matched features for explainability.
func (m *StatisticalProfileModel) PredictBadProbWithReasons(s ProfileSample, topK int) (float64, []string) {
	if m == nil || m.totalBad == 0 || m.totalGood == 0 {
		return 0.5, nil
	}
	featSet := extractProfileFeatureSet(s)
	if len(featSet) == 0 {
		return 0.5, nil
	}
	sumW := 0.0
	matched := 0
	type featWeight struct {
		feat   string
		weight float64
	}
	var topPos []featWeight
	for f := range featSet {
		if m.vocab[f] {
			w := m.weights[f]
			sumW += w
			matched++
			if topK > 0 && w > 0 {
				topPos = append(topPos, featWeight{feat: f, weight: w})
			}
		}
	}
	if matched < 3 {
		return 0.5, nil
	}
	z := m.bias + sumW/math.Sqrt(float64(matched))
	prob := sigmoid(z)
	if topK <= 0 || len(topPos) == 0 {
		return prob, nil
	}
	sort.Slice(topPos, func(i, j int) bool {
		return topPos[i].weight > topPos[j].weight
	})
	if len(topPos) > topK {
		topPos = topPos[:topK]
	}
	reasons := make([]string, len(topPos))
	for i, fw := range topPos {
		reasons[i] = fmt.Sprintf("%s(+%.2f)", fw.feat, fw.weight)
	}
	return prob, reasons
}

func hasSubstantiveProfileEvidence(s ProfileSample) bool {
	if strings.TrimSpace(s.Bio) != "" ||
		strings.TrimSpace(s.PersonalChatTitle) != "" ||
		strings.TrimSpace(s.PersonalChatUsername) != "" ||
		strings.TrimSpace(s.BusinessIntro) != "" {
		return true
	}
	return hasDisplayNameSignal(strings.TrimSpace(s.DisplayName))
}

func extractProfileFeatures(s ProfileSample) []string {
	featSet := extractProfileFeatureSet(s)
	if len(featSet) == 0 {
		return nil
	}
	feats := make([]string, 0, len(featSet))
	for f := range featSet {
		feats = append(feats, f)
	}
	return feats
}

func addTextFieldFeatures(featSet map[string]bool, field string) {
	field = strings.TrimSpace(field)
	if field == "" {
		return
	}
	norm := NormalizeProfileName(field)
	compact := stripStatisticalSeparators(norm)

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
}

type textSignals struct {
	hasURL     bool
	hasHandle  bool
	hasMixed   bool
	highSepDen bool
}

func scanTextSignals(text string) textSignals {
	var sig textSignals
	if text == "" {
		return sig
	}
	lower := strings.ToLower(text)
	sig.hasURL = strings.Contains(lower, "t.me/") || strings.Contains(lower, "wa.me/") || strings.Contains(lower, "http")
	sig.hasHandle = strings.Contains(lower, "@")

	hasCJK, hasLat := false, false
	sepCount, runeCount := 0, 0
	for _, r := range text {
		runeCount++
		if IsCJK(r) {
			hasCJK = true
		} else if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			hasLat = true
		}
		if r == '.' || r == '/' || r == '|' || r == '_' || r == '·' || r == '•' || r == '-' {
			sepCount++
		}
	}
	sig.hasMixed = hasCJK && hasLat
	sig.highSepDen = runeCount >= 10 && float64(sepCount)/float64(runeCount) >= 0.15
	return sig
}

func extractProfileFeatureSet(s ProfileSample) map[string]bool {
	fields := []string{
		s.DisplayName,
		s.Bio,
		s.PersonalChatTitle,
		s.PersonalChatUsername,
		s.BusinessIntro,
	}
	featSet := make(map[string]bool)
	var nonEmpty []string
	for _, f := range fields {
		if strings.TrimSpace(f) != "" {
			// Tokenize each field separately so DisplayName never glues onto Bio.
			addTextFieldFeatures(featSet, f)
			nonEmpty = append(nonEmpty, f)
		}
	}
	if len(nonEmpty) == 0 {
		return nil
	}

	if strings.Contains(s.Bio, "@") {
		featSet["st:bio_at"] = true
	}
	nameSig := scanTextSignals(s.DisplayName)
	if nameSig.hasMixed {
		featSet["st:mixed_cjk_latin"] = true
	}

	allSig := scanTextSignals(strings.Join(nonEmpty, " "))
	if allSig.hasURL {
		featSet["st:has_url"] = true
	}
	if allSig.hasHandle {
		featSet["st:has_handle"] = true
	}
	if allSig.highSepDen {
		featSet["st:high_sep_density"] = true
	}

	// Visual / avatar signals (supporting features only; never trigger standalone without text evidence).
	if s.HasPhoto {
		if s.PhotoCount == 1 {
			featSet["img:single_photo"] = true
		} else if s.PhotoCount >= 2 {
			featSet["img:multi_photo"] = true
		}
	}
	if s.Photo != nil && s.Photo.Analyzed {
		if s.Photo.IsGraphicOrBanner {
			featSet["img:graphic_banner"] = true
		}
		if s.Photo.Width > 0 && s.Photo.Height > 0 && (s.Photo.Width < 160 || s.Photo.Height < 160) {
			featSet["img:low_res"] = true
		}
		if s.Photo.UniformRatio >= 0.45 {
			featSet["img:unif_high"] = true
		}
		if s.Photo.EdgeDensity >= 0.25 {
			featSet["img:edge_high"] = true
		}
		if s.Photo.BimodalRatio >= 0.40 {
			featSet["img:bimodal_high"] = true
		}
		if s.Photo.SkinToneRatio >= 0.25 {
			featSet["img:skin_high"] = true
		}
		if s.Photo.AxisAlignedEdgeRatio >= 0.75 {
			featSet["img:axis_aligned"] = true
		}
		if s.Photo.GrayscaleRatio >= 0.85 {
			featSet["img:grayscale"] = true
		}
		if s.Photo.Top3ColorRatio >= 0.70 {
			featSet["img:flat_palette"] = true
		}
		if s.Photo.HasQRPattern {
			featSet["img:qr_pattern"] = true
		}
	}
	return featSet
}

// hasDisplayNameSignal reports whether a display name carries explicit solicitation
// or obfuscation signals (URLs, handles, high separator density, or mixed CJK+Latin).
func hasDisplayNameSignal(displayName string) bool {
	if displayName == "" {
		return false
	}
	sig := scanTextSignals(displayName)
	return sig.hasURL || sig.hasHandle || sig.hasMixed || sig.highSepDen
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

// StatisticalProfileTrigger evaluates new/low-rep users using a DB-trained L2-regularized Logistic Regression classifier.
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

	// Minimum-evidence gate: require either secondary profile text (bio, linked channel,
	// or business intro) or an explicit solicitation/obfuscation signal in the display name.
	// A plain display name alone (even >15 runes) is never enough evidence to classify as spam.
	hasSecondaryText := strings.TrimSpace(ctx.UserBio) != "" ||
		strings.TrimSpace(ctx.PersonalChatTitle) != "" ||
		strings.TrimSpace(ctx.PersonalChatUsername) != "" ||
		strings.TrimSpace(ctx.BusinessIntro) != ""
	displayName := strings.TrimSpace(ctx.DisplayName())
	if !hasSecondaryText && !hasDisplayNameSignal(displayName) {
		return &TriggerResult{Triggered: false}, nil
	}

	sample := ProfileSample{
		Username:             ctx.User.Username,
		DisplayName:          ctx.DisplayName(),
		Bio:                  ctx.UserBio,
		PersonalChatTitle:    ctx.PersonalChatTitle,
		PersonalChatUsername: ctx.PersonalChatUsername,
		BusinessIntro:        ctx.BusinessIntro,
		HasPhoto:             ctx.HasPhoto,
		PhotoCount:           ctx.PhotoCount,
		Photo:                ctx.PhotoAnalysis,
	}
	prob, topFeats := t.model.PredictBadProbWithReasons(sample, 3)
	topStr := ""
	if len(topFeats) > 0 {
		topStr = " [" + strings.Join(topFeats, ", ") + "]"
	}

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
				Reason:    fmt.Sprintf("Shadow trigger (statistical_profile): P=%.3f%s", prob, topStr),
			}, nil
		}
		return &TriggerResult{Triggered: false}, nil
	}

	if prob >= banTh && mode != "flag_only" {
		penalty := t.cfg.RepPenalty
		if penalty < 50 {
			penalty = 50
		}
		reason := fmt.Sprintf("Detection trigger (statistical_profile): High-ID new user profile classified as spam (P=%.3f >= %.2f)%s", prob, banTh, topStr)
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
		reason := fmt.Sprintf("Detection trigger (statistical_profile): High-ID new user profile flagged as suspicious (P=%.3f >= %.2f)%s", prob, flagTh, topStr)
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
