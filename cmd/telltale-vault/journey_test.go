package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/hub/internet"
	"github.com/flanksource/telltale/pkg/vault/service"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/authority"
)

const (
	runTelltale = "TELLTALE_VAULT_TEST_TELLTALE"
	runHub      = "TELLTALE_VAULT_TEST_HUB"
	appleAt     = "TELLTALE_VAULT_TEST_APPLE"
)

// hubSettings are for the hub that this program can be. The real one adds a tailnet
// and keys in hardware, in a module of its own.
type hubSettings struct {
	Listen        string   `json:"listen"`
	Directory     string   `json:"directory"`
	Organizations []string `json:"organizations"`
}

func serveHub(path string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	s, err := service.Load[hubSettings](path)
	if err != nil {
		return err
	}
	h, err := hub.New(ctx, hub.Options{Directory: s.Directory, Organizations: s.Organizations, Key: keeper.NewLocal([32]byte{7}), Client: &http.Client{Timeout: 10 * time.Second}, Address: func(string) error { return nil }, Interval: 200 * time.Millisecond, Log: slog.New(slog.NewJSONHandler(os.Stderr, nil))})
	if err != nil {
		return err
	}
	doors, err := hub.Open(ctx, &internet.Place{Listen: s.Listen})
	if err != nil {
		return err
	}
	go h.Run(ctx)
	return hub.Serve(ctx, h, doors...)
}

// vouchFor is Apple, for a device that asks as its app would.
func vouchFor(address string) error {
	response, err := http.Post(address, "text/plain", os.Stdin)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	_, err = io.Copy(os.Stdout, response.Body)
	return err
}

// somebody has a folder of their own, as on their own computer.
type somebody struct {
	*journey
	folder string
}

type journey struct {
	directory string
	apple     *authority.Authority
	vouches   string
	attester  string
	hub       string
	// ends stops every process, and shows what each said if the journey failed.
	ends []func(failed bool)
}

func (j *journey) at(name string) somebody {
	return somebody{j, filepath.Join(j.directory, name)}
}

func (s somebody) file(name ...string) string {
	return filepath.Join(append([]string{s.folder}, name...)...)
}

func (s somebody) command(args ...string) *exec.Cmd {
	command := exec.Command(must(os.Executable()), append([]string{"vault", "--identity", s.file("vault-identity.yaml")}, args...)...)
	command.Env = append(os.Environ(), runTelltale+"=1", "HOME="+s.folder, "TELLTALE_ENCLAVE="+s.file("no-enclave"), appleAt+"="+s.vouches, "NO_COLOR=1")
	return command
}

func (s somebody) try(input string, args ...string) (string, error) {
	var out, problems bytes.Buffer
	command := s.command(args...)
	command.Stdin, command.Stdout, command.Stderr = strings.NewReader(input), &out, &problems
	if err := command.Run(); err != nil {
		return out.String(), fmt.Errorf("%w: %s", err, problems.String())
	}
	return out.String(), nil
}

func (s somebody) run(args ...string) string {
	GinkgoHelper()
	out, err := s.try("", args...)
	Expect(err).NotTo(HaveOccurred(), strings.Join(args, " "))
	return out
}

// answer is what somebody types when they see a question.
type answer struct{ question, text string }

// asked goes through the questions of a command in a terminal.
func (s somebody) asked(answers []answer, args ...string) string {
	GinkgoHelper()
	command := s.command(args...)
	command.Env = append(command.Env, "ACCESSIBLE=1", "TERM=dumb")
	terminal := must(pty.StartWithSize(command, &pty.Winsize{Rows: 40, Cols: 120}))
	defer func() { _ = terminal.Close() }()
	shown, seen := &output{}, 0
	done := make(chan struct{})
	go func() { defer close(done); _, _ = io.Copy(shown, terminal) }()
	for _, a := range answers {
		Eventually(func() string { return shown.String()[seen:] }, "20s", "20ms").Should(ContainSubstring(a.question))
		seen += strings.Index(shown.String()[seen:], a.question) + len(a.question)
		must(io.WriteString(terminal, a.text+"\r"))
	}
	Expect(command.Wait()).To(Succeed(), shown.String())
	<-done
	return shown.String()
}

