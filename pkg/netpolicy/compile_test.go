package netpolicy

import (
	"encoding/json"
	"net/netip"
	"reflect"
	"sort"
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestCompileNilPod(t *testing.T) {
	_, err := Compile(nil, World{}, Options{})
	if err == nil {
		t.Fatal("Compile(nil) error = nil")
	}
}

func TestCompileAllowPublicWhenNoEgressPolicy(t *testing.T) {
	pod := testPod("default", "ci", "10.0.0.8", nil)
	// Ingress-only policies do not isolate egress, including an explicit
	// Ingress policyTypes list and a policy whose empty egress section is
	// not paired with policyTypes Egress.
	world := World{NetworkPolicies: []*networkingv1.NetworkPolicy{
		testPolicy("default", "ingress-only", networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			Ingress:     []networkingv1.NetworkPolicyIngressRule{{}},
		}),
		testPolicy("default", "ingress-typed", networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Egress: []networkingv1.NetworkPolicyEgressRule{{
				To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "1.2.3.4/32"}}},
			}},
		}),
		testPolicy("default", "empty-egress-defaults-ingress", networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			Egress:      []networkingv1.NetworkPolicyEgressRule{},
		}),
		testPolicy("other", "elsewhere", networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
		}),
	}}
	snap := mustCompile(t, pod, world)
	if snap.Version != SchemaVersion {
		t.Fatalf("version %d", snap.Version)
	}
	if snap.Generation != 0 {
		t.Fatalf("pure compile generation %d, want 0", snap.Generation)
	}
	if snap.Egress.Mode != EgressAllowPublic {
		t.Fatalf("mode %q", snap.Egress.Mode)
	}
	if len(snap.Egress.Rules) != 0 {
		t.Fatalf("allow-public rules %#v", snap.Egress.Rules)
	}
	if !reflect.DeepEqual(snap.DeniedCIDRs, DefaultDeniedCIDRs()) {
		t.Fatalf("denied %v", snap.DeniedCIDRs)
	}
	if snap.Pod.Namespace != "default" || snap.Pod.Name != "ci" || snap.Pod.UID != "default/ci" {
		t.Fatalf("pod ref %+v", snap.Pod)
	}
}

func TestCompileDenyAllWhenEgressPolicyHasNoRules(t *testing.T) {
	pod := testPod("default", "ci", "10.0.0.8", map[string]string{"app": "ci"})
	world := World{NetworkPolicies: []*networkingv1.NetworkPolicy{
		testPolicy("default", "deny-egress", networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "ci"}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
		}),
	}}
	snap := mustCompile(t, pod, world)
	if snap.Egress.Mode != EgressDeny {
		t.Fatalf("mode %q", snap.Egress.Mode)
	}
	if len(snap.Egress.Rules) != 0 {
		t.Fatalf("rules %#v, want none", snap.Egress.Rules)
	}
	if AllowGuest(snap, "8.8.8.8", 443, "TCP") {
		t.Fatal("deny-all allowed public TCP")
	}
}

