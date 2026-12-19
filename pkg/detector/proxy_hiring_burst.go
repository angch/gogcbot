package detector

import (
	"cmp"
	"slices"
	"time"

	"github.com/angch/gogcbot/pkg/db"
)

const (
	proxyHiringBurstWindow   = 5 * time.Minute
	ProxyHiringMaxBurstPosts = 5
	ProxyHiringMaxJoinAge    = 24 * time.Hour
)

// ProxyHiringKickContext supplies trusted facts for the offline kick-ban gate.
// FirstJoinAt is the first known join in this chat. HistoryComplete must be false
// when the poster's history is unavailable, truncated, or of unknown coverage.
type ProxyHiringKickContext struct {
	FirstJoinAt     time.Time
	EvaluatedAt     time.Time
	HistoryComplete bool
	MinRecentUserID int64
	Protected       bool
}

// ProxyHiringBurst records a detection and the source posts that supplied its evidence.
type ProxyHiringBurst struct {
	Evidence ProxyHiringEvidence

	current    db.Message
	oldest     time.Time
	otherPosts bool
}

func (b ProxyHiringBurst) MatchingMessageIDs() []int {
	return slices.Clone(b.Evidence.messageIDs)
}

// KickEligible reports whether a match qualifies for a future kick-ban. It performs no action.
// A high ID is a cohort proxy, so callers must explicitly supply a positive cutoff.
func (b ProxyHiringBurst) KickEligible(context ProxyHiringKickContext) bool {
	return b.Evidence.Matched() && !b.Evidence.Forwarded && !context.Protected &&
		context.HistoryComplete && !b.otherPosts &&
		context.MinRecentUserID > 0 && b.current.UserID >= context.MinRecentUserID &&
		!context.FirstJoinAt.IsZero() && !context.FirstJoinAt.After(b.oldest) &&
		!context.EvaluatedAt.IsZero() && !b.current.CreatedAt.After(context.EvaluatedAt) &&
		context.EvaluatedAt.Sub(context.FirstJoinAt) <= ProxyHiringMaxJoinAge
}

// EvaluateBurst combines recent original text from one poster in one chat.
// Supply other known posts, including posts elsewhere, to account for activity outside
// the matching burst. Forwarded text is evaluated alone and cannot support a kick-ban.
func (m *ProxyHiringMatcher) EvaluateBurst(current db.Message, history []db.Message) ProxyHiringBurst {
	result := ProxyHiringBurst{current: current}
	if current.ChatID >= 0 || current.UserID <= 0 || current.MessageID <= 0 || current.CreatedAt.IsZero() {
		return result
	}
	if current.IsForward {
		result.Evidence = m.Evaluate(current.Text, true)
		if result.Evidence.Matched() {
			result.Evidence.messageIDs = []int{current.MessageID}
		}
		return result
	}

	type postKey struct {
		chatID    int64
		messageID int
	}
	currentKey := postKey{current.ChatID, current.MessageID}
	seen := map[postKey]bool{currentKey: true}
	posts := []db.Message{current}
	for _, post := range history {
		if post.UserID != current.UserID {
			continue
		}
		key := postKey{post.ChatID, post.MessageID}
		if seen[key] {
			continue
		}
		seen[key] = true

		age := current.CreatedAt.Sub(post.CreatedAt)
		if post.ChatID != current.ChatID || post.MessageID <= 0 || post.MessageID >= current.MessageID ||
			post.IsForward || post.CreatedAt.IsZero() || age < 0 || age > proxyHiringBurstWindow {
			result.otherPosts = true
			continue
		}
		posts = append(posts, post)
	}
	slices.SortFunc(posts, func(a, b db.Message) int { return cmp.Compare(a.MessageID, b.MessageID) })
	if len(posts) > ProxyHiringMaxBurstPosts {
		result.otherPosts = true
		posts = posts[len(posts)-ProxyHiringMaxBurstPosts:]
	}

	var messages []proxyHiringMessage
	for _, post := range posts {
		messages = append(messages, proxyHiringMessage{id: post.MessageID, text: post.Text})
	}
	authored, reported := m.findHits(messages)
	result.Evidence = evaluateHiringHits(authored, current.MessageID)
	result.Evidence.ReportedOffer = evaluateHiringHits(reported, current.MessageID).Matched()
	for _, post := range posts {
		if !slices.Contains(result.Evidence.messageIDs, post.MessageID) {
			result.otherPosts = true
		} else if result.oldest.IsZero() || post.CreatedAt.Before(result.oldest) {
			result.oldest = post.CreatedAt
		}
	}
	return result
}
