// Package calls tells a person what a command calls, and with what options.
package calls

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// Announcer says what is called and with what, before it is. Whoever adds one leaves out
// what is secret, and says that it is there.
type Announcer struct {
	tell func(format string, args ...any)
	mu   sync.Mutex
	said map[string]int
}

// New says them by tell. A nil Announcer says nothing.
func New(tell func(format string, args ...any)) *Announcer {
	return &Announcer{tell: tell, said: map[string]int{}}
}

// Option is a value that a call has. Empty ones are left out.
type Option struct {
	Name  string
	Value any
}

// Made says a call that is about to be made.
func (c *Announcer) Made(call string, options ...Option) {
	if c == nil {
		return
	}
	lines := []string{"→ " + call}
	for _, one := range options {
		value, isText := one.Value.(string)
		if !isText {
			// These are names, lists and settings, which JSON always has.
			data, _ := json.Marshal(one.Value)
			value = string(data)
		}
		if value != "" && value != "null" {
			lines = append(lines, fmt.Sprintf("    %s: %s", one.Name, value))
		}
	}
	c.tell("%s", strings.Join(lines, "\n"))
}

// Asked is for what is asked until it is done. The same call is said once, and once
// more that it is repeated.
func (c *Announcer) Asked(call string, options ...Option) {
	if c == nil {
		return
	}
	c.mu.Lock()
	key := fmt.Sprint(call, options)
	c.said[key]++
	times := c.said[key]
	c.mu.Unlock()
	switch times {
	case 1:
		c.Made(call, options...)
	case 2:
		c.tell("↻ %s, again until it is done", call)
	}
}

// Note adds to the call that was said last.
func (c *Announcer) Note(text string) {
	if c != nil {
		c.tell("    %s", text)
	}
}
