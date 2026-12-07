package service

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// taskMediaJSONKeyPattern is taskMediaKeyPattern as it appears inside a JSON
// string, where every slash may be written as `\/`.
const taskMediaJSONKeyPattern = `(task-videos\\?/[0-9]{4}\\?/[0-9]{2}\\?/[a-f0-9]{64}\.(?:mp4|webm|mov)|reference-media\\?/[a-f0-9-]{36}\.(?:mp4|webm|mov|mp3|wav|ogg|m4a|flac|png|jpg|webp|gif))`

// TASK_MEDIA_PUBLIC_ALIAS_BASE_URLS lists earlier public media base URLs
// (comma separated, same form as TASK_MEDIA_PUBLIC_BASE_URL) that still serve
// the same objects. Clients keep sending links on those domains, for example
// canvases that stored them before the media domain moved, while some
// upstreams can no longer reach them. Submit bodies carry the current domain.
func taskMediaPublicAliasBases() []string {
	var bases []string
	for item := range strings.SplitSeq(common.GetEnvOrDefaultString("TASK_MEDIA_PUBLIC_ALIAS_BASE_URLS", ""), ",") {
		base := strings.TrimRight(strings.TrimSpace(item), "/")
		parsed, err := url.Parse(base)
		if base == "" || err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || strings.ContainsAny(base, "\r\n\\\"") {
			continue
		}
		bases = append(bases, base)
	}
	return bases
}

// CanonicalTaskMediaURLsInJSON replaces every JSON string that is exactly
// <alias base>/<media key> with <current base>/<media key>, leaving the rest
// of the body byte for byte. Strings with a query or any other text around the
// link are not touched. It returns the original body and 0 when nothing
// matched.
func CanonicalTaskMediaURLsInJSON(raw []byte) ([]byte, int) {
	if !TaskMediaPublicEnabled() || len(raw) == 0 {
		return raw, 0
	}
	base, err := taskMediaPublicBase()
	if err != nil {
		return raw, 0
	}
	count := 0
	out := raw
	for _, alias := range taskMediaPublicAliasBases() {
		if alias == base || !strings.Contains(strings.ReplaceAll(string(out), `\/`, "/"), alias+"/") {
			continue
		}
		prefix := strings.ReplaceAll(regexp.QuoteMeta(alias+"/"), "/", `\\?/`)
		pattern := regexp.MustCompile(`"` + prefix + taskMediaJSONKeyPattern + `"`)
		out = pattern.ReplaceAllFunc(out, func(match []byte) []byte {
			count++
			key := strings.ReplaceAll(string(pattern.FindSubmatch(match)[1]), `\/`, "/")
			return []byte(`"` + base + "/" + key + `"`)
		})
	}
	return out, count
}
