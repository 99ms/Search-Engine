package server

import (
	"math"
	"slices"
	"sync"
)

type observation struct {
	duration float64
	zero     bool
	index    string
}
type history struct {
	mu    sync.Mutex
	count uint64
	ring  [2048]observation
}
type Analytics struct {
	Enabled bool           `json:"enabled"`
	Total   uint64         `json:"total_queries"`
	Samples int            `json:"samples"`
	Average float64        `json:"average_ms"`
	Median  float64        `json:"median_ms"`
	P95     float64        `json:"p95_ms"`
	Zero    int            `json:"zero_results"`
	Indexes map[string]int `json:"indexes"`
}

func (h *history) record(o observation) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ring[h.count%uint64(len(h.ring))] = o
	h.count++
}

func (h *history) snapshot(enabled bool) Analytics {
	h.mu.Lock()
	defer h.mu.Unlock()
	a := Analytics{Enabled: enabled, Total: h.count, Indexes: map[string]int{}}
	size := min(h.count, uint64(len(h.ring)))
	samples := make([]float64, 0, size)
	for _, o := range h.ring[:size] {
		a.Average += o.duration
		a.Indexes[o.index]++
		if o.zero {
			a.Zero++
		}
		samples = append(samples, o.duration)
	}
	a.Samples = len(samples)
	if a.Samples == 0 {
		return a
	}
	a.Average /= float64(a.Samples)
	slices.Sort(samples)
	a.Median = (samples[(len(samples)-1)/2] + samples[len(samples)/2]) / 2
	a.P95 = samples[int(math.Ceil(.95*float64(len(samples))))-1]
	return a
}

func (h *history) clear() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.count = 0
	clear(h.ring[:])
}
