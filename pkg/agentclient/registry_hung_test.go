package agentclient_test

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/agentclient"
	telltale "github.com/flanksource/telltale/sdk"
	"github.com/flanksource/telltale/sdk/protocol"
)

var _ = Describe("discovery with an unresponsive agent", func() {
	It("discovers the healthy agent and fails only a lookup of the hung pid", func() {
		dir := GinkgoT().TempDir()
		server, err := telltale.Start(telltale.Options{ConfigDir: dir, Listen: "tcp"})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(server.Close()).To(Succeed()) })

		hung, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(hung.Close()).To(Succeed()) })
		go func() {
			for {
				conn, err := hung.Accept()
				if err != nil {
					return
				}
				DeferCleanup(func() { _ = conn.Close() })
			}
		}()
		hungPID := os.Getppid()
		agentsDir := filepath.Join(dir, "telltale", "agents")
		data, err := json.Marshal(protocol.Endpoint{PID: hungPID, Addr: hung.Addr().String(), Token: "unused", Started: time.Now().Add(-time.Hour)})
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(agentsDir, strconv.Itoa(hungPID)+".json"), data, 0o600)).To(Succeed())

		registry := agentclient.NewRegistry()
		registry.Dir = agentsDir
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		DeferCleanup(cancel)

		Expect(registry.Discover(ctx, "")).To(Succeed())
		healthy := registry.ByPID(os.Getpid())
		Expect(healthy).NotTo(BeNil())
		DeferCleanup(func() { Expect(healthy.Close()).To(Succeed()) })
		Expect(registry.ByPID(hungPID)).To(BeNil())

		agent, err := registry.Lookup(context.Background(), strconv.Itoa(os.Getpid()), agentclient.Want{})
		Expect(err).NotTo(HaveOccurred())
		Expect(agent).To(Equal(healthy))

		lookupCtx, lookupCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		DeferCleanup(lookupCancel)
		_, err = registry.Lookup(lookupCtx, strconv.Itoa(hungPID), agentclient.Want{})
		Expect(err).To(MatchError(ContainSubstring("discover pid " + strconv.Itoa(hungPID))))
	})
})
