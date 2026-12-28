package githubpin

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	subject = regexp.MustCompile(`^repo:([^:/]+/[^:]+):`)
	named   = regexp.MustCompile(`"?\brepository(_owner)?\b"?|\brepo:`)
)

// yaml pins the claims of issuers and principals in the documents from start to end,
// and the Cedar in them. JSON is YAML too.
func (p *pinner) yaml(start, end int) {
	section := p.text[start:end]
	if !named.Match(section) {
		return
	}
	decoder := yaml.NewDecoder(bytes.NewReader(section))
	for {
		var document yaml.Node
		if err := decoder.Decode(&document); errors.Is(err, io.EOF) {
			return
		} else if err != nil {
			p.fail(start, "%w", err)
			return
		}
		(&yamlPinner{pinner: p, start: start, section: section}).walk(&document, "")
	}
}

type yamlPinner struct {
	*pinner
	start   int
	section []byte
}

func (p *yamlPinner) walk(node *yaml.Node, key string) {
	switch node.Kind {
	case yaml.MappingNode:
		if key == "require" || key == "claims" {
			p.claims(node)
		}
		for i := 0; i < len(node.Content); i += 2 {
			name, value := node.Content[i], node.Content[i+1]
			if name.Value == "policy" && value.Kind == yaml.ScalarNode {
				p.policy(value)
			}
			p.walk(value, name.Value)
		}
	case yaml.SequenceNode, yaml.DocumentNode:
		for _, item := range node.Content {
			if key == "principals" && item.Kind == yaml.MappingNode {
				p.principal(item)
			}
			p.walk(item, "")
		}
	}
}

func field(node *yaml.Node, name string) (key, value *yaml.Node) {
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value == name {
			return node.Content[i], node.Content[i+1]
		}
	}
	return nil, nil
}

// claims pins the names that a mapping of claims has.
func (p *yamlPinner) claims(node *yaml.Node) {
	owned := false
	if key, value := field(node, "repository_owner"); value != nil {
		owned = true
		if strings.ContainsAny(value.Value, `*?[\`) {
			p.fail(p.offset(value), "%q can be anybody: write the whole name of the owner", value.Value)
			return
		}
		p.set(node, key, value, value.Value, "repository_owner_id")
	}
	if key, value := field(node, "repository"); value != nil {
		name, claim, ok := target(value.Value)
		if !ok {
			p.fail(p.offset(value), "%q can be anybody's: write it with the whole name of its owner", value.Value)
			return
		}
		if claim != "repository_owner_id" || !owned {
			p.set(node, key, value, name, claim)
		}
	}
}

// principal pins the repository that a subject begins with, unless its claims do.
func (p *yamlPinner) principal(node *yaml.Node) {
	key, value := field(node, "subject")
	if value == nil {
		return
	}
	found := subject.FindStringSubmatch(value.Value)
	if found == nil {
		return
	}
	name, claim, ok := target(found[1])
	if !ok {
		p.fail(p.offset(value), "%q can be anybody's: write it with the whole name of its owner", value.Value)
		return
	}
	_, claims := field(node, "claims")
	if claims == nil {
		if id, change := p.want(p.offset(value), name, ""); change {
			p.insert(node, key, value, "claims", "{"+quote(key, claim)+": \""+id+"\"}")
		}
		return
	}
	if claims.Kind != yaml.MappingNode || len(claims.Content) == 0 {
		p.fail(p.offset(value), "add the claim %s by hand", claim)
		return
	}
	if _, there := field(claims, "repository"); there != nil {
		return
	}
	if _, there := field(claims, "repository_owner"); there != nil && claim == "repository_owner_id" {
		return
	}
	last := len(claims.Content) - 2
	p.set(claims, claims.Content[last], claims.Content[last+1], name, claim)
}

// set gives a mapping the ID of a name as a claim, after the entry key: value.
func (p *yamlPinner) set(node, key, value *yaml.Node, name, claim string) {
	_, there := field(node, claim)
	old := ""
	if there != nil {
		old = there.Value
	}
	id, change := p.want(p.offset(value), name, old)
	if !change {
		return
	}
	if there == nil {
		p.insert(node, key, value, claim, `"`+id+`"`)
		return
	}
	if from, to, ok := p.span(there); ok {
		p.edits = append(p.edits, edit{from, to, `"` + id + `"`})
	}
}

// insert adds an entry after another one, in the way that the mapping is written.
func (p *yamlPinner) insert(node, key, after *yaml.Node, name, value string) {
	_, end, ok := p.span(after)
	if !ok {
		return
	}
	entry := quote(key, name) + ": " + value
	if node.Style&yaml.FlowStyle != 0 {
		p.edits = append(p.edits, edit{end, end, ", " + entry})
		return
	}
	if rest := bytes.IndexByte(p.text[end:], '\n'); rest >= 0 {
		end += rest
	} else {
		end = len(p.text)
	}
	p.edits = append(p.edits, edit{end, end, "\n" + strings.Repeat(" ", key.Column-1) + entry})
}

func quote(like *yaml.Node, name string) string {
	if like.Style&yaml.DoubleQuotedStyle != 0 {
		return `"` + name + `"`
	}
	return name
}

// offset is where a node begins in the file.
func (p *yamlPinner) offset(node *yaml.Node) int {
	at := 0
	for range node.Line - 1 {
		at += bytes.IndexByte(p.section[at:], '\n') + 1
	}
	left := node.Column - 1
	for i := range string(p.section[at:]) {
		if left == 0 {
			return p.start + at + i
		}
		left--
	}
	return p.start + at
}

// span is where a scalar on one line is, with its quotes. If it is written in another
// way, nothing is changed, and Pin sees that the ID is still not there.
func (p *yamlPinner) span(node *yaml.Node) (start, end int, ok bool) {
	start = p.offset(node)
	for _, written := range []string{`"` + node.Value + `"`, "'" + node.Value + "'", node.Value} {
		if node.Kind == yaml.ScalarNode && bytes.HasPrefix(p.text[start:], []byte(written)) {
			return start, start + len(written), true
		}
	}
	return 0, 0, false
}

// policy pins the Cedar of a block, which is the lines below its key that are further in.
func (p *yamlPinner) policy(node *yaml.Node) {
	if !cedarName.MatchString(node.Value) {
		return
	}
	at := p.offset(node)
	if node.Style&yaml.LiteralStyle == 0 {
		p.fail(at, "write the policy as a block, after policy: |")
		return
	}
	start := at + bytes.IndexByte(p.text[at:], '\n') + 1
	first := bytes.TrimLeft(p.text[start:], "\n")
	indent := len(first) - len(bytes.TrimLeft(first, " "))
	end := start
	for end < p.start+len(p.section) {
		next := bytes.IndexByte(p.text[end:], '\n') + 1
		if next == 0 {
			next = len(p.text) - end
		}
		line := p.text[end : end+next]
		if len(bytes.TrimSpace(line)) > 0 && len(line)-len(bytes.TrimLeft(line, " ")) < indent {
			break
		}
		end += next
	}
	p.cedar(start, end)
}
