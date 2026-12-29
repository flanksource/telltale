package main

import (
	"context"
	"crypto/ecdh"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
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

// touches has each process of telltale-enclave leave what it was asked. One process is
// one touch.
func (w *world) touches() (asked func() map[string][]string) {
	GinkgoHelper()
	folder := GinkgoT().TempDir()
	helper := filepath.Join(folder, "telltale-enclave")
	Expect(os.WriteFile(helper, []byte("#!/bin/sh\n/usr/bin/tee \""+folder+"/$$.asked\" | \""+os.Getenv("TELLTALE_ENCLAVE")+"\" \"$@\"\n"), 0o700)).To(Succeed())
	GinkgoT().Setenv("TELLTALE_ENCLAVE", helper)
	return func() map[string][]string {
		found := map[string][]string{}
		for _, path := range must(filepath.Glob(folder + "/*.asked")) {
			reason, operations := "", ""
			for line := range strings.Lines(string(must(os.ReadFile(path)))) {
				var one struct{ Op, Reason string }
				Expect(json.Unmarshal([]byte(line), &one)).To(Succeed())
				reason, operations = one.Reason, strings.TrimSpace(operations+" "+one.Op)
			}
			if reason != "" {
				found[reason] = append(found[reason], operations)
			}
		}
		return found
	}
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

		asked := func() map[string][]string { return nil }
		if w.enclaves["partner/dan-mac"] {
			asked = w.touches()
		}
		command := exec.Command("task", "vault-app:test", "--", "--filter", "LiveTests")
		command.Dir, command.Env = "../..", append(os.Environ(), "TELLTALE_VAULT_LIVE="+w.directory)
		command.Stdout, command.Stderr = GinkgoWriter, GinkgoWriter
		Expect(command.Run()).To(Succeed())
		if !w.enclaves["partner/dan-mac"] {
			return
		}
		touches := asked()
		GinkgoWriter.Printf("touches: %v\n", touches)
		Expect(touches).To(HaveKeyWithValue("read your vault for an hour", []string{"sign"}))
		approved := 0
		for reason, each := range touches {
			if strings.HasPrefix(reason, "approve ") {
				approved++
				Expect(each).To(HaveEach("agree sign"), reason)
			}
		}
		Expect(approved).NotTo(BeZero())
	})
})