func (s somebody) network() *vault.Network {
	GinkgoHelper()
	return must(vault.LoadNetwork(s.file("network.yaml")))
}

var draftWaits = regexp.MustCompile(`([0-9a-f]{12}) waits`)

func draftIn(text string) string {
	GinkgoHelper()
	found := draftWaits.FindStringSubmatch(text)
	Expect(found).To(HaveLen(2), text)
	return found[1]
}

// newJourney has Acme with alice and bob, who both have to sign, and the partner with
// carol alone. Each begins on their own computer, as the documentation says.
func newJourney() *journey {
	GinkgoHelper()
	j := &journey{directory: GinkgoT().TempDir(), apple: must(authority.New("apple"))}
	DeferCleanup(func() {
		for _, end := range j.ends {
			end(CurrentSpecReport().Failed())
		}
	})
	apple := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hash, err := base64.StdEncoding.DecodeString(string(must(io.ReadAll(r.Body))))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		object := must(j.apple.Apple(authority.App{ID: appID, ClientDataHash: hash, Category: 4, At: time.Now()}))
		_ = json.NewEncoder(w).Encode(vault.Device{Platform: vault.Simulated, AppID: appID, Attestation: object})
	}))
	DeferCleanup(apple.Close)
	j.vouches, j.attester = apple.URL, filepath.Join(j.directory, "apple-attest")
	Expect(os.Symlink(must(os.Executable()), j.attester)).To(Succeed())

	acme, partner := address(), address()
	var bob service.Made
	Expect(yaml.Unmarshal([]byte(j.at("bob").run("keys", "--in", "keychain")), &bob)).To(Succeed())
	began := j.at("alice").asked([]answer{
		{"Name of the organization", "acme"}, {"Enter a number between 1 and 2", "1"}, {"Address of its ledger", "http://" + acme},
		{"Your name", "alice"}, {"Enter a number between 1 and 2", "1"},
		{"Is there another administrator?", "y"}, {"Their name", "bob"}, {"Their signKey", base64.StdEncoding.EncodeToString(bob.SignKey)}, {"Is there another administrator?", "n"},
		{"Enter a number between 1 and 2", "2"}, {"Enter a number between 1 and 3", "1"},
	}, "init")
	Expect(began).To(ContainSubstring("acme has begun"))
	j.at("carol").asked([]answer{
		{"Name of the organization", "partner"}, {"Enter a number between 1 and 2", "1"}, {"Address of its ledger", "http://" + partner},
		{"Your name", "carol"}, {"Enter a number between 1 and 2", "1"}, {"Is there another administrator?", "n"}, {"Enter a number between 1 and 3", "1"},
	}, "init")

	// Each gives the other what init wrote. The roots are the only thing that no
	// command writes, since they stand in for Apple's and AWS's.
	root := string(j.apple.PEM())
	for name, other := range map[string]string{"alice": "carol", "carol": "alice"} {
		theirs := j.at(name).file("theirs.yaml")
		Expect(os.WriteFile(theirs, must(os.ReadFile(j.at(other).file("network.yaml"))), 0o600)).To(Succeed())
	}
	for _, name := range []string{"alice", "carol"} {
		s := j.at(name)
		network := s.network()
		network.Emulated = &vault.Emulated{Nitro: root, Apple: root, Web: root}
		s.write("network.yaml", network)
		s.run("network", "add", s.file("theirs.yaml"), "--app", appID)
	}
	s := j.at("bob")
	s.write("network.yaml", j.at("alice").network())
	s.write("vault-identity.yaml", service.Person{Identity: service.Identity{Name: "acme/bob", Key: bob.Key, Network: s.file("network.yaml"), Directory: s.file("ledgers")}})

	for name, organization := range map[string]string{"alice": "acme", "carol": "partner"} {
		listen := map[string]string{"alice": acme, "carol": partner}[name]
		j.process("ledger-"+organization, runCommand, []string{"ledger"}, service.Ledger{Organization: organization, Network: j.at(name).file("network.yaml"), Seed: j.at(name).file("ledger.seed"), Directory: filepath.Join(j.directory, "ledger-"+organization), Listener: service.Listener{Listen: listen}, Refresh: "1s"})
		j.answers(listen)
	}
	return j
}

