package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/internal/githubpin"
)

var _ = Describe("access policies pin", func() {
	const named, pinned = "claims:\n  repository: acme/app\n", "claims:\n  repository: acme/app\n  repository_id: \"10\"\n"
	var directory string
	var said bytes.Buffer
	var asked []string

	write := func(name, text string) {
		Expect(os.MkdirAll(filepath.Dir(filepath.Join(directory, name)), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(directory, name), []byte(text), 0o600)).To(Succeed())
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(directory, name))
		Expect(err).NotTo(HaveOccurred())
		return string(data)
	}
	run := func(args ...string) error {
		cmd := newPinCommand(func(context.Context) githubpin.Lookup {
			return func(_ context.Context, name string) (string, error) {
				asked = append(asked, name)
				if name != "acme/app" {
					return "", fmt.Errorf("no %s", name)
				}
				return "10", nil
			}
		})
		cmd.SetContext(context.Background())
		cmd.SetErr(&said)
		cmd.SetOut(&said)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(append(args, directory))
		return cmd.Execute()
	}
	BeforeEach(func() { directory, asked = GinkgoT().TempDir(), nil; said.Reset() })

	It("pins the files of a directory, and asks for each name once", func() {
		write("a.yaml", named)
		write("b/c.yaml", named)
		write("notes.md", named)
		write(".git/x.yaml", named)
		Expect(run("--check")).To(MatchError(And(ContainSubstring("a.yaml:2: acme/app has no ID here, and is 10"), ContainSubstring("nothing was changed"))))
		Expect(read("a.yaml")).To(Equal(named))
		asked = nil
		Expect(run()).To(Succeed())
		Expect([]string{read("a.yaml"), read("b/c.yaml"), read("notes.md"), read(".git/x.yaml")}).To(Equal([]string{pinned, pinned, named, named}))
		Expect(asked).To(Equal([]string{"acme/app"}))
		Expect(said.String()).To(ContainSubstring("a.yaml:2: acme/app is 10"))
		Expect(run("--check")).To(Succeed())
		info, err := os.Stat(filepath.Join(directory, "a.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
	})

	It("replaces the ID of something else only when told to", func() {
		write("a.yaml", "claims:\n  repository: acme/app\n  repository_id: \"9\"\n")
		write("b.yaml", named)
		Expect(run()).To(MatchError(ContainSubstring("acme/app has the ID 9 here and 10 on GitHub: somebody else may have the name now")))
		Expect(read("b.yaml")).To(Equal(named))
		Expect(run("--update")).To(Succeed())
		Expect(read("a.yaml")).To(Equal(pinned))
	})

	It("changes no file when one has a problem", func() {
		write("a.yaml", named)
		write("b.yaml", "claims: {repository: acme/gone}")
		Expect(run()).To(MatchError(ContainSubstring("no acme/gone")))
		Expect(read("a.yaml")).To(Equal(named))
	})
})
