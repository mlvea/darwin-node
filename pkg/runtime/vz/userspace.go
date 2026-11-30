package vz

// SetUserspaceGateway selects VZFileHandleNetworkDeviceAttachment with a
// 4MiB socketpair and starts the per-slot egress gateway inside this
// process. The default remains NAT. The node agent must not call this:
// guest Ethernet is parsed only in the supervisor.
func (r *Runtime) SetUserspaceGateway(on bool) {
	if r == nil {
		return
	}
	r.userspace = on
}