func (j *journey) answers(listen string) {
	GinkgoHelper()
	Eventually(func() error {
		connection, err := net.Dial("tcp", listen)
		if err == nil {
			err = connection.Close()
		}
		return err
	}, patience, "50ms").Should(Succeed())
}

// process runs this program as another one, until the journey ends or stop is called.
func (j *journey) process(name, as string, args []string, settings any) (stop func()) {
	GinkgoHelper()
	path := filepath.Join(j.directory, name+".yaml")
	Expect(os.WriteFile(path, must(yaml.Marshal(settings)), 0o600)).To(Succeed())
	command := exec.Command(must(os.Executable()), append(args, path)...)
	command.Env = append(os.Environ(), as+"=1")
	said := &output{}
	command.Stdout, command.Stderr = said, said
	Expect(command.Start()).To(Succeed())
	stop = sync.OnceFunc(func() {
		_ = command.Process.Signal(syscall.SIGTERM)
		_ = command.Wait()
	})
	j.ends = append(j.ends, func(failed bool) {
		stop()
		if failed {
			GinkgoWriter.Printf("%s:\n%s\n", name, said)
		}
	})
	return stop
}

// startHub runs the hub that both organizations may use.
func (j *journey) startHub(listen string) (stop func()) {
	GinkgoHelper()
	var admitted []string
	for _, o := range j.at("alice").network().Organizations {
		admitted = append(admitted, o.Ledger.Genesis)
	}
	j.hub = "http://" + listen
	stop = j.process("hub", runHub, nil, hubSettings{Listen: listen, Directory: j.directory, Organizations: admitted})
	j.answers(listen)
	return stop
}

func (s somebody) write(name string, value any) {
	GinkgoHelper()
	Expect(os.WriteFile(s.file(name), must(yaml.Marshal(value)), 0o600)).To(Succeed())
}

// connect has both organizations use the hub, and enrol it.
func (j *journey) connect() {
	GinkgoHelper()
	id := draftIn(j.at("alice").run("hub", "connect", j.hub))
	Expect(j.at("bob").run("hub", "connect", j.hub)).To(ContainSubstring("waits for your signature: telltale vault sign " + id))
	Expect(j.at("bob").run("sign", id)).To(ContainSubstring("counts now"))
	Expect(j.at("carol").run("hub", "connect", j.hub)).To(ContainSubstring("counts now"), "she signs alone")
}

// invited is an administrator who waits for a device.
type invited struct {
	words, link string
	answer      io.WriteCloser
	shown       *output
	ended       chan error
}

func (s somebody) invite(device, person string) *invited {
	GinkgoHelper()
	command := s.command("invite", device, "--person", person)
	i := &invited{answer: must(command.StdinPipe()), shown: &output{}, ended: make(chan error, 1)}
	command.Stdout, command.Stderr = i.shown, i.shown
	Expect(command.Start()).To(Succeed())
	go func() { i.ended <- command.Wait() }()
	DeferCleanup(func() { _ = command.Process.Kill() })
	Eventually(i.shown.String, patience, "20ms").Should(ContainSubstring("Waiting for " + device))
	i.words = regexp.MustCompile(`Words: (.*)`).FindStringSubmatch(i.shown.String())[1]
	i.link = regexp.MustCompile(`Link: +(.*)`).FindStringSubmatch(i.shown.String())[1]
	return i
}

// says answers whether the person's device joined.
func (i *invited) says(text string) {
	GinkgoHelper()
	Eventually(i.shown.String, patience, "20ms").Should(ContainSubstring("does your device say that it joined?"))
	must(io.WriteString(i.answer, text+"\n"))
}

