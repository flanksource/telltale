package server

import (
	"context"
	"io"
	"net/http"
	"net/url"

	"github.com/flanksource/telltale"
	"github.com/flanksource/telltale/pkg/datadir"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
)

var _ = Describe("the names a local server answers to", func() {
	It("refuses to start with what is not a name", func() {
		err := Run(context.Background(), Options{Root: &cobra.Command{}, DataDir: GinkgoT().TempDir(), ConfigDirs: []datadir.ConfigDir{{}}, AllowedHosts: []string{"https://telltale.example.com"}})
		Expect(err).To(MatchError(ContainSubstring("--allowed-host")))
	})

	It("keeps other sites from the viewer of a run", func() {
		dataDir := GinkgoT().TempDir()
		run, err := telltale.Start(context.Background(), telltale.StartOptions{DataDir: dataDir, Command: []string{"true"}})
		Expect(err).NotTo(HaveOccurred())
		_, err = run.Wait()
		Expect(err).NotTo(HaveOccurred())
		viewer, err := StartViewer(ViewerOptions{DataDir: dataDir, RunIDs: []string{run.ID()}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(viewer.Close(context.Background())).To(Succeed()) })
		address, err := url.Parse(viewer.URL)
		Expect(err).NotTo(HaveOccurred())
		for host, status := range map[string]int{address.Host: http.StatusOK, "attacker.example:" + address.Port(): http.StatusForbidden} {
			request, err := http.NewRequest(http.MethodGet, "http://"+address.Host+TracesMount, nil)
			Expect(err).NotTo(HaveOccurred())
			request.Host = host
			response, err := http.DefaultClient.Do(request)
			Expect(err).NotTo(HaveOccurred())
			_, _ = io.Copy(io.Discard, response.Body)
			Expect(response.Body.Close()).To(Succeed())
			Expect(response.StatusCode).To(Equal(status), host)
		}
	})
})
