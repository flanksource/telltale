package setup

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

const hidden = "<hidden>"

// Plan is what a person sees of what would be made.
type Plan struct {
	ID        string     `json:"id"`
	Steps     []string   `json:"steps"`
	Warnings  []string   `json:"warnings"`
	Manifests []Manifest `json:"manifests"`
}

// Manifest is an object without its secrets.
type Manifest struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	YAML      string `json:"yaml"`
}

// plan has the objects with their secrets, in the order to make them.
type plan struct {
	shown   Plan
	ends    time.Time
	busy    bool
	objects []*unstructured.Unstructured
	// broker is what to wait for, if there is one.
	broker string
	// key is what makes one in a cloud, in place of objects.
	key    keyMaker
	keyIn  KeyInput
	result Result
}

// secretOf is a Secret that no one else made.
func secretOf(namespace, name string, content map[string]any) *unstructured.Unstructured {
	return object("v1", "Secret", namespace, name, map[string]any{"type": "Opaque", "stringData": content})
}

func object(version, kind, namespace, name string, content map[string]any) *unstructured.Unstructured {
	made := &unstructured.Unstructured{Object: content}
	made.SetAPIVersion(version)
	made.SetKind(kind)
	made.SetName(name)
	if namespace != "" {
		made.SetNamespace(namespace)
	}
	made.SetLabels(labels())
	return made
}

func labels() map[string]string {
	return map[string]string{"app.kubernetes.io/managed-by": "telltale-setup"}
}

func (s *Service) namespace() string {
	if s.Cluster == nil {
		return ""
	}
	return s.Cluster.Namespace()
}

func manifestOf(one *unstructured.Unstructured) (Manifest, error) {
	shown := one.DeepCopy()
	if content, ok := shown.Object["stringData"].(map[string]any); ok {
		for name := range content {
			content[name] = hidden
		}
	}
	text, err := yaml.Marshal(shown.Object)
	return Manifest{Kind: one.GetKind(), Name: one.GetName(), Namespace: one.GetNamespace(), YAML: string(text)}, err
}

// keep shows a plan, and has it for later. The oldest makes room.
func (s *Service) keep(token string, p *plan) (*Plan, error) {
	for _, one := range p.objects {
		manifest, err := manifestOf(one)
		if err != nil {
			return nil, err
		}
		p.shown.Manifests = append(p.shown.Manifests, manifest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session, err := s.of(token)
	if err != nil {
		return nil, err
	}
	p.shown.ID, p.ends = rand.Text(), s.Now().Add(planLifetime)
	s.forget(session)
	if len(session.plans) == maxPlans {
		session.plans = slices.Delete(session.plans, 0, 1)
	}
	session.plans = append(session.plans, p)
	// Its secrets should not stay for longer than it can be used.
	time.AfterFunc(planLifetime, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.forget(session)
	})
	return &p.shown, nil
}

// forget drops the plans that are too old. The caller has the lock.
func (s *Service) forget(session *session) {
	session.plans = slices.DeleteFunc(session.plans, func(p *plan) bool { return !s.Now().Before(p.ends) })
}

// take is a plan that nobody else applies meanwhile.
func (s *Service) take(token, id string) (*plan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, err := s.of(token)
	if err != nil {
		return nil, err
	}
	s.forget(session)
	at := slices.IndexFunc(session.plans, func(p *plan) bool { return p.shown.ID == id })
	if at < 0 {
		return nil, &Problem{Code: http.StatusNotFound, Text: "This plan was applied already, or is too old. Make a new plan."}
	}
	if session.plans[at].busy {
		return nil, conflict("This plan is being applied.")
	}
	session.plans[at].busy = true
	return session.plans[at], nil
}

// hide takes the secrets of a plan out of what a cluster said. A cluster may have them
// in base64 or with other line ends.
func (p *plan) hide(text string) string {
	for _, one := range p.objects {
		content, _ := one.Object["stringData"].(map[string]any)
		for _, value := range content {
			secret, _ := value.(string)
			text = strings.ReplaceAll(text, base64.StdEncoding.EncodeToString([]byte(secret)), hidden)
			for line := range strings.Lines(secret) {
				if line = strings.TrimSpace(line); line != "" {
					text = strings.ReplaceAll(text, line, hidden)
				}
			}
		}
	}
	return text
}
