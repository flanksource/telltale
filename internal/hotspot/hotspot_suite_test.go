package hotspot

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestHotspot(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Hotspot Suite")
}
