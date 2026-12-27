package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	trailtypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/policy"
	"github.com/flanksource/telltale/pkg/vault/service"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/authority"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/awsfront"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/ministack"
)

const (
	appID        = "TEAM.com.example.vault"
	runCommand   = "TELLTALE_VAULT_TEST_COMMAND"
	attestDevice = "TELLTALE_VAULT_TEST_DEVICE"
)

// TestMain lets the test's own program be the command, and nitro-tpm-attest,
// when it starts itself as another process.
func TestMain(m *testing.M) {
	switch {
	case filepath.Base(os.Args[0]) == "nitro-tpm-attest":
		if err := attestFrom(os.Getenv(attestDevice), os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case os.Getenv(runCommand) != "":
		main()
	default:
		os.Exit(m.Run())
	}
}

func attestFrom(device string, args []string) error {
	var claims attest.Claims
	for i := 0; i+1 < len(args); i += 2 {
		data, err := os.ReadFile(args[i+1])
		if err != nil {
			return err
		}
		switch args[i] {
		case "--public-key":
			claims.PublicKey = data
		case "--user-data":
			claims.UserData = data
		case "--nonce":
			claims.Nonce = data
		}
	}
	body, err := json.Marshal(claims)
	if err != nil {
		return err
	}
	response, err := http.Post(device, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", response.StatusCode)
	}
	_, err = io.Copy(os.Stdout, response.Body)
	return err
}

func TestVault(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault end to end")
}

var release = map[string]string{"4": strings.Repeat("a4", 48), "12": strings.Repeat("c2", 48)}

// person is a member or an administrator, with their keys and their own copy of
// the ledgers.
type person struct {
	node  *vault.Node
	sign  crypto.Signer
	share ecdh.KeyExchanger
	// member is how it was enrolled.
	member vault.Member
}

// process is one service that runs.
type process struct {
	command  *exec.Cmd
	settings string
	env      []string
	kind     string
	output   *output
}

type cloud struct {
	vault.AWS
	name     string
	instance string
	access   string
}

// world is two organizations with everything that they run.
type world struct {
	directory string
	front     *awsfront.Front
	apple     *authority.Authority
	network   *vault.Network
	github    *httptest.Server
	app       []byte
	people    map[string]*person
	clouds    map[string]*cloud
	processes map[string]*process
	document  *policy.VaultPolicy
	// enclaves are the members whose keys are in a real Secure Enclave.
	enclaves map[string]bool

	mu       sync.Mutex
	requests []string
}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

func newWorld(ctx context.Context) *world {
	GinkgoHelper()
	w := &world{directory: GinkgoT().TempDir(), people: map[string]*person{}, clouds: map[string]*cloud{}, processes: map[string]*process{}, enclaves: map[string]bool{}}
	emulator := must(ministack.Start(ctx))
	DeferCleanup(emulator.Stop)
	w.front = must(awsfront.New(emulator.URL))
	DeferCleanup(w.front.Close)
	w.apple = must(authority.New("apple"))
	w.startGitHub()
	w.startLedgers()
	for i, name := range []string{"acme/acme-aws-1", "acme/acme-aws-2", "partner/partner-aws"} {
		w.launch(ctx, name, fmt.Sprintf("%012d", 111111111111*(i+1)))
	}
	w.enrolPeople(ctx)
	w.enrolClouds(ctx)
	w.applyPolicy(ctx)
	w.put(ctx, "github-app-key", w.app)
	key := must(rsa.GenerateKey(rand.Reader, 2048))
	w.put(ctx, "release-key", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	return w
}

// startGitHub gives tokens to who can sign as the app.
func (w *world) startGitHub() {
	GinkgoHelper()
	key := must(rsa.GenerateKey(rand.Reader, 2048))
	w.app = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	w.github = httptest.NewTLSServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if err := checkAssertion(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), &key.PublicKey); err != nil {
			http.Error(out, err.Error(), http.StatusUnauthorized)
			return
		}
		w.mu.Lock()
		w.requests = append(w.requests, r.URL.Path+" "+string(body))
		w.mu.Unlock()
		out.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(out).Encode(map[string]any{"token": "ghs_for_the_job", "expires_at": time.Now().Add(time.Hour)})
	}))
	DeferCleanup(w.github.Close)
}

