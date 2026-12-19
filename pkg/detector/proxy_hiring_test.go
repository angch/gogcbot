package detector

import (
	"testing"

	"github.com/angch/gogcbot/pkg/db"
)

func TestProxyHiringMatcher(t *testing.T) {
	matcher := NewProxyHiringMatcher([]db.SpamSnippet{
		{Category: ProxyHiringRecruitmentCategory, Snippet: "seeking illustrators"},
		{Category: ProxyHiringRecruitmentCategory, Snippet: "an opening ... artists"},
		{Category: ProxyHiringCandidateStepCategory, Snippet: "you ... attend the audition"},
		{Category: ProxyHiringCandidateStepCategory, Snippet: "appear at the screening"},
		{Category: ProxyHiringCandidateIdentityCategory, Snippet: "submitted as the named illustrator"},
		{Category: ProxyHiringCandidateIdentityCategory, Snippet: "the client sees your name on the commission"},
		{Category: ProxyHiringProxyWorkCategory, Snippet: "our studio draws the commissions assigned to you"},
		{Category: ProxyHiringProxyWorkCategory, Snippet: "the studio completes your assigned designs"},
		{Category: ProxyHiringVerificationCategory, Snippet: "confirm your account"},
		{Category: ProxyHiringCompensationCategory, Snippet: "divide the commission fee"},
		{Category: ProxyHiringDisclosureCategory, Snippet: "the client approves our studio doing your commissions"},
		{Category: ProxyHiringReportIntroCategory, Snippet: "safety alert"},
		{Category: ProxyHiringReportIntroCategory, Snippet: "please report messages like"},
		{Category: ProxyHiringReportEnvelopeCategory, Snippet: "moderator review record"},
		{Category: "spam", Snippet: "unrelated promotion"},
	})

	const recruitment = "Seeking illustrators. "
	const candidate = "You attend the audition. You are submitted as the named illustrator"
	const proxyWork = "Our studio draws the commissions assigned to you. "
	const verification = "Confirm your account"
	const compensation = "We divide the commission fee."
	const substitution = candidate + ". " + proxyWork
	const offer = recruitment + substitution + compensation

	for _, tt := range []struct {
		name          string
		text          string
		forwarded     bool
		recruitment   bool
		substitution  bool
		corroboration bool
		matched       bool
		reportedOffer bool
	}{
		{name: "linked compensation", text: offer, recruitment: true, substitution: true, corroboration: true, matched: true},
		{name: "linked verification", text: recruitment + candidate + ", so " + verification + ". " + proxyWork, recruitment: true, substitution: true, corroboration: true, matched: true},
		{name: "linked paragraphs", text: recruitment + "\n\n" + substitution + "\n\n" + compensation, recruitment: true, substitution: true, corroboration: true, matched: true},
		{name: "ordinary recruiting with verification", text: recruitment + candidate + ". " + verification, recruitment: true, corroboration: true},
		{name: "no corroboration", text: recruitment + substitution, recruitment: true, substitution: true},
		{name: "no solicitation", text: substitution + compensation, substitution: true, corroboration: true},
		{name: "disclosed subcontracting", text: offer + " The client approves our studio doing your commissions.", recruitment: true, corroboration: true},
		{name: "unrelated sections", text: recruitment + "\n\n" + candidate + ".\n\n" + proxyWork + "\n\n" + compensation, recruitment: true, corroboration: true},
		{name: "unrelated verification in same paragraph", text: recruitment + substitution + "To reset a forum password, " + verification, recruitment: true, substitution: true, corroboration: true},
		{name: "negated compensation", text: recruitment + substitution + "We never divide the commission fee.", recruitment: true, substitution: true},
		{name: "negated recruitment", text: "We are not seeking illustrators. " + substitution + compensation, substitution: true, corroboration: true},
		{name: "negation inside a configured gap", text: recruitment + "You do not attend the audition. You are submitted as the named illustrator. " + proxyWork + compensation, recruitment: true, corroboration: true},
		{name: "report lead-in", text: "Safety alert: " + offer, reportedOffer: true},
		{name: "inline reported quote", text: "Please report messages like: “" + offer + "”", reportedOffer: true},
		{name: "quoted offer", text: "Has anyone seen this before?\n> " + offer, reportedOffer: true},
		{name: "forwarded offer", text: offer, forwarded: true, recruitment: true, substitution: true, corroboration: true, matched: true},
		{name: "forwarded moderation record", text: "Moderator review record\n\nReason for review.\n\n" + offer, forwarded: true, reportedOffer: true},
		{name: "independent author offer after report", text: "Safety alert: a different post was reported.\n\n" + offer, recruitment: true, substitution: true, corroboration: true, matched: true},
		{name: "unrelated snippet and partial word", text: "Unrelated promotion. Seeking illustratorship. " + substitution + compensation, substitution: true, corroboration: true},
		{name: "phrase crosses sentences", text: "Seeking. Illustrators are welcome. " + substitution + compensation, substitution: true, corroboration: true},
		{name: "phrase crosses a quote", text: "Seeking\n> quotation\nillustrators are welcome. " + substitution + compensation, substitution: true, corroboration: true},
		{name: "new wording and configurable gaps", text: "An opening for visiting artists. Please appear at the screening. The client sees your name on the commission. The studio completes your assigned designs. " + compensation, recruitment: true, substitution: true, corroboration: true, matched: true},
		{name: "unicode and punctuation", text: "ＳＥＥＫＩＮＧ—ILLUS\u200bTRATORS. " + substitution + compensation, recruitment: true, substitution: true, corroboration: true, matched: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			evidence := matcher.Evaluate(tt.text, tt.forwarded)
			if (len(evidence.Recruitment) > 0) != tt.recruitment ||
				evidence.CandidateSubstitution() != tt.substitution ||
				evidence.Corroboration() != tt.corroboration ||
				evidence.Matched() != tt.matched || evidence.Forwarded != tt.forwarded || evidence.ReportedOffer != tt.reportedOffer {
				t.Errorf("unexpected evidence: %+v", evidence)
			}
		})
	}
}
