package decode

import (
	"testing"
	"time"

	"github.com/grafana/jfr-parser/parser"
	"github.com/grafana/jfr-parser/parser/types"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestDecode(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "JFR Decode Suite")
}

var _ = Describe("an event's stack", func() {
	const empty, missing = types.StackTraceRef(22), types.StackTraceRef(23)
	var d *decoder
	BeforeEach(func() {
		d = &decoder{
			parser:     &parser.Parser{Stacktrace: types.StackTraceList{IDMap: map[types.StackTraceRef]uint32{empty: 0}, StackTrace: []types.StackTrace{{}}}},
			aggregates: map[key]*aggregate{},
		}
		Expect(d.enterChunk(parser.ChunkHeader{StartNanos: uint64(time.Hour), TicksPerSecond: uint64(time.Second)})).To(Succeed())
	})

	It("is no stack when its trace has no frames, as when it has no trace", func() {
		Expect(d.add(occurrence{event: EventAlloc, stack: empty, samples: 1, value: 64})).To(Succeed())
		Expect(d.add(occurrence{event: EventAlloc, stack: 0, samples: 1, value: 8})).To(Succeed())
		profile := d.profile()
		Expect(profile.Counts).To(Equal(map[string]int64{EventAlloc: 2}))
		Expect(profile.Samples).To(ConsistOf(And(HaveField("Stack", noStack), HaveField("Samples", int64(2)), HaveField("Value", int64(72)))))
	})

	It("is an error when the recording does not hold its trace", func() {
		Expect(d.add(occurrence{event: EventAlloc, stack: missing, samples: 1})).To(MatchError(ContainSubstring("stack trace 23 is not in its chunk's constant pool")))
	})
})