func address() string {
	GinkgoHelper()
	listener := must(net.Listen("tcp", "127.0.0.1:0"))
	defer func() { Expect(listener.Close()).To(Succeed()) }()
	return listener.Addr().String()
}

func (w *world) write(name string, value any) string {
	GinkgoHelper()
	path := filepath.Join(w.directory, strings.ReplaceAll(name, "/", "-"))
	data, isRaw := value.([]byte)
	if !isRaw {
		data = must(yaml.Marshal(value))
	}
	Expect(os.WriteFile(path, data, 0o600)).To(Succeed())
	return path
}

func (w *world) startLedgers() {
	GinkgoHelper()
	organizations := []string{"acme", "partner"}
	seeds, addresses, witnesses, keys := map[string][]byte{}, map[string]string{}, map[string]string{}, []string{}
	for _, name := range organizations {
		seeds[name], addresses[name], witnesses["witness-"+name] = ledger.NewSeed(), address(), address()
		seeds["witness-"+name] = ledger.NewSeed()
		keys = append(keys, must(ledger.NewCosigner("witness-"+name, seeds["witness-"+name], time.Now)).VerifierKey())
	}
	apple, web := string(w.apple.PEM()), string(w.front.WebRoot())+string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: w.github.Certificate().Raw}))
	w.network = &vault.Network{Apps: []string{appID}, Emulated: &vault.Emulated{Nitro: string(w.front.Nitro.PEM()), Apple: apple, Web: web}}
	for i, name := range organizations {
		genesis := vault.Genesis{Organization: name, Need: 2 - i}
		for _, admin := range []string{"admin-1", "admin-2"} {
			key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
			w.people[name+"/"+admin] = &person{sign: key}
			genesis.Admins = append(genesis.Admins, vault.Admin{Name: admin, Key: must(vault.Point(key.Public()))})
		}
		w.network.Organizations = append(w.network.Organizations, *must(client.Begin{Environment: ledger.Test, Genesis: genesis, Seed: seeds[name], URL: "http://" + addresses[name], Witnesses: keys, Need: 2, Now: time.Now()}.Make()))
	}
	w.write("network.yaml", w.network)
	encode := func(name string) string {
		return w.write(name+".seed", []byte(base64.StdEncoding.EncodeToString(seeds[name])))
	}
	urls := map[string]string{}
	for _, name := range organizations {
		witness := "witness-" + name
		w.start("witness", witness, service.Witness{Name: witness, Seed: encode(witness), Ledgers: []string{w.network.Organizations[0].Ledger.Key, w.network.Organizations[1].Ledger.Key}, File: filepath.Join(w.directory, witness+".jsonl"), Listener: service.Listener{Listen: witnesses[witness]}})
		urls[witness] = "http://" + witnesses[witness]
	}
	for _, name := range organizations {
		w.start("ledger", "ledger-"+name, service.Ledger{Organization: name, Network: w.path("network.yaml"), Seed: encode(name), Directory: filepath.Join(w.directory, "ledger-"+name), Listener: service.Listener{Listen: addresses[name]}, Witnesses: urls, Refresh: "1s"})
	}
	for name, p := range w.people {
		p.node = w.node(name, p.sign, nil)
	}
}

func (w *world) path(name string) string { return filepath.Join(w.directory, name) }

func (w *world) node(name string, key crypto.Signer, member *vault.Signed) *vault.Node {
	GinkgoHelper()
	return must(vault.NewNode(vault.NodeOptions{Network: w.network, Signer: vault.Signer{Name: name, Key: key}, Member: member, Directory: w.path("copies-" + strings.ReplaceAll(name, "/", "-"))}))
}