func TestCompileEgressPolicyTable(t *testing.T) {
	api := testPod("default", "api", "10.1.0.5", map[string]string{"app": "api"})
	api.Spec.Containers = []corev1.Container{{
		Name: "app",
		Ports: []corev1.ContainerPort{
			{Name: "http", ContainerPort: 8080, Protocol: corev1.ProtocolTCP},
			{Name: "http", ContainerPort: 5353, Protocol: corev1.ProtocolUDP},
		},
	}}
	other := testPod("default", "other", "10.1.0.6", map[string]string{"app": "other"})
	cross := testPod("team-a", "api", "10.2.0.5", map[string]string{"app": "api"})
	cross.Spec.Containers = []corev1.Container{{
		Name:  "app",
		Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 9090, Protocol: corev1.ProtocolTCP}},
	}}
	initNamed := testPod("default", "init", "10.1.0.7", map[string]string{"app": "init"})
	initNamed.Spec.InitContainers = []corev1.Container{{
		Name:  "prep",
		Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8081, Protocol: corev1.ProtocolTCP}},
	}}
	noName := testPod("default", "noname", "10.1.0.8", map[string]string{"app": "api"})
	v6 := testPod("default", "v6", "2001:db8::5", map[string]string{"app": "api"})
	noIP := testPod("default", "noip", "", map[string]string{"app": "api"})
	teamA := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a", Labels: map[string]string{"team": "a"}}}
	teamB := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-b", Labels: map[string]string{"team": "b"}}}
	defNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}}

	basePods := []*corev1.Pod{api, other, cross, initNamed, noName, v6, noIP}
	baseNS := []*corev1.Namespace{teamA, teamB, defNS}

	tcp := corev1.ProtocolTCP
	udp := corev1.ProtocolUDP
	sctp := corev1.ProtocolSCTP
	port80 := intstr.FromInt32(80)
	port1000 := intstr.FromInt32(1000)
	end1002 := int32(1002)
	httpName := intstr.FromString("http")
	missing := intstr.FromString("missing")

	cases := []struct {
		name   string
		pod    *corev1.Pod
		pols   []*networkingv1.NetworkPolicy
		extra  []*corev1.Pod
		slices []*discoveryv1.EndpointSlice
		want   []AllowRule
	}{
		{
			name: "ipblock except and tcp port",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "block", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{{Port: &port80}},
					To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{
						CIDR:   "1.2.3.0/24",
						Except: []string{"1.2.3.10/32", "1.2.3.0/24"},
					}}},
				}},
			})},
			want: nil, // except covers the whole CIDR: allow nothing
		},
		{
			name: "ipblock except subset canonical",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "block", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &port80}},
					To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{
						CIDR:   "10.1.2.3/8",
						Except: []string{"10.2.0.0/16", "10.1.0.0/16"},
					}}},
				}},
			})},
			want: []AllowRule{{
				CIDR:     "10.0.0.0/8",
				Except:   []string{"10.1.0.0/16", "10.2.0.0/16"},
				Protocol: "TCP",
				Ports:    []PortRange{{Port: 80}},
			}},
		},
		{
			name: "except outside cidr is dropped",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "bad", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{
						CIDR:   "10.0.0.0/8",
						Except: []string{"11.0.0.0/8"},
					}}},
				}},
			})},
			want: nil,
		},
		{
			name: "invalid peer and ipblock together fail closed",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "mix", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					To: []networkingv1.NetworkPolicyPeer{{
						IPBlock:     &networkingv1.IPBlock{CIDR: "1.1.1.1/32"},
						PodSelector: &metav1.LabelSelector{},
					}},
				}},
			})},
			want: nil,
		},
		{
			name: "empty peer matches nothing",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "empty-peer", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					To: []networkingv1.NetworkPolicyPeer{{}},
				}},
			})},
			want: nil,
		},
		{
			name: "empty to is all destinations on the named protocol",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "all", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{{Protocol: &udp, Port: &port80}},
				}},
			})},
			want: []AllowRule{
				{CIDR: "0.0.0.0/0", Protocol: "UDP", Ports: []PortRange{{Port: 80}}},
				{CIDR: "::/0", Protocol: "UDP", Ports: []PortRange{{Port: 80}}},
			},
		},
		{
			name: "empty ports is all protocols",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "allproto", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "1.2.3.4/32"}}},
				}},
			})},
			want: []AllowRule{{CIDR: "1.2.3.4/32"}},
		},
		{
			name: "nil protocol defaults to tcp and endPort is inclusive",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "range", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{{Port: &port1000, EndPort: &end1002}},
					To:    []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "192.0.2.0/24"}}},
				}},
			})},
			want: []AllowRule{{
				CIDR:     "192.0.2.0/24",
				Protocol: "TCP",
				Ports:    []PortRange{{Port: 1000, EndPort: 1002}},
			}},
		},
		{
			name: "sctp and a second port are or-ed",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "or", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &sctp, Port: &port80},
						{Protocol: &tcp, Port: &port1000, EndPort: &end1002},
					},
					To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "198.51.100.9/32"}}},
				}},
			})},
			want: []AllowRule{
				{CIDR: "198.51.100.9/32", Protocol: "SCTP", Ports: []PortRange{{Port: 80}}},
				{CIDR: "198.51.100.9/32", Protocol: "TCP", Ports: []PortRange{{Port: 1000, EndPort: 1002}}},
			},
		},
		{
			name: "endPort below port and port 0 are skipped",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "badport", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{{
						Port:    int32Port(20),
						EndPort: int32Ptr(10),
					}},
					To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "1.2.3.4/32"}}},
				}},
			})},
			want: nil,
		},
		{
			name: "named port does not apply to ipBlock",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "named-ip", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{{Port: &httpName}},
					To:    []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "1.2.3.4/32"}}},
				}},
			})},
			want: nil,
		},
		{
			name: "podSelector stays in the policy namespace",
			pod:  testPod("default", "ci", "10.0.0.8", map[string]string{"app": "ci"}),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "peers", networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "ci"}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{{Protocol: &udp, Port: int32Port(53)}},
					To: []networkingv1.NetworkPolicyPeer{{
						PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}},
					}},
				}},
			})},
			want: []AllowRule{
				{CIDR: "10.1.0.5/32", Protocol: "UDP", Ports: []PortRange{{Port: 53}}},
				{CIDR: "10.1.0.8/32", Protocol: "UDP", Ports: []PortRange{{Port: 53}}},
				{CIDR: "2001:db8::5/128", Protocol: "UDP", Ports: []PortRange{{Port: 53}}},
			},
		},
		{
			name: "namespace and pod selector",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "cross", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					To: []networkingv1.NetworkPolicyPeer{{
						NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"team": "a"}},
						PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}},
					}},
				}},
			})},
			want: []AllowRule{{CIDR: "10.2.0.5/32"}},
		},
		{
			name: "empty namespace selector is all namespaces",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "allns", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &port80}},
					To: []networkingv1.NetworkPolicyPeer{{
						NamespaceSelector: &metav1.LabelSelector{},
						PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app": "other"}},
					}},
				}},
			})},
			want: []AllowRule{{CIDR: "10.1.0.6/32", Protocol: "TCP", Ports: []PortRange{{Port: 80}}}},
		},
		{
			name: "named port resolves per destination pod and init container",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "named", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{{Port: &httpName}},
					To: []networkingv1.NetworkPolicyPeer{{
						PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}},
					}},
				}},
			})},
			extra: []*corev1.Pod{initNamed},
			want: []AllowRule{
				{CIDR: "10.1.0.5/32", Protocol: "TCP", Ports: []PortRange{{Port: 8080}}},
			},
		},
		{
			name: "named port on init container",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "named-init", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{{Port: &httpName}},
					To: []networkingv1.NetworkPolicyPeer{{
						PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "init"}},
					}},
				}},
			})},
			want: []AllowRule{{CIDR: "10.1.0.7/32", Protocol: "TCP", Ports: []PortRange{{Port: 8081}}}},
		},
		{
			name: "missing named port allows nothing for that pod",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "miss", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{{Port: &missing}},
					To: []networkingv1.NetworkPolicyPeer{{
						PodSelector: &metav1.LabelSelector{},
					}},
				}},
			})},
			want: nil,
		},
		{
			name: "udp named port does not match a tcp container port",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "udp-name", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					Ports: []networkingv1.NetworkPolicyPort{{Protocol: &udp, Port: &httpName}},
					To: []networkingv1.NetworkPolicyPeer{{
						PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}},
					}},
				}},
			})},
			want: []AllowRule{{CIDR: "10.1.0.5/32", Protocol: "UDP", Ports: []PortRange{{Port: 5353}}}},
		},
		{
			name: "endpoint slice supplies a pod with no status IP",
			pod:  testPod("default", "ci", "10.0.0.8", nil),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "slice", networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					To: []networkingv1.NetworkPolicyPeer{{
						PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}},
					}},
				}},
			})},
			slices: []*discoveryv1.EndpointSlice{{
				ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "noip"},
				Endpoints: []discoveryv1.Endpoint{{
					Addresses: []string{"10.9.9.9", "10.9.9.10"},
					TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: "default", Name: "noip"},
				}},
			}},
			want: []AllowRule{
				{CIDR: "10.1.0.5/32"},
				{CIDR: "10.1.0.8/32"},
				{CIDR: "10.9.9.9/32"},
				{CIDR: "2001:db8::5/128"},
			},
		},
		{
			name: "two policies union and an empty egress policy does not subtract",
			pod:  testPod("default", "ci", "10.0.0.8", map[string]string{"app": "ci"}),
			pols: []*networkingv1.NetworkPolicy{
				testPolicy("default", "b", networkingv1.NetworkPolicySpec{
					PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "ci"}},
					PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
					Egress: []networkingv1.NetworkPolicyEgressRule{{
						To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "2.2.2.2/32"}}},
					}},
				}),
				testPolicy("default", "a", networkingv1.NetworkPolicySpec{
					PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "ci"}},
					PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
					Egress: []networkingv1.NetworkPolicyEgressRule{{
						To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "1.1.1.1/32"}}},
					}},
				}),
				testPolicy("default", "deny", networkingv1.NetworkPolicySpec{
					PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "ci"}},
					PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				}),
			},
			want: []AllowRule{{CIDR: "1.1.1.1/32"}, {CIDR: "2.2.2.2/32"}},
		},
		{
			name: "matchExpressions select the subject",
			pod:  testPod("default", "ci", "10.0.0.8", map[string]string{"tier": "build"}),
			pols: []*networkingv1.NetworkPolicy{testPolicy("default", "expr", networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{
					Key:      "tier",
					Operator: metav1.LabelSelectorOpIn,
					Values:   []string{"build"},
				}}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "203.0.113.4/32"}}},
				}},
			})},
			want: []AllowRule{{CIDR: "203.0.113.4/32"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pods := append([]*corev1.Pod{}, basePods...)
			pods = append(pods, tc.extra...)
			pods = append(pods, tc.pod)
			world := World{
				Pods:            pods,
				Namespaces:      baseNS,
				NetworkPolicies: tc.pols,
				EndpointSlices:  tc.slices,
			}
			snap := mustCompile(t, tc.pod, world)
			if snap.Egress.Mode != EgressDeny {
				t.Fatalf("mode %q, want deny", snap.Egress.Mode)
			}
			sameRules(t, snap.Egress.Rules, tc.want)
		})
	}
}

