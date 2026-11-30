package netgw

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

const clusterSuffix = ".svc.cluster.local"

// Resolver looks up a name the gateway does not serve from its cluster table.
// A not-found result must be ErrNotFound or a net.DNSError with IsNotFound
// so the guest receives NXDOMAIN instead of a failure.
type Resolver interface {
	Lookup(ctx context.Context, name string) ([]net.IP, error)
}

// ErrNotFound is the resolver's NXDOMAIN.
var ErrNotFound = errors.New("netgw: name not found")

// SystemResolver uses the host resolver. Answers still pass the rebinding
// filter, and the dial gate checks the address again.
type SystemResolver struct{}

// Lookup implements Resolver.
func (SystemResolver) Lookup(ctx context.Context, name string) ([]net.IP, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", name)
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return nil, ErrNotFound
		}
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, net.IP(a.AsSlice()))
	}
	return out, nil
}

// ClusterTable is the static *.svc.cluster.local map. A later snapshot
// fills it; lookups do not leave the supervisor.
type ClusterTable struct {
	mu  sync.RWMutex
	rec map[string]net.IP
}

// Set records one name. name may be absolute. A nil IP removes it.
func (t *ClusterTable) Set(name string, ip net.IP) {
	if t == nil {
		return
	}
	key := normalizeName(name)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rec == nil {
		t.rec = map[string]net.IP{}
	}
	if ip == nil {
		delete(t.rec, key)
		return
	}
	t.rec[key] = canon(ip)
}

// Replace swaps the whole table. Names absent from rec are removed, so a
// snapshot cannot leave a previous pod's cluster names in place.
func (t *ClusterTable) Replace(rec map[string]net.IP) {
	if t == nil {
		return
	}
	next := make(map[string]net.IP, len(rec))
	for name, ip := range rec {
		c := canon(ip)
		if c == nil || name == "" {
			continue
		}
		next[normalizeName(name)] = c
	}
	t.mu.Lock()
	t.rec = next
	t.mu.Unlock()
}

