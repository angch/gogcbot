package detector

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/angch/gogcbot/pkg/db"
)

// RuleMatchViolation records details of an unexpected rule trigger against a user who should be exempt (e.g. rep > 40).
type RuleMatchViolation struct {
	TriggerID   string          `json:"trigger_id"`
	TriggerName string          `json:"trigger_name"`
	User        *db.User        `json:"user"`
	Profile     *db.UserProfile `json:"profile,omitempty"`
	Message     *db.Message     `json:"message,omitempty"`
	ContextType string          `json:"context_type"` // e.g. "join", "rescan", "message"
	Reason      string          `json:"reason"`
}

func (v RuleMatchViolation) String() string {
	var userStr string
	if v.User != nil {
		userStr = fmt.Sprintf("User %d (@%s, %q, rep=%d, admin=%v)", v.User.UserID, v.User.Username, v.User.DisplayName(), v.User.Reputation, v.User.IsAdmin)
	} else {
		userStr = "User <nil>"
	}
	msgStr := ""
	if v.Message != nil {
		msgStr = fmt.Sprintf(" [Message ID %d: %q]", v.Message.MessageID, v.Message.Text)
	}
	return fmt.Sprintf("Rule %q (%s) matched against %s in %s context: %s%s", v.TriggerID, v.TriggerName, userStr, v.ContextType, v.Reason, msgStr)
}

