package setup_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/flanksource/telltale/internal/setup"
)

func TestSetup(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Setup")
}

// cluster is one that only has what setup uses.
type cluster struct {
	mu      sync.Mutex
	refused string
	// failing is the kind that can't be made, though a try says that it can.
	failing     string
	made        map[string]*unstructured.Unstructured
	deployments map[string]*appsv1.Deployment
	// status is what an operator says of every broker.
	status map[string]any
	asked  int
}

func (c *cluster) Namespace() string { return "shop" }

func (c *cluster) Refuses(context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked++
	return c.refused, nil
}

func (c *cluster) Create(_ context.Context, object *unstructured.Unstructured, try bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	name := object.GetKind() + "/" + object.GetName()
	if c.made[name] != nil {
		return apierrors.NewAlreadyExists(schema.GroupResource{Resource: strings.ToLower(object.GetKind()) + "s"}, object.GetName())
	}
	if try {
		return nil
	}
	if object.GetKind() == c.failing {
		// Some admission webhooks repeat what they refuse.
		said, err := json.Marshal(c.made)
		Expect(err).NotTo(HaveOccurred())
		return errors.New("refused after " + string(said))
	}
	c.made[name] = object.DeepCopy()
	return nil
}

func (c *cluster) Brokers(context.Context) ([]unstructured.Unstructured, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var all []unstructured.Unstructured
	for name, one := range c.made {
		if strings.HasPrefix(name, "AccessBroker/") {
			shown := one.DeepCopy()
			shown.SetGeneration(1)
			if c.status != nil {
				Expect(unstructured.SetNestedSlice(shown.Object, []any{c.status}, "status", "conditions")).To(Succeed())
			}
			all = append(all, *shown)
		}
	}
	return all, nil
}

func (c *cluster) Deployment(_ context.Context, name string) (*appsv1.Deployment, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deployments[name], nil
}

func (c *cluster) has(name string) *unstructured.Unstructured {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.made[name]
}

func (c *cluster) says(status, reason, message string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status = map[string]any{"type": "Ready", "status": status, "reason": reason, "message": message, "observedGeneration": int64(1), "lastTransitionTime": "2026-01-01T00:00:00Z"}
}

func problem(code int, field, text string) OmegaMatcher {
	return And(
		WithTransform(func(err error) int { p := &setup.Problem{}; errors.As(err, &p); return p.Code }, Equal(code)),
		WithTransform(func(err error) string { p := &setup.Problem{}; errors.As(err, &p); return p.Field }, Equal(field)),
		MatchError(ContainSubstring(text)),
	)
}

const secret = "GOCSPX-the-client-secret"

func accessInput() setup.AccessInput {
	return setup.AccessInput{
		Name: "telltale-access", Address: "https://access.example.com",
		SignIn:         setup.SignIn{Provider: "google", ClientID: "1234.apps.googleusercontent.com", ClientSecret: secret, Domain: "example.com"},
		Administrators: []string{"ada@example.com"},
	}
}

type world struct {
	*setup.Service
	cluster *cluster
	code    string
	// printed are the codes that were asked for later.
	printed []string
	now     time.Time
	mu      sync.Mutex
}

func (w *world) later(by time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(by)
}

func open(c *cluster) *world {
	GinkgoHelper()
	w := &world{cluster: c, now: time.Now()}
	options := setup.Options{Release: "telltale", Poll: 5 * time.Millisecond, Patience: 5 * time.Second, Now: func() time.Time {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.now
	}}
	options.Print = func(code string) error {
		w.printed = append(w.printed, code)
		return nil
	}
	if c != nil {
		c.made = map[string]*unstructured.Unstructured{}
		options.Cluster = c
	}
	ctx, cancel := context.WithCancel(context.Background())
	DeferCleanup(cancel)
	var err error
	w.Service, w.code, err = setup.New(ctx, options)
	Expect(err).NotTo(HaveOccurred())
	return w
}

func (w *world) signedIn() string {
	GinkgoHelper()
	token, err := w.SignIn(w.code)
	Expect(err).NotTo(HaveOccurred())
	return token
}

func (w *world) ended(token, id string) *setup.Run {
	GinkgoHelper()
	var run *setup.Run
	Eventually(func() (string, error) {
		var err error
		run, err = w.Run(token, id)
		if err != nil {
			return "", err
		}
		return run.State, nil
	}, 10*time.Second, 5*time.Millisecond).ShouldNot(Equal("running"))
	return run
}

