package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/internal/cli"
	"github.com/flanksource/telltale/pkg/tracing"
)

func TestDocsCatalog(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Docs catalog")
}

func exampleRoot() *cobra.Command {
	run := func(*cobra.Command, []string) {}
	root := &cobra.Command{Use: "telltale"}
	root.PersistentFlags().BoolP("json", "j", false, "Output in JSON")

	vault := &cobra.Command{Use: "vault", Short: "Use secrets"}
	vault.PersistentFlags().String("identity", "/home/someone/.config/telltale/me.yaml", "File with <keys> | network")
	request := &cobra.Command{Use: "request <secret>", Aliases: []string{"ask"}, Short: "Ask for it", Run: run,
		Long: "Ask for {it} with `--reason`.\n\nSee https://example.com/a_b.\n\n#### Linux:\n\n\tapt install it\n", Example: "  # Ask for one\n  telltale vault request one\n\n  # Ask for two\n  telltale vault request \\\n    two"}
	request.SetHelpFunc(func(c *cobra.Command, _ []string) {
		_, _ = fmt.Fprint(c.OutOrStdout(), "Ask.\n\nUSAGE\n  telltale\n\nEXAMPLES\n  # Ask for two\n  telltale vault request \\\n    two\n")
	})
	request.Flags().String("reason", "", "Why")
	request.Flags().Duration("wait", 0, "How long")
	request.Flags().String("internal", "", "Not for people")
	Expect(request.MarkFlagRequired("reason")).To(Succeed())
	Expect(request.Flags().MarkHidden("internal")).To(Succeed())
	vault.AddCommand(request, &cobra.Command{Use: "secret", Short: "Hidden", Hidden: true, Run: run})

	runs := &cobra.Command{Use: "run", Short: "Trace a command", Run: run, Annotations: map[string]string{cli.HelpPage: "true"}}
	kind := &cobra.Command{Use: "http", Short: "Record HTTP", Run: run}
	kind.Flags().String("mode", "", "Repeated on the page of the kind")
	runs.AddCommand(kind)
	runs.SetHelpFunc(func(c *cobra.Command, _ []string) {
		_, _ = fmt.Fprint(c.OutOrStdout(), "Trace it.\n\nUSAGE\n  telltale run <kind> -- command\n      start it\n\nHOW IT WORKS\n  It starts the command.\n  jfr        records {all}\n      --http-mode string\n\nEXAMPLES\n  telltale run http -- true\n\nCOMMAND FLAGS\n  -h, --help  help\n")
	})
	root.AddCommand(vault, runs)
	return root
}

const commandPage = `## Global flags

Every command takes these flags, and ` + "`-h`, `--help`" + `.

| Flag | Type | Description |
| --- | --- | --- |
| ` + "`-j`, `--json`" + ` | bool | Output in JSON |

## telltale run

Trace a command.

` + "```text" + `
# start it
telltale run <kind> -- command
` + "```" + `

**How it works:**

It starts the command.

- ` + "`jfr`" + `: records \{all\}

**Examples:**

` + "```sh" + `
telltale run http -- true
` + "```" + `

Each trace kind is a command of its own. Its page has its flags.

| Command | Description |
| --- | --- |
| [` + "`telltale run http`" + `](/traces/http) | Record HTTP |

## telltale vault

Use secrets.

| Flag | Type | Description |
| --- | --- | --- |
| ` + "`--identity`" + ` | string | File with \<keys\> \| network. The commands below take it too. Default ` + "`~/.config/telltale/me.yaml`" + `. |

### telltale vault request

Ask for \{it\} with ` + "`--reason`" + `.

See ` + "`https://example.com/a_b`" + `.

**Linux:**

` + "```text" + `
apt install it
` + "```" + `

` + "```text" + `
telltale vault request <secret> [flags]
` + "```" + `

Also ` + "`telltale vault ask`" + `.

**Examples:**

` + "```sh" + `
# Ask for one
telltale vault request one

# Ask for two
telltale vault request \
  two
` + "```" + `

| Flag | Type | Description |
| --- | --- | --- |
| ` + "`--reason`" + ` | string | **Required.** Why |
| ` + "`--wait`" + ` | duration | How long |
`

const exampleCRD = `
spec:
  names: {kind: Example}
  versions:
  - schema:
      openAPIV3Schema:
        type: object
        properties:
          apiVersion: {type: string}
          kind: {type: string}
          metadata: {type: object}
          spec:
            type: object
            required: [mode]
            properties:
              groups:
                type: array
                description: Who has to agree
                items:
                  type: object
                  required: [name]
                  properties:
                    name: {type: string, description: Its name}
                    limits: {type: object, description: By use, additionalProperties: {type: object, properties: {max: {type: integer, description: At most}}}}
              mode: {type: string, description: How to look, enum: [read, write], default: read}
          status:
            type: object
            description: What happened
            properties:
              state: {type: string, description: Where it is}
`

const resourcePage = `### mode

**Required.** ` + "`string`" + `. How to look. One of ` + "`read`, `write`" + `. Default ` + "`read`" + `.

### groups

` + "`[]object`" + `. Who has to agree.

| Field | Type | Description |
| --- | --- | --- |
| ` + "`groups[].name`" + ` | string | **Required.** Its name |
| ` + "`groups[].limits`" + ` | map\[string\]object | By use |
| ` + "`groups[].limits.<name>.max`" + ` | integer | At most |

### status

` + "`object`" + `. What happened.

| Field | Type | Description |
| --- | --- | --- |
| ` + "`status.state`" + ` | string | Where it is |
`

var _ = Describe("the documentation catalog", func() {
	BeforeEach(func() { GinkgoT().Setenv("HOME", "/home/someone") })

	It("writes every visible command, with global flags once and no home folder", func() {
		Expect(commandReference(exampleRoot(), []kind{{KindInfo: tracing.KindInfo{Name: "http"}}})).To(Equal(commandPage))
	})

	It("writes every field of a CRD by its path", func() {
		Expect(resourceReference([]byte(exampleCRD))).To(Equal(resourcePage))
	})

	It("writes an address, and an account that looks like one, as code", func() {
		Expect(prose("such as serviceAccount:broker@acme.example.com, or see https://example.com/a_b.")).
			To(Equal("such as `serviceAccount:broker@acme.example.com`, or see `https://example.com/a_b`."))
	})

	It("refuses a field without a description", func() {
		_, err := resourceReference([]byte(`{spec: {names: {kind: Example}, versions: [{schema: {openAPIV3Schema: {properties: {spec: {properties: {mode: {type: string}}}}}}}]}}`))
		Expect(err).To(MatchError(ContainSubstring("Example: spec.mode has no description")))
	})

	It("keeps what people wrote above the marker, and says which pages are stale", func() {
		page := filepath.Join(GinkgoT().TempDir(), "cli.mdx")
		Expect(os.WriteFile(page, []byte("# Mine\n"), 0o600)).To(Succeed())
		_, err := withReference(page, "new\n")
		Expect(err).To(MatchError(ContainSubstring("has no line")))

		Expect(os.WriteFile(page, []byte("# Mine\n\n"+marker+"\n\nold\n"), 0o600)).To(Succeed())
		data, err := withReference(page, "new\n")
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).To(Equal("# Mine\n\n" + marker + "\n\nnew\n"))

		files := []file{{page, data}}
		Expect(checkFiles(files)).To(MatchError(ContainSubstring(page + " is stale")))
		Expect(writeFiles(files)).To(Succeed())
		Expect(checkFiles(files)).To(Succeed())
	})
})