// ValidateAgainstHighRepUsers checks all registered triggers in the detector against users in the database with reputation > minRep.
// If minRep is <= 0, it defaults to 40.
// It verifies:
// 1. Join context: when user joins with IsNewUser=true, UserMessageCount=0
// 2. Rescan context: when user is rescanned with IsNewUser=false, UserMessageCount=actual
// 3. Message context: for each logged message sent by the user
//
// Returns a list of any violations where Triggered == true.
func (d *Detector) ValidateAgainstHighRepUsers(database *db.DB, minRep int) ([]RuleMatchViolation, error) {
	if minRep <= 0 {
		minRep = 40
	}
	if database == nil {
		return nil, fmt.Errorf("database cannot be nil")
	}

	users, err := database.GetUsersWithReputationAbove(minRep)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch users with reputation > %d: %w", minRep, err)
	}

	var violations []RuleMatchViolation

	for _, u := range users {
		userCopy := u

		// Fetch profile if exists
		profile, err := database.GetUserProfile(userCopy.UserID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("failed to fetch user profile for %d: %w", userCopy.UserID, err)
		}
		msgCount, err := database.GetUserMessageCount(userCopy.UserID)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch message count for %d: %w", userCopy.UserID, err)
		}
		msgs, err := database.GetAllUserMessages(userCopy.UserID)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch messages for %d: %w", userCopy.UserID, err)
		}

		userBio := ""
		personalChatTitle := ""
		personalChatUsername := ""
		businessIntro := ""
		hasPhoto := false
		photoCount := 0
		hasPrivateForwards := false

		if profile != nil {
			userBio = profile.Bio
			personalChatTitle = profile.PersonalChatTitle
			personalChatUsername = profile.PersonalChatUsername
			businessIntro = profile.BusinessIntro
			hasPhoto = profile.HasPhoto
			photoCount = profile.PhotoCount
			hasPrivateForwards = profile.HasPrivateForwards
		}

		baseCtx := func() *TriggerContext {
			return &TriggerContext{
				User:                 &userCopy,
				UserBio:              userBio,
				LanguageCode:         userCopy.LanguageCode,
				IsPremium:            userCopy.IsPremium,
				HasPrivateForwards:   hasPrivateForwards,
				PersonalChatTitle:    personalChatTitle,
				PersonalChatUsername: personalChatUsername,
				BusinessIntro:        businessIntro,
				HasPhoto:             hasPhoto,
				PhotoCount:           photoCount,
			}
		}

		// 1. Check Join context (simulating brand new join)
		joinCtx := baseCtx()
		joinCtx.IsNewUser = true
		joinCtx.UserMessageCount = 0
		joinResults, err := d.Evaluate(joinCtx)
		if err != nil {
			return nil, fmt.Errorf("error evaluating join context for user %d: %w", userCopy.UserID, err)
		}
		for _, res := range joinResults {
			if res != nil && res.Triggered {
				violations = append(violations, RuleMatchViolation{
					TriggerID:   res.TriggerID,
					TriggerName: d.getTriggerName(res.TriggerID),
					User:        &userCopy,
					Profile:     profile,
					ContextType: "join",
					Reason:      res.Reason,
				})
			}
		}

		// 2. Check Rescan context (simulating user directory / rescan)
		rescanCtx := baseCtx()
		rescanCtx.IsNewUser = false
		rescanCtx.UserMessageCount = msgCount
		rescanResults, err := d.Evaluate(rescanCtx)
		if err != nil {
			return nil, fmt.Errorf("error evaluating rescan context for user %d: %w", userCopy.UserID, err)
		}
		for _, res := range rescanResults {
			if res != nil && res.Triggered {
				violations = append(violations, RuleMatchViolation{
					TriggerID:   res.TriggerID,
					TriggerName: d.getTriggerName(res.TriggerID),
					User:        &userCopy,
					Profile:     profile,
					ContextType: "rescan",
					Reason:      res.Reason,
				})
			}
		}

		// 3. Check Message context for each message from this user
		for _, m := range msgs {
			msgCopy := m
			msgCtx := baseCtx()
			msgCtx.Message = &msgCopy
			msgCtx.Text = msgCopy.Text
			msgCtx.ChatID = msgCopy.ChatID
			msgCtx.IsNewUser = false
			msgCtx.UserMessageCount = msgCount

			msgResults, err := d.Evaluate(msgCtx)
			if err != nil {
				return nil, fmt.Errorf("error evaluating message %d for user %d: %w", msgCopy.MessageID, userCopy.UserID, err)
			}
			for _, res := range msgResults {
				if res != nil && res.Triggered {
					violations = append(violations, RuleMatchViolation{
						TriggerID:   res.TriggerID,
						TriggerName: d.getTriggerName(res.TriggerID),
						User:        &userCopy,
						Profile:     profile,
						Message:     &msgCopy,
						ContextType: "message",
						Reason:      res.Reason,
					})
				}
			}
		}

		// 4. Check Secondary Group context (simulating user joining secondary group without primary group)
		secJoinCtx := baseCtx()
		secJoinCtx.IsNewUser = true
		secJoinCtx.UserMessageCount = 0
		secJoinCtx.IsSecondaryGroup = true
		secJoinCtx.IsMemberOfPrimaryGroup = false
		secJoinResults, err := d.Evaluate(secJoinCtx)
		if err != nil {
			return nil, fmt.Errorf("error evaluating secondary group join context for user %d: %w", userCopy.UserID, err)
		}
		for _, res := range secJoinResults {
			if res != nil && res.Triggered {
				violations = append(violations, RuleMatchViolation{
					TriggerID:   res.TriggerID,
					TriggerName: d.getTriggerName(res.TriggerID),
					User:        &userCopy,
					Profile:     profile,
					ContextType: "secondary_group_join",
					Reason:      res.Reason,
				})
			}
		}
	}

	return violations, nil
}

// ValidateAgainstDB is an alias for ValidateAgainstHighRepUsers.
func (d *Detector) ValidateAgainstDB(database *db.DB, minRep int) ([]RuleMatchViolation, error) {
	return d.ValidateAgainstHighRepUsers(database, minRep)
}

// ConfusionMatrix summarizes unique-profile classification metrics.
type ConfusionMatrix struct {
	TP        int     `json:"tp"`
	FP        int     `json:"fp"`
	TN        int     `json:"tn"`
	FN        int     `json:"fn"`
	Precision float64 `json:"precision"`
	Recall    float64 `json:"recall"`
	F1        float64 `json:"f1"`
	FPR       float64 `json:"fpr"`
}

