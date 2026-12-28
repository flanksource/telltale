package main

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var flagColumns = []string{"Flag", "Type", "Description"}

// commandPages writes the commands below one root.
type commandPages struct {
	strings.Builder
	home  string
	kinds []kind
}

// commandReference is every visible command of root. The trace kinds are links to their
// own pages, which have their flags.
func commandReference(root *cobra.Command, kinds []kind) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	pages := &commandPages{home: home, kinds: kinds}
	pages.WriteString("## Global flags\n\nEvery command takes these flags, and `-h`, `--help`.\n\n")
	pages.WriteString(table(flagColumns, pages.flags(root.PersistentFlags(), nil)))
	for _, command := range root.Commands() {
		if err := pages.command(command, 2); err != nil {
			return "", err
		}
	}
	return strings.TrimRight(pages.String(), "\n") + "\n", nil
}

func (p *commandPages) command(c *cobra.Command, depth int) error {
	if c.Hidden || c.Deprecated != "" {
		return nil
	}
	p.WriteString(strings.Repeat("#", min(depth, 4)) + " " + c.CommandPath() + "\n\n")
	if err := p.describe(c); err != nil {
		return err
	}
	p.WriteString(table(flagColumns, p.flags(c.LocalFlags(), c.PersistentFlags())))
	if c.CommandPath() == c.Root().Name()+" run" {
		return p.kindLinks(c)
	}
	for _, child := range c.Commands() {
		if err := p.command(child, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (p *commandPages) kindLinks(run *cobra.Command) error {
	var rows [][]string
	for _, child := range run.Commands() {
		if !slices.ContainsFunc(p.kinds, func(one kind) bool { return one.Name == child.Name() }) {
			return fmt.Errorf("%s is not a trace kind, so it has no page", child.CommandPath())
		}
		rows = append(rows, []string{fmt.Sprintf("[%s](/traces/%s)", code(child.CommandPath()), child.Name()), prose(child.Short)})
	}
	p.WriteString("Each trace kind is a command of its own. Its page has its flags.\n\n" + table([]string{"Command", "Description"}, rows))
	return nil
}

func (p *commandPages) describe(c *cobra.Command) error {
	sections, err := helpSections(c)
	if err != nil {
		return err
	}
	// The help of a command with examples of its own has nothing that is not also here.
	if c.Example != "" {
		sections = nil
	}
	usage, example := "", ""
	if c.Runnable() {
		usage = c.UseLine()
	}
	if c.Example != "" {
		example = dedent(c.Example)
	}
	if c.Long == "" {
		p.WriteString(sentence(c.Short) + "\n\n")
	} else {
		p.WriteString(paragraphs(c.Long))
	}
	var about strings.Builder
	for _, one := range sections {
		switch one.title {
		case "USAGE":
			usage = one.commands()
		case "EXAMPLES":
			example = one.commands()
		case "SEE ALSO":
		default:
			about.WriteString(one.markdown())
		}
	}
	if usage != "" {
		p.WriteString(fence("text", usage))
	}
	var aliases []string
	for _, alias := range c.Aliases {
		aliases = append(aliases, c.Parent().CommandPath()+" "+alias)
	}
	if len(aliases) > 0 {
		p.WriteString("Also " + codes(aliases) + ".\n\n")
	}
	p.WriteString(about.String())
	if example != "" {
		p.WriteString("**Examples:**\n\n" + fence("sh", example))
	}
	return nil
}

// flags are those of set. The commands below also take those in persistent.
func (p *commandPages) flags(set, persistent *pflag.FlagSet) [][]string {
	var rows [][]string
	set.VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" || f.Name == "version" {
			return
		}
		names := []string{"--" + f.Name}
		if f.Shorthand != "" {
			names = []string{"-" + f.Shorthand, "--" + f.Name}
		}
		_, usage := pflag.UnquoteUsage(f)
		rows = append(rows, []string{codes(names), flagType(f), p.flagText(f, usage, persistent != nil && persistent.Lookup(f.Name) != nil)})
	})
	return rows
}

func (p *commandPages) flagText(f *pflag.Flag, usage string, persistent bool) string {
	text := prose(p.portable(usage))
	if required(f) {
		text = "**Required.** " + text
	}
	var more []string
	if persistent {
		more = append(more, "The commands below take it too.")
	}
	switch f.DefValue {
	case "", "false", "0", "0s", "[]":
	default:
		if !strings.Contains(usage, "(default") {
			more = append(more, "Default "+code(p.portable(f.DefValue))+".")
		}
	}
	if len(more) == 0 {
		return text
	}
	return strings.TrimSuffix(text, ".") + ". " + strings.Join(more, " ")
}

// portable is text without the home folder of whoever runs this.
func (p *commandPages) portable(text string) string {
	return strings.ReplaceAll(text, p.home, "~")
}

func flagType(f *pflag.Flag) string {
	switch kind := f.Value.Type(); kind {
	case "stringSlice", "stringArray", "strings":
		return "list"
	case "stringToString":
		return "key=value"
	default:
		return prose(kind)
	}
}

// helpSection is one of a help page that the program writes itself, instead of cobra
// from the command's texts.
type helpSection struct {
	title string
	lines []string
}

var (
	heading = regexp.MustCompile(`^[A-Z][A-Z :']+$`)
	term    = regexp.MustCompile(`^  (\S+(?: \S+)?) {2,}(\S.*)$`)
)

// helpSections are those of c's own help page without its flags, or none if cobra
// writes the page.
func helpSections(c *cobra.Command) ([]helpSection, error) {
	var page bytes.Buffer
	c.SetOut(&page)
	defer c.SetOut(nil)
	c.HelpFunc()(c, nil)
	if page.Len() == 0 {
		return nil, fmt.Errorf("%s has no help", c.CommandPath())
	}
	var sections []helpSection
	for _, line := range strings.Split(page.String(), "\n") {
		if heading.MatchString(line) {
			sections = append(sections, helpSection{title: line})
		} else if len(sections) > 0 && strings.TrimSpace(line) != "" {
			last := &sections[len(sections)-1]
			last.lines = append(last.lines, line)
		}
	}
	return slices.DeleteFunc(sections, func(one helpSection) bool {
		return len(one.lines) == 0 || !slices.ContainsFunc(one.lines, func(line string) bool { return !strings.HasPrefix(line, "  -") })
	}), nil
}

// commands are lines of a shell, each below what it does.
func (h helpSection) commands() string {
	var out []string
	for i, line := range h.lines {
		if strings.HasPrefix(line, "   ") {
			continue
		}
		if i+1 < len(h.lines) && strings.HasPrefix(h.lines[i+1], "   ") {
			out = append(out, "# "+strings.TrimSpace(h.lines[i+1]))
		}
		out = append(out, strings.TrimSpace(line))
	}
	return strings.Join(out, "\n")
}

// markdown is the section's paragraphs and terms. Lines that are indented further have
// the parameters of a trace kind, which its page has too.
func (h helpSection) markdown() string {
	out := "**" + h.title[:1] + strings.ToLower(h.title[1:]) + ":**\n\n"
	listing := false
	for _, line := range h.lines {
		if strings.HasPrefix(line, "   ") {
			continue
		}
		found := term.FindStringSubmatch(line)
		if listing && found == nil {
			out += "\n"
		}
		if listing = found != nil; listing {
			out += "- " + code(found[1]) + ": " + prose(found[2]) + "\n"
		} else {
			out += prose(line) + "\n\n"
		}
	}
	if listing {
		out += "\n"
	}
	return out
}
