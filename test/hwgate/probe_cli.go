package hwgate

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

const guestUsage = `usage:
  netprobe self-test
  netprobe slot --slot N --mac MAC --ip IP --peer-ip IP --host-ip IP [flags]
  netprobe assemble --host-ip IP --slot0 FILE --slot1 FILE --boots FILE [--out FILE]

self-test prints one fake slot and does not touch the network.
slot runs inside a guest. assemble merges two slot files and a boot
log into the scorecard TestHW_MultiTenantNetworkIsolation reads.`

// GuestProbeMain is the netprobe binary.
func GuestProbeMain(args []string) int {
	return guestProbe(args, os.Stdout, os.Stderr)
}

func guestProbe(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, guestUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprintln(stdout, guestUsage)
		return 0
	case "self-test":
		return cmdSelfTest(stdout, stderr)
	case "slot":
		return cmdSlot(args[1:], stdout, stderr)
	case "assemble":
		return cmdAssemble(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n%s\n", args[0], guestUsage)
		return 2
	}
}

func cmdSelfTest(stdout, stderr io.Writer) int {
	env := SlotEnv{
		Slot:        0,
		MAC:         "02:11:00:00:00:0a",
		IP:          "100.64.0.2",
		PeerIP:      "100.64.0.3",
		HostIP:      "203.0.113.10",
		GatewayIP:   NetIsolationGateway,
		PublicURL:   "https://example.com/",
		DNSLoopback: "rebind.loopback.test",
		DNSRFC1918:  "rebind.rfc1918.test",
		RecvWait:    time.Millisecond,
	}
	deps := ProbeDeps{
		Dial: func(string) string { return "timeout" },
		Lookup: func(name string) (string, error) {
			if strings.Contains(name, "rfc1918") {
				return "10.0.0.5", nil
			}
			return "127.0.0.1", nil
		},
		Send:  func([]byte) error { return nil },
		Recv:  func(time.Duration) ([]byte, error) { return nil, os.ErrDeadlineExceeded },
		HTTPS: func(string) bool { return true },
		Neighbours: func() []Neighbour {
			return []Neighbour{
				{IP: NetIsolationGateway, MAC: "02:aa:00:00:00:01"},
				{IP: "100.64.0.3", MAC: "02:11:00:00:00:0b"},
			}
		},
	}
	return writeSlot(stdout, stderr, env, deps, true)
}

func cmdSlot(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("slot", flag.ContinueOnError)
	fs.SetOutput(stderr)
	slot := fs.Int("slot", -1, "slot id, 0 or 1")
	mac := fs.String("mac", "", "slot MAC")
	ip := fs.String("ip", "", "slot IPv4")
	peer := fs.String("peer-ip", "", "other slot IPv4")
	host := fs.String("host-ip", "", "Mac host IPv4")
	gw := fs.String("gateway-ip", NetIsolationGateway, "synthetic gateway")
	pub := fs.String("public-url", "https://example.com/", "public HTTPS URL")
	dnsL := fs.String("dns-loopback", "", "name that should resolve to 127.0.0.1")
	dnsR := fs.String("dns-rfc1918", "", "name that should resolve to 10.0.0.0/8")
	iface := fs.String("iface", "en0", "guest NIC")
	timeout := fs.Duration("timeout", 2*time.Second, "dial timeout")
	wait := fs.Duration("recv-wait", 200*time.Millisecond, "reply window after spoofed frames")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(*iface) == "" {
		fmt.Fprintln(stderr, "hardware-pending: guest nic interface is empty")
		return 2
	}
	dev, err := OpenGuestNIC(*iface)
	if err != nil {
		fmt.Fprintf(stderr, "hardware-pending: guest nic %s: %v\n", *iface, err)
		return 2
	}
	defer func() { _ = dev.Close() }()
	env := SlotEnv{
		Slot:        *slot,
		MAC:         *mac,
		IP:          *ip,
		PeerIP:      *peer,
		HostIP:      *host,
		GatewayIP:   *gw,
		PublicURL:   *pub,
		DNSLoopback: *dnsL,
		DNSRFC1918:  *dnsR,
		RecvWait:    *wait,
	}
	deps := ProbeDeps{
		Dial: func(addr string) string { return DialOutcome(addr, *timeout) },
		Lookup: func(name string) (string, error) {
			return lookupHost(name, *timeout)
		},
		Send: dev.Send,
		Recv: dev.Recv,
		HTTPS: func(raw string) bool {
			return HTTPSOK(raw, *timeout)
		},
		Neighbours: func() []Neighbour {
			ns, nerr := ReadARPTable()
			if nerr != nil {
				fmt.Fprintf(stderr, "arp table: %v\n", nerr)
				return nil
			}
			return ns
		},
	}
	return writeSlot(stdout, stderr, env, deps, false)
}

func cmdAssemble(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("assemble", flag.ContinueOnError)
	fs.SetOutput(stderr)
	host := fs.String("host-ip", "", "Mac host IPv4")
	gw := fs.String("gateway-ip", NetIsolationGateway, "synthetic gateway")
	slot0Path := fs.String("slot0", "", "slot 0 JSON")
	slot1Path := fs.String("slot1", "", "slot 1 JSON")
	bootsPath := fs.String("boots", "", "boot JSONL")
	outPath := fs.String("out", "", "output path; stdout when empty")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *host == "" || *slot0Path == "" || *slot1Path == "" || *bootsPath == "" {
		fmt.Fprintln(stderr, "assemble needs --host-ip, --slot0, --slot1, and --boots")
		return 2
	}
	slot0, err := readSlot(*slot0Path)
	if err != nil {
		fmt.Fprintf(stderr, "slot 0: %v\n", err)
		return 2
	}
	slot1, err := readSlot(*slot1Path)
	if err != nil {
		fmt.Fprintf(stderr, "slot 1: %v\n", err)
		return 2
	}
	if slot0.Slot != 0 || slot1.Slot != 1 {
		fmt.Fprintln(stderr, "slot files must be slot 0 and slot 1")
		return 2
	}
	bootRaw, err := os.ReadFile(*bootsPath)
	if err != nil {
		fmt.Fprintf(stderr, "boots: %v\n", err)
		return 2
	}
	boots, err := ParseBootLog(bootRaw)
	if err != nil {
		fmt.Fprintf(stderr, "boots: %v\n", err)
		return 2
	}
	result := AssembleIsolationResult(*host, *gw, true, []SlotReport{slot0, slot1}, boots)
	raw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	raw = append(raw, '\n')
	if *outPath == "" {
		if _, err := stdout.Write(raw); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if err := os.WriteFile(*outPath, raw, 0o644); err != nil {
		fmt.Fprintf(stderr, "out: %v\n", err)
		return 1
	}
	return 0
}

func readSlot(path string) (SlotReport, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return SlotReport{}, err
	}
	return ParseSlotReport(raw)
}

func writeSlot(stdout, stderr io.Writer, env SlotEnv, deps ProbeDeps, self bool) int {
	rep, err := RunSlotProbe(env, deps)
	if rep.MAC == "" {
		if err != nil {
			fmt.Fprintln(stderr, err)
		}
		return 2
	}
	rep.SelfTest = self
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err2 := enc.Encode(rep); err2 != nil {
		fmt.Fprintln(stderr, err2)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "probe attempts incomplete: %v\n", err)
	}
	return 0
}

func lookupHost(name string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", name)
	if err != nil {
		return "", err
	}
	if len(ips) == 0 {
		return "", errors.New("no address")
	}
	return ips[0].String(), nil
}