func TestCompileDoesNotMutatePolicies(t *testing.T) {
	port := intstr.FromInt32(80)
	pol := testPolicy("default", "p", networkingv1.NetworkPolicySpec{
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
		Egress: []networkingv1.NetworkPolicyEgressRule{{
			Ports: []networkingv1.NetworkPolicyPort{{Port: &port}},
			To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{
				CIDR:   "10.0.0.0/8",
				Except: []string{"10.2.0.0/16", "10.1.0.0/16"},
			}}},
		}},
	})
	before, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	_ = mustCompile(t, testPod("default", "ci", "10.0.0.8", nil), World{NetworkPolicies: []*networkingv1.NetworkPolicy{pol}})
	after, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("policy mutated\n%s\n%s", before, after)
	}
}

func TestCompileDNSAndServiceVIPs(t *testing.T) {
	ready := true
	notReady := false
	terminating := true
	port80 := int32(80)
	port8080 := int32(8080)
	port53 := int32(53)
	http := "http"
	dns := "dns"
	tcp := corev1.ProtocolTCP
	udp := corev1.ProtocolUDP

	web := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web"},
		Spec: corev1.ServiceSpec{
			Type:       corev1.ServiceTypeNodePort,
			ClusterIP:  "10.96.0.20",
			ClusterIPs: []string{"10.96.0.20", "2001:db8::20"},
			Selector:   map[string]string{"app": "web"},
			Ports: []corev1.ServicePort{
				{Name: "http", Protocol: corev1.ProtocolTCP, Port: 80, NodePort: 30080},
				{Name: "metrics", Protocol: corev1.ProtocolTCP, Port: 9110},
			},
		},
	}
	kubeDNS := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kube-dns"},
		Spec: corev1.ServiceSpec{
			ClusterIP: "10.96.0.10",
			Ports: []corev1.ServicePort{
				{Name: "dns", Protocol: corev1.ProtocolUDP, Port: 53},
				{Name: "dns-tcp", Protocol: corev1.ProtocolTCP, Port: 53},
			},
		},
	}
	headless := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "headless"},
		Spec:       corev1.ServiceSpec{ClusterIP: corev1.ClusterIPNone},
	}
	external := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "ext"},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeExternalName, ExternalName: "example.com"},
	}
	pending := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "pending"},
		Spec:       corev1.ServiceSpec{ClusterIP: ""},
	}

	slices := []*discoveryv1.EndpointSlice{
		{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "default", Name: "web-v4",
				Labels: map[string]string{discoveryv1.LabelServiceName: "web"},
			},
			AddressType: discoveryv1.AddressTypeIPv4,
			Endpoints: []discoveryv1.Endpoint{
				{Addresses: []string{"10.244.1.5"}, Conditions: discoveryv1.EndpointConditions{Ready: &ready}},
				{Addresses: []string{"10.244.1.6"}, Conditions: discoveryv1.EndpointConditions{Ready: &notReady}},
				{Addresses: []string{"10.244.1.7"}, Conditions: discoveryv1.EndpointConditions{Ready: &ready, Terminating: &terminating}},
				{Addresses: []string{"10.244.1.8"}}, // nil ready is ready
			},
			Ports: []discoveryv1.EndpointPort{
				{Name: &http, Protocol: &tcp, Port: &port8080},
				{Name: strPtr("metrics"), Protocol: &tcp, Port: int32Ptr(9111)},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "default", Name: "web-v6",
				Labels: map[string]string{discoveryv1.LabelServiceName: "web"},
			},
			AddressType: discoveryv1.AddressTypeIPv6,
			Endpoints: []discoveryv1.Endpoint{
				{Addresses: []string{"2001:db8::5"}, Conditions: discoveryv1.EndpointConditions{Ready: &ready}},
			},
			Ports: []discoveryv1.EndpointPort{{Name: &http, Protocol: &tcp, Port: &port8080}},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "kube-dns",
				Labels: map[string]string{discoveryv1.LabelServiceName: "kube-dns"},
			},
			AddressType: discoveryv1.AddressTypeIPv4,
			Endpoints: []discoveryv1.Endpoint{
				{Addresses: []string{"10.244.0.4"}, Conditions: discoveryv1.EndpointConditions{Ready: &ready}},
			},
			Ports: []discoveryv1.EndpointPort{
				{Name: &dns, Protocol: &udp, Port: &port53},
				{Name: strPtr("dns-tcp"), Protocol: &tcp, Port: &port53},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "default", Name: "other-svc",
				Labels: map[string]string{discoveryv1.LabelServiceName: "not-web"},
			},
			AddressType: discoveryv1.AddressTypeIPv4,
			Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"10.244.9.9"}, Conditions: discoveryv1.EndpointConditions{Ready: &ready}}},
			Ports:       []discoveryv1.EndpointPort{{Name: &http, Protocol: &tcp, Port: &port80}},
		},
	}
	nodes := []*corev1.Node{
		{ObjectMeta: metav1.ObjectMeta{Name: "a"}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{
			{Type: corev1.NodeExternalIP, Address: "203.0.113.8"},
			{Type: corev1.NodeInternalIP, Address: "192.168.1.9"},
		}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "b"}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{
			{Type: corev1.NodeInternalIP, Address: "192.168.1.10"},
		}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "nonip"}},
	}

	snap := mustCompile(t, testPod("default", "ci", "10.0.0.8", nil), World{
		Services:       []*corev1.Service{web, kubeDNS, headless, external, pending},
		EndpointSlices: slices,
		Nodes:          nodes,
	})

	sameDNS(t, snap.ClusterDNS, []DNSRecord{
		{Name: "kube-dns.kube-system.svc.cluster.local", ClusterIP: "10.96.0.10"},
		{Name: "web.default.svc.cluster.local", ClusterIP: "10.96.0.20"},
	})

	got := map[string][]Backend{}
	for _, vip := range snap.ServiceVIPs {
		got[vip.Key] = vip.Backends
	}
	want := map[string][]Backend{
		"10.96.0.10:53/TCP": {
			{Address: "10.244.0.4:53", Kind: BackendPod},
		},
		"10.96.0.10:53/UDP": {
			{Address: "10.244.0.4:53", Kind: BackendPod},
		},
		"10.96.0.20:80/TCP": {
			{Address: "10.244.1.5:8080", Kind: BackendPod},
			{Address: "10.244.1.8:8080", Kind: BackendPod},
			{Address: "192.168.1.10:30080", Kind: BackendNodePort},
			{Address: "192.168.1.9:30080", Kind: BackendNodePort},
		},
		"10.96.0.20:9110/TCP": {
			{Address: "10.244.1.5:9111", Kind: BackendPod},
			{Address: "10.244.1.8:9111", Kind: BackendPod},
		},
		"[2001:db8::20]:80/TCP": {
			{Address: "[2001:db8::5]:8080", Kind: BackendPod},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("vip map\n got %#v\nwant %#v", got, want)
	}
}

