package obs

import (
	"sort"
	"sync"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

const (
	minutesPerHour = 60
	minutesPerDay  = 1440
)

type modelAgg struct {
	requests    int
	errors      int
	totalTokens int64
}

type upstreamAgg struct {
	requests     int
	errors       int
	totalLatency int64
}

type keyAgg struct {
	requests    int
	totalTokens int64
}

type bucket struct {
	minute       int64
	hasMinute    bool
	requests     int
	errors       int
	inputTokens  int64
	outputTokens int64
	totalLatency int64
	byModel      map[string]modelAgg
	byUpstream   map[string]upstreamAgg
	byKey        map[string]keyAgg
}

func (b *bucket) reset(minute int64) {
	b.minute = minute
	b.hasMinute = true
	b.requests = 0
	b.errors = 0
	b.inputTokens = 0
	b.outputTokens = 0
	b.totalLatency = 0
	b.byModel = nil
	b.byUpstream = nil
	b.byKey = nil
}

func (b *bucket) add(s types.StatSample) {
	u := s.Usage.Normalized()
	b.requests++
	if s.Failed {
		b.errors++
	}
	b.inputTokens += int64(u.Input)
	b.outputTokens += int64(u.Output)
	b.totalLatency += s.LatencyMs

	if s.Model != "" {
		if b.byModel == nil {
			b.byModel = make(map[string]modelAgg, 4)
		}
		m := b.byModel[s.Model]
		m.requests++
		if s.Failed {
			m.errors++
		}
		m.totalTokens += int64(u.Total)
		b.byModel[s.Model] = m
	}

	if s.UpstreamID != "" {
		if b.byUpstream == nil {
			b.byUpstream = make(map[string]upstreamAgg, 4)
		}
		up := b.byUpstream[s.UpstreamID]
		up.requests++
		if s.Failed {
			up.errors++
		}
		up.totalLatency += s.LatencyMs
		b.byUpstream[s.UpstreamID] = up
	}

	if s.KeyID != "" {
		if b.byKey == nil {
			b.byKey = make(map[string]keyAgg, 4)
		}
		k := b.byKey[s.KeyID]
		k.requests++
		k.totalTokens += int64(u.Total)
		b.byKey[s.KeyID] = k
	}
}

func (b *bucket) mergeInto(dst *bucket) {
	dst.requests += b.requests
	dst.errors += b.errors
	dst.inputTokens += b.inputTokens
	dst.outputTokens += b.outputTokens
	dst.totalLatency += b.totalLatency

	if len(b.byModel) > 0 {
		if dst.byModel == nil {
			dst.byModel = make(map[string]modelAgg, len(b.byModel))
		}
		for k, v := range b.byModel {
			m := dst.byModel[k]
			m.requests += v.requests
			m.errors += v.errors
			m.totalTokens += v.totalTokens
			dst.byModel[k] = m
		}
	}

	if len(b.byUpstream) > 0 {
		if dst.byUpstream == nil {
			dst.byUpstream = make(map[string]upstreamAgg, len(b.byUpstream))
		}
		for k, v := range b.byUpstream {
			up := dst.byUpstream[k]
			up.requests += v.requests
			up.errors += v.errors
			up.totalLatency += v.totalLatency
			dst.byUpstream[k] = up
		}
	}

	if len(b.byKey) > 0 {
		if dst.byKey == nil {
			dst.byKey = make(map[string]keyAgg, len(b.byKey))
		}
		for k, v := range b.byKey {
			ka := dst.byKey[k]
			ka.requests += v.requests
			ka.totalTokens += v.totalTokens
			dst.byKey[k] = ka
		}
	}
}

func (b *bucket) toSummary(window string) types.StatsSummary {
	summary := types.StatsSummary{
		Window:       window,
		Requests:     b.requests,
		Errors:       b.errors,
		InputTokens:  b.inputTokens,
		OutputTokens: b.outputTokens,
		ByModel:      make([]types.ModelStat, 0, len(b.byModel)),
		ByUpstream:   make([]types.UpstreamStat, 0, len(b.byUpstream)),
		ByKey:        make([]types.KeyStat, 0, len(b.byKey)),
	}
	if b.requests > 0 {
		summary.AvgLatencyMs = b.totalLatency / int64(b.requests)
	}

	for model, agg := range b.byModel {
		summary.ByModel = append(summary.ByModel, types.ModelStat{
			Model:       model,
			Requests:    agg.requests,
			Errors:      agg.errors,
			TotalTokens: agg.totalTokens,
		})
	}
	sort.Slice(summary.ByModel, func(i, j int) bool {
		return summary.ByModel[i].Model < summary.ByModel[j].Model
	})

	for upstreamID, agg := range b.byUpstream {
		var avg int64
		if agg.requests > 0 {
			avg = agg.totalLatency / int64(agg.requests)
		}
		summary.ByUpstream = append(summary.ByUpstream, types.UpstreamStat{
			UpstreamID:   upstreamID,
			Requests:     agg.requests,
			Errors:       agg.errors,
			AvgLatencyMs: avg,
		})
	}
	sort.Slice(summary.ByUpstream, func(i, j int) bool {
		return summary.ByUpstream[i].UpstreamID < summary.ByUpstream[j].UpstreamID
	})

	for keyID, agg := range b.byKey {
		summary.ByKey = append(summary.ByKey, types.KeyStat{
			KeyID:       keyID,
			Requests:    agg.requests,
			TotalTokens: agg.totalTokens,
		})
	}
	sort.Slice(summary.ByKey, func(i, j int) bool {
		return summary.ByKey[i].KeyID < summary.ByKey[j].KeyID
	})

	return summary
}

// Stats aggregates request metrics in constant memory using 1440 fixed 1-minute ring
// buckets for the sliding "hour" and "day" windows plus a cumulative "all" bucket.
// It implements types.StatsRecorder and types.StatsReader.
type Stats struct {
	mu      sync.RWMutex
	buckets [minutesPerDay]bucket
	all     bucket
	now     func() time.Time
}

// NewStats creates a new constant-memory Stats aggregator.
func NewStats() *Stats {
	return &Stats{now: time.Now}
}

// Record ingests one finished request sample.
func (s *Stats) Record(sample types.StatSample) {
	s.mu.Lock()
	defer s.mu.Unlock()

	at := sample.At
	if at <= 0 {
		at = s.now().UnixMilli()
	}
	min := at / 60000
	nowMin := s.now().UnixMilli() / 60000

	// Always accumulate into the lifetime aggregate.
	s.all.add(sample)

	// Only write into the 24h ring if the sample falls within the last 24 hours.
	if min >= nowMin-minutesPerDay+1 {
		idx := int(min % minutesPerDay)
		if idx < 0 {
			idx += minutesPerDay
		}
		if !s.buckets[idx].hasMinute || s.buckets[idx].minute != min {
			s.buckets[idx].reset(min)
		}
		s.buckets[idx].add(sample)
	}
}

// Summary returns the aggregated statistics for "hour", "day", or "all".
// Empty window defaults to "day".
func (s *Stats) Summary(window string) types.StatsSummary {
	if window == "" {
		window = types.StatsWindowDay
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if window == types.StatsWindowAll {
		return s.all.toSummary(types.StatsWindowAll)
	}

	span := int64(minutesPerDay)
	if window == types.StatsWindowHour {
		span = minutesPerHour
	} else {
		window = types.StatsWindowDay
	}

	nowMin := s.now().UnixMilli() / 60000
	minAllowed := nowMin - span + 1

	var agg bucket
	for i := range s.buckets {
		b := &s.buckets[i]
		if !b.hasMinute || b.requests == 0 {
			continue
		}
		if b.minute >= minAllowed && b.minute <= nowMin {
			b.mergeInto(&agg)
		}
	}
	return agg.toSummary(window)
}
