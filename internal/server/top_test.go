package server_test

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/flanksource/telltale/internal/server"
	"github.com/flanksource/telltale/pkg/tracing/groups"
	"github.com/flanksource/telltale/pkg/tracing/process"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the live process groups", func() {
	var top *server.TopHandler

	BeforeEach(func() {
		top = server.NewTopHandler()
		DeferCleanup(top.Close)
	})

	get := func(method, target string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		top.ServeHTTP(response, httptest.NewRequest(method, target, nil))
		return response
	}

	It("serves the host's latest frame, every program's group included with all=true", func() {
		response := get(http.MethodGet, server.TopMount+"?all=true")

		Expect(response.Code).To(Equal(http.StatusOK), response.Body.String())
		Expect(response.Header().Get("Cache-Control")).To(Equal("no-store"))
		var frame groups.Frame
		Expect(json.Unmarshal(response.Body.Bytes(), &frame)).To(Succeed())
		Expect(frame.Tick).To(BeNumerically(">=", 1))
		Expect(frame.Groups).To(ContainElement(HaveField("Kind", groups.KindOther)))
	})

	It("serves the processes running a program, and a process with those under it, with the host's use", func() {
		var byName, byPID server.TopProcesses
		self := filepath.Base(os.Args[0])
		response := get(http.MethodGet, server.TopProcessesPath+"?all=true&name="+url.QueryEscape(self))
		Expect(response.Code).To(Equal(http.StatusOK), response.Body.String())
		Expect(json.Unmarshal(response.Body.Bytes(), &byName)).To(Succeed())
		Expect(byName.Host).NotTo(BeNil())
		Expect(byName.Processes).To(ContainElement(HaveField("PID", os.Getpid())))
		Expect(byName.Processes).To(HaveEach(HaveField("Name", self)))

		response = get(http.MethodGet, server.TopProcessesPath+"?pid=1&all=true")
		Expect(response.Code).To(Equal(http.StatusOK), response.Body.String())
		Expect(json.Unmarshal(response.Body.Bytes(), &byPID)).To(Succeed())
		Expect(byPID.Processes).To(ContainElement(HaveField("PID", 1)))
		Expect(len(byPID.Processes)).To(BeNumerically(">", 1), "pid 1's subtree is every process")
	})

	It("serves the processes whose name, command or pid holds a search text", func() {
		var byText, byDigits server.TopProcesses
		self := filepath.Base(os.Args[0])
		response := get(http.MethodGet, server.TopProcessesPath+"?all=true&q="+url.QueryEscape(strings.ToUpper(self)))
		Expect(response.Code).To(Equal(http.StatusOK), response.Body.String())
		Expect(json.Unmarshal(response.Body.Bytes(), &byText)).To(Succeed())
		Expect(byText.Processes).To(ContainElement(HaveField("PID", os.Getpid())))

		response = get(http.MethodGet, server.TopProcessesPath+"?all=true&q="+strconv.Itoa(os.Getpid()))
		Expect(response.Code).To(Equal(http.StatusOK), response.Body.String())
		Expect(json.Unmarshal(response.Body.Bytes(), &byDigits)).To(Succeed())
		Expect(byDigits.Processes).To(ContainElement(HaveField("PID", os.Getpid())))
	})

	It("serves a listed process's header without its descriptors, and its open files a page at a time", func() {
		self := strconv.Itoa(os.Getpid())
		response := get(http.MethodGet, server.TopFacetsPath+"?all=true&pid="+self)
		Expect(response.Code).To(Equal(http.StatusOK), response.Body.String())
		var header map[string]any
		Expect(json.Unmarshal(response.Body.Bytes(), &header)).To(Succeed())
		Expect(header).To(HaveKeyWithValue("pid", BeNumerically("==", os.Getpid())))
		Expect(header).To(HaveKeyWithValue("environment", Not(BeEmpty())))
		Expect(header).NotTo(HaveKey("descriptors"))

		response = get(http.MethodGet, server.TopFacetsPath+"?all=true&pid="+self+"&facet="+process.FacetOpenFiles+"&offset=1&limit=2")
		Expect(response.Code).To(Equal(http.StatusOK), response.Body.String())
		var page groups.FacetPage
		Expect(json.Unmarshal(response.Body.Bytes(), &page)).To(Succeed())
		Expect(page.Facet).To(Equal(process.FacetOpenFiles))
		Expect(page.Offset).To(Equal(1))
		Expect(page.Total).To(BeNumerically(">", 3), "a test binary holds more than three open files")
		Expect(page.Rows).To(HaveLen(2))
	})

	It("streams a process's descriptors as a reset and pages ending complete, and ends the stream after one reading with once=1", func(ctx SpecContext) {
		live := httptest.NewServer(top)
		DeferCleanup(live.Close)
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, live.URL+server.TopFacetsPath+"?all=true&follow=1&once=1&pid="+strconv.Itoa(os.Getpid()), nil)
		Expect(err).NotTo(HaveOccurred())
		response, err := http.DefaultClient.Do(request)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(response.Body.Close)
		Expect(response.Header.Get("Content-Type")).To(HavePrefix("text/event-stream"))

		var frames []groups.FacetFrame
		var events []string
		scanner := bufio.NewScanner(response.Body)
		scanner.Buffer(make([]byte, 1<<20), 16<<20)
		for scanner.Scan() {
			line := scanner.Text()
			if name, ok := strings.CutPrefix(line, "event: "); ok {
				events = append(events, name)
			}
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok || !strings.HasPrefix(data, `{"op"`) {
				continue
			}
			var frame groups.FacetFrame
			Expect(json.Unmarshal([]byte(data), &frame)).To(Succeed())
			frames = append(frames, frame)
		}
		Expect(scanner.Err()).NotTo(HaveOccurred())

		Expect(events).To(ContainElement("end"), "once=1 ends the stream rather than following")
		Expect(frames).NotTo(BeEmpty())
		Expect(frames[0].Op).To(Equal(groups.FacetFrameReset))
		Expect(frames[0].Header).NotTo(BeNil())
		Expect(frames[len(frames)-1].Complete).To(BeTrue())
		received := 0
		for _, frame := range frames {
			received += len(frame.Rows[process.FacetOpenFiles])
		}
		Expect(received).To(Equal(frames[0].Counts[process.FacetOpenFiles]))
	})

	DescribeTable("refuses what it cannot serve",
		func(method, target string, status int, says string) {
			response := get(method, target)
			Expect(response.Code).To(Equal(status))
			Expect(response.Body.String()).To(ContainSubstring(says))
		},
		Entry("a flag that is no boolean", http.MethodGet, server.TopMount+"?all=maybe", http.StatusBadRequest, `all="maybe"`),
		Entry("a write", http.MethodPost, server.TopMount, http.StatusMethodNotAllowed, "method not allowed"),
		Entry("processes of neither a program nor a process", http.MethodGet, server.TopProcessesPath, http.StatusBadRequest, "one of them"),
		Entry("processes of both", http.MethodGet, server.TopProcessesPath+"?name=go&pid=1", http.StatusBadRequest, "one of them"),
		Entry("processes of a program and a search", http.MethodGet, server.TopProcessesPath+"?name=go&q=go", http.StatusBadRequest, "one of them"),
		Entry("a pid that is no process id", http.MethodGet, server.TopProcessesPath+"?pid=x", http.StatusBadRequest, `pid="x"`),
		Entry("facets of no process", http.MethodGet, server.TopFacetsPath, http.StatusBadRequest, `pid=""`),
		Entry("facets of a process the latest frame did not list", http.MethodGet, server.TopFacetsPath+"?pid=4194304", http.StatusNotFound, "not listed"),
		Entry("a page of no facet", http.MethodGet, server.TopFacetsPath+"?pid=1&all=true&facet=acme", http.StatusBadRequest, `facet="acme"`),
		Entry("a page of a negative offset", http.MethodGet, server.TopFacetsPath+"?pid=1&all=true&facet=openFiles&offset=-1", http.StatusBadRequest, `offset="-1"`),
		Entry("a page too large", http.MethodGet, server.TopFacetsPath+"?pid=1&all=true&facet=openFiles&limit=10001", http.StatusBadRequest, "more than 10000"),
	)
})