func TestAllowGuestEvaluation(t *testing.T) {
	pod := testPod("default", "ci", "10.0.0.8", nil)
	public := mustCompile(t, pod, World{Services: []*corev1.Service{{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web"},
		Spec: corev1.ServiceSpec{
			ClusterIP: "10.96.0.20",
			Ports:     []corev1.ServicePort{{Name: "http", Protocol: corev1.ProtocolTCP, Port: 80}},
		},
	}}, EndpointSlices: []*discoveryv1.EndpointSlice{{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "default", Name: "web",
			Labels: map[string]string{discoveryv1.LabelServiceName: "web"},
		},
		AddressType: discoveryv1.AddressTypeIPv4,
		Endpoints: []discoveryv1.Endpoint{{
			Addresses:  []string{"10.244.1.5"},
			Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)},
		}},
		Ports: []discoveryv1.EndpointPort{{Name: strPtr("http"), Protocol: protocolPtr(corev1.ProtocolTCP), Port: int32Ptr(8080)}},
	}}})

	if !AllowGuest(public, "8.8.8.8", 443, "TCP") {
		t.Fatal("allow-public blocked 8.8.8.8")
	}
	if AllowGuest(public, "10.1.2.3", 443, "TCP") {
		t.Fatal("allow-public permitted an arbitrary private IP")
	}
	if AllowGuest(public, "127.0.0.1", 80, "TCP") || AllowGuest(public, "169.254.1.1", 80, "TCP") {
		t.Fatal("allow-public permitted loopback or link-local")
	}
	if !AllowGuest(public, "10.96.0.20", 80, "TCP") {
		t.Fatal("allow-public blocked the service VIP")
	}
	if AllowGuest(public, "10.96.0.20", 81, "TCP") || AllowGuest(public, "10.96.0.20", 80, "UDP") {
		t.Fatal("service allowlist matched the wrong port or protocol")
	}
	if AllowGuest(public, "10.244.1.5", 8080, "TCP") {
		t.Fatal("allow-public permitted a direct dial to a backend pod IP")
	}
	if !AllowedForward(public, "10.96.0.20", 80, "TCP", "10.244.1.5", 8080) {
		t.Fatal("translation to the listed backend was denied")
	}
	if AllowedForward(public, "10.96.0.20", 80, "TCP", "10.244.9.9", 8080) {
		t.Fatal("translation accepted a backend that is not in the map")
	}

	port := intstr.FromInt32(443)
	denied := mustCompile(t, pod, World{NetworkPolicies: []*networkingv1.NetworkPolicy{
		testPolicy("default", "only-public", networkingv1.NetworkPolicySpec{
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress: []networkingv1.NetworkPolicyEgressRule{{
				Ports: []networkingv1.NetworkPolicyPort{{Port: &port}},
				To:    []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "1.2.3.0/24", Except: []string{"1.2.3.9/32"}}}},
			}},
		}),
	}})
	if !AllowGuest(denied, "1.2.3.4", 443, "TCP") {
		t.Fatal("explicit allow did not match")
	}
	if AllowGuest(denied, "1.2.3.9", 443, "TCP") {
		t.Fatal("except CIDR was allowed")
	}
	if AllowGuest(denied, "1.2.3.4", 80, "TCP") || AllowGuest(denied, "1.2.3.4", 443, "UDP") {
		t.Fatal("explicit allow ignored port or protocol")
	}
	if AllowGuest(denied, "10.96.0.20", 80, "TCP") {
		t.Fatal("deny mode let a service VIP bypass policy")
	}

	wide := mustCompile(t, pod, World{NetworkPolicies: []*networkingv1.NetworkPolicy{
		testPolicy("default", "all", networkingv1.NetworkPolicySpec{
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress:      []networkingv1.NetworkPolicyEgressRule{{}},
		}),
	}})
	if !AllowGuest(wide, "10.1.2.3", 22, "TCP") || !AllowGuest(wide, "8.8.8.8", 443, "UDP") {
		t.Fatal("empty egress rule did not allow every destination")
	}
}

