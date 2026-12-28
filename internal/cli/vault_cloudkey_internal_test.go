package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	cloudgcp "github.com/flanksource/commons-db/cloud/gcp"

	"github.com/flanksource/telltale/pkg/vault/vaulttest/kmsfront"
)

var _ = Describe("telltale vault keys for a service or job", func() {
	const role = "arn:aws:iam::111111111111:role/deploy"
	const ring = "projects/acme/locations/europe-west1/keyRings/telltale"
	var front *kmsfront.Front
	run := func(args ...string) (stdout, stderr string, err error) {
		cmd := newVaultCommand()
		var out, problems bytes.Buffer
		cmd.SetArgs(append([]string{"--identity", filepath.Join(GinkgoT().TempDir(), "id.yaml"), "keys"}, args...))
		cmd.SetIn(strings.NewReader(""))
		cmd.SetOut(&out)
		cmd.SetErr(&problems)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		err = cmd.Execute()
		return out.String(), problems.String(), err
	}

	BeforeEach(func() {
		var end func()
		front, end = kmsfront.New()
		DeferCleanup(end)
		// Nothing of this machine's own accounts is used.
		for name, value := range map[string]string{
			"AWS_ENDPOINT_URL": front.URL, "AWS_ACCESS_KEY_ID": "a", "AWS_SECRET_ACCESS_KEY": "b", "AWS_SESSION_TOKEN": "", "AWS_PROFILE": "",
			"AWS_REGION": "eu-west-1", "AWS_CONFIG_FILE": "/dev/null", "AWS_SHARED_CREDENTIALS_FILE": "/dev/null",
		} {
			GinkgoT().Setenv(name, value)
		}
		before := gcpKMS
		DeferCleanup(func() { gcpKMS = before })
		gcpKMS = func(context.Context) (*cloudgcp.KMSClient, error) {
			return cloudgcp.NewKMSClient(cloudgcp.Options{Endpoint: front.URL})
		}
	})

	It("only shows what it takes, and makes it with --apply", func() {
		args := []string{"--in", "aws-kms", "--name", "acme/deploy", "--allow", role}
		stdout, stderr, err := run(args...)
		Expect(err).NotTo(HaveOccurred())
		Expect(stdout).To(BeEmpty())
		Expect(stderr).To(And(ContainSubstring("In account 111111111111, region eu-west-1:"), ContainSubstring("Let "+role+" use it, and nobody else"), ContainSubstring("Nothing was changed. Add --apply to make this.")))
		Expect(front.Calls()).NotTo(ContainElement("CreateKey"))

		stdout, _, err = run(append(args, "--apply")...)
		Expect(err).NotTo(HaveOccurred())
		Expect(stdout).To(MatchRegexp(`(?s)^key:\n  awsKMS:\n    keyID: arn:aws:kms:eu-west-1:111111111111:key/\S+\n    region: eu-west-1\nsignKey: \S+\n$`))

		again, stderr, err := run(args...)
		Expect(err).NotTo(HaveOccurred())
		Expect(again).To(Equal(stdout), "a second run needs no --apply, since it makes nothing")
		Expect(stderr).To(ContainSubstring("The key is there already"))
	})

	It("does the same in Google Cloud", func() {
		stdout, stderr, err := run("--in", "gcp-kms", "--name", "acme/deploy", "--key-ring", ring, "--allow", "serviceAccount:d@acme.iam.gserviceaccount.com", "--apply")
		Expect(err).NotTo(HaveOccurred())
		Expect(stderr).To(ContainSubstring("Google Cloud never deletes a key"))
		Expect(stdout).To(MatchRegexp(`(?s)^key:\n  gcpKMS:\n    keyID: ` + ring + `/cryptoKeys/acme-deploy/cryptoKeyVersions/1\nsignKey: \S+\n$`))
	})

	It("makes a key to store with, which has nothing to enrol", func() {
		stdout, stderr, err := run("--in", "aws-kms", "--name", "acme/ledger", "--for", "storage", "--allow", role, "--apply")
		Expect(err).NotTo(HaveOccurred())
		Expect(stdout).NotTo(ContainSubstring("signKey"))
		Expect(stderr).NotTo(ContainSubstring("Enrol"))
	})

	DescribeTable("refuses", func(why string, args ...string) {
		_, _, err := run(args...)
		Expect(err).To(MatchError(ContainSubstring(why)))
		Expect(front.Calls()).To(BeEmpty())
	},
		Entry("a finger", "--touch-id is for keys of a person", "--in", "aws-kms", "--touch-id"),
		Entry("files", "--from is for keys of a person", "--in", "gcp-kms", "--from", "x"),
		Entry("a directory", "has no directory", "--in", "aws-kms", "keys"),
		Entry("the options of a cloud for a person", "--name is for --in aws-kms or --in gcp-kms", "--in", "keychain", "--name", "acme/alice"),
		Entry("a key ring in AWS", "--key-ring is for --in gcp-kms", "--in", "aws-kms", "--name", "a/b", "--allow", role, "--key-ring", ring),
		Entry("a region in Google Cloud", "--region is for --in aws-kms", "--in", "gcp-kms", "--region", "x"),
		Entry("no key ring in Google Cloud", "needs its key ring", "--in", "gcp-kms", "--name", "a/b", "--allow", "user:a@b.c"),
		Entry("another use", `not for "fun"`, "--in", "aws-kms", "--name", "a/b", "--allow", role, "--for", "fun"),
	)

	It("is not where the keys of a person go", func() {
		cmd := newVaultCommand()
		cmd.SetArgs([]string{"--identity", filepath.Join(GinkgoT().TempDir(), "id.yaml"), "init", "--in", "aws-kms"})
		cmd.SetIn(strings.NewReader(""))
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		Expect(cmd.Execute()).To(MatchError(ContainSubstring("is for a service or job")))
	})
})
