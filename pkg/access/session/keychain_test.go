package session_test

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access/session"
)

var _ = Describe("the macOS keychain", func() {
	var secrets session.Secrets

	BeforeEach(func() {
		if runtime.GOOS != "darwin" {
			Skip("there is no keychain")
		}
		// One of its own, never the user's.
		file := filepath.Join(GinkgoT().TempDir(), "spec.keychain")
		for _, args := range [][]string{{"create-keychain", "-p", "spec", file}, {"unlock-keychain", "-p", "spec", file}} {
			Expect(exec.Command("/usr/bin/security", args...).Run()).To(Succeed())
		}
		DeferCleanup(func() { Expect(exec.Command("/usr/bin/security", "delete-keychain", file).Run()).To(Succeed()) })
		secrets = session.Keychain{File: file}
	})

	It("keeps a secret, and the newer one", func() {
		Expect(secrets.Load()).To(BeNil())
		for _, secret := range []string{`{"a":"b c\n\"'"}`, strings.Repeat("x", 2000)} {
			Expect(secrets.Save([]byte(secret))).To(Succeed())
			Expect(secrets.Load()).To(Equal([]byte(secret)))
		}
	})

	It("says how to get rid of an item that is damaged, and not what is in it", func() {
		Expect(exec.Command("/usr/bin/security", "add-generic-password", "-a", "session", "-s", "telltale-access", "-w", "not base64!", secrets.(session.Keychain).File).Run()).To(Succeed())
		_, err := secrets.Load()
		Expect(err).To(MatchError(And(ContainSubstring("security delete-generic-password -s telltale-access"), Not(ContainSubstring("base64")))))
	})

	It("refuses one that security would cut and print", func() {
		err := secrets.Save([]byte(strings.Repeat("x", 4000)))
		Expect(err).To(MatchError(ContainSubstring("too long")))
		Expect(err.Error()).NotTo(ContainSubstring("eHh4"))
	})
})
