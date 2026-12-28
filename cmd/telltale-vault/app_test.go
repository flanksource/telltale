package main

import (
	"context"
	"crypto/ecdh"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// settings writes those with which telltale is somebody.
func (w *world) settings(name string) {
	GinkgoHelper()
	p, file := w.people[name], strings.ReplaceAll(name, "/", "-")
	person := service.Person{Identity: service.Identity{Name: name, Network: w.path("network.yaml"), Directory: w.path("cli-" + file)}}
	if signer, ok := p.sign.(*enclave.Signer); ok {
		person.Key.Enclave = &service.EnclaveKey{File: w.write(name+".enclave", must(json.Marshal(enclave.Pair{Sign: signer.Key, Share: p.share.(*enclave.Exchanger).Key})))}
	} else {
		person.Key = w.writeKey(name, p.sign)
	}
	if share, ok := p.share.(*ecdh.PrivateKey); ok {
		person.Key.Insecure.Share = w.write(name+".share", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: must(x509.MarshalPKCS8PrivateKey(share))}))
	}
	if p.member.Name != "" {
		person.Member = w.path(file + ".member")
	}
	w.write(name+".identity.yaml", person)
}

var _ = Describe("the vault app", func() {
	It("works a real network through the telltale command", func() {
		if os.Getenv("TELLTALE_VAULT_APP") == "" {
			Skip("set TELLTALE_VAULT_APP=1 on a Mac, after `task binary`")
		}
		ctx := context.Background()
		w := newWorld(ctx)
		for _, name := range []string{"acme/alice-iphone", "partner/dan-mac", "acme/deploy-job", "partner/admin-1"} {
			w.settings(name)
		}
		c := w.clouds["acme/acme-aws-2"]
		must(secretsmanager.NewFromConfig(w.front.Config(c.Account)).GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: &c.Canaries[0]}))
		Eventually(func() (int, error) {
			state, err := w.people["acme/admin-1"].node.Sync(ctx)
			if err != nil {
				return 0, err
			}
			return len(state.Trips), nil
		}, patience, time.Second).ShouldNot(BeZero())

		command := exec.Command("task", "vault-app:test", "--", "--filter", "LiveTests")
		command.Dir, command.Env = "../..", append(os.Environ(), "TELLTALE_VAULT_LIVE="+w.directory)
		command.Stdout, command.Stderr = GinkgoWriter, GinkgoWriter
		Expect(command.Run()).To(Succeed())
	})
})