// TriggerConfusionStats records unique-profile TP and FP counts for a single trigger.
type TriggerConfusionStats struct {
	TriggerID string `json:"trigger_id"`
	TP        int    `json:"tp"`
	FP        int    `json:"fp"`
}

// KnownDataValidationReport encapsulates the results of regression testing against known good and bad datasets.
type KnownDataValidationReport struct {
	KnownGoodTotal  int                     `json:"known_good_total"`
	KnownBadTotal   int                     `json:"known_bad_total"`
	FalsePositives  []RuleMatchViolation    `json:"false_positives,omitempty"`
	KnownBadMatches []RuleMatchViolation    `json:"known_bad_matches,omitempty"`
	Matrix          ConfusionMatrix         `json:"confusion_matrix"`
	PerTrigger      []TriggerConfusionStats `json:"per_trigger,omitempty"`
	Passed          bool                    `json:"passed"`
	Summary         string                  `json:"summary"`
}

// ValidateAgainstKnownGoodAndBad checks all registered triggers against known good and known bad datasets,
// explicitly bypassing reputation and banned requirements to ensure no false positives on good data
// and verifying detections on bad data.
func (d *Detector) ValidateAgainstKnownGoodAndBad(database *db.DB) (*KnownDataValidationReport, error) {
	if database == nil {
		return nil, fmt.Errorf("database cannot be nil")
	}

	goodUsers, err := database.GetKnownGoodUsers()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch known good users: %w", err)
	}

	badUsers, err := database.GetKnownBadUsers()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch known bad users: %w", err)
	}

	report := &KnownDataValidationReport{
		KnownGoodTotal: len(goodUsers),
		KnownBadTotal:  len(badUsers),
	}

	goodMatched := make(map[int]bool)
	badMatched := make(map[int]bool)
	perTriggerTP := make(map[string]map[int]bool)
	perTriggerFP := make(map[string]map[int]bool)
	recordPerTrigger := func(m map[string]map[int]bool, triggerID string, idx int) {
		if m[triggerID] == nil {
			m[triggerID] = make(map[int]bool)
		}
		m[triggerID][idx] = true
	}

	// 1. Evaluate Known Good users (Bypassing reputation & banned requirements)
	for goodIdx, kg := range goodUsers {
		kgCopy := kg

		baseCtx := func(simUserID int64) *TriggerContext {
			u := &db.User{
				UserID:       simUserID,
				Username:     kgCopy.Username,
				FirstName:    kgCopy.FirstName,
				LastName:     kgCopy.LastName,
				LanguageCode: kgCopy.LanguageCode,
				IsPremium:    kgCopy.IsPremium,
				Reputation:   0,     // BYPASS rep requirement
				IsAdmin:      false, // BYPASS admin exemption
				IsBanned:     false, // BYPASS banned check
			}
			return &TriggerContext{
				User:                 u,
				UserBio:              kgCopy.Bio,
				LanguageCode:         kgCopy.LanguageCode,
				IsPremium:            kgCopy.IsPremium,
				HasPrivateForwards:   kgCopy.HasPrivateForwards,
				PersonalChatTitle:    kgCopy.PersonalChatTitle,
				PersonalChatUsername: kgCopy.PersonalChatUsername,
				BusinessIntro:        kgCopy.BusinessIntro,
				HasPhoto:             kgCopy.HasPhoto,
				PhotoCount:           kgCopy.PhotoCount,
			}
		}

		testUserIDs := []int64{kgCopy.UserID}
		if kgCopy.UserID < 1000000000 {
			testUserIDs = append(testUserIDs, 5000000000+kgCopy.UserID)
		}

		evalAndRecord := func(ctx *TriggerContext, prof *db.UserProfile, contextType string, dst *[]RuleMatchViolation) error {
			resList, err := d.Evaluate(ctx)
			if err != nil {
				return fmt.Errorf("evaluate %s for user %d: %w", contextType, ctx.User.UserID, err)
			}
			if len(resList) == 0 {
				fbList, fbErr := d.EvaluateFallback(ctx)
				if fbErr != nil {
					return fmt.Errorf("evaluate fallback %s for user %d: %w", contextType, ctx.User.UserID, fbErr)
				}
				resList = fbList
			}
			for _, res := range resList {
				if res != nil && res.Triggered {
					goodMatched[goodIdx] = true
					recordPerTrigger(perTriggerFP, res.TriggerID, goodIdx)
					*dst = append(*dst, RuleMatchViolation{
						TriggerID:   res.TriggerID,
						TriggerName: d.getTriggerName(res.TriggerID),
						User:        ctx.User,
						Message:     ctx.Message,
						Profile:     prof,
						ContextType: contextType,
						Reason:      res.Reason,
					})
				}
			}
			return nil
		}

		kgProfile := &db.UserProfile{
			UserID:               kgCopy.UserID,
			Username:             kgCopy.Username,
			FirstName:            kgCopy.FirstName,
			LastName:             kgCopy.LastName,
			Bio:                  kgCopy.Bio,
			PersonalChatTitle:    kgCopy.PersonalChatTitle,
			PersonalChatUsername: kgCopy.PersonalChatUsername,
			BusinessIntro:        kgCopy.BusinessIntro,
			HasPhoto:             kgCopy.HasPhoto,
			PhotoCount:           kgCopy.PhotoCount,
		}

		for _, testUID := range testUserIDs {
			// (A) Join context
			joinCtx := baseCtx(testUID)
			joinCtx.IsNewUser = true
			joinCtx.UserMessageCount = 0
			if err := evalAndRecord(joinCtx, kgProfile, "known_good_join", &report.FalsePositives); err != nil {
				return nil, err
			}

			// (B) Rescan context
			rescanCtx := baseCtx(testUID)
			rescanCtx.IsNewUser = false
			rescanCtx.UserMessageCount = len(kgCopy.SampleMessages)
			if err := evalAndRecord(rescanCtx, kgProfile, "known_good_rescan", &report.FalsePositives); err != nil {
				return nil, err
			}

			// (C) Sample Messages context
			for idx, msgText := range kgCopy.SampleMessages {
				msgCtx := baseCtx(testUID)
				msgCtx.IsNewUser = false
				msgCtx.UserMessageCount = len(kgCopy.SampleMessages)
				msgCtx.Text = msgText
				msgCtx.Message = &db.Message{
					ChatID:    123456,
					MessageID: idx + 1,
					UserID:    testUID,
					Text:      msgText,
				}
				if err := evalAndRecord(msgCtx, nil, "known_good_message", &report.FalsePositives); err != nil {
					return nil, err
				}
			}

			// (D) Secondary group context (testing that primary members are not flagged in secondary groups)
			secCtx := baseCtx(testUID)
			secCtx.IsNewUser = true
			secCtx.UserMessageCount = 0
			secCtx.IsSecondaryGroup = true
			secCtx.IsMemberOfPrimaryGroup = true
			if err := evalAndRecord(secCtx, nil, "known_good_secondary_group", &report.FalsePositives); err != nil {
				return nil, err
			}
		}
	}

	// 2. Evaluate Known Bad users (Bypassing reputation & banned requirements)
	for badIdx, kb := range badUsers {
		kbCopy := kb
		badCtx := &TriggerContext{
			User: &db.User{
				UserID:       kbCopy.UserID,
				Username:     kbCopy.Username,
				FirstName:    kbCopy.FirstName,
				LastName:     kbCopy.LastName,
				LanguageCode: kbCopy.LanguageCode,
				IsPremium:    kbCopy.IsPremium,
				Reputation:   0,     // BYPASS
				IsAdmin:      false, // BYPASS
				IsBanned:     false, // BYPASS
			},
			UserBio:              kbCopy.Bio,
			LanguageCode:         kbCopy.LanguageCode,
			IsPremium:            kbCopy.IsPremium,
			HasPrivateForwards:   kbCopy.HasPrivateForwards,
			PersonalChatTitle:    kbCopy.PersonalChatTitle,
			PersonalChatUsername: kbCopy.PersonalChatUsername,
			BusinessIntro:        kbCopy.BusinessIntro,
			HasPhoto:             kbCopy.HasPhoto,
			PhotoCount:           kbCopy.PhotoCount,
			IsNewUser:            true,
			UserMessageCount:     0,
		}

		resList, err := d.Evaluate(badCtx)
		if err != nil {
			return nil, fmt.Errorf("evaluate known_bad for user %d: %w", badCtx.User.UserID, err)
		}
		if len(resList) == 0 {
			fbList, fbErr := d.EvaluateFallback(badCtx)
			if fbErr != nil {
				return nil, fmt.Errorf("evaluate fallback known_bad for user %d: %w", badCtx.User.UserID, fbErr)
			}
			resList = fbList
		}
		for _, res := range resList {
			if res != nil && res.Triggered {
				badMatched[badIdx] = true
				recordPerTrigger(perTriggerTP, res.TriggerID, badIdx)
				report.KnownBadMatches = append(report.KnownBadMatches, RuleMatchViolation{
					TriggerID:   res.TriggerID,
					TriggerName: d.getTriggerName(res.TriggerID),
					User:        badCtx.User,
					ContextType: "known_bad_profile",
					Reason:      res.Reason,
				})
			}
		}

		for idx, msgText := range kbCopy.SampleMessages {
			msgCtx := &TriggerContext{
				User:             badCtx.User,
				UserBio:          kbCopy.Bio,
				Text:             msgText,
				IsNewUser:        true,
				UserMessageCount: 0,
				Message: &db.Message{
					ChatID:    123456,
					MessageID: idx + 1,
					UserID:    kbCopy.UserID,
					Text:      msgText,
				},
			}
			mResList, err := d.Evaluate(msgCtx)
			if err != nil {
				return nil, fmt.Errorf("evaluate known_bad_message for user %d: %w", kbCopy.UserID, err)
			}
			for _, res := range mResList {
				if res != nil && res.Triggered {
					badMatched[badIdx] = true
					recordPerTrigger(perTriggerTP, res.TriggerID, badIdx)
					report.KnownBadMatches = append(report.KnownBadMatches, RuleMatchViolation{
						TriggerID:   res.TriggerID,
						TriggerName: d.getTriggerName(res.TriggerID),
						User:        msgCtx.User,
						Message:     msgCtx.Message,
						ContextType: "known_bad_message",
						Reason:      res.Reason,
					})
				}
			}
		}
	}

	tp := len(badMatched)
	fn := report.KnownBadTotal - tp
	fp := len(goodMatched)
	tn := report.KnownGoodTotal - fp
	cm := ConfusionMatrix{TP: tp, FP: fp, TN: tn, FN: fn}
	if tp+fp > 0 {
		cm.Precision = float64(tp) / float64(tp+fp)
	}
	if tp+fn > 0 {
		cm.Recall = float64(tp) / float64(tp+fn)
	}
	if cm.Precision+cm.Recall > 0 {
		cm.F1 = 2 * cm.Precision * cm.Recall / (cm.Precision + cm.Recall)
	}
	if fp+tn > 0 {
		cm.FPR = float64(fp) / float64(fp+tn)
	}
	report.Matrix = cm

	triggerIDs := make(map[string]bool)
	for id := range perTriggerTP {
		triggerIDs[id] = true
	}
	for id := range perTriggerFP {
		triggerIDs[id] = true
	}
	for id := range triggerIDs {
		report.PerTrigger = append(report.PerTrigger, TriggerConfusionStats{
			TriggerID: id,
			TP:        len(perTriggerTP[id]),
			FP:        len(perTriggerFP[id]),
		})
	}
	sort.Slice(report.PerTrigger, func(i, j int) bool {
		if report.PerTrigger[i].TP != report.PerTrigger[j].TP {
			return report.PerTrigger[i].TP > report.PerTrigger[j].TP
		}
		return report.PerTrigger[i].TriggerID < report.PerTrigger[j].TriggerID
	})

	report.Passed = len(report.FalsePositives) == 0
	report.Summary = FormatKnownDataReport(report)
	return report, nil
}

