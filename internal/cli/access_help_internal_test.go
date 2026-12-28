package cli

import (
	"regexp"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
)

var _ = Describe("The help of telltale access", func() {
	// fresh is a command line of its own, in which no flag is left from another one.
	fresh := func() *cobra.Command {
		root := &cobra.Command{Use: "telltale"}
		root.PersistentFlags().String("format", "", "")
		root.AddCommand(newAccessCommand(accessSignIn{}))
		return root
	}
	// every is each command that a person sees, by its name below telltale.
	every := func() map[string]*cobra.Command {
		seen := map[string]*cobra.Command{}
		var add func(*cobra.Command)
		add = func(cmd *cobra.Command) {
			seen[strings.TrimPrefix(cmd.CommandPath(), "telltale ")] = cmd
			for _, child := range cmd.Commands() {
				if child.IsAvailableCommand() {
					add(child)
				}
			}
		}
		add(fresh().Commands()[0])
		return seen
	}

	It("has examples for every command, and none for others", func() {
		commands := every()
		for name, cmd := range commands {
			Expect(cmd.Example).NotTo(BeEmpty(), name)
			if cmd.Runnable() {
				Expect(cmd.Example).To(ContainSubstring("telltale "+name), name)
			}
		}
		for name := range accessExamples {
			Expect(commands).To(HaveKey(name))
		}
	})

	It("has examples that the commands take", func() {
		comment := regexp.MustCompile(`(?m)^\s*#.*$`)
		script := regexp.MustCompile(`telltale (access(?:"[^"]*"|[^|>)"])*)`)
		word := regexp.MustCompile(`"[^"]*"|\S+`)
		for name, text := range accessExamples {
			text = strings.ReplaceAll(comment.ReplaceAllString(text, ""), "\\\n", " ")
			for line := range strings.SplitSeq(text, "\n") {
				call := script.FindStringSubmatch(line)
				if call == nil {
					continue
				}
				words := word.FindAllString(call[1], -1)
				for i := range words {
					words[i] = strings.Trim(words[i], `"`)
				}
				cmd, rest, err := fresh().Find(words)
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
		page := accessHelp(every()["access policies pin"])
		plain := page.String()
		for _, part := range []string{"USAGE", "telltale access policies pin <path>...", "EXAMPLES", "  # In CI: fail if", "  telltale access policies pin --check .", "--update"} {
			Expect(plain).To(ContainSubstring(part))
		}
		Expect(plain).NotTo(ContainSubstring("\x1b["))

		color := regexp.MustCompile(`\x1b\[[0-9;]*m`)
		_, examples, _ := strings.Cut(page.ANSI(), "EXAMPLES")
		Expect(color.ReplaceAllString(examples, "")).To(ContainSubstring("  telltale access policies pin --check ."))
		var styles []string
		for _, text := range []string{"# In CI", "--check", "telltale", `"$(gh auth token)"`} {
			before, _, there := strings.Cut(examples, text)
			Expect(there).To(BeTrue(), text)
			codes := color.FindAllString(before, -1)
			styles = append(styles, codes[len(codes)-1])
		}
		slices.Sort(styles)
		Expect(slices.Compact(styles)).To(HaveLen(4), "%q", styles)
	})

	It("lists the commands of a group", func() {
		Expect(accessHelp(every()["access policies"]).String()).To(And(ContainSubstring("COMMANDS"), MatchRegexp(`(?m)^  pin +Write the IDs`)))
	})
})