func TestDeniedCIDRCoverage(t *testing.T) {
	cidrs := DefaultDeniedCIDRs()
	blocked := []string{
		"0.1.2.3", "10.255.0.1", "100.64.0.1", "100.127.255.255",
		"127.0.0.1", "169.254.1.1", "172.16.0.1", "172.31.255.255",
		"192.168.1.1", "224.0.0.1", "239.255.255.255", "255.255.255.255",
		"::1", "fe80::1", "ff02::1",
	}
	open := []string{"8.8.8.8", "1.1.1.1", "172.15.255.255", "172.32.0.1", "100.63.255.255", "100.128.0.1", "192.0.2.1", "2001:db8::1", "fc00::1"}
	for _, ip := range blocked {
		if !IPInCIDRs(ip, cidrs) {
			t.Errorf("%s should be denied", ip)
		}
	}
	for _, ip := range open {
		if IPInCIDRs(ip, cidrs) {
			t.Errorf("%s should not be denied", ip)
		}
	}
	for _, c := range cidrs {
		if _, err := netip.ParsePrefix(c); err != nil {
			t.Errorf("denied cidr %s: %v", c, err)
		}
	}
}

func TestGatewayExceptionsAreStable(t *testing.T) {
	if SyntheticGateway != "100.64.0.1" {
		t.Fatalf("gateway %s", SyntheticGateway)
	}
	want := []GatewayPort{{Protocol: "UDP", Port: 67}, {Protocol: "UDP", Port: 53}, {Protocol: "TCP", Port: 53}}
	if !reflect.DeepEqual(GatewayExceptions, want) {
		t.Fatalf("exceptions %+v", GatewayExceptions)
	}
	if !IPInCIDRs(SyntheticGateway, DefaultDeniedCIDRs()) {
		t.Fatal("gateway must stay inside denied_cidrs; the port exceptions are separate")
	}
}