var _ = Describe("signing in to setup", func() {
	It("takes the code once, however it is typed", func() {
		w := open(nil)
		Expect(w.code).To(MatchRegexp(`^([A-Z2-7]{5}-){3}[A-Z2-7]{5}$`))
		token, err := w.SignIn(" " + strings.ToLower(strings.ReplaceAll(w.code, "-", "")) + "\n")
		Expect(err).NotTo(HaveOccurred())
		Expect(w.SignedIn(token)).To(BeTrue())
		Expect(w.SignedIn("")).To(BeFalse())
		Expect(w.SignedIn(w.code)).To(BeFalse())
		_, err = w.SignIn(w.code)
		Expect(err).To(problem(http.StatusUnauthorized, "code", "new one"))
		Expect(w.SignedIn(token)).To(BeTrue())
	})

	It("ends the code after five wrong ones", func() {
		w := open(nil)
		_, err := w.SignIn(" ")
		Expect(err).To(problem(http.StatusBadRequest, "code", "code"))
		for range 5 {
			_, err := w.SignIn("AAAAA-AAAAA-AAAAA-AAAAA")
			Expect(err).To(problem(http.StatusUnauthorized, "code", ""))
		}
		_, err = w.SignIn(w.code)
		Expect(err).To(problem(http.StatusUnauthorized, "code", "new one"))
	})

	It("ends the code, and a session, after an hour", func() {
		w := open(nil)
		w.later(time.Hour)
		_, err := w.SignIn(w.code)
		Expect(err).To(problem(http.StatusUnauthorized, "code", "new one"))

		w = open(nil)
		token := w.signedIn()
		w.later(time.Hour)
		Expect(w.SignedIn(token)).To(BeFalse())
	})

	It("prints a new code once a minute, which ends the old one and no session", func() {
		w := open(&cluster{})
		Expect(w.NewCode()).To(problem(http.StatusTooManyRequests, "", "minute"))
		token := w.signedIn()
		plan, err := w.PlanAccess(token, accessInput())
		Expect(err).NotTo(HaveOccurred())
		w.later(time.Minute)
		Expect(w.NewCode()).To(Succeed())
		Expect(w.NewCode()).To(problem(http.StatusTooManyRequests, "", "minute"))
		w.later(time.Minute)
		Expect(w.NewCode()).To(Succeed())
		Expect(w.printed).To(HaveLen(2))
		_, err = w.SignIn(w.printed[0])
		Expect(err).To(problem(http.StatusUnauthorized, "code", "4 more times"))
		other, err := w.SignIn(w.printed[1])
		Expect(err).NotTo(HaveOccurred())
		Expect(w.SignedIn(token)).To(BeTrue())

		_, err = w.Apply(context.Background(), other, plan.ID)
		Expect(err).To(problem(http.StatusNotFound, "", "new plan"), "a plan is only of its own session")
		w.cluster.says("True", "Running", "The broker is running")
		id, err := w.Apply(context.Background(), token, plan.ID)
		Expect(err).NotTo(HaveOccurred())
		w.later(58*time.Minute + time.Second)
		Expect(w.SignedIn(token)).To(BeFalse())
		Expect(w.ended(other, id).State).To(Equal("done"), "a run outlives the session that began it")
	})

	It("gives a new code its own five tries", func() {
		w := open(nil)
		for range 5 {
			_, err := w.SignIn("wrong")
			Expect(err).To(HaveOccurred())
		}
		w.later(time.Minute)
		Expect(w.NewCode()).To(Succeed())
		_, err := w.SignIn(w.printed[0])
		Expect(err).NotTo(HaveOccurred())
	})

	It("does nothing without a session", func() {
		w := open(&cluster{})
		token := w.signedIn()
		plan, err := w.PlanAccess(token, accessInput())
		Expect(err).NotTo(HaveOccurred())
		for _, other := range []string{"", "guess", w.code} {
			_, err := w.PlanAccess(other, accessInput())
			Expect(err).To(problem(http.StatusUnauthorized, "", "code"))
			_, err = w.PlanVault(context.Background(), other, setup.VaultInput{})
			Expect(err).To(problem(http.StatusUnauthorized, "", "code"))
			_, err = w.Apply(context.Background(), other, plan.ID)
			Expect(err).To(problem(http.StatusUnauthorized, "", "code"))
			_, err = w.Run(other, "run")
			Expect(err).To(problem(http.StatusUnauthorized, "", "code"))
		}
		Expect(w.cluster.made).To(BeEmpty())
	})
})

