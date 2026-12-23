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
	Expect(egress.Types()).To(ConsistOf(
		models.ConnectionTypeHTTP, models.ConnectionTypeGithub, models.ConnectionTypeAnthropic, models.ConnectionTypeOpenAI))
})
