package processcapture

import (
	"fmt"
	"maps"
	"time"
)

const (
	// peakEvery is how long a running process's stored peaks may lag.
	peakEvery = 30 * time.Second
	// peakGrowth is how much higher a peak must be to be stored before the
	// process exits.
	peakGrowth = 1.05
)

// peak is the highest a process has used, and what of it was last stored.
type peak struct {
	cpu       *float64
	rss       uint64
	storedCPU float64
	storedRSS uint64
	storedAt  time.Time
}

// raisePeaks are the peaks with o's metrics.
func (s *Store) raisePeaks(o Observation) (map[string]peak, error) {
	peaks := maps.Clone(s.peaks)
	for _, sample := range o.Metrics {
		reached := peaks[sample.Entity]
		if value := sample.Values["cpuPercent"]; value != nil {
			cpu, ok := value.(float64)
			if !ok {
				return nil, fmt.Errorf("process %s: cpuPercent is a %T, not a float64", sample.Entity, value)
			}
			if reached.cpu == nil || cpu > *reached.cpu {
				reached.cpu = &cpu
			}
		}
		if value := sample.Values["rssBytes"]; value != nil {
			rss, ok := value.(uint64)
			if !ok {
				return nil, fmt.Errorf("process %s: rssBytes is a %T, not a uint64", sample.Entity, value)
			}
			reached.rss = max(reached.rss, rss)
		}
		peaks[sample.Entity] = reached
	}
	return peaks, nil
}

func (p peak) cpuPercent() float64 {
	if p.cpu == nil {
		return 0
	}
	return *p.cpu
}

// due reports a peak to store although its process neither started nor exited.
func (p peak) due(o Observation) bool {
	if o.Final {
		return p.cpuPercent() > p.storedCPU || p.rss > p.storedRSS
	}
	grown := p.cpuPercent() > p.storedCPU*peakGrowth || float64(p.rss) > float64(p.storedRSS)*peakGrowth
	return grown && o.At.Sub(p.storedAt) >= peakEvery
}

func (p peak) store(at time.Time) peak {
	p.storedCPU, p.storedRSS, p.storedAt = p.cpuPercent(), p.rss, at
	return p
}
