package definition_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

var _ = Describe("the VaultPolicy CRD", func() {
	It("is the one `task generate` writes, and takes the example with nothing pruned", func() {
		generated, err := definition.VaultPolicyCRD()
		Expect(err).NotTo(HaveOccurred())
		committed, err := os.ReadFile(filepath.Join("..", "..", policy.CRDFile))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(committed)).To(Equal(string(generated)), "run `task generate`")

		var crd apiextensionsv1.CustomResourceDefinition
		Expect(yaml.UnmarshalStrict(committed, &crd)).To(Succeed())
		var schema apiextensions.JSONSchemaProps
		Expect(apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(crd.Spec.Versions[0].Schema.OpenAPIV3Schema, &schema, nil)).To(Succeed())
		structural, err := structuralschema.NewStructural(&schema)
		Expect(err).NotTo(HaveOccurred())
		Expect(structuralschema.ValidateStructural(nil, structural)).To(BeEmpty())

		document, err := os.ReadFile(filepath.Join("..", "..", "examples", "vault", "partner-deploy.yaml"))
		Expect(err).NotTo(HaveOccurred())
		var object map[string]any
		Expect(yaml.Unmarshal(document, &object)).To(Succeed())
		validator, _, err := validation.NewSchemaValidator(&schema)
		Expect(err).NotTo(HaveOccurred())
		Expect(validation.ValidateCustomResource(nil, object, validator)).To(BeEmpty())
		pruned := pruning.PruneWithOptions(object, structural, true, structuralschema.UnknownFieldPathOptions{TrackUnknownFieldPaths: true})
		Expect(pruned).To(BeEmpty())
	})
})
