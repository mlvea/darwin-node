// Package netgw is the per-slot userspace egress gateway.
//
// It owns the host end of one SOCK_DGRAM socketpair. The guest end is the
// VM NIC (VZFileHandleNetworkDeviceAttachment on Darwin, the simulator's
// datagram pair on Linux). Ethernet frames are parsed and filtered in this
// process before any byte is handed to the embedded gVisor netstack.
//
// The node agent must not parse these frames. It holds kubelet credentials.
// A later batch pushes a NetPolicySnapshot over ctrl.sock; this package
// exposes Policy and ClusterTable so that snapshot can be applied without
// a new control message here.
package netgw
