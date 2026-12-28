package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
	"github.com/flanksource/clicky/rpc"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
)

// turn is a question that a terminal shows, and what somebody types then.
type turn struct{ question, answer string }

// terminal is what a command did there.
type terminal struct {
	stdout, text string
	err          error
}

// inTerminalWith runs a command in a terminal with plain questions, and answers each
// once it is there.
func inTerminalWith(root *cobra.Command, args []string, turns ...turn) terminal {
	GinkgoHelper()
	GinkgoT().Setenv("ACCESSIBLE", "1")
	person, tty, err := pty.Open()
	Expect(err).NotTo(HaveOccurred())
	Expect(pty.Setsize(tty, &pty.Winsize{Rows: 40, Cols: 200})).To(Succeed())
	var lock sync.Mutex
	var all bytes.Buffer
	read := make(chan struct{})
	go func() {
		defer close(read)
		buffer := make([]byte, 4096)
		for {
			n, err := person.Read(buffer)
			lock.Lock()
			all.Write(buffer[:n])
			lock.Unlock()
			if err != nil {
				return
			}
		}
	}()
	text := func() string {
		lock.Lock()
		defer lock.Unlock()
		return strings.ReplaceAll(ansi.Strip(all.String()), "\r\n", "\n")
	}

	var out bytes.Buffer
	root.SetArgs(append([]string{}, args...))
	root.SetIn(tty)
	root.SetOut(&out)
	root.SetErr(tty)
	root.SilenceUsage, root.SilenceErrors = true, true
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- root.ExecuteContext(ctx) }()

	seen, over := 0, false
	for _, t := range turns {
		Eventually(func() bool {
			select {
			case err = <-ended:
				over = true
			default:
			}
			return over || strings.Contains(text()[seen:], t.question)
		}, "10s", "5ms").Should(BeTrue(), "%q in:\n%s", t.question, text())
		Expect(over).To(BeFalse(), "ended with %v before %q in:\n%s", err, t.question, text())
		seen += strings.Index(text()[seen:], t.question) + len(t.question)
		// The terminal stops its echo just after it asks for a secret.
		time.Sleep(20 * time.Millisecond)
		_, err := person.WriteString(t.answer + "\n")
		Expect(err).NotTo(HaveOccurred())
	}
	Eventually(ended, "20s").Should(Receive(&err), "%s", text())
	Expect(tty.Close()).To(Succeed())
	Eventually(read, "5s").Should(BeClosed())
	_ = person.Close()
	return terminal{stdout: out.String(), text: text(), err: err}
}

var _ = Describe("questions", func() {
	It("asks nobody without a terminal, and nobody for a request to the server", func() {
		person, tty, err := pty.Open()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = tty.Close(); _ = person.Close() })
		cmd := asking(&cobra.Command{Args: cobra.ExactArgs(1)}, nil)
		cmd.SetIn(tty)
		cmd.SetErr(tty)
		Expect(cmd.Args(cmd, nil)).NotTo(Succeed(), "the server says that it is required")
		cmd.SetContext(context.Background())
		Expect(questionsFor(cmd)).NotTo(BeNil())
		cmd.SetContext(rpc.ContextWithRequest(context.Background(), httptest.NewRequest(http.MethodPost, "/", nil)))
		Expect(questionsFor(cmd)).To(BeNil())
		cmd.SetContext(context.Background())
		cmd.SetErr(&bytes.Buffer{})
		Expect(questionsFor(cmd)).To(BeNil())
	})

	It("writes a command as a shell reads it", func() {
		cmd := &cobra.Command{Use: "make"}
		cmd.Flags().String("name", "", "")
		cmd.Flags().StringSlice("list", nil, "")
		cmd.Flags().StringToString("pairs", nil, "")
		cmd.Flags().Bool("on", false, "")
		cmd.Flags().Bool("off", true, "")
		cmd.Flags().String("unset", "x", "")
		Expect(cmd.ParseFlags([]string{"--name", "it's $HOME", "--list", "a,b", "--pairs", "b=2,a=1", "--on", "--off=false"})).To(Succeed())
		Expect(commandLine(cmd, []string{"a file"})).To(Equal(`make 'a file' --list a,b --name 'it'\''s $HOME' --off=false --on --pairs a=1,b=2`))
	})

	It("reads ~ in a path as the home directory", func() {
		home, err := os.UserHomeDir()
		Expect(err).NotTo(HaveOccurred())
		Expect(text{path: true}.read(" ~/keys ")).To(Equal(home + "/keys"))
		Expect(text{}.read("~/keys")).To(Equal("~/keys"))
	})
})
