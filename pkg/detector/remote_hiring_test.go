package detector

import (
	"strings"
	"testing"
	"time"

	"github.com/angch/gogcbot/pkg/db"
)

func TestRemoteHiringBait(t *testing.T) {
	matcher := NewProxyHiringMatcher([]db.SpamSnippet{
		{Category: RemoteHiringPitchCategory, Snippet: "offsite workshop helpers"},
		{Category: RemoteHiringEntryCategory, Snippet: "first time volunteers qualify"},
		{Category: RemoteHiringRegionCategory, Snippet: "atlantis"},
		{Category: RemoteHiringRegionCategory, Snippet: "avalon"},
		{Category: RemoteHiringWorldwideCategory, Snippet: "every other territory"},
		{Category: RemoteHiringDetailsCategory, Snippet: "organizing institution"},
		{Category: ProxyHiringReportIntroCategory, Snippet: "review this example"},
	})
	if !matcher.Ready() {
		t.Fatal("remote hiring signals should work without proxy work data")
	}
	const intro = "Offsite workshop helpers!\n\nFirst-time volunteers qualify.\n\n"
	const location = "Open to Atlantis, Avalon, and every other territory.\n\n"
	const offer = intro + location + "2–3 hrs a day and $0.6k – $1.2k monthly."
	for _, tc := range []struct {
		name, text        string
		matched, reported bool
	}{
		{name: "original offer", text: offer, matched: true},
		{name: "separate terms", text: intro + location + "3 hours per day.\n\n$750 to $1,500 per month.", matched: true},
		{name: "different currency formatting", text: intro + location + "2 hours/day and $0.7–1k/month.", matched: true},
		{name: "long working day", text: strings.Replace(offer, "2–3", "2–8", 1)},
		{name: "low monthly pay", text: strings.Replace(offer, "$0.6k", "$60", 1)},
		{name: "one named region", text: strings.Replace(offer, "Avalon", "Atlantis", 1)},
		{name: "specific locations only", text: strings.Replace(offer, " and every other territory", "", 1)},
		{name: "requires experience", text: strings.Replace(offer, "First-time volunteers qualify", "Only experienced volunteers qualify", 1)},
		{name: "has employer details", text: offer + "\n\nOrganizing institution: Blue Planetarium."},
		{name: "has application website", text: offer + "\n\nhttps://example.org/application"},
		{name: "reported over several paragraphs", text: "Review this example:\n\n" + offer, reported: true},
		{name: "quoted", text: "> " + strings.ReplaceAll(offer, "\n", "\n> "), reported: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence := matcher.Evaluate(tc.text, false)
			if evidence.Matched() != tc.matched || evidence.RemoteHiringBait != tc.matched || evidence.ReportedOffer != tc.reported {
				t.Fatalf("unexpected evidence: %+v", evidence)
			}
		})
	}

	now := time.Now()
	current := db.Message{ChatID: -1, UserID: 1, MessageID: 2, CreatedAt: now, Text: location + "2 hrs a day and $750 monthly."}
	earlier := db.Message{ChatID: -1, UserID: 1, MessageID: 1, CreatedAt: now.Add(-time.Minute), Text: intro}
	if burst := matcher.EvaluateBurst(current, []db.Message{earlier}); burst.Evidence.Matched() {
		t.Fatal("separate messages should not create a remote hiring bait match")
	}
}
