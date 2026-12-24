package transform_test

import (
	"encoding/json/jsontext"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/transform"
)

func TestTransform(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Transforms")
}

var given = map[string]jsontext.Value{
	"tools":  jsontext.Value(`[{"name":"run","description":"Runs.","inputSchema":{"type":"object","properties":{"task":{"type":"string"}}}},{"name":"delete","annotations":{"destructiveHint":true}}]`),
	"params": jsontext.Value(`{"name":"run","arguments":{"id":9007199254740993,"cost":0.5,"whole":2.0,"task":"<a&b> 世界","none":null}}`),
}

var _ = DescribeTable("gives the value of an expression", func(expression, value string) {
	Expect(transform.Evaluate(expression, given)).To(MatchJSON(value))
},
	Entry("some of a list", `tools.filter(t, !t.?annotations.?destructiveHint.orValue(false)).map(t, t.name)`, `["run"]`),
	Entry("a changed object", `tools.map(t, t.merge({"description": "Ours."}))[1]`, `{"name":"delete","description":"Ours.","annotations":{"destructiveHint":true}}`),
	Entry("a nested field", `params.merge({"arguments": params.arguments.merge({"keep_alive": false})}).arguments.keep_alive`, `false`),
	Entry("one of gomplate's functions", `math.Add([1, 2])`, `3`),
	Entry("a statement", `let own = {"a": 1}; own.merge({"b": 2})`, `{"a":1,"b":2}`),
)

var _ = It("leaves what it does not change as it was", func() {
	value, err := transform.Evaluate("params", given)
	Expect(err).NotTo(HaveOccurred())
	Expect(string(value)).To(ContainSubstring(`"id":9007199254740993`))
	Expect(string(value)).To(ContainSubstring(`"task":"<a&b> 世界"`))
	Expect(string(value)).To(MatchJSON(string(given["params"])))
})

var _ = DescribeTable("fails, without quoting what it was given", func(expression, reason string) {
	_, err := transform.Evaluate(expression, given)
	Expect(err).To(MatchError(ContainSubstring(reason)))
	Expect(err.Error()).NotTo(ContainSubstring("世界"))
},
	Entry("on a field that is not there", `tools.filter(t, t.annotations.destructiveHint)`, "failed on what it was given"),
	Entry("when told to", `test.Fail([params.arguments.task])`, "failed on what it was given"),
	Entry("on a variable that is not there", `tool`, "undeclared reference"),
	Entry("on a mistake", `tools.filter(`, "unclosed bracket"),
)

var _ = It("refuses a number that it would change", func() {
	_, err := transform.Evaluate("params", map[string]jsontext.Value{"params": jsontext.Value(`{"id":92233720368547758080}`)})
	Expect(err).To(MatchError(ContainSubstring("too large")))
})

var _ = It("checks an expression without anything to give it", func() {
	Expect(transform.Check(`tools.filter(t, t.name != caller.subject)`, []string{"tools", "caller"})).To(Succeed())
	Expect(transform.Check(`tools.filter(t, t.name != caller.subject)`, []string{"tools"})).To(MatchError(ContainSubstring("caller")))
	Expect(transform.Check(`let own = {"a": 1}; own.merge({"b": 2})`, nil)).To(Succeed())
	Expect(transform.Check(`let own = {"a": 1}; own.merge(other)`, nil)).To(MatchError(ContainSubstring("other")))
})