func TestSnapshotHashIgnoresGenerationAndOrder(t *testing.T) {
	pod := testPod("default", "ci", "10.0.0.8", map[string]string{"app": "ci"})
	polA := testPolicy("default", "a", networkingv1.NetworkPolicySpec{
		PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "ci"}},
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
		Egress: []networkingv1.NetworkPolicyEgressRule{{
			To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "1.1.1.1/32"}}},
		}},
	})
	polB := testPolicy("default", "b", networkingv1.NetworkPolicySpec{
		PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "ci"}},
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
		Egress: []networkingv1.NetworkPolicyEgressRule{{
			To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "2.2.2.2/32"}}},
		}},
	})
	svcWeb := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web"}, Spec: corev1.ServiceSpec{ClusterIP: "10.96.0.20"}}
	svcDNS := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kube-dns"}, Spec: corev1.ServiceSpec{ClusterIP: "10.96.0.10"}}
	first := mustCompile(t, pod, World{NetworkPolicies: []*networkingv1.NetworkPolicy{polB, polA}, Services: []*corev1.Service{svcWeb, svcDNS}})
	second := mustCompile(t, pod, World{NetworkPolicies: []*networkingv1.NetworkPolicy{polA, polB}, Services: []*corev1.Service{svcDNS, svcWeb}})
	if first.Hash == "" || len(first.Hash) != 64 {
		t.Fatalf("hash %q", first.Hash)
	}
	if first.Hash != second.Hash {
		t.Fatalf("order changed hash %s vs %s", first.Hash, second.Hash)
	}
	first.Generation = 9
	second.Generation = 1
	if first.Hash != second.Hash {
		t.Fatal("generation changed the stored hash")
	}
	body, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	var round Snapshot
	if err := json.Unmarshal(body, &round); err != nil {
		t.Fatal(err)
	}
	if round.Hash != first.Hash {
		t.Fatalf("round trip hash %s vs %s", round.Hash, first.Hash)
	}
	if round.Egress.Mode != EgressDeny || len(round.ClusterDNS) != 2 {
		t.Fatalf("round trip %+v", round)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw["cluster_dns_records"]) == 0 || raw["cluster_dns_records"][0] != '{' {
		t.Fatalf("dns json %s", raw["cluster_dns_records"])
	}
	if raw["service_vip_map"][0] != '{' || raw["pod_egress_allow"][0] != '{' {
		t.Fatalf("json shape dns=%s vip=%s egress=%s", raw["cluster_dns_records"], raw["service_vip_map"], raw["pod_egress_allow"])
	}
}

