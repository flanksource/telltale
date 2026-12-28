package setup

import (
	"context"
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// How a part is. A refused one is shown as failed.
const (
	stateMissing  = "missing"
	stateStarting = "starting"
	stateReady    = "ready"
	stateFailed   = "failed"
	stateRefused  = "refused"
)

// fresh is how long an answer counts, since everybody can ask.
const fresh = 3 * time.Second

// Status is what there is already.
type Status struct {
	Enabled   bool   `json:"enabled"`
	SignedIn  bool   `json:"signedIn"`
	Cluster   bool   `json:"cluster"`
	Namespace string `json:"namespace"`
	CanApply  bool   `json:"canApply"`
	Access    Part   `json:"access"`
	Vault     Part   `json:"vault"`
}

// Part is the access broker or the ledger. Name, Address and Message are only for a
// session.
type Part struct {
	Installed bool   `json:"installed"`
	State     string `json:"state"`
	Name      string `json:"name,omitempty"`
	Address   string `json:"address,omitempty"`
	Message   string `json:"message,omitempty"`
}

// Status asks the cluster, or gives the last answer.
func (s *Service) Status(ctx context.Context, token string) Status {
	shown := s.current(ctx)
	shown.SignedIn = s.SignedIn(token)
	if !shown.SignedIn {
		for _, part := range []*Part{&shown.Access, &shown.Vault} {
			part.Name, part.Address, part.Message = "", "", ""
		}
	}
	return shown
}

func (s *Service) current(ctx context.Context) Status {
	s.asking.Lock()
	defer s.asking.Unlock()
	if !s.asked.IsZero() && s.Now().Sub(s.asked) < fresh {
		return s.status
	}
	s.status = Status{Enabled: true, Access: Part{State: stateMissing}, Vault: Part{State: stateMissing}}
	if s.Cluster != nil {
		// Others get this answer too, whoever asked first.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTimeout)
		defer cancel()
		s.status.Cluster, s.status.Namespace = true, s.namespace()
		refused, err := s.Cluster.Refuses(ctx)
		s.status.CanApply = err == nil && refused == ""
		s.status.Access, s.status.Vault = s.access(ctx), s.ledger(ctx)
	}
	s.asked = s.Now()
	return s.status
}

func unknown(err error) Part {
	return Part{State: stateFailed, Message: "The cluster does not say: " + err.Error()}
}

func (s *Service) access(ctx context.Context) Part {
	all, err := s.Cluster.Brokers(ctx)
	if apierrors.IsNotFound(err) {
		return Part{State: stateMissing, Message: "The cluster has no resources of the kind AccessBroker. Install the chart with accessBroker.enabled=true."}
	}
	if err != nil {
		return unknown(err)
	}
	operator, err := s.Cluster.Deployment(ctx, s.Release+"-access-operator")
	if err != nil {
		return unknown(err)
	}
	part := Part{Installed: operator != nil, State: stateMissing}
	if len(all) == 0 {
		if operator == nil {
			part.Message = "This release has no operator. Install the chart with accessBroker.enabled=true, unless an operator of another release looks after this namespace."
		}
		return part
	}
	one := &all[max(0, slices.IndexFunc(all, func(one unstructured.Unstructured) bool { return one.GetName() == "telltale-access" }))]
	part.Installed, part.Name = true, one.GetName()
	part.Address, _, _ = unstructured.NestedString(one.Object, "spec", "address")
	if part.State, part.Message = stateOf(one); part.State == stateRefused {
		part.State = stateFailed
	}
	return part
}

// stateOf is what the operator says of a broker as it is now.
func stateOf(broker *unstructured.Unstructured) (state, message string) {
	conditions, _, err := unstructured.NestedSlice(broker.Object, "status", "conditions")
	if err != nil {
		return stateFailed, err.Error()
	}
	for _, one := range conditions {
		condition, _ := one.(map[string]any)
		seen, _ := condition["observedGeneration"].(int64)
		if condition["type"] != "Ready" || seen < broker.GetGeneration() {
			continue
		}
		message, _ = condition["message"].(string)
		switch {
		case condition["status"] == "True":
			return stateReady, message
		case condition["reason"] == "Refused":
			return stateRefused, message
		case condition["reason"] == "Starting":
			return stateStarting, message
		}
		return stateFailed, message
	}
	return stateStarting, "No operator has looked at the broker yet"
}

func (s *Service) ledger(ctx context.Context) Part {
	deployment, err := s.Cluster.Deployment(ctx, s.Release+"-ledger")
	if err != nil {
		return unknown(err)
	}
	if deployment == nil {
		return Part{State: stateMissing, Message: "This release has no ledger. Install the chart with vault.enabled=true."}
	}
	part := Part{Installed: true, State: stateStarting, Message: "The pod of the ledger is not ready. If that lasts, see its events and its log."}
	if deployment.Status.AvailableReplicas > 0 {
		part.State, part.Message = stateReady, ""
		return part
	}
	if !s.waits(deployment) {
		for _, one := range deployment.Status.Conditions {
			if one.Type == appsv1.DeploymentProgressing && one.Status == corev1.ConditionFalse {
				part.State = stateFailed
			}
		}
		return part
	}
	// The server may not read what it made, but the cluster says whether the name is taken.
	err = s.Cluster.Create(ctx, object("v1", "ConfigMap", s.namespace(), s.filesName(), map[string]any{}), true)
	if err == nil {
		part.State, part.Message = stateMissing, "The pod of the ledger waits for what setup makes."
	} else if !apierrors.IsAlreadyExists(err) {
		return unknown(err)
	}
	return part
}

// waits is whether a ledger has its settings from setup.
func (s *Service) waits(deployment *appsv1.Deployment) bool {
	return slices.ContainsFunc(deployment.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
		return v.ConfigMap != nil && v.ConfigMap.Name == s.filesName()
	})
}
