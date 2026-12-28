package accessgateway

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"reflect"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	"github.com/flanksource/telltale/pkg/access/gateway"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// AccessGateways is the kind whose status says what a gateway serves.
var AccessGateways = schema.GroupVersionResource{Group: policy.Group, Version: policy.Version, Resource: "accessgateways"}

// served is one role in the status.
type served struct {
	Name   string `json:"name"`
	Policy string `json:"policy"`
	Ready  bool   `json:"ready"`
	Reason string `json:"reason"`
}

// serving is what this process has made of its settings and the resources. Each replica
// has the same.
type serving struct {
	ObservedGeneration int64    `json:"observedGeneration"`
	Roles              []served `json:"roles"`
	Connections        []used   `json:"connections"`
}

func servingOf(roles []gateway.Served, connections []used) serving {
	made := serving{Roles: []served{}, Connections: connections}
	for _, role := range roles {
		one := served{Name: role.Role, Policy: role.Policy, Ready: role.Err == nil}
		if role.Err != nil {
			one.Reason = oneLine(role.Err)
		}
		made.Roles = append(made.Roles, one)
	}
	slices.SortFunc(made.Roles, func(a, b served) int { return cmp.Compare(a.Name, b.Name) })
	return made
}

// status writes status.serving of one AccessGateway, and nothing else of it.
type status struct {
	resource dynamic.ResourceInterface
	name     string
	written  *serving
}

// write does so if now is new. The operator writes to the same status, so this is a patch.
func (s *status) write(ctx context.Context, now serving) error {
	if s.written != nil && reflect.DeepEqual(*s.written, now) {
		return nil
	}
	object, err := s.resource.Get(ctx, s.name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read the AccessGateway: %w", err)
	}
	about := now
	about.ObservedGeneration = object.GetGeneration()
	wanted, err := json.Marshal(about)
	if err != nil {
		return err
	}
	if before, found, _ := unstructured.NestedMap(object.Object, "status", "serving"); found {
		var after map[string]any
		if err := json.Unmarshal(wanted, &after); err != nil {
			return err
		}
		// Another replica was first. Both go through JSON, whose numbers are alike.
		if text, err := json.Marshal(before); err == nil {
			var had map[string]any
			if json.Unmarshal(text, &had) == nil && reflect.DeepEqual(had, after) {
				s.written = &now
				return nil
			}
		}
	}
	patch := fmt.Appendf(nil, `{"status":{"serving":%s}}`, wanted)
	if _, err := s.resource.Patch(ctx, s.name, types.MergePatchType, patch, metav1.PatchOptions{}, "status"); err != nil {
		return fmt.Errorf("write the status of the AccessGateway: %w", err)
	}
	s.written = &now
	return nil
}