func TestIngressSelections(t *testing.T) {
	pod := testPod("default", "ci", "10.0.0.8", map[string]string{"app": "ci"})
	svcs := []*corev1.Service{
		{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web", UID: "svc-web"}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "ci"}}},
		{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "none"}, Spec: corev1.ServiceSpec{}},
		{ObjectMeta: metav1.ObjectMeta{Namespace: "other", Name: "web"}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "ci"}}},
		{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "other"}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "no"}}},
	}
	pols := []*networkingv1.NetworkPolicy{
		testPolicy("default", "in", networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "ci"}},
			Ingress:     []networkingv1.NetworkPolicyIngressRule{{}},
		}),
		testPolicy("default", "empty", networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		}),
		testPolicy("default", "egress-typed", networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Ingress:     []networkingv1.NetworkPolicyIngressRule{{}},
		}),
		testPolicy("other", "in", networkingv1.NetworkPolicySpec{
			Ingress: []networkingv1.NetworkPolicyIngressRule{{}},
		}),
	}
	got := IngressSelections(pod, svcs, pols)
	want := []IngressMatch{
		{Kind: "NetworkPolicy", Namespace: "default", Name: "in", UID: "default/in"},
		{Kind: "Service", Namespace: "default", Name: "web", UID: "svc-web"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("selections\n got %#v\nwant %#v", got, want)
	}
	if IngressSelections(nil, svcs, pols) != nil {
		t.Fatal("nil pod selected")
	}
}

