package cloudflare_test

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
)

type part struct{ name, filename, kind, text string }

func form(parts ...part) (string, []byte) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, p := range parts {
		header := map[string][]string{"Content-Disposition": {`form-data; name="` + p.name + `"`}}
		if p.filename != "" {
			header["Content-Disposition"] = []string{multipart.FileContentDisposition(p.name, p.filename)}
		}
		if p.kind != "" {
			header["Content-Type"] = []string{p.kind}
		}
		to, err := writer.CreatePart(header)
		Expect(err).NotTo(HaveOccurred())
		_, err = io.WriteString(to, p.text)
		Expect(err).NotTo(HaveOccurred())
	}
	Expect(writer.Close()).To(Succeed())
	return writer.FormDataContentType(), body.Bytes()
}

func parts(r *http.Request) []part {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	Expect(err).NotTo(HaveOccurred())
	reader := multipart.NewReader(r.Body, params["boundary"])
	var found []part
	for {
		p, err := reader.NextRawPart()
		if err == io.EOF {
			return found
		}
		Expect(err).NotTo(HaveOccurred())
		text, err := io.ReadAll(p)
		Expect(err).NotTo(HaveOccurred())
		_, disposition, _ := mime.ParseMediaType(p.Header.Get("Content-Disposition"))
		found = append(found, part{disposition["name"], disposition["filename"], p.Header.Get("Content-Type"), string(text)})
	}
}

// endless is a body that must not be read to its end.
type endless struct{ read int }

