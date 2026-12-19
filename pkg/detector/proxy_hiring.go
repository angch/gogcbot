package detector

import (
	"slices"
	"strings"
	"unicode"

	"github.com/angch/gogcbot/pkg/db"
	"golang.org/x/text/unicode/norm"
)

const (
	ProxyHiringRecruitmentCategory       = db.ProxyHiringSnippetPrefix + "recruitment"
	ProxyHiringCandidateStepCategory     = db.ProxyHiringSnippetPrefix + "candidate_step"
	ProxyHiringCandidateIdentityCategory = db.ProxyHiringSnippetPrefix + "candidate_identity"
	ProxyHiringProxyWorkCategory         = db.ProxyHiringSnippetPrefix + "proxy_work"
	ProxyHiringVerificationCategory      = db.ProxyHiringSnippetPrefix + "verification"
	ProxyHiringCompensationCategory      = db.ProxyHiringSnippetPrefix + "compensation"
	ProxyHiringDisclosureCategory        = db.ProxyHiringSnippetPrefix + "disclosure"
	ProxyHiringReportIntroCategory       = db.ProxyHiringSnippetPrefix + "report_intro"
	ProxyHiringReportEnvelopeCategory    = db.ProxyHiringSnippetPrefix + "report_envelope"
)

// ProxyHiringEvidence includes individual phrase matches for offline review.
// CandidateSubstitution and Matched also account for the location of the evidence.
type ProxyHiringEvidence struct {
	Recruitment       []string
	CandidateSteps    []string
	CandidateIdentity []string
	ProxyWork         []string
	Verification      []string
	Compensation      []string
	Disclosure        []string
	Forwarded         bool
	// ReportedOffer surfaces a complete pattern in quoted or report-labeled text
	// without attributing it to the author.
	ReportedOffer bool
	// RemoteHiringBait identifies an offer matched by the remote hiring pattern.
	RemoteHiringBait bool

	candidateSubstitution bool
	matched               bool
	messageIDs            []int
}

func (e ProxyHiringEvidence) CandidateSubstitution() bool { return e.candidateSubstitution }
func (e ProxyHiringEvidence) Corroboration() bool {
	return len(e.Verification) > 0 || len(e.Compensation) > 0
}
func (e ProxyHiringEvidence) Matched() bool { return e.matched }

// ProxyHiringMatcher evaluates offer wording without taking moderation actions.
type ProxyHiringMatcher struct {
	phrases     []proxyHiringPhrase
	remoteReady bool
}

type proxyHiringPhrase struct {
	category string
	label    string
	parts    [][]string
}

type proxyHiringHit struct {
	label     string
	paragraph int
	clause    int
	word      int
	messageID int
}

// NewProxyHiringMatcher loads language variants from the dedicated spam_snippets categories.
// Candidate identity phrases should identify who appears to the client as the worker.
// Proxy work and compensation phrases should identify the work or proceeds
// covered by the arrangement.
// Use "..." between phrase fragments to allow a short gap within a clause.
func NewProxyHiringMatcher(snippets []db.SpamSnippet) *ProxyHiringMatcher {
	m := &ProxyHiringMatcher{}
	for _, snippet := range snippets {
		switch snippet.Category {
		case ProxyHiringRecruitmentCategory, ProxyHiringCandidateStepCategory, ProxyHiringCandidateIdentityCategory,
			ProxyHiringProxyWorkCategory, ProxyHiringVerificationCategory, ProxyHiringCompensationCategory,
			ProxyHiringDisclosureCategory, ProxyHiringReportIntroCategory, ProxyHiringReportEnvelopeCategory,
			RemoteHiringPitchCategory, RemoteHiringEntryCategory, RemoteHiringRegionCategory,
			RemoteHiringWorldwideCategory, RemoteHiringDetailsCategory:
			phrase := proxyHiringPhrase{category: snippet.Category, label: strings.TrimSpace(snippet.Snippet)}
			for _, fragment := range strings.Split(phrase.label, "...") {
				words := proxyHiringWords(normalizeProxyHiringText(fragment))
				if len(words) == 0 {
					phrase.parts = nil
					break
				}
				phrase.parts = append(phrase.parts, words)
			}
			if len(phrase.parts) > 0 {
				m.phrases = append(m.phrases, phrase)
			}
		}
	}
	configured := m.configuredCategories()
	m.remoteReady = configured[RemoteHiringPitchCategory] && configured[RemoteHiringEntryCategory] &&
		configured[RemoteHiringRegionCategory] && configured[RemoteHiringWorldwideCategory]
	return m
}

func (m *ProxyHiringMatcher) configuredCategories() map[string]bool {
	configured := make(map[string]bool)
	for _, phrase := range m.phrases {
		configured[phrase.category] = true
	}
	return configured
}

