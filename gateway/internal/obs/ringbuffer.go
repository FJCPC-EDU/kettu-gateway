package obs

import (
	"strconv"
	"sync"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

const defaultRecentLimit = 50

// RingBuffer is a fixed-capacity, concurrency-safe in-memory log buffer implementing
// types.LogBuffer. It redacts secrets, truncates excerpts to <= 500 runes, and emits
// types.EventLogEntry to an optional EventSink on each append.
type RingBuffer struct {
	mu      sync.RWMutex
	entries [types.LogRingCapacity]types.LogEntry
	head    int // next write position
	count   int // number of valid entries (<= LogRingCapacity)
	seq     uint64
	sink    types.EventSink
	now     func() time.Time
}

// NewRingBuffer creates a RingBuffer with an optional EventSink.
func NewRingBuffer(sink types.EventSink) *RingBuffer {
	return &RingBuffer{
		sink: sink,
		now:  time.Now,
	}
}

// SetEventSink replaces the EventSink used for EventLogEntry notifications.
func (r *RingBuffer) SetEventSink(sink types.EventSink) {
	r.mu.Lock()
	r.sink = sink
	r.mu.Unlock()
}

// Append sanitizes entry, stores it in the ring buffer, and emits EventLogEntry.
func (r *RingBuffer) Append(entry types.LogEntry) {
	r.mu.Lock()
	r.seq++
	if entry.ID == "" {
		entry.ID = "l-" + strconv.FormatUint(r.seq, 10)
	}
	if entry.TS == 0 {
		entry.TS = r.now().UnixMilli()
	}
	entry = sanitizeLogEntry(entry)

	r.entries[r.head] = entry
	r.head = (r.head + 1) % types.LogRingCapacity
	if r.count < types.LogRingCapacity {
		r.count++
	}
	sink := r.sink
	r.mu.Unlock()

	if sink != nil {
		sink.Emit(types.EventLogEntry, entry)
	}
}

// Recent returns up to limit entries, newest first.
// When limit <= 0, it defaults to 50; values above types.MaxLogLimit are clamped.
func (r *RingBuffer) Recent(limit int) []types.LogEntry {
	if limit <= 0 {
		limit = defaultRecentLimit
	}
	if limit > types.MaxLogLimit {
		limit = types.MaxLogLimit
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	n := r.count
	if limit < n {
		n = limit
	}
	out := make([]types.LogEntry, n)
	for i := 0; i < n; i++ {
		idx := (r.head - 1 - i + types.LogRingCapacity) % types.LogRingCapacity
		out[i] = cloneLogEntry(r.entries[idx])
	}
	return out
}

func sanitizeLogEntry(e types.LogEntry) types.LogEntry {
	e.Message = RedactText(e.Message, MaxExcerptLen)
	if e.Tokens != nil {
		u := e.Tokens.Normalized()
		e.Tokens = &u
	}
	if e.Decision != nil {
		d := *e.Decision
		if len(e.Decision.Candidates) > 0 {
			d.Candidates = append([]types.Candidate(nil), e.Decision.Candidates...)
		}
		if len(e.Decision.Rules) > 0 {
			d.Rules = append([]string(nil), e.Decision.Rules...)
		}
		if len(e.Decision.Attempts) > 0 {
			d.Attempts = make([]types.Attempt, len(e.Decision.Attempts))
			for i, a := range e.Decision.Attempts {
				a.Error = RedactText(a.Error, MaxExcerptLen)
				d.Attempts[i] = a
			}
		}
		d.Reason = RedactText(d.Reason, MaxExcerptLen)
		e.Decision = &d
	}
	return e
}

func cloneLogEntry(e types.LogEntry) types.LogEntry {
	if e.Tokens != nil {
		u := *e.Tokens
		e.Tokens = &u
	}
	if e.Decision != nil {
		d := *e.Decision
		if len(e.Decision.Candidates) > 0 {
			d.Candidates = append([]types.Candidate(nil), e.Decision.Candidates...)
		}
		if len(e.Decision.Rules) > 0 {
			d.Rules = append([]string(nil), e.Decision.Rules...)
		}
		if len(e.Decision.Attempts) > 0 {
			d.Attempts = append([]types.Attempt(nil), e.Decision.Attempts...)
		}
		e.Decision = &d
	}
	return e
}
