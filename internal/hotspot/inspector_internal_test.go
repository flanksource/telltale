package hotspot

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeDebugger answers as Node.js's debugger does, each evaluation with
// answer, and keeps the expressions it was asked to evaluate.
type fakeDebugger struct {
	port        int
	mu          sync.Mutex
	expressions []string
}

func (f *fakeDebugger) asked() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.expressions, "\n")
}

func startFakeDebugger(answer string) *fakeDebugger {
	GinkgoHelper()
	fake := &fakeDebugger{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/list" {
			_, _ = fmt.Fprintf(w, `[{"webSocketDebuggerUrl":"ws://127.0.0.1:%d/session"}]`, fake.port)
			return
		}
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for {
			var request struct {
				ID     int `json:"id"`
				Params struct {
					Expression string `json:"expression"`
				} `json:"params"`
			}
			if conn.ReadJSON(&request) != nil {
				return
			}
			fake.mu.Lock()
			fake.expressions = append(fake.expressions, request.Params.Expression)
			fake.mu.Unlock()
			if conn.WriteMessage(websocket.TextMessage, fmt.Appendf(nil, `{"id":%d,%s}`, request.ID, answer)) != nil {
				return
			}
		}
	}))
	DeferCleanup(server.Close)
	fake.port = server.Listener.Addr().(*net.TCPAddr).Port
	return fake
}

func freePort() int {
	GinkgoHelper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = listener.Close() }()
	return listener.Addr().(*net.TCPAddr).Port
}

// signalled is a process that handles SIGUSR1 as no Node.js does: by leaving
// a file, whose path is the second result.
func signalled() (int, string) {
	GinkgoHelper()
	mark := filepath.Join(GinkgoT().TempDir(), "signalled")
	return startReady("sh", "-c", "trap 'touch "+mark+"' USR1; echo ready; while :; do sleep 0.1; done"), mark
}