// joins runs the device's side until it is enrolled, or fails.
func (s somebody) joins(args ...string) (shown *output, ended chan error) {
	GinkgoHelper()
	command := s.command(append(append([]string{"join"}, args...), "--in", "keychain", "--attest", s.attester, "--every", "200ms")...)
	shown, ended = &output{}, make(chan error, 1)
	command.Stdout, command.Stderr = shown, shown
	Expect(command.Start()).To(Succeed())
	go func() { ended <- command.Wait() }()
	DeferCleanup(func() { _ = command.Process.Kill() })
	return shown, ended
}

// domain is a web server that says where Acme's vault is.
func (j *journey) domain() string {
	GinkgoHelper()
	said := j.at("alice").run("hub", "well-known")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/telltale-vault" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, said)
	}))
	DeferCleanup(server.Close)
	return server.URL
}

// enrolled has a device join by three words, with both administrators signing.
func (j *journey) enrolled(device, person string) somebody {
	GinkgoHelper()
	phone := j.at(device)
	i := j.at("alice").invite(device, person)
	shown, ended := phone.joins(append([]string{j.domain()}, strings.Fields(i.words)...)...)
	i.says("yes")
	Eventually(i.ended, patience).Should(Receive(Succeed()), i.shown.String())
	Eventually(shown.String, patience, "50ms").Should(ContainSubstring("1 of 2 administrators signed"))
	id := draftIn(i.shown.String())
	Expect(j.at("bob").run("drafts")).To(And(ContainSubstring(id), ContainSubstring("acme/"+device+" "+person)))
	Expect(j.at("bob").run("sign", id)).To(ContainSubstring("counts now"))
	Eventually(ended, patience).Should(Receive(Succeed()), shown.String())
	Expect(shown.String()).To(ContainSubstring("acme/" + device + " is enrolled"))
	return phone
}

