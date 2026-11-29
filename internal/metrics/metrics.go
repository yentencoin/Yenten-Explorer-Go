// Package metrics provides lightweight, dependency-free counters and gauges in
// Prometheus text exposition format.
package metrics

import (
	"fmt"
	"io"
	"sort"
	"sync"
	"sync/atomic"
)

// Metrics holds registered counters and gauges.
type Metrics struct {
	mu       sync.RWMutex
	counters map[string]*atomic.Int64
	gauges   map[string]func() int64
	help     map[string]string
}

// New creates an empty metrics registry.
func New() *Metrics {
	return &Metrics{
		counters: make(map[string]*atomic.Int64),
		gauges:   make(map[string]func() int64),
		help:     make(map[string]string),
	}
}

// Counter registers (or returns) a counter.
func (m *Metrics) Counter(name, help string) *atomic.Int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.counters[name]; ok {
		return c
	}
	c := &atomic.Int64{}
	m.counters[name] = c
	m.help[name] = help
	return c
}

// Gauge registers a gauge backed by a function.
func (m *Metrics) Gauge(name, help string, fn func() int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gauges[name] = fn
	m.help[name] = help
}

// WriteTo writes the metrics in Prometheus text format.
func (m *Metrics) WriteTo(w io.Writer) (int64, error) {
	m.mu.RLock()
	var names []string
	for n := range m.counters {
		names = append(names, n)
	}
	for n := range m.gauges {
		names = append(names, n)
	}
	m.mu.RUnlock()
	sort.Strings(names)
	var written int64
	for _, n := range names {
		m.mu.RLock()
		help := m.help[n]
		c, isCounter := m.counters[n]
		g, isGauge := m.gauges[n]
		m.mu.RUnlock()
		var val int64
		typ := "counter"
		if isCounter {
			val = c.Load()
		} else if isGauge {
			val = g()
			typ = "gauge"
		}
		line := ""
		if help != "" {
			line += fmt.Sprintf("# HELP %s %s\n# TYPE %s %s\n", n, help, n, typ)
		}
		line += fmt.Sprintf("%s %d\n", n, val)
		cnt, err := io.WriteString(w, line)
		written += int64(cnt)
		if err != nil {
			return written, err
		}
	}
	return written, nil
}
