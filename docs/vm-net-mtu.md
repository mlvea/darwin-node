# Userspace NIC MTU

`--vm-net-mtu` sets the MTU on `VZFileHandleNetworkDeviceAttachment`
(macOS 13 and newer). The default is 1500. The allowed range is 1500
through 32768. Code-Hex/vz v3.7.1 exposes
`SetMaximumTransmissionUnit`; the process fails VM creation if that
call returns an error.

The flag applies to the userspace file-handle NIC. NAT ignores it.

## Datagram limits

Each frame on the socketpair is the MTU plus a 14-byte Ethernet header.
At startup, userspace mode reads:

- `net.local.dgram.maxdgram`
- `net.local.dgram.recvspace`

If the frame is larger than either value, the process exits. It does
not fall back to a smaller MTU. macOS defaults are 2048 and 4096, so
1500 starts and a jumbo MTU does not until both limits are raised:

```
sudo sysctl -w net.local.dgram.maxdgram=32800 net.local.dgram.recvspace=32800
```

A frame that does not fit returns `EMSGSIZE`. Hosts without those
sysctls (Linux tests) skip the comparison.

## Socket buffers

Both ends of the socketpair request `SO_SNDBUF` and `SO_RCVBUF` large
enough for at least 64 frames. `SO_SNDBUF` is at least 4 MiB.
`SO_RCVBUF` is twice `SO_SNDBUF`, which is the minimum
Virtualization.framework accepts before it drops frames. The kernel
may clamp the values.

## Guest MTU

The guest interface MTU has to match `--vm-net-mtu`. The userspace
DHCP server sends option 26 (interface MTU) on OFFER and ACK, not on
NAK. macOS `ipconfig` applies option 26 when the guest is a DHCP
client. The guest agent does not set the MTU itself. An image with a
static address must set the interface MTU to the same value as
`--vm-net-mtu`.

## gVisor TCP

The slot gateway sets the gVisor TCP send and receive buffer range to
4 KiB minimum, 1 MiB default, and 16 MiB maximum. SACK and moderate
receive-buffer tuning are enabled. Window scaling is on because the
receive-buffer maximum is above 65535; gVisor has no separate switch
for it. The 16 MiB maximum is a 2.5 Gbit/s bandwidth-delay product at
about 50 ms.
