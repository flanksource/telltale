package awsfront_test

import (
	"compress/gzip"
	"context"
	"crypto/x509"
	"io"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/vaulttest/awsfront"
)

func unpack(ctx context.Context, front *awsfront.Front, name string) []byte {
	GinkgoHelper()
	object, err := front.S3(account).GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("acme-logs"), Key: &name})
	Expect(err).NotTo(HaveOccurred())
	defer func() { Expect(object.Body.Close()).To(Succeed()) }()
	reader, err := gzip.NewReader(object.Body)
	Expect(err).NotTo(HaveOccurred())
	text, err := io.ReadAll(reader)
	Expect(err).NotTo(HaveOccurred())
	return text
}

func certificatePool(encoded []byte) *x509.CertPool {
	GinkgoHelper()
	pool := x509.NewCertPool()
	Expect(pool.AppendCertsFromPEM(encoded)).To(BeTrue())
	return pool
}