var _ = Describe("from nothing to a vault of two organizations", Ordered, func() {
	var (
		j       *journey
		listen  string
		stopHub func()
	)
	BeforeAll(func() {
		j = newJourney()
		listen = address()
		stopHub = j.startHub(listen)
	})

	It("begins both ledgers by what their people answered", func() {
		for _, name := range []string{"alice", "bob", "carol"} {
			Eventually(func() error { _, err := j.at(name).try("", "log"); return err }, patience, "200ms").Should(Succeed(), name)
		}
		Expect(j.at("alice").network().Everybody()).To(Equal([]string{"acme", "partner"}))
		Expect(j.at("carol").network().Everybody()).To(Equal([]string{"partner", "acme"}))
	})

	It("needs both of Acme's administrators to enrol the hub, and the partner's one", func() { j.connect() })

	It("enrols a device by three words, without a file being passed on", func() {
		phone := j.enrolled("dave-iphone", "dave")
		Eventually(func() error { _, err := phone.try("", "log"); return err }, patience, "200ms").Should(Succeed(), "it reads the ledgers of both")
		Expect(phone.file("joining.json")).NotTo(BeAnExistingFile())
	})

	It("signs nothing if the person says that their device did not join", func() {
		i := j.at("alice").invite("erin-iphone", "erin")
		_, ended := j.at("mallory").joins(i.link)
		i.says("no")
		Eventually(i.ended, patience).Should(Receive(HaveOccurred()))
		Expect(i.shown.String()).To(ContainSubstring("nothing was signed"))
		Expect(j.at("bob").run("drafts")).NotTo(ContainSubstring("erin"))
		Consistently(ended, "1s").ShouldNot(Receive(), "it waits for a signature that nobody gives")
	})

	It("is over after wrong words, and leaves nothing on the device", func() {
		i := j.at("alice").invite("frank-iphone", "frank")
		words := strings.Fields(i.words)
		words[2] = "acorn"
		shown, ended := j.at("frank").joins(append([]string{j.domain()}, words...)...)
		Eventually(ended, patience).Should(Receive(HaveOccurred()))
		Expect(shown.String()).To(ContainSubstring("the words do not match"))
		Expect(j.at("frank").folder).NotTo(BeADirectory())
	})

	It("shows the partner nothing that waits at Acme", func() {
		member := vault.Member{Organization: "acme", Name: "job", Role: vault.RoleRequester, SignKey: j.keys("job").SignKey}
		j.at("alice").write("job.yaml", member)
		id := draftIn(j.at("alice").run("enrol", j.at("alice").file("job.yaml"), "--share"))
		Expect(j.at("carol").run("drafts")).NotTo(ContainSubstring(id))
		_, err := j.at("carol").try("", "sign", id)
		Expect(err).To(MatchError(ContainSubstring("no draft that waits begins with " + id)))

		// The hub goes away and comes back, and still has it.
		stopHub()
		_, err = j.at("bob").try("", "sign", id)
		Expect(err).To(HaveOccurred())
		stopHub = j.startHub(listen)
		Eventually(func() error { _, err := j.at("bob").try("", "sign", id); return err }, patience, "200ms").Should(Succeed())
	})

	It("asks for a member in a terminal, and leaves the draft at the hub", func() {
		shown := j.at("alice").asked([]answer{
			{"What joins acme?", "1"}, {"Its name", "job3"}, {"Its signKey", base64.StdEncoding.EncodeToString(j.keys("job3").SignKey)},
			{"Draft this member?", "y"}, {"Leave the draft at your hub", "y"},
		}, "enrol")
		Expect(j.at("bob").run("sign", draftIn(shown))).To(ContainSubstring("counts now"))
	})

	It("refuses the same administrator twice, and somebody who is none", func() {
		j.at("alice").write("job2.yaml", vault.Member{Organization: "acme", Name: "job2", Role: vault.RoleRequester, SignKey: j.keys("job2").SignKey})
		id := draftIn(j.at("alice").run("enrol", j.at("alice").file("job2.yaml"), "--share"))
		again, err := j.at("alice").try("", "sign", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(again).To(ContainSubstring("1 of the 2 administrators"), "her signature counts once")
		_, err = j.at("dave-iphone").try("", "sign", id)
		Expect(err).To(HaveOccurred())
	})

	It("lets one administrator take a lost phone out at once, for both organizations", func() {
		Expect(j.at("alice").run("suspend", "acme/dave-iphone", "--reason", "lost")).To(BeEmpty())
		Eventually(func() error { _, err := j.at("dave-iphone").try("", "log"); return err }, patience, "200ms").Should(MatchError(ContainSubstring("acme/dave-iphone is suspended: lost")))
		_, err := j.at("carol").try("", "suspend", "acme/bob-iphone")
		Expect(err).To(HaveOccurred(), "another organization's members are not hers")
	})

	It("gives everybody of an organization the network that its administrators changed", func() {
		id := draftIn(j.at("alice").run("network", "add", "--app", "TEAM.com.example.second"))
		Expect(j.at("bob").run("network", "update")).To(ContainSubstring("changed nothing"))
		Expect(j.at("bob").run("sign", id)).To(ContainSubstring("counts now"))
		for _, name := range []string{"alice", "bob"} {
			Expect(j.at(name).run("network", "update")).To(ContainSubstring("your network is now of acme, partner"))
			Expect(j.at(name).network().Apps).To(Equal([]string{appID, "TEAM.com.example.second"}))
			Expect(j.at(name).run("network", "update")).To(ContainSubstring("you have the latest"))
		}
		Expect(j.at("carol").run("network", "update")).To(ContainSubstring("changed nothing"), "it is Acme's own")
	})

	It("begins no second organization over the first, and leaves no key in a file", func() {
		out, err := j.at("alice").try("", "init")
		Expect(err).To(MatchError(ContainSubstring("run this in a terminal")), out)
		for _, name := range []string{"alice", "bob", "carol", "dave-iphone"} {
			Expect(filepath.Glob(j.at(name).file("*", "*.pem"))).To(BeEmpty())
			Expect(must(service.Load[service.Person](j.at(name).file("vault-identity.yaml"))).Key.Keychain).NotTo(BeNil())
		}
	})
})

func (j *journey) keys(name string) (made service.Made) {
	GinkgoHelper()
	Expect(yaml.Unmarshal([]byte(j.at(name).run("keys", "--in", "keychain")), &made)).To(Succeed())
	return made
}
