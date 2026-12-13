package contracts

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Metrics provides a lightweight thread-safe Prometheus text-format metrics registry without external dependencies.
type Metrics struct {
	mu       sync.RWMutex
	counters map[string]*atomic.Int64
	gauges   map[string]*atomic.Int64
}

func NewMetrics() *Metrics {
	return &Metrics{
		counters: make(map[string]*atomic.Int64),
		gauges:   make(map[string]*atomic.Int64),
	}
}

func (m *Metrics) IncCounter(name string, delta int64) {
	if m == nil {
		return
	}
	m.mu.RLock()
	c, ok := m.counters[name]
	m.mu.RUnlock()
	if ok {
		c.Add(delta)
		return
	}

	m.mu.Lock()
	c, ok = m.counters[name]
	if !ok {
		c = &atomic.Int64{}
		m.counters[name] = c
	}
	m.mu.Unlock()
	c.Add(delta)
}

func (m *Metrics) SetGauge(name string, val int64) {
	if m == nil {
		return
	}
	m.mu.RLock()
	g, ok := m.gauges[name]
	m.mu.RUnlock()
	if ok {
		g.Store(val)
		return
	}

	m.mu.Lock()
	g, ok = m.gauges[name]
	if !ok {
		g = &atomic.Int64{}
		m.gauges[name] = g
	}
	m.mu.Unlock()
	g.Store(val)
}

func (m *Metrics) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		if m == nil {
			return
		}

		var sb strings.Builder
		m.mu.RLock()
		counterNames := make([]string, 0, len(m.counters))
		for k := range m.counters {
			counterNames = append(counterNames, k)
		}
		gaugeNames := make([]string, 0, len(m.gauges))
		for k := range m.gauges {
			gaugeNames = append(gaugeNames, k)
		}
		sort.Strings(counterNames)
		sort.Strings(gaugeNames)

		for _, name := range counterNames {
			val := m.counters[name].Load()
			base := metricBaseName(name)
			fmt.Fprintf(&sb, "# TYPE %s counter\n%s %d\n", base, name, val)
		}
		for _, name := range gaugeNames {
			val := m.gauges[name].Load()
			base := metricBaseName(name)
			fmt.Fprintf(&sb, "# TYPE %s gauge\n%s %d\n", base, name, val)
		}
		m.mu.RUnlock()

		_, _ = w.Write([]byte(sb.String()))
	}
}

func metricBaseName(name string) string {
	if idx := strings.IndexByte(name, '{'); idx != -1 {
		return name[:idx]
	}
	return name
}
