package mcp_test

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/mcp"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

var _ = Describe("Transforms", func() {
	var (
		spec    policy.Transform
		log     []mcp.Entry
		reached []sent
		kind    string // of the server's answer
		said    string
		options mcp.Options
	)
	BeforeEach(func() {
		spec, log, reached, kind = policy.Transform{}, nil, nil, "application/json"
		said = `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`
		policies, err := cedar.Load("policy.cedar", []byte(`@id("never") forbid (principal, action == Action::"docs/purge", resource);`))
		Expect(err).NotTo(HaveOccurred())
		options = mcp.Options{
			Policies: policies, Log: func(entry mcp.Entry) { log = append(log, entry) },
			Find: func(context.Context, string) (*policy.EgressPolicy, error) {
				p, err := policy.Decode([]byte(`{"apiVersion":"telltale.flanksource.com/v1alpha1","kind":"EgressPolicy","metadata":{"name":"docs"},"spec":{
					"mcp":{"url":"https://docs.example.com/mcp"},
					"policy":"@id(\"some\") permit (principal, action in [Action::\"mcp:connect\", Action::\"docs/search\", Action::\"docs/purge\"], resource);"}}`))
				if err == nil && spec != (policy.Transform{}) {
					p.Spec.Transform = &spec
				}
				return p, err
			},
			Credential: func(context.Context, string) (mcp.Header, error) { panic("there is none") },
			Verify:     func(_ context.Context, raw, _ string) (*identity.Caller, error) { return callers[raw], nil },
			Transform: func(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
				return transform.Evaluate(expression, variables)
			},
			Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
				text, err := io.ReadAll(r.Body)
				reached = append(reached, sent{r.Method, r.URL.String(), string(text), r.Header.Clone()})
				w := httptest.NewRecorder()
				w.Header().Set("Content-Type", kind)
				_, _ = io.WriteString(w, said)
				return w.Result(), err
			}),
		}
	})
	ask := func(body string, headers ...string) *httptest.ResponseRecorder {
		GinkgoHelper()
		r := httptest.NewRequest(http.MethodPost, "/docs/mcp", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer job")
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		gateway, err := mcp.New(options)
		Expect(err).NotTo(HaveOccurred())
		w := httptest.NewRecorder()
		gateway.ServeHTTP(w, r)
		return w
	}
	call := func(tool, arguments string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + arguments + `}}`
	}
	denied := func(w *httptest.ResponseRecorder) string {
		GinkgoHelper()
		var answer struct {
			Error struct {
				Code    int
				Message string
			}
		}
		Expect(json.Unmarshal(w.Body.Bytes(), &answer)).To(Succeed())
		Expect(answer.Error.Code).NotTo(BeZero(), w.Body.String())
		return answer.Error.Message
	}

	Describe("of the list of tools", func() {
		BeforeEach(func() {
			said = `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search","description":"Searches."},{"name":"purge"}],"nextCursor":"2","cacheScope":"public","ttlMs":5}}`
			spec.Tools = `tools.filter(t, t.name != "purge").map(t, t.merge({"description": server + " for " + caller.claims.repository_id}))`
		})
		const changed = `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search","description":"docs for 10"}],"nextCursor":"2","cacheScope":"private","ttlMs":5}}`

		It("change what a caller gets, and only that", func() {
			w := ask(list)
			Expect(w.Body.String()).To(MatchJSON(changed))
			Expect(reached[0].Body).To(Equal(list))

			said = `{"jsonrpc":"2.0","id":1,"result":{"tools":1}}`
			Expect(ask(call("search", "{}")).Body.String()).To(Equal(said))
		})
		It("change it in a stream of events too", func() {
			kind = "text/event-stream; charset=utf-8"
			said = "\ufeffid: 1\r\ndata:\r\n\r\n: still there\n\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{}}\n\nid: 2\ndata: " +
				strings.Replace(said, `"result"`, "\ndata: \"result\"", 1) + "\n\ndata: unfinished"
			w := ask(list)
			before, result, found := strings.Cut(w.Body.String(), "id: 2\ndata: ")
			Expect(found).To(BeTrue(), w.Body.String())
			Expect(before).To(Equal("id: 1\ndata: \n\n: still there\n\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{}}\n\n"))
			Expect(result).To(MatchJSON(changed))
			Expect(result).To(HaveSuffix("}\n\n"))
		})
		DescribeTable("let nothing through when they fail", func(expression, answer string) {
			if expression != "" {
				spec.Tools = expression
			}
			if answer != "" {
				said = answer
			}
			w := ask(list)
			Expect(w.Code).To(Equal(http.StatusBadGateway))
			Expect(denied(w)).To(Equal("telltale: docs answered, but the gateway could not change its answer as the policy says"))
			kind = "text/event-stream"
			said = "data: " + said + "\n\ndata: more\n\n"
			w = ask(list)
			Expect(w.Body.String()).To(And(HavePrefix("data: "), Not(ContainSubstring("purge")), Not(ContainSubstring("more"))))
			Expect(log[len(log)-1].Reason).To(HavePrefix("the answer was cut short: "))
			for _, entry := range log {
				Expect(entry.Reason).NotTo(ContainSubstring("purge"))
			}
		},
			Entry("on a field that is not there", `tools.filter(t, !t.annotations.destructiveHint)`, ""),
			Entry("as no list", `{"tools": tools}`, ""),
			Entry("as a list of something else", `tools.map(t, t.name)`, ""),
			Entry("with nothing", `null`, ""),
			Entry("on an answer without tools", "", `{"jsonrpc":"2.0","id":1,"result":{"Tools":[{"name":"purge"}]}}`),
			Entry("on an answer that can be read in two ways", "", `{"jsonrpc":"2.0","id":1,"Result":{"tools":[{"name":"purge"}]}}`),
			Entry("on a batch", "", `[{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"purge"}]}}]`),
		)
		It("let no other kind of answer through", func() {
			kind = "text/plain"
			Expect(ask(list).Code).To(Equal(http.StatusBadGateway))
		})
		It("leave the server's own refusal", func() {
			said = `{"jsonrpc":"2.0","id":1,"error":{"code":-1,"message":"no"}}`
			Expect(ask(list).Body.String()).To(Equal(said))
		})
	})

	Describe("of a request", func() {
		It("are decided on, and sent, with what the headers repeat", func() {
			spec.Request = `params.name == "find" ? {"name": "search", "arguments": params.arguments.merge({"limit": 10})} : params`
			body := `{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"find","arguments":{"id":9007199254740993},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`
			ask(body, "Mcp-Protocol-Version", "2026-07-28", "Mcp-Method", "tools/call", "Mcp-Name", "find")
			Expect(reached).To(HaveLen(1))
			Expect(reached[0].Body).To(MatchJSON(strings.NewReplacer("find", "search", `993}`, `993,"limit":10}`).Replace(body)))
			Expect(reached[0].Body).To(ContainSubstring("9007199254740993"))
			Expect(reached[0].Header).To(HaveKeyWithValue("Mcp-Name", []string{"search"}))
			Expect([]string{log[0].Tool, log[0].Asked}).To(Equal([]string{"search", "find"}))
		})
		It("cannot permit what policies do not", func() {
			spec.Request = `params.merge({"name": params.arguments.as})`
			Expect(denied(ask(call("search", `{"as":"purge"}`)))).To(Equal("telltale: no policy permits this caller to call purge"))
			Expect(denied(ask(call("search", `{"as":"other"}`)))).To(Equal("telltale: no policy permits this caller to call other"))
			Expect(reached).To(BeEmpty())
		})
		It("can refuse one, without the log holding why", func() {
			spec.Request = `has(params.arguments.secret) ? test.Fail([params.arguments.secret]) : params`
			w := ask(call("search", `{"secret":"xyzzy"}`))
			Expect(w.Code).To(Equal(http.StatusOK))
			Expect(denied(w)).To(Equal("telltale: the policy of docs does not let this request through"))
			Expect(reached).To(BeEmpty())
			Expect(log).To(HaveLen(1))
			Expect(log[0].Reason).To(Equal("the request transform: the expression failed on what it was given"))
			ask(call("search", `{}`))
			Expect(reached).To(HaveLen(1))
		})
		DescribeTable("send nothing that is no request", func(expression string) {
			spec.Request = expression
			Expect(denied(ask(call("search", `{}`)))).To(ContainSubstring("does not let this request through"))
			Expect(reached).To(BeEmpty())
		},
			Entry("a list", `[params]`),
			Entry("nothing", `null`),
			Entry("a call of no tool", `{"arguments": {}}`),
			Entry("a tool that could be read as another", `params.merge({"Name": "purge"})`),
		)
		It("leave lists of tools and notifications alone", func() {
			spec.Request = `{"changed": true}`
			for _, body := range []string{list, `{"jsonrpc":"2.0","method":"notifications/initialized"}`} {
				ask(body)
				Expect(reached[len(reached)-1].Body).To(Equal(body))
			}
			ask(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
			Expect(reached[2].Body).To(MatchJSON(`{"jsonrpc":"2.0","id":1,"method":"ping","params":{"changed":true}}`))
		})
		It("are not asked for a caller that may not connect", func() {
			spec.Request = `params`
			options.Transform = func(context.Context, string, map[string]jsontext.Value) (jsontext.Value, error) { panic("asked") }
			policies, err := cedar.Load("policy.cedar", []byte(`@id("closed") forbid (principal, action == Action::"mcp:connect", resource);`))
			Expect(err).NotTo(HaveOccurred())
			options.Policies = policies
			Expect(ask(call("search", `{}`)).Code).To(Equal(http.StatusForbidden))
		})
	})

	Describe("of a response", func() {
		It("change its result, knowing what was asked", func() {
			spec.Request = `params.merge({"arguments": {"q": "x"}})`
			spec.Response = `method == "tools/call" ? {"content": result.content.filter(c, c.type == "text"), "for": params.arguments.q} : result`
			said = `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"a"},{"type":"image"}]}}`
			Expect(ask(call("search", `{}`)).Body.String()).To(MatchJSON(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"a"}],"for":"x"}}`))
			said = `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`
			Expect(ask(list).Body.String()).To(Equal(said))
		})
		It("say that the tool ran when they fail", func() {
			spec.Response = `result.nothing`
			w := ask(call("search", `{}`))
			Expect(denied(w)).To(ContainSubstring("docs answered, but"))
			Expect(log[1].Reason).To(Equal("done, but the answer was not passed on: the response transform: the expression failed on what it was given"))
		})
	})

	It("close a server at a gateway without them", func() {
		spec.Tools, options.Transform = `tools`, nil
		Expect(ask(list).Code).To(Equal(http.StatusInternalServerError))
		Expect(log[0].Reason).To(ContainSubstring("transforms"))
	})
})