// Lookup returns a table hit.
func (t *ClusterTable) Lookup(name string) (net.IP, bool) {
	if t == nil {
		return nil, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	ip, ok := t.rec[normalizeName(name)]
	if !ok || ip == nil {
		return nil, false
	}
	return append(net.IP(nil), ip...), true
}

type dnsServer struct {
	policy   *Policy
	cluster  *ClusterTable
	resolver Resolver
	// adm is the gateway admission lock. clusterAnswer holds it so one
	// reply observes the policy and the cluster table from one snapshot.
	adm *sync.Mutex
}

func (d dnsServer) reply(query []byte) []byte {
	if len(query) < 12 {
		return nil
	}
	id := binary.BigEndian.Uint16(query[0:2])
	qd := binary.BigEndian.Uint16(query[4:6])
	if qd != 1 {
		return dnsAnswer(id, query, 12, 1, 0, nil)
	}
	name, off, err := decodeName(query, 12)
	if err != nil || off+4 > len(query) {
		return dnsAnswer(id, query, 12, 1, 0, nil)
	}
	qtype := binary.BigEndian.Uint16(query[off:])
	qclass := binary.BigEndian.Uint16(query[off+2:])
	qend := off + 4
	if qclass != 1 && qclass != 255 {
		return dnsAnswer(id, query, qend, 4, qtype, nil)
	}
	if strings.HasSuffix(strings.ToLower(name), clusterSuffix) {
		return d.clusterAnswer(id, query, qend, qtype, name)
	}
	return d.upstreamAnswer(id, query, qend, qtype, name)
}

func (d dnsServer) clusterAnswer(id uint16, query []byte, qend int, qtype uint16, name string) []byte {
	if d.adm != nil {
		d.adm.Lock()
		defer d.adm.Unlock()
	}
	ip, ok := d.cluster.Lookup(name)
	if !ok {
		return dnsAnswer(id, query, qend, 3, qtype, nil)
	}
	if d.policy != nil && !d.policy.ClusterAnswer(ip) {
		return dnsAnswer(id, query, qend, 5, qtype, nil)
	}
	if !familyMatch(qtype, ip) {
		return dnsAnswer(id, query, qend, 0, qtype, nil)
	}
	return dnsAnswer(id, query, qend, 0, qtype, []net.IP{ip})
}

func (d dnsServer) upstreamAnswer(id uint16, query []byte, qend int, qtype uint16, name string) []byte {
	if d.resolver == nil || (qtype != 1 && qtype != 28) {
		return dnsAnswer(id, query, qend, 0, qtype, nil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := d.resolver.Lookup(ctx, name)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return dnsAnswer(id, query, qend, 3, qtype, nil)
		}
		return dnsAnswer(id, query, qend, 2, qtype, nil)
	}
	var kept []net.IP
	blocked := false
	for _, ip := range ips {
		if !familyMatch(qtype, ip) {
			continue
		}
		if d.policy != nil && !d.policy.AnswerAllowed(ip) {
			blocked = true
			continue
		}
		kept = append(kept, canon(ip))
	}
	if len(kept) == 0 && blocked {
		return dnsAnswer(id, query, qend, 5, qtype, nil)
	}
	return dnsAnswer(id, query, qend, 0, qtype, kept)
}

func familyMatch(qtype uint16, ip net.IP) bool {
	v4 := ip.To4() != nil
	switch qtype {
	case 1:
		return v4
	case 28:
		return !v4 && ip.To16() != nil
	default:
		return false
	}
}

func normalizeName(name string) string {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	return name
}

func decodeName(msg []byte, off int) (string, int, error) {
	if off < 0 || off >= len(msg) {
		return "", 0, errors.New("name")
	}
	var b strings.Builder
	pos := off
	end := -1
	jumps := 0
	labels := 0
	for {
		if pos >= len(msg) || labels > 128 {
			return "", 0, errors.New("name")
		}
		n := int(msg[pos])
		switch {
		case n == 0:
			if end < 0 {
				end = pos + 1
			}
			return b.String(), end, nil
		case n&0xC0 == 0xC0:
			if pos+1 >= len(msg) {
				return "", 0, errors.New("name")
			}
			ptr := int(n&0x3F)<<8 | int(msg[pos+1])
			if ptr >= len(msg) {
				return "", 0, errors.New("name")
			}
			if end < 0 {
				end = pos + 2
			}
			jumps++
			if jumps > 8 {
				return "", 0, errors.New("name")
			}
			pos = ptr
		case n&0xC0 != 0:
			return "", 0, errors.New("name")
		default:
			if n > 63 || pos+1+n > len(msg) {
				return "", 0, errors.New("name")
			}
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.Write(msg[pos+1 : pos+1+n])
			pos += 1 + n
			labels++
		}
	}
}

func dnsAnswer(id uint16, query []byte, qend, rcode int, qtype uint16, answers []net.IP) []byte {
	flags := uint16(0x8000 | 0x0080) // QR, RA
	if len(query) >= 3 && query[2]&0x01 != 0 {
		flags |= 0x0100 // RD
	}
	flags |= uint16(rcode) & 0x0f
	qd := 0
	var question []byte
	if qend > 12 && qend <= len(query) && rcode != 1 {
		qd = 1
		question = query[12:qend]
	}
	if rcode == 1 {
		qd = 0
		question = nil
		answers = nil
	}
	buf := make([]byte, 12, 12+len(question)+16*len(answers))
	binary.BigEndian.PutUint16(buf[0:], id)
	binary.BigEndian.PutUint16(buf[2:], flags)
	binary.BigEndian.PutUint16(buf[4:], uint16(qd))
	binary.BigEndian.PutUint16(buf[6:], uint16(len(answers)))
	buf = append(buf, question...)
	for _, ip := range answers {
		buf = append(buf, 0xC0, 0x0C)
		var rd []byte
		typ := qtype
		if v4 := ip.To4(); v4 != nil {
			rd = append([]byte(nil), v4...)
			if typ == 0 {
				typ = 1
			}
		} else {
			rd = append([]byte(nil), ip.To16()...)
			if typ == 0 {
				typ = 28
			}
		}
		var tail [10]byte
		binary.BigEndian.PutUint16(tail[0:], typ)
		binary.BigEndian.PutUint16(tail[2:], 1)
		binary.BigEndian.PutUint32(tail[4:], 30)
		binary.BigEndian.PutUint16(tail[8:], uint16(len(rd)))
		buf = append(buf, tail[:]...)
		buf = append(buf, rd...)
	}
	return buf
}

func serveDNSStream(conn net.Conn, d dnsServer, idle time.Duration) {
	defer func() { _ = conn.Close() }()
	for {
		if idle > 0 {
			_ = conn.SetReadDeadline(time.Now().Add(idle))
		}
		var nbuf [2]byte
		if _, err := io.ReadFull(conn, nbuf[:]); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint16(nbuf[:]))
		if n == 0 || n > 4096 {
			return
		}
		q := make([]byte, n)
		if _, err := io.ReadFull(conn, q); err != nil {
			return
		}
		resp := d.reply(q)
		if resp == nil {
			return
		}
		binary.BigEndian.PutUint16(nbuf[:], uint16(len(resp)))
		if _, err := conn.Write(nbuf[:]); err != nil {
			return
		}
		if _, err := conn.Write(resp); err != nil {
			return
		}
	}
}

func serveDNSPacket(conn net.Conn, d dnsServer, idle time.Duration) {
	defer func() { _ = conn.Close() }()
	buf := make([]byte, 2048)
	for {
		if idle > 0 {
			_ = conn.SetReadDeadline(time.Now().Add(idle))
		}
		n, err := conn.Read(buf)
		if n > 0 {
			resp := d.reply(buf[:n])
			if resp != nil {
				_, _ = conn.Write(resp)
			}
		}
		if err != nil {
			return
		}
	}
}

func encodeName(name string) []byte {
	name = normalizeName(name)
	var b []byte
	if name == "" {
		return []byte{0}
	}
	for _, label := range strings.Split(name, ".") {
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	return append(b, 0)
}

func dnsQuery(id uint16, name string, qtype uint16) []byte {
	qname := encodeName(name)
	buf := make([]byte, 12+len(qname)+4)
	binary.BigEndian.PutUint16(buf[0:], id)
	binary.BigEndian.PutUint16(buf[2:], 0x0100) // RD
	binary.BigEndian.PutUint16(buf[4:], 1)
	copy(buf[12:], qname)
	off := 12 + len(qname)
	binary.BigEndian.PutUint16(buf[off:], qtype)
	binary.BigEndian.PutUint16(buf[off+2:], 1)
	return buf
}