// Ready reports whether at least one hiring pattern has all required categories.
func (m *ProxyHiringMatcher) Ready() bool {
	configured := m.configuredCategories()
	return m.remoteReady || (configured[ProxyHiringRecruitmentCategory] && configured[ProxyHiringCandidateStepCategory] &&
		configured[ProxyHiringCandidateIdentityCategory] && configured[ProxyHiringProxyWorkCategory] &&
		(configured[ProxyHiringVerificationCategory] || configured[ProxyHiringCompensationCategory]))
}

// Evaluate scores the text of a forwarded post and records its attribution separately.
func (m *ProxyHiringMatcher) Evaluate(text string, forwarded bool) ProxyHiringEvidence {
	authored, reported := m.findHits([]proxyHiringMessage{{text: text}})
	evidence := evaluateHiringHits(authored, 0)
	evidence.Forwarded = forwarded
	evidence.ReportedOffer = evaluateHiringHits(reported, 0).Matched()
	return evidence
}

func evaluateHiringHits(hits map[string][]proxyHiringHit, messageID int) ProxyHiringEvidence {
	evidence := evaluateProxyHiringHits(hits)
	if evidence.Matched() && (messageID == 0 || slices.Contains(evidence.messageIDs, messageID)) {
		return evidence
	}
	if matchesRemoteHiring(hits, messageID) {
		evidence.matched = true
		evidence.RemoteHiringBait = true
		evidence.messageIDs = nil
		evidence.addMatchingMessages(proxyHiringHit{messageID: messageID})
	}
	return evidence
}

func evaluateProxyHiringHits(hits map[string][]proxyHiringHit) ProxyHiringEvidence {
	evidence := ProxyHiringEvidence{
		Recruitment:       proxyHiringLabels(hits[ProxyHiringRecruitmentCategory]),
		CandidateSteps:    proxyHiringLabels(hits[ProxyHiringCandidateStepCategory]),
		CandidateIdentity: proxyHiringLabels(hits[ProxyHiringCandidateIdentityCategory]),
		ProxyWork:         proxyHiringLabels(hits[ProxyHiringProxyWorkCategory]),
		Verification:      proxyHiringLabels(hits[ProxyHiringVerificationCategory]),
		Compensation:      proxyHiringLabels(hits[ProxyHiringCompensationCategory]),
		Disclosure:        proxyHiringLabels(hits[ProxyHiringDisclosureCategory]),
	}
	for _, work := range hits[ProxyHiringProxyWorkCategory] {
		step, hasStep := work.findNearby(hits[ProxyHiringCandidateStepCategory], 0, 50)
		identity, hasIdentity := work.findNearby(hits[ProxyHiringCandidateIdentityCategory], 0, 50)
		_, disclosed := work.findNearby(hits[ProxyHiringDisclosureCategory], 1, 60)
		if !hasStep || !hasIdentity || disclosed {
			continue
		}
		evidence.candidateSubstitution = true

		recruitment, recruited := work.findNearby(hits[ProxyHiringRecruitmentCategory], 1, 100)
		verification, verified := identity.linkedVerification(hits[ProxyHiringVerificationCategory])
		compensation, paid := work.findNearby(hits[ProxyHiringCompensationCategory], 1, 60)
		if !recruited || (!verified && !paid) {
			continue
		}
		evidence.matched = true
		evidence.addMatchingMessages(recruitment, step, identity, work, verification, compensation)
		break
	}
	return evidence
}

func (e *ProxyHiringEvidence) addMatchingMessages(hits ...proxyHiringHit) {
	for _, hit := range hits {
		if hit.messageID > 0 && !slices.Contains(e.messageIDs, hit.messageID) {
			e.messageIDs = append(e.messageIDs, hit.messageID)
		}
	}
}

type proxyHiringMessage struct {
	id   int
	text string
}

