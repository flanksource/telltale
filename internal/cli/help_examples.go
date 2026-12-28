package cli

import (
	"regexp"
	"strings"

	"github.com/flanksource/clicky/api"
	"github.com/spf13/cobra"
)

const quotedStyle = "text-yellow-500"

// withHelp gives every command its examples, and the help that shows them in color. A
// command that has a help page of its own keeps it.
func withHelp(root *cobra.Command) {
	var each func(cmd *cobra.Command)
	each = func(cmd *cobra.Command) {
		if cmd.Annotations[HelpPage] == "" {
			cmd.Example = strings.Trim(examples[strings.TrimPrefix(strings.TrimPrefix(cmd.CommandPath(), root.Name()), " ")], "\n")
		}
		for _, child := range cmd.Commands() {
			each(child)
		}
	}
	each(root)
	root.SetHelpFunc(helpFunc(func(cmd *cobra.Command) api.Text { return commandHelp(cmd).Text }))
}

func commandHelp(cmd *cobra.Command) helpText {
	h := newHelp(cmd.Short + ".")
	if cmd.Long != "" {
		h = helpText{h.NewLine()}.prose(cmd.Long)
	}
	h = h.section("Usage")
	if cmd.Runnable() {
		h = h.shell("  " + cmd.UseLine())
	}
	if cmd.HasAvailableSubCommands() {
		h = h.shell("  " + cmd.CommandPath() + " [command]").section("Commands")
		width := 0
		for _, child := range cmd.Commands() {
			width = max(width, len(child.Name()))
		}
		for _, child := range cmd.Commands() {
			if child.IsAvailableCommand() {
				h = h.term(child.Name(), child.Short, width)
			}
		}
	}
	if cmd.Example != "" {
		h = h.section("Examples")
		for line := range strings.SplitSeq(cmd.Example, "\n") {
			h = h.shell(line)
		}
	}
	return h.flags(cmd)
}

// prose is text in which code stands between backquotes.
func (h helpText) prose(text string) helpText {
	t := h.Text
	for i, part := range strings.Split(text, "`") {
		if i%2 == 1 {
			t = t.Append("`"+part+"`", codeStyle)
		} else {
			t = t.Append(part)
		}
	}
	return helpText{t.NewLine()}
}

var commandWord = regexp.MustCompile(`"[^"]*"|'[^']*'|\s+|[^\s"']+`)

// shell is one line of a script: a comment, or a command with its flags and strings.
func (h helpText) shell(line string) helpText {
	if strings.HasPrefix(strings.TrimSpace(line), "#") {
		return helpText{h.Append(line, mutedStyle).NewLine()}
	}
	t := h.Text
	for _, word := range commandWord.FindAllString(line, -1) {
		style := codeStyle
		switch word[0] {
		case '-':
			style = flagStyle
		case '"', '\'':
			style = quotedStyle
		}
		t = t.Append(word, style)
	}
	return helpText{t.NewLine()}
}
