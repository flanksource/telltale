package cli

import (
	"regexp"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
)

var _ = Describe("The help of every command", func() {
	// The output format is a setting of the whole program, which a new root resets.
	AfterEach(func() { NewRoot("test") })

	// every is each command that a person sees, by its name below telltale, but those
	// with a help page of their own.
	every := func() map[string]*cobra.Command {
		seen := map[string]*cobra.Command{}
		var add func(name string, cmd *cobra.Command)
		add = func(name string, cmd *cobra.Command) {
			if cmd.Annotations[HelpPage] == "" {
				seen[name] = cmd
			}
			for _, child := range cmd.Commands() {
				if child.IsAvailableCommand() {
					add(strings.TrimSpace(name+" "+child.Name()), child)
				}
			}
		}
		add("", NewRoot("test"))
		return seen
	}

	It("has examples, and none for commands that are not there", func() {
		commands := every()
		for name, cmd := range commands {
			Expect(cmd.Example).NotTo(BeEmpty(), name)
			if cmd.Runnable() {
				Expect(cmd.Example).To(ContainSubstring("telltale "+name), name)
			}
		}
		for name := range examples {
			Expect(commands).To(HaveKey(name))
		}
	})

	It("has examples that the commands take", func() {
		comment := regexp.MustCompile(`(?m)^\s*#.*$`)
		script := regexp.MustCompile(`telltale ((?:"[^"]*"|'[^']*'|[^|<>)"'])*)`)
		word := regexp.MustCompile(`"[^"]*"|'[^']*'|\S+`)
		for name, text := range examples {
			text = strings.ReplaceAll(comment.ReplaceAllString(text, ""), "\\\n", " ")
			for line := range strings.SplitSeq(text, "\n") {
				call := script.FindStringSubmatch(line)
				if call == nil {
					continue
				}
				words := word.FindAllString(call[1], -1)
				for i := range words {
					words[i] = strings.Trim(words[i], `"'`)
				}
				// A root of its own, in which no flag is left from the line before.
				cmd, rest, err := NewRoot("test").Find(words)
				Expect(err).NotTo(HaveOccurred(), "%s: %s", name, line)
				Expect(cmd.Runnable()).To(BeTrue(), "%s: %s", name, line)
				Expect(cmd.ParseFlags(rest)).To(Succeed(), "%s: %s", name, line)
				Expect(cmd.ValidateArgs(cmd.Flags().Args())).To(Succeed(), "%s: %s", name, line)
				Expect(cmd.ValidateRequiredFlags()).To(Succeed(), "%s: %s", name, line)
				Expect(cmd.ValidateFlagGroups()).To(Succeed(), "%s: %s", name, line)
			}
		}
	})

	It("shows them in color, and plain elsewhere", func() {
		page := commandHelp(every()["access policies pin"])
		plain := page.String()
		for _, part := range []string{"USAGE", "telltale access policies pin <path>...", "EXAMPLES", "  # In CI: fail if", "  telltale access policies pin --check .", "--update"} {
			Expect(plain).To(ContainSubstring(part))
		}
		Expect(plain).NotTo(ContainSubstring("\x1b["))

		color := regexp.MustCompile(`\x1b\[[0-9;]*m`)
		_, shown, _ := strings.Cut(page.ANSI(), "EXAMPLES")
		Expect(color.ReplaceAllString(shown, "")).To(ContainSubstring("  telltale access policies pin --check ."))
		var styles []string
		for _, text := range []string{"# In CI", "--check", "telltale", `"$(gh auth token)"`} {
			before, _, there := strings.Cut(shown, text)
			Expect(there).To(BeTrue(), text)
			codes := color.FindAllString(before, -1)
			styles = append(styles, codes[len(codes)-1])
		}
		slices.Sort(styles)
		Expect(slices.Compact(styles)).To(HaveLen(4), "%q", styles)
	})

	It("lists the commands of a group", func() {
		Expect(commandHelp(every()["access policies"]).String()).To(And(ContainSubstring("COMMANDS"), MatchRegexp(`(?m)^  pin +Write the IDs`)))
	})
})