func (e *endless) Read(p []byte) (int, error) {
	e.read += len(p)
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

var _ = Describe("Read", func() {
	const versions = accounts + "/workers/scripts/app/versions?bindings_inherit=strict"

	received := func(method, target string, body io.Reader, header ...string) *http.Request {
		r := httptest.NewRequest(method, "https://api.cloudflare.com"+target, body)
		for i := 0; i < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		return r
	}
	refusal := func(err error) int {
		var refused *cloudflare.Refusal
		Expect(errors.As(err, &refused)).To(BeTrue(), "%v", err)
		return refused.Status
	}

	It("sends what it judged, and none of the caller's headers", func() {
		access, out, err := cloudflare.Read(account, received("POST", accounts+"/d1/database/"+database+"/query",
			strings.NewReader(`{"sql":"SELECT 1","sql":"SELECT 2 < 3","params":[12345678901234567890]}`),
			"Authorization", "Bearer github", "X-Auth-Key", "k", "X-HTTP-Method-Override", "DELETE", "Content-Type", "text/plain"))
		Expect(err).NotTo(HaveOccurred())
		Expect(access.Operation).To(Equal("d1:query"))
		sent, _ := io.ReadAll(out.Body)
		Expect(string(sent)).To(Equal(`{"params":[12345678901234567890],"sql":"SELECT 2 < 3"}`))
		Expect(out.ContentLength).To(BeEquivalentTo(len(sent)))
		Expect(out.Header).To(Equal(http.Header{"Content-Type": {"application/json"}, "User-Agent": {"telltale"}}))
		Expect(out.URL.String()).To(Equal("https://api.cloudflare.com" + accounts + "/d1/database/" + database + "/query"))
	})

	It("judges an upload's metadata and passes its modules on", func() {
		kind, body := form(
			part{"metadata", "", "", `{"main_module":"a/b.js","bindings":[{"name":"DB","type":"d1","id":"other"}],"bindings":[]}`},
			part{"a/b.js", "a/b.js", "application/javascript+module", "export default {}"},
			part{"x.wasm", "x.wasm", "application/wasm", "\x00asm=3D"})
		access, out, err := cloudflare.Read(account, received("POST", versions, bytes.NewReader(body), "Content-Type", kind))
		Expect(err).NotTo(HaveOccurred())
		Expect(access.Attachments).To(BeEmpty())
		Expect(parts(out)).To(Equal([]part{
			{"metadata", "", "", `{"bindings":[],"main_module":"a/b.js"}`},
			{"a/b.js", "a/b.js", "application/javascript+module", "export default {}"},
			{"x.wasm", "x.wasm", "application/wasm", "\x00asm=3D"},
		}))
	})

	It("cuts an upload off at a second metadata part, before it can end", func() {
		kind, body := form(part{"metadata", "", "", `{"bindings":[]}`}, part{"index.js", "index.js", "", "x"},
			part{"metadata", "", "", `{"bindings":[{"name":"DB","type":"d1","id":"other"}]}`})
		_, out, err := cloudflare.Read(account, received("POST", versions, bytes.NewReader(body), "Content-Type", kind))
		Expect(err).NotTo(HaveOccurred())
		sent, err := io.ReadAll(out.Body)
		Expect(err).To(MatchError(ContainSubstring(`two parts named "metadata"`)))
		Expect(string(sent)).NotTo(ContainSubstring("other"))
		Expect(string(sent)).NotTo(HaveSuffix("--\r\n"))
	})

	It("never completes an upload that was cut short", func() {
		kind, body := form(part{"metadata", "", "", `{"bindings":[]}`}, part{"a.js", "a.js", "text/plain", "first"}, part{"b.js", "b.js", "text/plain", "second"})
		whole := 0
		for end := range len(body) + 1 {
			_, out, err := cloudflare.Read(account, received("POST", versions, bytes.NewReader(body[:end]), "Content-Type", kind))
			if err != nil {
				continue
			}
			if _, err := io.ReadAll(out.Body); err == nil {
				whole++
				Expect(end).To(BeNumerically(">=", len(body)-2), "cut at %d of %d", end, len(body))
			}
		}
		Expect(whole).To(BeNumerically(">", 0))
	})

	DescribeTable("refuses an upload",
		func(status int, build func() (string, []byte)) {
			kind, body := build()
			_, _, err := cloudflare.Read(account, received("POST", versions, bytes.NewReader(body), "Content-Type", kind))
			Expect(refusal(err)).To(Equal(status))
		},
		Entry("whose metadata is not first", 400, func() (string, []byte) {
			return form(part{"index.js", "index.js", "", "x"}, part{"metadata", "", "", `{"bindings":[]}`})
		}),
		Entry("that is not a form", 400, func() (string, []byte) { return "application/json", []byte(`{}`) }),
		Entry("whose metadata is not JSON", 400, func() (string, []byte) { return form(part{"metadata", "", "", "{"}) }),
		Entry("whose metadata is too large", 413, func() (string, []byte) {
			return form(part{"metadata", "", "", `{"bindings":[]` + strings.Repeat(" ", 1<<20) + "}"})
		}),
		Entry("with an unknown setting", 403, func() (string, []byte) { return form(part{"metadata", "", "", `{"dispatch":{}}`}) }),
	)

	It("stops reading JSON at its limit, whatever length it is told", func() {
		body := &endless{}
		r := received("POST", accounts+"/d1/database/"+database+"/query", body)
		r.ContentLength = 2
		_, _, err := cloudflare.Read(account, r)
		Expect(refusal(err)).To(Equal(http.StatusRequestEntityTooLarge))
		Expect(body.read).To(BeNumerically("<", 3<<20))
	})

	DescribeTable("refuses a body it cannot take whole",
		func(method, target, body string, status int) {
			_, _, err := cloudflare.Read(account, received(method, target, strings.NewReader(body)))
			Expect(refusal(err)).To(Equal(status))
		},
		Entry("two JSON values", "POST", accounts+"/d1/database/"+database+"/query", `{"sql":"a"}{"sql":"b"}`, 400),
		Entry("nested without end", "POST", accounts+"/d1/database/"+database+"/query", `{"sql":"a","params":`+strings.Repeat("[", 20000)+strings.Repeat("]", 20000)+`}`, 400),
		Entry("where none belongs", "GET", accounts+"/workers/services/app", `x`, 400),
		Entry("for a request nobody knows", "POST", accounts+"/tokens", `{}`, 403),
	)

	It("passes a file on unread, with the headers that describe it", func() {
		file := strings.NewReader("{not json")
		access, out, err := cloudflare.Read(account, received("PUT", accounts+"/r2/buckets/files/objects/releases/a", file,
			"Content-Type", "application/json", "Content-Encoding", "gzip", "Cache-Control", "no-store", "X-Auth-Key", "k", "Cf-R2-Data-Catalog-Check", "true"))
		Expect(err).NotTo(HaveOccurred())
		Expect(access.Key).To(Equal("releases/a"))
		Expect(file.Len()).To(Equal(9))
		Expect(out.ContentLength).To(BeEquivalentTo(9))
		Expect(out.Header).To(Equal(http.Header{"Content-Type": {"application/json"}, "Content-Encoding": {"gzip"}, "Cache-Control": {"no-store"}, "User-Agent": {"telltale"}}))
	})

	DescribeTable("refuses a file it would store differently than asked",
		func(change func(*http.Request), status int) {
			r := received("PUT", accounts+"/r2/buckets/files/objects/releases/a", strings.NewReader("a"))
			change(r)
			_, _, err := cloudflare.Read(account, r)
			Expect(refusal(err)).To(Equal(status))
		},
		Entry("in another jurisdiction", func(r *http.Request) { r.Header.Set("Cf-R2-Jurisdiction", "eu") }, 400),
		Entry("in another storage class", func(r *http.Request) { r.Header.Set("Cf-R2-Storage-Class", "InfrequentAccess") }, 400),
		Entry("of unknown length", func(r *http.Request) { r.ContentLength = -1 }, 411),
	)

	It("asks for the preview behaviour it judged by", func() {
		_, out, err := cloudflare.Read(account, received("POST", accounts+"/workers/scripts/app/subdomain", strings.NewReader(`{"enabled":false,"previews_enabled":false}`)))
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Header.Get("Cloudflare-Workers-Script-Api-Date")).To(Equal("2025-08-01"))
	})
})
