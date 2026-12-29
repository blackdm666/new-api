package operation_setting

import (
	"strings"
	"sync/atomic"
)

var DemoSiteEnabled = false
var SelfUseModeEnabled = false

var AutomaticDisableKeywords = []string{
	"Your credit balance is too low",
	"This organization has been disabled.",
	"You exceeded your current quota",
	"Permission denied",
	"The security token included in the request is invalid",
	"Operation not allowed",
	"Your account is not authorized",
}

// automaticRetryKeywords is empty by default, so only status codes decide.
var automaticRetryKeywords atomic.Pointer[[]string]

// AutomaticRetryKeywordsFromString reads one keyword per line.
func AutomaticRetryKeywordsFromString(s string) {
	keywords := []string{}
	for keyword := range strings.SplitSeq(s, "\n") {
		if keyword = strings.ToLower(strings.TrimSpace(keyword)); keyword != "" {
			keywords = append(keywords, keyword)
		}
	}
	automaticRetryKeywords.Store(&keywords)
}

func AutomaticRetryKeywordsToString() string {
	keywords := automaticRetryKeywords.Load()
	if keywords == nil {
		return ""
	}
	return strings.Join(*keywords, "\n")
}

// ShouldRetryByKeyword reports whether an upstream error message contains a
// retry keyword, ignoring case.
func ShouldRetryByKeyword(message string) bool {
	keywords := automaticRetryKeywords.Load()
	if keywords == nil || len(*keywords) == 0 {
		return false
	}
	message = strings.ToLower(message)
	for _, keyword := range *keywords {
		if strings.Contains(message, keyword) {
			return true
		}
	}
	return false
}

func AutomaticDisableKeywordsToString() string {
	return strings.Join(AutomaticDisableKeywords, "\n")
}

func AutomaticDisableKeywordsFromString(s string) {
	AutomaticDisableKeywords = []string{}
	ak := strings.SplitSeq(s, "\n")
	for k := range ak {
		k = strings.TrimSpace(k)
		k = strings.ToLower(k)
		if k != "" {
			AutomaticDisableKeywords = append(AutomaticDisableKeywords, k)
		}
	}
}
