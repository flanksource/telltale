package processcapture

import (
	"maps"
	"slices"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/telltale/pkg/tracing"
	sdk "github.com/flanksource/telltale/sdk"
)

// maskCache masks texts, remembering those of the latest observation: a
// process keeps most of what it has open from one tick to the next.
type maskCache struct {
	mask       func(string) string
	last, used map[string]string
}

func newMaskCache(mask func(string) string) *maskCache {
	return &maskCache{mask: mask, last: map[string]string{}, used: map[string]string{}}
}

func (c *maskCache) text(value string) string {
	if c.mask == nil || value == "" {
		return value
	}
	if masked, ok := c.used[value]; ok {
		return masked
	}
	masked, ok := c.last[value]
	if !ok {
		masked = c.mask(value)
	}
	c.used[value] = masked
	return masked
}

func (c *maskCache) command(value string) string {
	if c.mask == nil {
		return sdk.Mask(value)
	}
	return c.text(value)
}

// turn forgets the texts that the observation just stored did not hold.
func (c *maskCache) turn() { c.last, c.used = c.used, make(map[string]string, len(c.used)) }

func (c *maskCache) descriptors(held []clickyprocess.Descriptor) []clickyprocess.Descriptor {
	if c.mask == nil {
		return held
	}
	masked := slices.Clone(held)
	for i := range masked {
		masked[i].Name = c.text(masked[i].Name)
	}
	return masked
}

// identity is a copy of p that shares nothing with it, with its texts masked.
func (c *maskCache) identity(p Identity) Identity {
	p.Name, p.Command, p.CWD = c.text(p.Name), c.command(p.Command), c.text(p.CWD)
	p.Environment = maps.Clone(tracing.MaskEnvironment(p.Environment))
	p.StackTransports = slices.Clone(p.StackTransports)
	p.Tags = maps.Clone(p.Tags)
	for name, value := range p.Tags {
		if name == "groupCommand" {
			p.Tags[name] = c.command(value)
		} else {
			p.Tags[name] = c.text(value)
		}
	}
	p.Groups = slices.Clone(p.Groups)
	for i := range p.Groups {
		p.Groups[i] = c.group(p.Groups[i])
	}
	if p.ExitedAt != nil {
		exited := *p.ExitedAt
		p.ExitedAt = &exited
	}
	return p
}

func (c *maskCache) group(g GroupInfo) GroupInfo {
	g.Command = c.command(g.Command)
	g.Key, g.ParentKey, g.Name, g.Target = c.text(g.Key), c.text(g.ParentKey), c.text(g.Name), c.text(g.Target)
	g.Context.CWD, g.Context.Repo, g.Context.GitCommonDir = c.text(g.Context.CWD), c.text(g.Context.Repo), c.text(g.Context.GitCommonDir)
	g.Origin.Owner, g.Origin.Source, g.Origin.Service = c.text(g.Origin.Owner), c.text(g.Origin.Source), c.text(g.Origin.Service)
	return g
}
