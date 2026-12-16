package logs

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/models"
	"github.com/flanksource/commons-db/types"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("GCP Cloud Logging source", func() {
	It("reads log entries using a configured connection", func() {
		token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"access_token":"example-token","token_type":"Bearer","expires_in":3600}`)
		}))
		DeferCleanup(token.Close)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"entries":[{"timestamp":%q,"textPayload":"gcp history"}]}`, time.Now().UTC().Format(time.RFC3339Nano))
		}))
		DeferCleanup(server.Close)
		credentials := fmt.Sprintf(`{"type":"authorized_user","client_id":"example","client_secret":"example","refresh_token":"example","token_uri":%q}`, token.URL)
		ctx := dbcontext.New().WithConnectionResolver(func(_ dbcontext.Context, _ string) (*models.Connection, error) {
			return &models.Connection{Name: "gcp", Type: models.ConnectionTypeGCP, URL: server.URL, Certificate: credentials, Properties: types.JSONStringMap{"project": "example"}}, nil
		})
		var records []Log
		err := followCloud(ctx, Options{Backend: "gcpcloudlogging", Connection: "connection://gcp"}, func(row Log) error { records = append(records, row); return nil })
		Expect(err).NotTo(HaveOccurred())
		Expect(records).To(HaveLen(1))
		Expect(records[0].Message).To(Equal("gcp history"))
		Expect(records[0].Resource).To(HaveKeyWithValue("cloud.provider", "gcp"))
	})
})
