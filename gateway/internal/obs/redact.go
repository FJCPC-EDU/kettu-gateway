package obs

import (
	"regexp"
	"unicode/utf8"
)

// MaxExcerptLen is the maximum length (in runes) of log messages and error excerpts.
const MaxExcerptLen = 500

var secretPatterns = []*regexp.Regexp{
	// Authorization: Bearer <token>
	regexp.MustCompile(`(?i)(Bearer[[:space:]]+)[^[:space:]"',;}{]+`),
	// API key headers / key=value pairs
	regexp.MustCompile(`(?i)((?:x-api-key|x-goog-api-key|api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|copilot[_-]?token)[[:space:]]*[:=][[:space:]]*["']?)[^[:space:]"',;}{]+`),
	// JWTs (header.payload.signature)
	regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}[.][A-Za-z0-9_-]{8,}[.][A-Za-z0-9_-]{8,}`),
	// Gateway keys and OpenAI / Anthropic style sk-... keys
	regexp.MustCompile(`sk-(?:kgw-|kmr-|ant-|proj-)?[A-Za-z0-9_-]{8,}`),
	// GitHub tokens
	regexp.MustCompile(`(?:gh[pousr]_[A-Za-z0-9]{12,}|github_pat_[A-Za-z0-9_]{12,})`),
	// Google API keys
	regexp.MustCompile(`AIza[0-9A-Za-z_-]{20,}`),
}

// RedactText masks credential-like tokens in s and truncates it to at most maxLen runes.
// If maxLen <= 0, no truncation is applied.
func RedactText(s string, maxLen int) string {
	if s == "" {
		return ""
	}
	out := s
	for i, re := range secretPatterns {
		if i < 2 {
			out = re.ReplaceAllString(out, "${1}***")
		} else {
			out = re.ReplaceAllString(out, "***")
		}
	}
	if maxLen > 0 {
		out = truncateRunes(out, maxLen)
	}
	return out
}

func truncateRunes(s string, maxLen int) string {
	if utf8.RuneCountInString(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		runes := []rune(s)
		return string(runes[:maxLen])
	}
	runes := []rune(s)
	return string(runes[:maxLen-3]) + "..."
}
