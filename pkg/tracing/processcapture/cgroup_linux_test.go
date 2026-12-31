package processcapture_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/process"
	"github.com/flanksource/telltale/pkg/tracing/processcapture"
	"github.com/flanksource/telltale/pkg/tracing/target"
	"github.com/flanksource/telltale/pkg/tracing/tracingtest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func inCgroup(dir, script string) *exec.Cmd {
	GinkgoHelper()
	group, err := os.Open(dir)
	Expect(err).NotTo(HaveOccurred())
	defer func() { Expect(group.Close()).To(Succeed()) }()
	command := exec.Command("sh", "-c", script)
	command.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(group.Fd())}
	Expect(command.Start()).To(Succeed())
	return command
}

var _ = Describe("a capture of a live cgroup", func() {
	It("holds a process that left its parent and none from outside, and outlives the first one and the group", func() {
		dir := filepath.Join("/sys/fs/cgroup", fmt.Sprintf("telltale-spec-%d", os.Getpid()))
		if err := os.Mkdir(dir, 0o755); err != nil {
			Expect(os.Getenv("TELLTALE_REQUIRE_CGROUP")).To(BeEmpty(), "the spec must run here: %v", err)
			Skip("only root on a host with cgroup v2 may make a cgroup: " + err.Error())
		}
		killed := func() { _ = os.WriteFile(filepath.Join(dir, "cgroup.kill"), []byte("1"), 0) }
		DeferCleanup(func() { killed(); _ = os.Remove(dir) })
		outside := exec.Command("sleep", "6103")
		Expect(outside.Start()).To(Succeed())
		DeferCleanup(func() { _ = outside.Process.Kill(); _ = outside.Wait() })
		first := inCgroup(dir, "(setsid sleep 6101 &); sleep 2; exit 0")

		env := tracingtest.NewEnv(map[string]tracing.TracePlugin{processcapture.Kind: processcapture.NewKind(process.NewSampler(), processcapture.KindOptions{PIDs: target.Cgroup(dir).PIDs})})
		session := env.Start(processcapture.Kind, `{"interval":"250ms","facets":["files","sockets","connections"]}`)
		tracingtest.Running(session)
		stream := session.Snapshot().Events.Stream
		byCommand := func() map[string]processcapture.Identity {
			found := map[string]processcapture.Identity{}
			Expect(env.Results.Backend.Scan(context.Background(), stream, 0, func(_ int64, row recordstore.Row) error {
				encoded, err := json.Marshal(row)
				Expect(err).NotTo(HaveOccurred())
				var identity processcapture.Identity
				Expect(json.Unmarshal(encoded, &identity)).To(Succeed())
				found[identity.Command] = identity
				return nil
			})).To(Succeed())
			return found
		}
		Eventually(byCommand, 5*time.Second).Should(HaveKey("sleep 6101"))
		Expect(first.Wait()).To(Succeed())
		ended := time.Now()
		firstCommand := "sh -c (setsid sleep 6101 &); sleep 2; exit 0"
		Eventually(func() *time.Time { return byCommand()[firstCommand].ExitedAt }, 5*time.Second).Should(HaveValue(BeTemporally("~", ended, 2*time.Second)))
		Consistently(session.Snapshot, time.Second).Should(HaveField("State", query.SessionRunning))
		Expect(byCommand()["sleep 6101"].ExitedAt).To(BeNil())
		Expect(byCommand()).NotTo(HaveKey("sleep 6103"))

		killed()
		Eventually(func() *time.Time { return byCommand()["sleep 6101"].ExitedAt }, 5*time.Second).ShouldNot(BeNil())
		Eventually(func() error { return os.Remove(dir) }, 5*time.Second).Should(Succeed())
		Consistently(session.Snapshot, time.Second).Should(HaveField("State", query.SessionRunning))
		session.Stop("test")
		Expect(tracingtest.Ended(session).Error).To(BeEmpty())
	})
})
