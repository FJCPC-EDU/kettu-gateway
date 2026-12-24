package obs

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

type captureSink struct {
	mu     sync.Mutex
	events []struct {
		name string
		data any
	}
}

func (c *captureSink) Emit(event string, data any) {
	c.mu.Lock()
	c.events = append(c.events, struct {
		name string
		data any
	}{name: event, data: data})
	c.mu.Unlock()
}

func TestRedactTextAndTruncate(t *testing.T) {
	raw := "Authorization: Bearer secret_token_12345 failed with sk-kmr-abcdef1234567890 and x-api-key: my-super-secret"
	redacted := RedactText(raw, MaxExcerptLen)
	if strings.Contains(redacted, "secret_token_12345") {
		t.Fatalf("bearer token leaked: %s", redacted)
	}
	if strings.Contains(redacted, "sk-kmr-abcdef1234567890") {
		t.Fatalf("sk-kmr key leaked: %s", redacted)
	}
	if strings.Contains(redacted, "my-super-secret") {
		t.Fatalf("x-api-key leaked: %s", redacted)
	}

	longMsg := strings.Repeat("中", 600)
	truncated := RedactText(longMsg, MaxExcerptLen)
	if utf8.RuneCountInString(truncated) != MaxExcerptLen {
		t.Fatalf("expected %d runes, got %d", MaxExcerptLen, utf8.RuneCountInString(truncated))
	}
	if !strings.HasSuffix(truncated, "...") {
		t.Fatalf("expected ellipsis suffix")
	}
}

func TestRingBufferCapacityOrderAndEvent(t *testing.T) {
	sink := &captureSink{}
	rb := NewRingBuffer(sink)

	const total = types.LogRingCapacity + 35
	for i := 1; i <= total; i++ {
		rb.Append(types.LogEntry{
			Level:   types.LogInfo,
			Kind:    types.LogRoute,
			Message: fmt.Sprintf("msg-%d Bearer tok_%d", i, i),
			Decision: &types.RouteDecision{
				Model: "group/main",
				Attempts: []types.Attempt{
					{Target: "openai/gpt-5", Error: "upstream err sk-proj-1234567890abcdef"},
				},
			},
		})
	}

	// Default limit = 50
	def := rb.Recent(0)
	if len(def) != 50 {
		t.Fatalf("expected default 50, got %d", len(def))
	}
	// Max limit = 200
	all := rb.Recent(500)
	if len(all) != types.LogRingCapacity {
		t.Fatalf("expected %d entries, got %d", types.LogRingCapacity, len(all))
	}
	// Newest first
	if !strings.HasPrefix(all[0].Message, fmt.Sprintf("msg-%d ", total)) {
		t.Fatalf("expected newest entry first, got %q", all[0].Message)
	}
	if !strings.HasPrefix(all[len(all)-1].Message, "msg-36 ") {
		t.Fatalf("expected oldest retained entry msg-36, got %q", all[len(all)-1].Message)
	}
	// Secret redaction on both message and attempt error
	if strings.Contains(all[0].Message, "tok_") {
		t.Fatalf("token leaked in log message: %s", all[0].Message)
	}
	if strings.Contains(all[0].Decision.Attempts[0].Error, "sk-proj-") {
		t.Fatalf("secret leaked in attempt error: %s", all[0].Decision.Attempts[0].Error)
	}
	// Event emitted for every append
	if len(sink.events) != total {
		t.Fatalf("expected %d emitted events, got %d", total, len(sink.events))
	}
	if sink.events[0].name != types.EventLogEntry {
		t.Fatalf("unexpected event name: %s", sink.events[0].name)
	}
}

func TestRingBufferConcurrency(t *testing.T) {
	rb := NewRingBuffer(nil)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				rb.Append(types.LogEntry{Level: types.LogInfo, Kind: types.LogSystem, Message: "ok"})
				_ = rb.Recent(20)
			}
		}(g)
	}
	wg.Wait()
	if got := len(rb.Recent(200)); got != types.LogRingCapacity {
		t.Fatalf("expected full buffer %d, got %d", types.LogRingCapacity, got)
	}
}

func TestStatsWindowsAndSorting(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	st := NewStats()
	st.now = func() time.Time { return now }

	// Sample 1: 10 minutes ago (in hour, day, all)
	st.Record(types.StatSample{
		At:         now.Add(-10 * time.Minute).UnixMilli(),
		Model:      "z-model",
		UpstreamID: "u-b",
		KeyID:      "k-2",
		LatencyMs:  200,
		Usage:      types.Usage{Input: 100, Output: 50},
	})
	// Sample 2: 30 minutes ago (in hour, day, all)
	st.Record(types.StatSample{
		At:         now.Add(-30 * time.Minute).UnixMilli(),
		Model:      "a-model",
		UpstreamID: "u-a",
		KeyID:      "k-1",
		LatencyMs:  400,
		Failed:     true,
		Usage:      types.Usage{Input: 20, Output: 10},
	})
	// Sample 3: 3 hours ago (in day, all; NOT hour)
	st.Record(types.StatSample{
		At:         now.Add(-3 * time.Hour).UnixMilli(),
		Model:      "a-model",
		UpstreamID: "u-a",
		KeyID:      "k-1",
		LatencyMs:  600,
		Usage:      types.Usage{Input: 300, Output: 100},
	})
	// Sample 4: 48 hours ago (ONLY in all)
	st.Record(types.StatSample{
		At:         now.Add(-48 * time.Hour).UnixMilli(),
		Model:      "old-model",
		UpstreamID: "u-old",
		KeyID:      "k-old",
		LatencyMs:  1000,
		Usage:      types.Usage{Input: 500, Output: 500},
	})

	hour := st.Summary(types.StatsWindowHour)
	if hour.Requests != 2 || hour.Errors != 1 || hour.AvgLatencyMs != 300 {
		t.Fatalf("unexpected hour summary: %+v", hour)
	}
	if len(hour.ByModel) != 2 || hour.ByModel[0].Model != "a-model" || hour.ByModel[1].Model != "z-model" {
		t.Fatalf("byModel not sorted: %+v", hour.ByModel)
	}
	if len(hour.ByUpstream) != 2 || hour.ByUpstream[0].UpstreamID != "u-a" || hour.ByUpstream[1].UpstreamID != "u-b" {
		t.Fatalf("byUpstream not sorted: %+v", hour.ByUpstream)
	}
	if len(hour.ByKey) != 2 || hour.ByKey[0].KeyID != "k-1" || hour.ByKey[1].KeyID != "k-2" {
		t.Fatalf("byKey not sorted: %+v", hour.ByKey)
	}

	day := st.Summary(types.StatsWindowDay)
	if day.Requests != 3 || day.Errors != 1 || day.InputTokens != 420 || day.OutputTokens != 160 {
		t.Fatalf("unexpected day summary: %+v", day)
	}

	all := st.Summary(types.StatsWindowAll)
	if all.Requests != 4 || all.InputTokens != 920 || all.OutputTokens != 660 {
		t.Fatalf("unexpected all summary: %+v", all)
	}
}
