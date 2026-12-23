package connections_test

import (
	"testing"

	"github.com/flanksource/commons-db/models"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/egress"
)

func TestConnections(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Egress connections")
}

var _ = It("knows connections by the types commons-db stores", func() {
	// commons-db has no cloudflare connection yet; the gateway makes its own.
	Expect(egress.Types()).To(ConsistOf("cloudflare",
		models.ConnectionTypeHTTP, models.ConnectionTypeGithub, models.ConnectionTypeAnthropic, models.ConnectionTypeOpenAI))
})