// ValidateTriggersAgainstKnownGoodAndBad is a convenience function that constructs a detector with the given triggers
// and validates them against known good and known bad datasets in database.
func ValidateTriggersAgainstKnownGoodAndBad(database *db.DB, triggers ...Trigger) (*KnownDataValidationReport, error) {
	det := NewDetector(triggers...)
	return det.ValidateAgainstKnownGoodAndBad(database)
}

// FormatKnownDataReport formats the validation report into a human-readable summary.
func FormatKnownDataReport(report *KnownDataValidationReport) string {
	if report == nil {
		return "No validation report available."
	}
	var sb strings.Builder
	sb.WriteString("📊 Known Data Rule Validation Report:\n")
	sb.WriteString(fmt.Sprintf("  • Known Good Profiles Evaluated: %d\n", report.KnownGoodTotal))
	sb.WriteString(fmt.Sprintf("  • Known Bad Profiles Evaluated:  %d\n", report.KnownBadTotal))
	sb.WriteString(fmt.Sprintf("  • False Positives (Violations):  %d\n", len(report.FalsePositives)))
	sb.WriteString(fmt.Sprintf("  • Known Bad Detections (Events): %d\n", len(report.KnownBadMatches)))
	cm := report.Matrix
	sb.WriteString("\n🧮 Confusion Matrix (Unique Profiles):\n")
	sb.WriteString(fmt.Sprintf("  • TP: %d | FN: %d | FP: %d | TN: %d\n", cm.TP, cm.FN, cm.FP, cm.TN))
	sb.WriteString(fmt.Sprintf("  • Precision: %.2f%% | Recall: %.2f%% | F1: %.2f%% | FPR: %.2f%%\n",
		cm.Precision*100, cm.Recall*100, cm.F1*100, cm.FPR*100))
	if len(report.PerTrigger) > 0 {
		sb.WriteString("  • Per-Trigger (Unique Profiles):\n")
		for _, pt := range report.PerTrigger {
			sb.WriteString(fmt.Sprintf("    - %-26s TP: %4d | FP: %3d\n", pt.TriggerID, pt.TP, pt.FP))
		}
	}

	if len(report.FalsePositives) > 0 {
		sb.WriteString("\n❌ FALSE POSITIVE REGRESSIONS (Rules falsely triggered on known good data):\n")
		for i, fp := range report.FalsePositives {
			sb.WriteString(fmt.Sprintf("  [%d] %s\n", i+1, fp.String()))
		}
	} else {
		sb.WriteString("\n✅ All Known Good profiles passed with 0 false positive regressions!\n")
	}

	return sb.String()
}

func (d *Detector) getTriggerName(id string) string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, t := range d.triggers {
		if t != nil && t.ID() == id {
			return t.Name()
		}
	}
	for _, t := range d.fallbackTriggers {
		if t != nil && t.ID() == id {
			return t.Name()
		}
	}
	return id
}

// ValidateTriggersAgainstHighRepUsers is a convenience function that constructs a detector with the given triggers
// and validates them against all users in database with reputation > minRep.
func ValidateTriggersAgainstHighRepUsers(database *db.DB, minRep int, triggers ...Trigger) ([]RuleMatchViolation, error) {
	det := NewDetector(triggers...)
	return det.ValidateAgainstHighRepUsers(database, minRep)
}

// FormatRuleMatchViolations formats a slice of violations into a descriptive error summary string.
func FormatRuleMatchViolations(violations []RuleMatchViolation) string {
	if len(violations) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Found %d rule violation(s) matching against high-reputation (>40) users in DB:\n", len(violations)))
	for i, v := range violations {
		sb.WriteString(fmt.Sprintf("  [%d] %s\n", i+1, v.String()))
	}
	return sb.String()
}
