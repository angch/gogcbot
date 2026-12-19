package detector

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/angch/gogcbot/pkg/db"
)

const (
	remoteHiringPrefix            = db.ProxyHiringSnippetPrefix + "remote_"
	RemoteHiringPitchCategory     = remoteHiringPrefix + "pitch"
	RemoteHiringEntryCategory     = remoteHiringPrefix + "entry"
	RemoteHiringRegionCategory    = remoteHiringPrefix + "region"
	RemoteHiringWorldwideCategory = remoteHiringPrefix + "worldwide"
	RemoteHiringDetailsCategory   = remoteHiringPrefix + "details"
	remoteHiringHoursCategory     = remoteHiringPrefix + "hours"
	remoteHiringPayCategory       = remoteHiringPrefix + "pay"
)

var (
	remoteHiringHours   = regexp.MustCompile(`\b([0-9]+(?:\.[0-9]+)?)(?:\s*(?:[-–—−]|to)\s*([0-9]+(?:\.[0-9]+)?))?\s*(?:h|hrs?|hours?)\.?\s*(?:(?:a|per|each)\s+day|/\s*day|daily)\b`)
	remoteHiringPay     = regexp.MustCompile(`\$\s*([0-9]+(?:,[0-9]{3})*(?:\.[0-9]+)?)(k?)(?:\s*(?:[-–—−]|to)\s*\$?\s*([0-9]+(?:,[0-9]{3})*(?:\.[0-9]+)?)(k?))?\s*(?:monthly|(?:a|per|each)\s+month|/\s*(?:month|mo))\b`)
	remoteHiringContact = regexp.MustCompile(`(?:https?://|\bwww\.|[\pL\pN._%+\-]+@[\pL\pN.\-]+\.[\pL]{2,}\b)`)
)

func addRemoteHiringTerms(hits map[string][]proxyHiringHit, text string, paragraph, messageID int) {
	hit := proxyHiringHit{paragraph: paragraph, messageID: messageID}
	if remoteHiringContact.MatchString(text) {
		hits[RemoteHiringDetailsCategory] = append(hits[RemoteHiringDetailsCategory], hit)
	}
	if shortWorkingDay(text) {
		hits[remoteHiringHoursCategory] = append(hits[remoteHiringHoursCategory], hit)
	}
	if substantialMonthlyPay(text) {
		hits[remoteHiringPayCategory] = append(hits[remoteHiringPayCategory], hit)
	}
}

func shortWorkingDay(text string) bool {
	for _, match := range remoteHiringHours.FindAllStringSubmatch(text, -1) {
		low, _ := strconv.ParseFloat(match[1], 64)
		high, _ := strconv.ParseFloat(match[2], 64)
		if match[2] == "" {
			high = low
		}
		if low > 0 && low <= high && high <= 4 {
			return true
		}
	}
	return false
}

func substantialMonthlyPay(text string) bool {
	for _, match := range remoteHiringPay.FindAllStringSubmatch(text, -1) {
		low := remoteHiringDollars(match[1], match[2])
		high := low
		if match[3] != "" {
			high = remoteHiringDollars(match[3], match[4])
			if match[2] == "" && match[4] == "k" && low < 10 {
				low *= 1000
			}
		}
		if low >= 500 && high >= low {
			return true
		}
	}
	return false
}

func remoteHiringDollars(amount, suffix string) float64 {
	value, _ := strconv.ParseFloat(strings.ReplaceAll(amount, ",", ""), 64)
	if suffix == "k" {
		value *= 1000
	}
	return value
}

func matchesRemoteHiring(hits map[string][]proxyHiringHit, messageID int) bool {
	inMessage := func(hit proxyHiringHit) bool { return hit.messageID == messageID }
	if !slices.ContainsFunc(hits[RemoteHiringPitchCategory], inMessage) ||
		!slices.ContainsFunc(hits[RemoteHiringEntryCategory], inMessage) ||
		slices.ContainsFunc(hits[RemoteHiringDetailsCategory], inMessage) {
		return false
	}
	linkedTerms := slices.ContainsFunc(hits[remoteHiringHoursCategory], func(hours proxyHiringHit) bool {
		return inMessage(hours) && slices.ContainsFunc(hits[remoteHiringPayCategory], func(pay proxyHiringHit) bool {
			return inMessage(pay) && pay.paragraph >= hours.paragraph-1 && pay.paragraph <= hours.paragraph+1
		})
	})
	if !linkedTerms {
		return false
	}
	for _, worldwide := range hits[RemoteHiringWorldwideCategory] {
		if !inMessage(worldwide) {
			continue
		}
		var firstRegion string
		for _, region := range hits[RemoteHiringRegionCategory] {
			if !inMessage(region) || region.paragraph != worldwide.paragraph ||
				region.word < worldwide.word-24 || region.word > worldwide.word+24 {
				continue
			}
			if firstRegion != "" && region.label != firstRegion {
				return true
			}
			firstRegion = region.label
		}
	}
	return false
}