// start runs a part of the real command as another process.
func (w *world) start(kind, name string, settings any, env ...string) {
	GinkgoHelper()
	p := &process{settings: w.write(name+".yaml", settings), env: env, kind: kind, output: &output{}}
	w.processes[name] = p
	p.command = exec.Command(must(os.Executable()), kind, p.settings)
	p.command.Env = append(append(os.Environ(), runCommand+"=1"), env...)
	p.command.Stdout, p.command.Stderr = p.output, p.output
	Expect(p.command.Start()).To(Succeed())
	DeferCleanup(func() { w.stop(name) })
}

func (w *world) stop(name string) string {
	GinkgoHelper()
	p := w.processes[name]
	if p.command.ProcessState == nil {
		Expect(p.command.Process.Signal(syscall.SIGTERM)).To(Succeed())
		_ = p.command.Wait()
		if CurrentSpecReport().Failed() {
			GinkgoWriter.Printf("%s:\n%s\n", name, p.output.String())
		}
	}
	return p.output.String()
}

// launch makes everything in AWS that a vault needs, as its operator would.
func (w *world) launch(ctx context.Context, name, account string) {
	GinkgoHelper()
	short := name[strings.Index(name, "/")+1:]
	config := w.front.Config(account)
	arn := func(service, region, rest string) string {
		return fmt.Sprintf("arn:aws:%s:%s:%s:%s", service, region, account, rest)
	}
	c := &cloud{name: name, access: "ASIA" + strings.ToUpper(strings.ReplaceAll(short, "-", "")), AWS: vault.AWS{Account: account, Region: awsfront.Region, Issuer: w.front.Issuer, Role: arn("iam", "", "role/"+short), ObserverRole: arn("iam", "", "role/observer"), Bucket: short + "-logs"}}
	w.clouds[name] = c

	started := must(ec2.NewFromConfig(config).RunInstances(ctx, &ec2.RunInstancesInput{ImageId: aws.String("ami-12345678"), InstanceType: ec2types.InstanceTypeM5Large, MinCount: aws.Int32(1), MaxCount: aws.Int32(1), MetadataOptions: &ec2types.InstanceMetadataOptionsRequest{HttpTokens: ec2types.HttpTokensStateRequired}}))
	c.instance = *started.Instances[0].InstanceId
	w.front.Launch(awsfront.Machine{ID: c.instance, Account: account, Role: c.Role, PCRs: release}, c.access)

	created := must(kms.NewFromConfig(config).CreateKey(ctx, &kms.CreateKeyInput{KeySpec: kmstypes.KeySpecEccNistP256, KeyUsage: kmstypes.KeyUsageTypeKeyAgreement, Policy: aws.String(c.keyPolicy(true)), BypassPolicyLockoutSafetyCheck: true}))
	c.Key = *created.KeyMetadata.Arn

	store := w.front.S3(account)
	must(store.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &c.Bucket, ObjectLockEnabledForBucket: aws.Bool(true)}))
	w.lock(ctx, c, s3types.ObjectLockRetentionModeCompliance)

	trails := cloudtrail.NewFromConfig(config)
	trail := must(trails.CreateTrail(ctx, &cloudtrail.CreateTrailInput{Name: &short, S3BucketName: &c.Bucket, IsMultiRegionTrail: aws.Bool(true), EnableLogFileValidation: aws.Bool(true), IncludeGlobalServiceEvents: aws.Bool(true)}))
	c.Trail = *trail.TrailARN
	must(trails.StartLogging(ctx, &cloudtrail.StartLoggingInput{Name: &short}))
	w.selectEvents(ctx, c)

	secrets := secretsmanager.NewFromConfig(config)
	c.Canaries = []string{*must(secrets.CreateSecret(ctx, &secretsmanager.CreateSecretInput{Name: aws.String("backup-root-key"), SecretString: aws.String("a trap")})).ARN}
	c.Probe = *must(secrets.CreateSecret(ctx, &secretsmanager.CreateSecretInput{Name: aws.String("probe"), SecretString: aws.String("nothing")})).ARN
	digests := awsfront.Trail{Account: account, Name: short, Bucket: c.Bucket}
	for hours := 2; hours >= 0; hours-- {
		must(w.front.Digest(ctx, digests, time.Now().Add(-time.Duration(hours)*time.Hour)))
	}
	DeferCleanup(w.front.Deliver(digests, 2*time.Second))
}