func (m *ProxyHiringMatcher) findHits(messages []proxyHiringMessage) (authored, reported map[string][]proxyHiringHit) {
	authored = make(map[string][]proxyHiringHit)
	reported = make(map[string][]proxyHiringHit)
	paragraph, wordOffset := 0, 0
	for _, message := range messages {
		text := normalizeProxyHiringText(message.text)
		messageWords := proxyHiringWords(text)
		reportEnvelope := m.hasLeadIn(ProxyHiringReportEnvelopeCategory, messageWords)
		remoteReport := m.remoteReady && m.hasLeadIn(ProxyHiringReportIntroCategory, messageWords)
		for _, block := range proxyHiringParagraphs(text) {
			paragraph++
			clauses := strings.FieldsFunc(block.text, func(r rune) bool {
				return strings.ContainsRune(".!?;…。！？；", r)
			})
			if len(clauses) == 0 {
				continue
			}
			firstClause := proxyHiringWords(clauses[0])
			hits := authored
			if reportEnvelope || block.quoted || m.hasLeadIn(ProxyHiringReportIntroCategory, firstClause) {
				hits = reported
			}
			remoteHits := hits
			if remoteReport {
				remoteHits = reported
			}
			if m.remoteReady {
				addRemoteHiringTerms(remoteHits, block.text, paragraph, message.id)
			}
			for clauseIndex, clause := range clauses {
				words := proxyHiringWords(clause)
				for _, phrase := range m.phrases {
					if phrase.category == ProxyHiringReportIntroCategory || phrase.category == ProxyHiringReportEnvelopeCategory {
						continue
					}
					for i := range words {
						if phrase.matchesAt(words, i) {
							hit := proxyHiringHit{
								label: phrase.label, paragraph: paragraph, clause: clauseIndex,
								word: wordOffset + i, messageID: message.id,
							}
							if strings.HasPrefix(phrase.category, remoteHiringPrefix) {
								remoteHits[phrase.category] = append(remoteHits[phrase.category], hit)
							} else {
								hits[phrase.category] = append(hits[phrase.category], hit)
							}
						}
					}
				}
				wordOffset += len(words)
			}
		}
	}
	return authored, reported
}

func (m *ProxyHiringMatcher) hasLeadIn(category string, words []string) bool {
	return slices.ContainsFunc(m.phrases, func(p proxyHiringPhrase) bool {
		return p.category == category && p.matchesAt(words, 0)
	})
}

func (p proxyHiringPhrase) matchesAt(words []string, start int) bool {
	if !proxyHiringHasFragment(words, p.parts[0], start) || proxyHiringNegated(words, start) {
		return false
	}
	end := start + len(p.parts[0])
	for _, part := range p.parts[1:] {
		found := false
		for i := end; i <= min(end+4, len(words)-len(part)); i++ {
			if proxyHiringHasFragment(words, part, i) && !proxyHiringNegated(words, i) {
				end = i + len(part)
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func proxyHiringHasFragment(words, fragment []string, start int) bool {
	return start+len(fragment) <= len(words) && slices.Equal(words[start:start+len(fragment)], fragment)
}

func proxyHiringNegated(words []string, start int) bool {
	for i := start - 1; i >= max(0, start-5); i-- {
		switch words[i] {
		case "but", "however":
			return false
		case "no", "not", "never", "neither", "without":
			if words[i] != "not" || i+1 == len(words) || words[i+1] != "only" {
				return true
			}
		}
	}
	return false
}

func (h proxyHiringHit) findNearby(other []proxyHiringHit, paragraphs, words int) (proxyHiringHit, bool) {
	for _, candidate := range other {
		sameMessage := candidate.messageID == h.messageID
		nearParagraph := candidate.paragraph >= h.paragraph-paragraphs && candidate.paragraph <= h.paragraph+paragraphs
		if (!sameMessage || nearParagraph) &&
			candidate.word >= h.word-words && candidate.word <= h.word+words {
			return candidate, true
		}
	}
	return proxyHiringHit{}, false
}

func (identity proxyHiringHit) linkedVerification(verification []proxyHiringHit) (proxyHiringHit, bool) {
	for _, hit := range verification {
		if hit.paragraph == identity.paragraph && hit.clause == identity.clause {
			return hit, true
		}
		// A separate short post from the same sender can supply verification.
		if hit.messageID != identity.messageID && hit.word >= identity.word-18 && hit.word <= identity.word+18 {
			return hit, true
		}
	}
	return proxyHiringHit{}, false
}

func proxyHiringLabels(hits []proxyHiringHit) []string {
	var labels []string
	for _, hit := range hits {
		if !slices.Contains(labels, hit.label) {
			labels = append(labels, hit.label)
		}
	}
	return labels
}

type proxyHiringParagraph struct {
	text   string
	quoted bool
}

func proxyHiringParagraphs(text string) []proxyHiringParagraph {
	var paragraphs []proxyHiringParagraph
	var block strings.Builder
	var quoted bool
	for _, line := range strings.Split(text+"\n", "\n") {
		line = strings.TrimSpace(line)
		lineQuoted := strings.HasPrefix(line, ">")
		if block.Len() > 0 && (line == "" || lineQuoted != quoted) {
			paragraphs = append(paragraphs, proxyHiringParagraph{text: block.String(), quoted: quoted})
			block.Reset()
		}
		if line == "" {
			continue
		}
		quoted = lineQuoted
		block.WriteByte(' ')
		block.WriteString(strings.TrimLeft(line, ">"))
	}
	return paragraphs
}

var proxyHiringContractions = strings.NewReplacer("n't", " not", "n’t", " not")

func normalizeProxyHiringText(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFKC.String(text))
	return proxyHiringContractions.Replace(text)
}

func proxyHiringWords(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	})
}
