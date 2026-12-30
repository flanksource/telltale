package release_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"os"
	"path/filepath"
)

func writeEmbedFixtures(directory string) {
	GinkgoHelper()
	Expect(os.MkdirAll(filepath.Join(directory, "webapp/hubpage/dist"), 0755)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(directory, "webapp/hubpage/dist/hub.html"), []byte("<html>The page of the hub</html>"), 0644)).To(Succeed())
	Expect(os.MkdirAll(filepath.Join(directory, "pkg/agentinstall/java/assets"), 0755)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(directory, "pkg/agentinstall/java/assets/telltale-agent.jar"), []byte("verified-agent-fixture"), 0644)).To(Succeed())
}