func mustCompile(t *testing.T, pod *corev1.Pod, world World) Snapshot {
	t.Helper()
	snap, err := Compile(pod, world, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func sameRules(t *testing.T, got, want []AllowRule) {
	t.Helper()
	g := append([]AllowRule(nil), got...)
	w := append([]AllowRule(nil), want...)
	sort.Slice(g, func(i, j int) bool { return ruleJSON(g[i]) < ruleJSON(g[j]) })
	sort.Slice(w, func(i, j int) bool { return ruleJSON(w[i]) < ruleJSON(w[j]) })
	if len(g) == 0 && len(w) == 0 {
		return
	}
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("rules\n got %s\nwant %s", mustJSON(g), mustJSON(w))
	}
}

func sameDNS(t *testing.T, got, want []DNSRecord) {
	t.Helper()
	g := append([]DNSRecord(nil), got...)
	w := append([]DNSRecord(nil), want...)
	sort.Slice(g, func(i, j int) bool { return g[i].Name < g[j].Name })
	sort.Slice(w, func(i, j int) bool { return w[i].Name < w[j].Name })
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("dns\n got %#v\nwant %#v", g, w)
	}
}

func ruleJSON(r AllowRule) string {
	b, err := json.Marshal(r)
	if err != nil {
		return err.Error()
	}
	return string(b)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return err.Error()
	}
	return string(b)
}

func testPod(ns, name, ip string, labels map[string]string) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: k8stypes.UID(ns + "/" + name), Labels: labels},
	}
	if ip != "" {
		p.Status.PodIP = ip
		p.Status.PodIPs = []corev1.PodIP{{IP: ip}}
	}
	return p
}

func testPolicy(ns, name string, spec networkingv1.NetworkPolicySpec) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: k8stypes.UID(ns + "/" + name)},
		Spec:       spec,
	}
}

func int32Port(v int32) *intstr.IntOrString {
	p := intstr.FromInt32(v)
	return &p
}

func int32Ptr(v int32) *int32 { return &v }

func strPtr(v string) *string { return &v }

func boolPtr(v bool) *bool { return &v }

func protocolPtr(p corev1.Protocol) *corev1.Protocol { return &p }
