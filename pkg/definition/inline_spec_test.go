package definition_test

import (
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale"
	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

var _ = Describe("an ad-hoc capture through an agent", func() {
	agent := target.Target{Seam: target.Agent, Selector: map[string]string{"service.name": "example"}}

	DescribeTable("lands in the one list that takes it, a preset group's only when no other does",
		func(kind string, params map[string]any, list string) {
			_, pointers, fields := definition.Inline([]telltale.RequestedCapture{{Kind: kind, Pointer: "/traces/" + kind, Params: params, Target: agent, Seam: target.Agent}}, definition.Options{})
			Expect(fields).To(BeEmpty())
			Expect(pointers).To(Equal(map[string]string{"/spec/collect/" + list + "/0": "/traces/" + kind}))
		},
		Entry("http, which collect.go also arms", "http", map[string]any{"features": []any{"http"}}, "go/http"),
		Entry("exec, which collect.go also arms", "exec", map[string]any{"name": "git"}, "go/exec"),
		Entry("entity, which only the clicky preset arms", "entity", map[string]any{"entity": "widget"}, "clicky/entity"),
		Entry("task, which only the clicky preset arms", "task", map[string]any{"name": "deploy *"}, "clicky/task"),
		Entry("filtered logs without a level change", "logs", map[string]any{"minLevel": "warn"}, "go/logs"),
	)

	It("arms temporary logger levels only with explicit mutation permission", func() {
		capture := telltale.RequestedCapture{
			Kind: "logs", Pointer: "/traces/logs", Seam: target.Agent, Target: agent,
			Params: map[string]any{"levels": map[string]any{"root": "debug"}, "minLevel": "debug"},
		}
		_, _, fields := definition.Inline([]telltale.RequestedCapture{capture}, definition.Options{})
		Expect(fields).To(HaveExactElements(telltale.FieldError{InstancePath: "/traces/logs", Message: "levels requires target.allowMutation to change the agent's log levels"}))

		capture.Target.AllowMutation = true
		def, pointers, fields := definition.Inline([]telltale.RequestedCapture{capture}, definition.Options{})
		Expect(fields).To(BeEmpty())
		Expect(pointers).To(Equal(map[string]string{"/spec/instrument/go/logs/0": "/traces/logs"}))
		specs, err := definition.Specs(def, definition.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(specs).To(HaveExactElements(HaveField("Params", MatchJSON(`{
			"levels":{"root":"debug"},"minLevel":"debug",
			"target":{"seam":"agent","selector":{"service.name":"example"},"allowMutation":true}
		}`))))
	})

	It("maps each of a kind's captures to its own entry and request element", func() {
		capture := func(index int, executable string) telltale.RequestedCapture {
			return telltale.RequestedCapture{Kind: "exec", Pointer: "/traces/exec/" + strconv.Itoa(index), Params: map[string]any{"name": executable}, Target: agent, Seam: target.Agent}
		}
		def, pointers, fields := definition.Inline([]telltale.RequestedCapture{capture(0, "git"), capture(1, "make")}, definition.Options{})
		Expect(fields).To(BeEmpty())
		Expect(def.Spec.Collect.Go.Exec).To(HaveExactElements(HaveField("Executable", "git"), HaveField("Executable", "make")))
		Expect(pointers).To(Equal(map[string]string{"/spec/collect/go/exec/0": "/traces/exec/0", "/spec/collect/go/exec/1": "/traces/exec/1"}))
	})

	It("selects JVM instrumentation when a shared agent probe is allowed to mutate", func() {
		mutable := agent
		mutable.AllowMutation = true
		_, pointers, fields := definition.Inline([]telltale.RequestedCapture{{Kind: "http", Pointer: "/traces/http", Params: map[string]any{"features": []any{"http"}}, Target: mutable, Seam: target.Agent}}, definition.Options{})
		Expect(fields).To(BeEmpty())
		Expect(pointers).To(Equal(map[string]string{"/spec/instrument/jvm/http/0": "/traces/http"}))
	})
})