var _ = Describe("the debugger of a Node.js process", func() {
	listening := func(pid int) []int {
		GinkgoHelper()
		ports, err := clickyprocess.ListeningPorts(context.Background(), pid)
		Expect(err).NotTo(HaveOccurred())
		return ports
	}

	It("is not opened where telltale could not reach it to close it", func() {
		pid, mark := signalled()
		apart := func(_ int, kinds ...string) error {
			Expect(kinds).To(ConsistOf("net", "pid"))
			return errors.New("in a container")
		}
		_, err := inspectorSource(true, apart).Read(context.Background(), pid, 1)
		Expect(err).To(MatchError(And(ContainSubstring("in a container"), ContainSubstring("could not be closed"))))
		Consistently(mark, 500*time.Millisecond).ShouldNot(BeAnExistingFile())
	})

	It("is said to be possibly open when it is not found after the signal", func() {
		pid, mark := signalled()
		_, err := inspectorSource(true, everywhere).Read(context.Background(), pid, 1)
		Expect(mark).To(BeAnExistingFile())
		Expect(err).To(MatchError(And(ContainSubstring("opened no debugger within 5s"), ContainSubstring("was sent SIGUSR1 and its debugger may still be open"))))
	})

	It("is not closed in a session of another process", func() {
		fake := startFakeDebugger(`"result":{"result":{"value":4242}}`)
		debugger := &inspector{pid: os.Getpid(), port: fake.port, opened: true}
		Expect(debugger.connect()).To(MatchError(ContainSubstring("is of process 4242")))
		Expect(debugger.close(context.Background())).To(MatchError(ContainSubstring("may still be open")))
		Expect(fake.asked()).To(Equal("process.pid"))
	})

	It("is closed, if the process is the one meant, in a session that failed to say whose it is", func() {
		fake := startFakeDebugger(`"error":{"message":"not now"}`)
		debugger := &inspector{pid: os.Getpid(), port: fake.port, opened: true}
		Expect(debugger.connect()).To(MatchError(ContainSubstring("not now")))
		Expect(debugger.close(context.Background())).To(MatchError(ContainSubstring("may still be open")))
		Expect(fake.asked()).To(Equal(fmt.Sprintf("process.pid\nprocess.pid === %d && process._debugEnd()", os.Getpid())))
	})

	DescribeTable("is used where the process already has it, and left open", func(start func(port int) int) {
		port := freePort()
		pid := start(port)
		Eventually(func() []int { return listening(pid) }, 5*time.Second).Should(ContainElement(port))
		report, err := Profile(context.Background(), options(pid, inspectorSource(true, everywhere)))
		Expect(err).NotTo(HaveOccurred())
		Expect(report.Functions).To(ContainElement(HaveField("Func", "tick")))
		Expect(listening(pid)).To(Equal([]int{port}))
	},
		Entry("by a flag", func(port int) int {
			return startReady("node", "--inspect=127.0.0.1:"+strconv.Itoa(port), "-e", busyNode, "loop")
		}),
		Entry("by NODE_OPTIONS", func(port int) int {
			GinkgoT().Setenv("NODE_OPTIONS", "--inspect="+strconv.Itoa(port))
			return startReady("node", "-e", busyNode, "loop")
		}),
	)

	It("names the ports it may be on when the process's own code opened it", func() {
		port := freePort()
		pid := startReady("node", "-e", fmt.Sprintf("require('inspector').open(%d);%s", port, busyNode), "loop")
		_, err := inspectorSource(true, everywhere).Read(context.Background(), pid, 1)
		Expect(err).To(MatchError(And(ContainSubstring("its own code opened the debugger already"), ContainSubstring(strconv.Itoa(port)))))
		Expect(listening(pid)).To(Equal([]int{port}))
	})

	DescribeTable("is where its flags say", func(arguments string, expected debuggerSettings) {
		Expect(parseDebugger(strings.Fields(arguments))).To(Equal(expected))
	},
		Entry("no flag", "node app.js", debuggerSettings{port: inspectorPort}),
		Entry("the default port", "node --inspect app.js", debuggerSettings{started: true, port: inspectorPort}),
		Entry("a port", "node --inspect-brk=9230 app.js", debuggerSettings{started: true, port: 9230}),
		Entry("a host and port", "node --inspect=[::1]:9231", debuggerSettings{started: true, port: 9231}),
		Entry("a host", "node --inspect=0.0.0.0", debuggerSettings{started: true, port: inspectorPort}),
		Entry("any port", "node --inspect=0", debuggerSettings{started: true}),
		Entry("only the port SIGUSR1 opens", "node --inspect-port 9232 app.js", debuggerSettings{port: 9232}),
		Entry("both flags", "node --inspect --debug-port=127.0.0.1:9233", debuggerSettings{started: true, port: 9233}),
	)
})

var _ = Describe("sameNamespaces", func() {
	It("refuses a process in another namespace, or one it cannot read", func() {
		root := GinkgoT().TempDir()
		link := func(process, kind, id string) {
			dir := filepath.Join(root, process, "ns")
			Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
			Expect(os.Symlink(kind+":["+id+"]", filepath.Join(dir, kind))).To(Succeed())
		}
		for _, process := range []string{"self", "7", "8"} {
			link(process, "net", map[string]string{"8": "2"}[process]+"1")
			link(process, "pid", "5")
		}
		link("self", "mnt", "9")
		Expect(sameNamespaces(root, 7, "net", "pid")).To(Succeed())
		Expect(sameNamespaces(root, 8, "pid")).To(Succeed())
		Expect(sameNamespaces(root, 8, "net", "pid")).To(MatchError(And(ContainSubstring("another net namespace"), ContainSubstring("run telltale in it"))))
		Expect(sameNamespaces(root, 7, "mnt")).To(MatchError(os.ErrNotExist))
	})

	It("keeps a JVM's recording from being written where telltale cannot read it", func() {
		apart := func(_ int, kinds ...string) error {
			Expect(kinds).To(ConsistOf("mnt", "pid"))
			return errors.New("in a container")
		}
		_, err := jfrSource(true, apart).Read(context.Background(), os.Getpid(), 1)
		Expect(err).To(MatchError(And(ContainSubstring("in a container"), ContainSubstring("out of reach"))))
	})
})
