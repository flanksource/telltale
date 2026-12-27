package recording

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/flanksource/clicky/process"
	"github.com/flanksource/telltale/pkg/tracing/processcapture"
	ps "github.com/shirou/gopsutil/v4/process"
)

const cgroupDir = "/sys/fs/cgroup"

func validGroup(group string, pid int) bool {
	return pid > 0 && strings.HasPrefix(group, cgroupDir+"/") && filepath.Clean(group) == group
}

type point struct {
	At      time.Time `json:"at"`
	PID     int       `json:"pid"`
	Parent  int32     `json:"parent"`
	Name    string    `json:"name"`
	Key     string    `json:"key"`
	CPU     float64   `json:"cpuSeconds"`
	RSS     uint64    `json:"rss"`
	Swap    uint64    `json:"swap"`
	Read    uint64    `json:"read"`
	Written uint64    `json:"written"`
}

var sensitive = regexp.MustCompile(`(?i)(://[^/ ]+@|token|secret|password|api[_-]?key|authorization|credential|gh[pousr]_|github_pat_|AKIA[A-Z0-9]{16}|eyJ[\w-]+\.)`)

func safe(value string) string {
	if sensitive.MatchString(value) {
		return "[masked]"
	}
	return value
}
func sample(ctx context.Context, pid int, at time.Time) (point, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return point{}, fmt.Errorf("invalid process ID %d", pid)
	}
	p, err := ps.NewProcessWithContext(ctx, int32(pid))
	if err != nil {
		return point{}, err
	}
	born, err := p.CreateTimeWithContext(ctx)
	if err != nil {
		return point{}, err
	}
	parent, err := p.PpidWithContext(ctx)
	if err != nil {
		return point{}, err
	}
	name, err := p.NameWithContext(ctx)
	if err != nil {
		return point{}, err
	}
	cpu, err := p.TimesWithContext(ctx)
	if err != nil {
		return point{}, err
	}
	mem, err := p.MemoryInfoWithContext(ctx)
	if err != nil {
		return point{}, err
	}
	io, err := p.IOCountersWithContext(ctx)
	if err != nil {
		return point{}, err
	}
	return point{At: at, PID: pid, Parent: parent, Name: safe(name), Key: fmt.Sprintf("%d:%d", pid, born), CPU: cpu.User + cpu.System, RSS: mem.RSS, Swap: mem.Swap, Read: io.ReadBytes, Written: io.WriteBytes}, nil
}
func (s *store) record(r *run, kind string, value interface{}) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	s.Lock()
	defer s.Unlock()
	return s.append(r, kind, b)
}

type observer struct {
	sampled  bool
	state    *processcapture.FacetState
	previous map[string]bool
	*store
	run *run
}

func (o *observer) diff(obs processcapture.FacetObservation) error {
	events, next := o.state.Diff(obs)
	o.state = next
	for _, event := range events {
		kind := event.Facet
		if strings.HasPrefix(kind, "connection_") {
			kind = "connections"
		}
		if err := o.record(o.run, kind, event); err != nil {
			return err
		}
	}
	return nil
}
func (o *observer) tick(ctx context.Context, h header, at time.Time) error {
	group := strings.TrimPrefix(h.Group, cgroupDir+"/")
	root, err := os.OpenRoot(cgroupDir)
	if err != nil {
		return err
	}
	b, err := root.ReadFile(filepath.Join(group, "cgroup.procs"))
	if err := errors.Join(err, root.Close()); err != nil {
		return err
	}
	var pids []int
	for _, id := range strings.Fields(string(b)) {
		pid, err := strconv.ParseInt(id, 10, 32)
		if err != nil || pid <= 0 {
			return fmt.Errorf("invalid process ID %q in cgroup.procs", id)
		}
		pids = append(pids, int(pid))
	}
	descriptors, err := process.Descriptors(ctx, pids...)
	if err != nil {
		return fmt.Errorf("descriptor capture failed")
	}
	current := map[string]bool{}
	for _, pid := range pids {
		p, err := sample(ctx, pid, at)
		if err != nil {
			if _, e := os.Stat(fmt.Sprintf("/proc/%d", pid)); os.IsNotExist(e) {
				continue
			}
			return fmt.Errorf("process metrics unavailable for %d", pid)
		}
		membership, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
		if err != nil || !strings.Contains(string(membership), ":/"+group+"\n") {
			continue
		}
		if err = o.record(o.run, "processes", p); err != nil {
			return err
		}
		o.sampled = true
		current[p.Key] = true
		for i, d := range descriptors[pid] {
			descriptors[pid][i].Name = safe(d.Name)
		}
		if err = o.diff(processcapture.FacetObservation{Process: p.Key, At: at, Tick: at.UnixMilli(), Complete: true, Descriptors: descriptors[pid]}); err != nil {
			return err
		}
	}
	for key := range o.previous {
		if !current[key] {
			if err = o.diff(processcapture.FacetObservation{Process: key, At: at, Tick: at.UnixMilli(), Exited: true}); err != nil {
				return err
			}
		}
	}
	o.previous = current
	return nil
}
func (s *store) observe(ctx context.Context, r *run, h header) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	o := observer{state: processcapture.NewFacetState(), store: s, run: r}
	for {
		err := o.tick(ctx, h, time.Now().UTC())
		if ctx.Err() == nil && err != nil {
			s.Lock()
			r.Reason = err.Error()
			s.Unlock()
			return
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			if !o.sampled {
				s.Lock()
				if r.Reason == "" {
					r.Reason = "run ended before process sampling completed"
				}
				s.Unlock()
			}
			for key := range o.previous {
				now := time.Now().UTC()
				if err := o.diff(processcapture.FacetObservation{Process: key, At: now, Tick: now.UnixMilli(), Exited: true}); err != nil {
					s.Lock()
					r.Reason = err.Error()
					s.Unlock()
					return
				}
			}
			return
		}
	}
}
