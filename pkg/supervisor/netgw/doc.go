// Package netgw is the per-slot userspace egress gateway.
//
// It owns the host end of one SOCK_DGRAM socketpair. The guest end is the
// VM NIC (VZFileHandleNetworkDeviceAttachment on Darwin, the simulator's
// datagram pair on Linux). Ethernet frames are parsed and filtered in this
// process before any byte is handed to the embedded gVisor netstack.
//
// The node agent must not parse these frames. It holds kubelet credentials.
// ApplySnapshot installs a NetPolicySnapshot pushed over ctrl.sock: the
// dial decision and the cluster DNS table swap together, and a flow the
// new snapshot disallows is cancelled. Before the first snapshot the
// built-in policy stands and *.svc.cluster.local is empty.
package netgw
