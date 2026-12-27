package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/awsfront"
)

// output is what a process wrote, which can be read while it still runs.
type output struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (o *output) Write(data []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.Write(data)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.String()
}

func (p *process) said() string { return p.output.String() }

// restart runs a process again as it was.
func (w *world) restart(name string) {
	GinkgoHelper()
	p := w.processes[name]
	again := exec.Command(p.command.Args[0], p.kind, p.settings)
	again.Env, again.Stdout, again.Stderr = p.command.Env, p.output, p.output
	Expect(again.Start()).To(Succeed())
	p.command = again
}

// again enrols a member as it is, which accepts what changed until now.
func (w *world) again(ctx context.Context, name string) {
	GinkgoHelper()
	w.enrol(ctx, w.people[name].member)
}

// hideDigest writes two digests, since those from before a vault was enrolled do
// not count. It deletes the first of them, which leaves a marker over the
// locked version, and gives what takes the marker away.
func (w *world) hideDigest(ctx context.Context, c *cloud) (back func()) {
	GinkgoHelper()
	store := w.front.S3(c.Account)
	trail := awsfront.Trail{Account: c.Account, Name: c.Bucket[:len(c.Bucket)-len("-logs")], Bucket: c.Bucket}
	key := aws.String(must(w.front.Digest(ctx, trail, time.Now())))
	must(w.front.Digest(ctx, trail, time.Now().Add(2*time.Second)))
	marker := must(store.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &c.Bucket, Key: key}))
	Expect(marker.VersionId).NotTo(BeNil())
	return func() {
		must(store.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &c.Bucket, Key: key, VersionId: marker.VersionId}))
	}
}

// keys makes those of a member. The partner's Mac is this one, if this is one,
// which needs its screen unlocked. TELLTALE_VAULT_SOFTWARE_KEYS=1 leaves its
// Secure Enclave out, for a Mac that nobody is at.
func (w *world) keys(name string, role vault.Role) *person {
	GinkgoHelper()
	if name == "partner/dan-mac" && runtime.GOOS == "darwin" && os.Getenv("TELLTALE_VAULT_SOFTWARE_KEYS") == "" {
		scratch := must(filepath.Abs("../../.tmp/swift"))
		built, err := exec.Command("swift", "build", "--package-path", "../../clients/apple", "--scratch-path", scratch).CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(built))
		// Without Touch ID, since nobody is there to touch it.
		pair := must(enclave.Create(enclave.Helper(filepath.Join(scratch, "debug", "telltale-enclave")), false))
		w.enclaves[name] = true
		return &person{sign: must(enclave.NewSigner(pair.Sign)), share: must(enclave.NewExchanger(pair.Share))}
	}
	p := &person{sign: must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))}
	if role == vault.RoleDevice {
		p.share = must(ecdh.P256().GenerateKey(rand.Reader))
	}
	return p
}