func (c *cloud) keyPolicy(strict bool) string {
	statement := map[string]any{"Sid": "Vault", "Effect": "Allow", "Principal": map[string]string{"AWS": c.Role}, "Action": "kms:DeriveSharedSecret", "Resource": "*"}
	if strict {
		statement["Condition"] = map[string]any{"StringEqualsIgnoreCase": map[string]string{"kms:RecipientAttestation:NitroTPMPCR4": release["4"], "kms:RecipientAttestation:NitroTPMPCR12": release["12"]}}
	}
	admin := map[string]any{"Sid": "Admin", "Effect": "Allow", "Principal": map[string]string{"AWS": "arn:aws:iam::" + c.Account + ":root"}, "Action": []string{"kms:Describe*", "kms:Get*", "kms:List*", "kms:PutKeyPolicy"}, "Resource": "*"}
	return string(must(json.Marshal(map[string]any{"Version": "2012-10-17", "Statement": []any{admin, statement}})))
}

func (w *world) lock(ctx context.Context, c *cloud, mode s3types.ObjectLockRetentionMode) {
	GinkgoHelper()
	must(w.front.S3(c.Account).PutObjectLockConfiguration(ctx, &s3.PutObjectLockConfigurationInput{Bucket: &c.Bucket, ObjectLockConfiguration: &s3types.ObjectLockConfiguration{ObjectLockEnabled: s3types.ObjectLockEnabledEnabled, Rule: &s3types.ObjectLockRule{DefaultRetention: &s3types.DefaultRetention{Mode: mode, Days: aws.Int32(400)}}}}))
}

func (w *world) selectEvents(ctx context.Context, c *cloud, excluded ...string) {
	GinkgoHelper()
	name := c.Trail[strings.LastIndex(c.Trail, "/")+1:]
	must(cloudtrail.NewFromConfig(w.front.Config(c.Account)).PutEventSelectors(ctx, &cloudtrail.PutEventSelectorsInput{TrailName: &name, EventSelectors: []trailtypes.EventSelector{{IncludeManagementEvents: aws.Bool(true), ReadWriteType: trailtypes.ReadWriteTypeAll, ExcludeManagementEventSources: excluded}}}))
}

// enrol has enough administrators sign a member, and gives its statement.
func (w *world) enrol(ctx context.Context, member vault.Member) *vault.Signed {
	GinkgoHelper()
	admin := w.people[member.Organization+"/admin-1"].node
	d := must(client.Enrol(admin, member))
	w.countersign(d, member.Organization+"/admin-2")
	Eventually(func() error { return d.Record(ctx, admin) }).WithTimeout(20 * time.Second).Should(Succeed())
	return &d.Signed
}

func (w *world) countersign(d *client.Draft, names ...string) {
	GinkgoHelper()
	for _, name := range names {
		Expect(d.Signed.Sign(w.people[name].node.Signer)).To(Succeed())
	}
}

func (w *world) newPerson(ctx context.Context, name, who string, role vault.Role) {
	GinkgoHelper()
	organization, short, _ := strings.Cut(name, "/")
	p := w.keys(name, role)
	member := vault.Member{Organization: organization, Name: short, Role: role, Person: who, SignKey: must(vault.Point(p.sign.Public()))}
	if role == vault.RoleDevice {
		member.ShareKey = p.share.PublicKey().Bytes()
		platform := vault.Simulated
		if w.enclaves[name] {
			platform = vault.MacOS
		}
		object := must(w.apple.Apple(authority.App{ID: appID, ClientDataHash: must(member.ClientDataHash()), Mac: platform == vault.MacOS, Category: 3, At: time.Now()}))
		member.Device = &vault.Device{Platform: platform, AppID: appID, Attestation: object}
	}
	signed := w.enrol(ctx, member)
	p.member = member
	p.node = w.node(name, p.sign, signed)
	w.people[name] = p
	w.write(name+".member", must(json.Marshal(signed)))
}

