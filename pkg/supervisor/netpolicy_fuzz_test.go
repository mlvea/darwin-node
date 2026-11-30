package supervisor

import "testing"

func FuzzNetPolicyMessage(f *testing.F) {
	f.Add([]byte(`{"version":1,"generation":1,"hash":"abc","pod":{"namespace":"ns","name":"pod"},"cluster_dns_records":{},"service_vip_map":{},"pod_egress_allow":{"mode":"allow-public","rules":[]},"denied_cidrs":[]}`))
	f.Add([]byte(""))
	f.Add([]byte("{"))
	f.Add([]byte("null"))
	f.Add([]byte("[]"))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = DecodeNetPolicy(data)
	})
}
