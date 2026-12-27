package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/executor"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// device is the hypervisor of one machine.
type device string

func (d device) Attest(_ context.Context, claims attest.Claims) ([]byte, error) {
	body, err := json.Marshal(claims)
	if err != nil {
		return nil, err
	}
	response, err := http.Post(string(d), "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	return io.ReadAll(response.Body)
}

// replay gives the first document that it got, again and again.
type replay struct {
	attest.Machine
	once     sync.Once
	document []byte
}

func (r *replay) Attest(ctx context.Context, claims attest.Claims) (document []byte, err error) {
	r.once.Do(func() { r.document, err = r.Machine.Attest(ctx, claims) })
	return r.document, err
}

// as is AWS for the holder of an access key.
func (w *world) as(access string) aws.Config {
	config := w.front.Config(access)
	config.Credentials = credentials.NewStaticCredentialsProvider(access, "test", "")
	return config
}

// lie takes the place of a vault's process, with its keys but other evidence.
func (w *world) lie(name string, machine attest.Machine, access string) (stop func()) {
	GinkgoHelper()
	p := w.people[name]
	config := w.front.Config(access)
	config.Credentials = credentials.NewStaticCredentialsProvider(access, "test", "")
	liar := &executor.Vault{Node: p.node, Machine: machine, Config: w.as(access), HTTP: http.DefaultClient, Outside: http.DefaultClient, Log: slog.New(slog.NewTextHandler(GinkgoWriter, nil))}
	listener := must(net.Listen("tcp", strings.TrimPrefix(p.member.URL, "http://")))
	server := &http.Server{Handler: liar}
	go func() { _ = server.Serve(listener) }()
	return func() { Expect(server.Close()).To(Succeed()) }
}

func liarSpecs(ctx context.Context, world func() *world) {
	It("is not believed when it is somewhere else, borrows a machine or repeats itself", func() {
		w := world()
		const name = "acme/acme-aws-2"
		self, other := w.clouds[name], w.clouds["partner/partner-aws"]
		machine := func(c *cloud) device { return device(w.front.URL + "/front/attest?machine=" + c.instance) }
		Eventually(w.failing(ctx, name), patience, "500ms").Should(BeEmpty())
		w.stop(name)

		for reason, lie := range map[string]func() func(){
			"the vault is " + other.Role + " in account " + other.Account: func() func() { return w.lie(name, machine(self), other.access) },
			"and the attestation document of " + other.instance:           func() func() { return w.lie(name, machine(other), self.access) },
			"the attestation document is not for this challenge":          func() func() { return w.lie(name, &replay{Machine: machine(self)}, self.access) },
		} {
			By(reason)
			stop := lie()
			Eventually(func() (string, error) {
				failed, err := w.failing(ctx, name)()
				return failed[policy.CheckIdentity], err
			}, patience, "500ms").Should(ContainSubstring(reason))
			Eventually(w.failing(ctx, name), patience, "500ms").Should(HaveLen(len(policy.Checks)))
			stop()
		}
		w.restart(name)
		Eventually(w.failing(ctx, name), patience, "500ms").Should(BeEmpty())
	})
}
