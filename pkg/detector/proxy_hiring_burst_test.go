package detector

import (
	"slices"
	"testing"
	"time"

	"github.com/angch/gogcbot/pkg/db"
)

func TestProxyHiringBurstKickEligibility(t *testing.T) {
	matcher := NewProxyHiringMatcher([]db.SpamSnippet{
		{Category: ProxyHiringRecruitmentCategory, Snippet: "seeking illustrators"},
		{Category: ProxyHiringCandidateStepCategory, Snippet: "you attend the audition"},
		{Category: ProxyHiringCandidateIdentityCategory, Snippet: "submit your name as the illustrator"},
		{Category: ProxyHiringProxyWorkCategory, Snippet: "our studio completes the commissions assigned to you"},
		{Category: ProxyHiringCompensationCategory, Snippet: "divide the commission fee"},
		{Category: ProxyHiringVerificationCategory, Snippet: "confirm your account"},
	})

	const chatID, posterID = int64(-1001), int64(301)
	now := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	post := func(id int, text string, age time.Duration) db.Message {
		return db.Message{ChatID: chatID, MessageID: id, UserID: posterID, Text: text, CreatedAt: now.Add(-age)}
	}
	recruitment := post(10, "Seeking illustrators.", 3*time.Minute)
	candidate := post(11, "You attend the audition. We submit your name as the illustrator.", 2*time.Minute)
	proxyWork := post(12, "Our studio completes the commissions assigned to you.", time.Minute)
	compensation := post(13, "We divide the commission fee.", 0)
	history := []db.Message{proxyWork, recruitment, candidate, compensation}
	context := ProxyHiringKickContext{FirstJoinAt: now.Add(-time.Hour), EvaluatedAt: now, HistoryComplete: true, MinRecentUserID: posterID}

	burst := matcher.EvaluateBurst(compensation, history)
	ids := burst.MatchingMessageIDs()
	slices.Sort(ids)
	if !burst.Evidence.Matched() || !burst.KickEligible(context) || !slices.Equal(ids, []int{10, 11, 12, 13}) {
		t.Fatalf("expected the four posts to form one eligible offer: evidence=%+v ids=%v", burst.Evidence, ids)
	}
	verification := compensation
	verification.Text = "Confirm your account."
	if result := matcher.EvaluateBurst(verification, history); !result.Evidence.Matched() || !result.KickEligible(context) {
		t.Fatalf("verification sent separately should corroborate the offer: %+v", result.Evidence)
	}

	for _, test := range []struct {
		name   string
		change func(*ProxyHiringKickContext)
	}{
		{name: "old first join", change: func(c *ProxyHiringKickContext) { c.FirstJoinAt = now.Add(-25 * time.Hour) }},
		{name: "unknown join", change: func(c *ProxyHiringKickContext) { c.FirstJoinAt = time.Time{} }},
		{name: "missing evaluation time", change: func(c *ProxyHiringKickContext) { c.EvaluatedAt = time.Time{} }},
		{name: "replayed after join window", change: func(c *ProxyHiringKickContext) { c.EvaluatedAt = now.Add(25 * time.Hour) }},
		{name: "offer started before join", change: func(c *ProxyHiringKickContext) { c.FirstJoinAt = now.Add(-2 * time.Minute) }},
		{name: "incomplete history", change: func(c *ProxyHiringKickContext) { c.HistoryComplete = false }},
		{name: "older Telegram ID", change: func(c *ProxyHiringKickContext) { c.MinRecentUserID = posterID + 1 }},
		{name: "missing configured cutoff", change: func(c *ProxyHiringKickContext) { c.MinRecentUserID = 0 }},
		{name: "protected poster", change: func(c *ProxyHiringKickContext) { c.Protected = true }},
	} {
		t.Run(test.name, func(t *testing.T) {
			facts := context
			test.change(&facts)
			if burst.KickEligible(facts) {
				t.Fatal("expected the kick gate to stay closed")
			}
		})
	}

	unrelated := post(9, "Thanks for the welcome.", 4*time.Minute)
	crossChat := unrelated
	crossChat.ChatID = -1002
	older := unrelated
	older.CreatedAt = now.Add(-time.Hour)
	for _, other := range []db.Message{unrelated, crossChat, older} {
		withOther := matcher.EvaluateBurst(compensation, append(slices.Clone(history), other))
		if !withOther.Evidence.Matched() || withOther.KickEligible(context) {
			t.Fatalf("unrelated post must block only the kick gate: %+v", withOther.Evidence)
		}
	}

	for _, test := range []struct {
		name   string
		change func(*db.Message)
	}{
		{name: "different chat", change: func(p *db.Message) { p.ChatID = -1002 }},
		{name: "different sender", change: func(p *db.Message) { p.UserID++ }},
		{name: "forwarded fragment", change: func(p *db.Message) { p.IsForward = true }},
		{name: "outside burst window", change: func(p *db.Message) { p.CreatedAt = now.Add(-6 * time.Minute) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			work := proxyWork
			test.change(&work)
			separated := matcher.EvaluateBurst(compensation, []db.Message{recruitment, candidate, work})
			if separated.Evidence.Matched() || separated.KickEligible(context) {
				t.Fatalf("unrelated fragment supplied evidence: %+v", separated.Evidence)
			}
		})
	}

	forwardedOffer := compensation
	forwardedOffer.Text = recruitment.Text + " " + candidate.Text + " " + proxyWork.Text + " " + compensation.Text
	original := matcher.EvaluateBurst(forwardedOffer, nil)
	if !original.KickEligible(context) {
		t.Fatalf("a complete first post should qualify for the gate: %+v", original.Evidence)
	}
	forwardedOffer.IsForward = true
	forwarded := matcher.EvaluateBurst(forwardedOffer, nil)
	if !forwarded.Evidence.Matched() || forwarded.KickEligible(context) {
		t.Fatalf("forwarded offer is review evidence only: %+v", forwarded.Evidence)
	}

	atBoundary := context
	atBoundary.FirstJoinAt = now.Add(-24 * time.Hour)
	if !burst.KickEligible(atBoundary) {
		t.Fatal("a join exactly 24 hours before the triggering post should qualify")
	}
	atBoundary.FirstJoinAt = atBoundary.FirstJoinAt.Add(-time.Nanosecond)
	if burst.KickEligible(atBoundary) {
		t.Fatal("a join just beyond 24 hours should not qualify")
	}
}
