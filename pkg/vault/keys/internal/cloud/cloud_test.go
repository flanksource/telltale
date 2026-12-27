package cloud_test

import (
	"context"
	"errors"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/connection"
	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault/keys/internal/cloud"
)

func TestCloud(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Key services")
}

// service is a cloud's, without the cloud.
type service struct {
	populated bool
	denied    error
}

func (s *service) Populate(connection.ConnectionContext) error {
	s.populated = true
	return s.denied
}

func (s *service) SecretKeeper(dbcontext.Context) (keeper.Keeper, error) {
	if !s.populated {
		return nil, errors.New("its credentials were not looked up")
	}
	return keeper.NewLocal([32]byte{}), nil
}

var _ = Describe("a cloud's key service", func() {
	It("looks up the credentials first", func() {
		k, err := cloud.Open(context.Background(), "k", &service{})
		Expect(err).NotTo(HaveOccurred())
		Expect(k).NotTo(BeNil())
	})

	It("says which key it was", func() {
		_, err := cloud.Open(context.Background(), "alias/hub", &service{denied: errors.New("no profile")})
		Expect(err).To(MatchError("key alias/hub: no profile"))
	})
})
