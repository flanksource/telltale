package processcapture

import (
	"hash/maphash"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/tracing/process"
)

const (
	// commandChanges are stored as they are seen: a process listed between its
	// fork and its exec, such as one started through sh and setsid, changes its
	// command a few times at first.
	commandChanges = 3
	// commandEvery limits those after them, of a process that rewrites its title.
	commandEvery = 30 * time.Second
)

// command follows what a process says it runs. It holds digests, so an
// unmasked command is kept no longer than the listing it is from.
type command struct {
	seen, stored uint64
	changes      int
	storedAt     time.Time
	// pending is the process as last seen, masked, while it is not stored.
	pending *Identity
}

// digest compares as much of a command as a row holds.
func (s *Store) digest(text string) uint64 {
	return maphash.String(s.seed, text[:min(len(text), maxValueBytes)])
}

// commandChanged reports that p, which is known, runs something else than when
// it was last seen.
func (s *Store) commandChanged(key string, p process.Observed) bool {
	return !standsIn(p) && s.digest(p.Command) != s.commands[key].seen
}

// standsIn reports a name that ps prints for want of a command line: of a
// process that is exiting or within its exec.
func standsIn(p process.Observed) bool {
	text := strings.TrimSpace(p.Command)
	return p.Status == "zombie" || p.Status == "exiting" || strings.HasSuffix(text, "<defunct>") ||
		strings.HasPrefix(text, "[") && strings.HasSuffix(text, "]") || strings.HasPrefix(text, "(") && strings.HasSuffix(text, ")")
}

// changeCommand is c once the process of held was seen as p, not yet masked.
func (s *Store) changeCommand(c command, held, p Identity) command {
	c.seen, c.pending = s.digest(p.Command), nil
	if c.seen == c.stored {
		return c
	}
	masked := s.mask.identity(p)
	held.Name, held.Command = masked.Name, masked.Command
	held.Tags, held.Groups, held.StackTransports = masked.Tags, masked.Groups, masked.StackTransports
	if masked.CWD != "" {
		held.CWD = masked.CWD
	}
	if masked.EnvironmentError == "" {
		held.Environment, held.EnvironmentError = masked.Environment, ""
	}
	c.pending = &held
	return c
}

func (c command) due(o Observation) bool {
	return c.pending != nil && (o.Final || c.changes < commandChanges || o.At.Sub(c.storedAt) >= commandEvery)
}

// store takes the pending change into identity, whose row is written at at.
func (c command) store(identity Identity, at time.Time) (command, Identity) {
	if c.pending == nil {
		return c, identity
	}
	changed := *c.pending
	changed.ExitedAt = identity.ExitedAt
	c.stored, c.storedAt, c.pending = c.seen, at, nil
	c.changes++
	return c, changed
}
