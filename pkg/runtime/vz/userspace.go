package vz

// SetUserspaceGateway selects VZFileHandleNetworkDeviceAttachment and
// starts the per-slot egress gateway inside this process. The node agent
// must not call this: guest Ethernet is parsed only in the supervisor.
func (r *Runtime) SetUserspaceGateway(on bool) {
	if r == nil {
		return
	}
	r.userspace = on
}
