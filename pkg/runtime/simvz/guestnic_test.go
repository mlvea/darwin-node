package simvz

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/supervisor/netgw"
)

func TestGuestNICDHCPOverSocketpair(t *testing.T) {
	before := fdBefore(t)
	t.Cleanup(func() { fdBack(t, before) })
	rt := newRT(t, Options{Faults: Faults{HoldAgent: true}})
	m := mustMachine(t, rt, "egress")
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	mac, err := net.ParseMAC(spec("egress").MAC)
	if err != nil {
		t.Fatal(err)
	}
	host, err := HostNIC(m)
	if err != nil {
		t.Fatal(err)
	}
	gw, err := netgw.Start(host, netgw.Config{
		GuestMAC: mac,
		Policy:   netgw.NewPolicy(),
		Resolver: netgw.SystemResolver{},
	})
	if err != nil {
		t.Fatal(err)
	}
	guest, err := GuestNIC(m, mac)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = guest.Close()
		_ = gw.Close()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ip, err := guest.DHCP(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !ip.Equal(netgw.GuestIP) {
		t.Fatalf("lease %s", ip)
	}
}