var _ = Describe("plans", func() {
	It("work once, for a quarter of an hour, and only so many are kept", func() {
		w := open(&cluster{})
		token := w.signedIn()
		plan := func() string {
			GinkgoHelper()
			made, err := w.PlanAccess(token, accessInput())
			Expect(err).NotTo(HaveOccurred())
			return made.ID
		}
		apply := func(id string) error {
			_, err := w.Apply(context.Background(), token, id)
			return err
		}
		old := plan()
		w.later(15 * time.Minute)
		Expect(apply(old)).To(problem(http.StatusNotFound, "", "new plan"))

		first := plan()
		for range 8 {
			plan()
		}
		Expect(apply(first)).To(problem(http.StatusNotFound, "", "new plan"))

		w.cluster.says("True", "Running", "The broker is running")
		used := plan()
		Expect(apply(used)).To(Succeed())
		Expect(apply(used)).To(problem(http.StatusNotFound, "", "new plan"))
	})

	DescribeTable("can't be applied where the server may not make anything", func(c *cluster, want string) {
		w := open(c)
		token := w.signedIn()
		plan, err := w.PlanAccess(token, accessInput())
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Apply(context.Background(), token, plan.ID)
		Expect(err).To(problem(http.StatusConflict, "", want))
	},
		Entry("outside a cluster", nil, "setup.enabled"),
		Entry("without the rights", &cluster{refused: "create secrets"}, "create secrets"),
	)
})

var _ = Describe("the status", func() {
	deployment := func(available int32, volume string) *appsv1.Deployment {
		d := &appsv1.Deployment{}
		d.Status.AvailableReplicas = available
		object := map[string]any{"name": "network", "configMap": map[string]any{"name": volume}}
		data, err := json.Marshal([]any{object})
		Expect(err).NotTo(HaveOccurred())
		Expect(json.Unmarshal(data, &d.Spec.Template.Spec.Volumes)).To(Succeed())
		return d
	}

	It("says nothing private without a session, and asks the cluster at most every few seconds", func() {
		w := open(&cluster{deployments: map[string]*appsv1.Deployment{"telltale-access-operator": deployment(1, "")}})
		token := w.signedIn()
		plan, err := w.PlanAccess(token, accessInput())
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Apply(context.Background(), token, plan.ID)
		Expect(err).NotTo(HaveOccurred())
		Eventually(func() any { return w.cluster.has("AccessBroker/telltale-access") }).ShouldNot(BeNil())
		w.cluster.says("False", "Refused", "spec.address is wrong")
		w.later(time.Minute)
		asked := w.cluster.asked

		status := w.Status(context.Background(), "")
		Expect(status).To(Equal(setup.Status{Enabled: true, Cluster: true, Namespace: "shop", CanApply: true, Access: setup.Part{Installed: true, State: "failed"}, Vault: setup.Part{State: "missing"}}))
		status = w.Status(context.Background(), token)
		Expect(status.SignedIn).To(BeTrue())
		Expect(status.Access).To(Equal(setup.Part{Installed: true, State: "failed", Name: "telltale-access", Address: "https://access.example.com", Message: "spec.address is wrong"}))
		Expect(w.cluster.asked).To(Equal(asked + 1))
	})

	It("is not of a cluster outside of one", func() {
		Expect(open(nil).Status(context.Background(), "")).To(Equal(setup.Status{Enabled: true, Access: setup.Part{State: "missing"}, Vault: setup.Part{State: "missing"}}))
	})

	DescribeTable("tells a ledger that waits for setup from one that starts", func(d *appsv1.Deployment, made bool, want setup.Part) {
		c := &cluster{deployments: map[string]*appsv1.Deployment{"telltale-ledger": d}}
		w := open(c)
		if made {
			c.made["ConfigMap/telltale-vault-setup"] = &unstructured.Unstructured{}
		}
		Expect(w.Status(context.Background(), "").Vault).To(Equal(want))
	},
		Entry("one that waits", deployment(0, "telltale-vault-setup"), false, setup.Part{Installed: true, State: "missing"}),
		Entry("one that setup made", deployment(0, "telltale-vault-setup"), true, setup.Part{Installed: true, State: "starting"}),
		Entry("one with a network of its own", deployment(0, "telltale-vault-network"), false, setup.Part{Installed: true, State: "starting"}),
		Entry("one that runs", deployment(1, "telltale-vault-setup"), true, setup.Part{Installed: true, State: "ready"}),
		Entry("none", nil, false, setup.Part{State: "missing"}),
	)
})
