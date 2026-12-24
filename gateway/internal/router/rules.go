package router

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

type regexCache struct {
	mu sync.RWMutex
	m  map[string]*regexp.Regexp
}

var compiledRegexes = &regexCache{m: make(map[string]*regexp.Regexp)}

func getCompiledRegex(pattern string) (*regexp.Regexp, bool) {
	compiledRegexes.mu.RLock()
	re, ok := compiledRegexes.m[pattern]
	compiledRegexes.mu.RUnlock()
	if ok {
		return re, true
	}

	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, false
	}
	compiledRegexes.mu.Lock()
	if len(compiledRegexes.m) > 1024 {
		compiledRegexes.m = make(map[string]*regexp.Regexp)
	}
	compiledRegexes.m[pattern] = compiled
	compiledRegexes.mu.Unlock()
	return compiled, true
}

// matchRule evaluates whether all specified conditions in rule.Match hold for features at now.
func matchRule(m types.RuleMatch, features types.Features, now time.Time) bool {
	hasAny := false

	if m.MinTokens > 0 {
		hasAny = true
		if features.EstimatedTokens < m.MinTokens {
			return false
		}
	}
	if m.HasImages != nil {
		hasAny = true
		if features.HasImages != *m.HasImages {
			return false
		}
	}
	if m.Reasoning != nil {
		hasAny = true
		if features.Reasoning != *m.Reasoning {
			return false
		}
	}

	evalTime := now
	if m.TimeRange != nil && m.TimeRange.TZ != "" {
		if loc, err := time.LoadLocation(m.TimeRange.TZ); err == nil {
			evalTime = now.In(loc)
		}
	} else {
		evalTime = now.Local()
	}

	if m.TimeRange != nil {
		hasAny = true
		if !matchTimeRange(*m.TimeRange, evalTime) {
			return false
		}
	}
	if len(m.DaysOfWeek) > 0 {
		hasAny = true
		day := int(evalTime.Weekday()) // 0 = Sunday .. 6 = Saturday
		matchedDay := false
		for _, d := range m.DaysOfWeek {
			if d == day {
				matchedDay = true
				break
			}
		}
		if !matchedDay {
			return false
		}
	}
	if m.ModelPattern != "" {
		hasAny = true
		if !wildcardMatch(m.ModelPattern, features.Model) {
			return false
		}
	}
	if m.SystemRegex != "" {
		hasAny = true
		re, ok := getCompiledRegex(m.SystemRegex)
		if !ok || !re.MatchString(features.SystemText) {
			return false
		}
	}

	return hasAny
}

// matchTimeRange checks whether t falls within [Start, End).
// When Start > End (e.g. "22:00" to "06:00"), the range spans midnight: [Start, 24:00) U [00:00, End).
// When Start == End, it covers the full 24h day.
func matchTimeRange(tr types.TimeRange, t time.Time) bool {
	startMin, ok1 := parseHHMM(tr.Start)
	endMin, ok2 := parseHHMM(tr.End)
	if !ok1 || !ok2 {
		return false
	}
	curMin := t.Hour()*60 + t.Minute()
	if startMin < endMin {
		return curMin >= startMin && curMin < endMin
	}
	if startMin > endMin {
		return curMin >= startMin || curMin < endMin
	}
	return true
}

func parseHHMM(s string) (int, bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, false
	}
	hh, err1 := strconv.Atoi(s[:2])
	mm, err2 := strconv.Atoi(s[3:])
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, false
	}
	return hh*60 + mm, true
}

// wildcardMatch matches s against pattern where '*' matches zero or more characters (including '/')
// and '?' matches any single byte/rune. Case-insensitive matching is not assumed unless exact;
// here we do exact rune matching with '*' and '?'.
func wildcardMatch(pattern, s string) bool {
	p := []rune(pattern)
	t := []rune(s)
	pi, ti := 0, 0
	starIdx, matchIdx := -1, 0

	for ti < len(t) {
		if pi < len(p) && (p[pi] == '?' || p[pi] == t[ti]) {
			pi++
			ti++
		} else if pi < len(p) && p[pi] == '*' {
			starIdx = pi
			matchIdx = ti
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			ti = matchIdx
		} else {
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

func normalizeModelBase(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndexByte(m, '/'); idx >= 0 && idx+1 < len(m) {
		return m[idx+1:]
	}
	return m
}
