package main

import (
	"os"
	"path/filepath"
	"regexp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/internal/accessoperator"
	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/deploy"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	vaultpolicy "github.com/flanksource/telltale/pkg/vault/policy"
)

var yamlBlock = regexp.MustCompile("(?s)```yaml\n(.*?)```")

var _ = DescribeTable("the example of a resource's page is valid", func(page string, validate func([]byte) error) {
	text, err := os.ReadFile(filepath.Join("..", "..", "docs", "reference", "resources", page+".mdx"))
	Expect(err).NotTo(HaveOccurred())
	blocks := yamlBlock.FindAllSubmatch(text, -1)
	Expect(blocks).To(HaveLen(1))
	Expect(validate(blocks[0][1])).To(Succeed())
},
	Entry(nil, "accessbroker", func(data []byte) error {
		var broker accessoperator.AccessBroker
		if err := yaml.UnmarshalStrict(data, &broker); err != nil {
			return err
		}
		return broker.Validate()
	}),
	Entry(nil, "accesspolicy", func(data []byte) error {
		policies, err := access.Load(data)
		if err != nil {
			return err
		}
		return access.Validate(policies)
	}),
	Entry(nil, "deployer", func(data []byte) error {
		deployer, err := deploy.Decode(data)
		if err != nil {
			return err
		}
		_, err = deployer.Spec.JavaContainer.Container()
		return err
	}),
	Entry(nil, "egresspolicy", func(data []byte) error {
		decoded, err := policy.Decode(data)
		if err != nil {
			return err
		}
		return decoded.Validate()
	}),
	Entry(nil, "tracedefinition", func(data []byte) error {
		decoded, err := definition.Decode(data)
		if err != nil {
			return err
		}
		return definition.Validate(decoded, definition.Options{})
	}),
	Entry(nil, "vaultpolicy", func(data []byte) error {
		decoded, err := vaultpolicy.Decode(data)
		if err != nil {
			return err
		}
		return decoded.Validate()
	}),
)
