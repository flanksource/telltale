package appsign

import (
	"context"
	"crypto/sha256"
	"encoding/asn1"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func explicit(value any) asn1.RawValue {
	GinkgoHelper()
	data, err := asn1.Marshal(value)
	Expect(err).NotTo(HaveOccurred())
	return asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: data}
}

// stampFor is what a server answers to a request.
func stampFor(asked timestampRequest, status int) []byte {
	GinkgoHelper()
	info, err := asn1.Marshal(struct {
		Version int
		Policy  asn1.ObjectIdentifier
		Imprint messageImprint
		Serial  int
		At      time.Time `asn1:"generalized"`
		Nonce   *big.Int
	}{1, oidData, asked.Imprint, 7, time.Now().UTC(), asked.Nonce})
	Expect(err).NotTo(HaveOccurred())
	token := contentInfo{oidSignedData, explicit(struct {
		Version    int
		Algorithms []int `asn1:"set"`
		Content    contentInfo
	}{3, nil, contentInfo{oidTimestamp, explicit(info)}})}
	answer, err := asn1.Marshal(struct {
		Status struct{ Status int }
		Token  contentInfo
	}{struct{ Status int }{status}, token})
	Expect(err).NotTo(HaveOccurred())
	return answer
}

var _ = DescribeTable("asking a server for the time", func(ctx context.Context, change func(*timestampRequest), status int, message string) {
	signature := []byte("a signature")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer GinkgoRecover()
		body, err := io.ReadAll(r.Body)
		Expect(err).NotTo(HaveOccurred())
		var asked timestampRequest
		_, err = asn1.Unmarshal(body, &asked)
		Expect(err).NotTo(HaveOccurred())
		digest := sha256.Sum256(signature)
		Expect(asked.Imprint.Digest).To(Equal(digest[:]))
		change(&asked)
		_, err = w.Write(stampFor(asked, status))
		Expect(err).NotTo(HaveOccurred())
	}))
	defer server.Close()
	token, err := StampWith(server.Client(), server.URL)(ctx, signature)
	if message != "" {
		Expect(err).To(MatchError(ContainSubstring(message)))
		return
	}
	Expect(err).NotTo(HaveOccurred())
	Expect(token).NotTo(BeEmpty())
},
	Entry("takes one of this signature", func(*timestampRequest) {}, 0, ""),
	Entry("refuses one of another signature", func(r *timestampRequest) { r.Imprint.Digest = make([]byte, 32) }, 0, "something else"),
	Entry("refuses one that was made before", func(r *timestampRequest) { r.Nonce = big.NewInt(1) }, 0, "something else"),
	Entry("tells that there is none", func(*timestampRequest) {}, 2, "status 2"),
)
