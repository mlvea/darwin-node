package admissionpolicy_test

import (
	"bytes"
	"os"
	"testing"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	admissionregistrationv1beta1 "k8s.io/api/admissionregistration/v1beta1"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

func TestActiveDeadlinePolicyParses(t *testing.T) {
	b, err := os.ReadFile("active-deadline.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(b), 4096)

	var policy admissionregistrationv1.ValidatingAdmissionPolicy
	if err := dec.Decode(&policy); err != nil {
		t.Fatal(err)
	}
	var binding admissionregistrationv1.ValidatingAdmissionPolicyBinding
	if err := dec.Decode(&binding); err != nil {
		t.Fatal(err)
	}
	if policy.APIVersion != "admissionregistration.k8s.io/v1" || policy.Kind != "ValidatingAdmissionPolicy" {
		t.Fatalf("policy type %s %s", policy.APIVersion, policy.Kind)
	}
	if policy.Name != "darwin-node-active-deadline" {
		t.Fatalf("policy name %q", policy.Name)
	}
	if binding.Spec.PolicyName != policy.Name {
		t.Fatalf("binding policyName %q", binding.Spec.PolicyName)
	}
	deny := false
	for _, action := range binding.Spec.ValidationActions {
		if action == admissionregistrationv1.Deny {
			deny = true
		}
	}
	if !deny {
		t.Fatalf("validationActions %v, want Deny", binding.Spec.ValidationActions)
	}
	if policy.Spec.FailurePolicy == nil || *policy.Spec.FailurePolicy != admissionregistrationv1.Fail {
		t.Fatalf("failurePolicy %v", policy.Spec.FailurePolicy)
	}
	if len(policy.Spec.MatchConditions) != 1 || len(policy.Spec.Validations) != 1 {
		t.Fatalf("match %d validations %d", len(policy.Spec.MatchConditions), len(policy.Spec.Validations))
	}

	var mutating admissionregistrationv1beta1.MutatingAdmissionPolicy
	if err := dec.Decode(&mutating); err != nil {
		t.Fatal(err)
	}
	var mutatingBinding admissionregistrationv1beta1.MutatingAdmissionPolicyBinding
	if err := dec.Decode(&mutatingBinding); err != nil {
		t.Fatal(err)
	}
	if mutating.APIVersion != "admissionregistration.k8s.io/v1beta1" || mutating.Kind != "MutatingAdmissionPolicy" {
		t.Fatalf("mutating type %s %s", mutating.APIVersion, mutating.Kind)
	}
	if mutating.Spec.ReinvocationPolicy != admissionregistrationv1beta1.NeverReinvocationPolicy {
		t.Fatalf("reinvocationPolicy %q", mutating.Spec.ReinvocationPolicy)
	}
	if mutating.Spec.FailurePolicy == nil || string(*mutating.Spec.FailurePolicy) != "Fail" {
		t.Fatalf("mutating failurePolicy %v", mutating.Spec.FailurePolicy)
	}
	if len(mutating.Spec.Mutations) != 1 || mutating.Spec.Mutations[0].JSONPatch == nil {
		t.Fatalf("mutations %+v", mutating.Spec.Mutations)
	}
	if mutating.Spec.Mutations[0].PatchType != admissionregistrationv1beta1.PatchTypeJSONPatch {
		t.Fatalf("patchType %s", mutating.Spec.Mutations[0].PatchType)
	}
	if mutatingBinding.Spec.PolicyName != mutating.Name {
		t.Fatalf("mutating binding policyName %q", mutatingBinding.Spec.PolicyName)
	}

	for _, needle := range []string{
		"darwin.node/os",
		"macos",
		"5400",
		"activeDeadlineSeconds",
		"MutatingAdmissionPolicy",
		"v1beta1",
	} {
		if !bytes.Contains(b, []byte(needle)) {
			t.Fatalf("manifest missing %q", needle)
		}
	}
}