func (w *world) writeKey(name string, key crypto.Signer) string {
	GinkgoHelper()
	return w.write(name+".pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: must(x509.MarshalPKCS8PrivateKey(key))}))
}

func (w *world) enrolPeople(ctx context.Context) {
	GinkgoHelper()
	for name, who := range map[string]string{"acme/alice-iphone": "alice", "acme/alice-mac": "alice", "acme/bob-iphone": "bob", "partner/carol-iphone": "carol", "partner/dan-mac": "dan"} {
		w.newPerson(ctx, name, who, vault.RoleDevice)
	}
	w.newPerson(ctx, "acme/deploy-job", "", vault.RoleRequester)
	for _, name := range []string{"acme/watcher", "partner/watcher"} {
		w.newPerson(ctx, name, "", vault.RoleObserver)
		w.start("observe", name, service.Observer{Identity: w.identity(name), Interval: "3s", ProbeWait: "3s", Delivery: "1s"}, "AWS_ENDPOINT_URL="+w.front.URL)
	}
}

func (w *world) identity(name string) service.Identity {
	GinkgoHelper()
	file := strings.ReplaceAll(name, "/", "-")
	return service.Identity{Name: name, Key: w.writeKey(name, w.people[name].sign), Member: w.path(file + ".member"), Network: w.path("network.yaml"), Directory: w.path("service-" + file)}
}

func (w *world) enrolClouds(ctx context.Context) {
	GinkgoHelper()
	link := w.path("nitro-tpm-attest")
	Expect(os.Symlink(must(os.Executable()), link)).To(Succeed())
	for name, c := range w.clouds {
		organization, short, _ := strings.Cut(name, "/")
		p, listen := &person{sign: must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))}, address()
		public := must(attest.ReadKMSKey(ctx, kms.NewFromConfig(w.front.Config(c.Account)), c.Key))
		p.member = vault.Member{Organization: organization, Name: short, Role: vault.RoleVault, SignKey: must(vault.Point(p.sign.Public())), ShareKey: public.Bytes(), URL: "http://" + listen, AWS: &c.AWS}
		signed := w.enrol(ctx, p.member)
		p.node = w.node(name, p.sign, signed)
		w.people[name] = p
		w.write(name+".member", must(json.Marshal(signed)))
		w.start("serve", name, service.Vault{Identity: w.identity(name), Listener: service.Listener{Listen: listen}, Interval: "500ms", Attest: link},
			"AWS_ENDPOINT_URL="+w.front.URL, "AWS_REGION="+awsfront.Region, "AWS_ACCESS_KEY_ID="+c.access, "AWS_SECRET_ACCESS_KEY=test", attestDevice+"="+w.front.URL+"/front/attest?machine="+c.instance)
	}
}

func (w *world) applyPolicy(ctx context.Context) {
	GinkgoHelper()
	read := func(name string) *policy.VaultPolicy {
		text := string(must(os.ReadFile("../../examples/vault/" + name)))
		return must(policy.Decode([]byte(strings.NewReplacer("https://api.github.com", w.github.URL, "settle: 20m", "settle: 6s").Replace(text))))
	}
	w.document = read("partner-deploy.yaml")
	w.apply(ctx, w.document)
	w.apply(ctx, read("partner-release.yaml"))
}

// put has enough of Acme's administrators keep a secret.
func (w *world) put(ctx context.Context, name string, secret []byte) {
	GinkgoHelper()
	admin := w.people["acme/admin-1"].node
	d := must(client.Put(ctx, admin, name, secret))
	w.countersign(d, "acme/admin-2")
	Expect(d.Record(ctx, admin)).To(Succeed())
}

func (w *world) apply(ctx context.Context, p *policy.VaultPolicy) {
	GinkgoHelper()
	admin := w.people["acme/admin-1"].node
	d := must(client.Apply(ctx, admin, p))
	w.countersign(d, "acme/admin-2", "partner/admin-1")
	Expect(d.Record(ctx, admin)).To(Succeed())
}
