package netprobe

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"discovery/app/core/netproxy"
)

const (
	// MaxDiscoveryPPS limits subnet scan rate to avoid flooding customer LANs.
	MaxDiscoveryPPS = 50
	// MaxDiscoveryHosts caps hosts scanned per subnet invocation (matches /22 limit).
	MaxDiscoveryHosts = 1024
)

// DefaultFingerprintPorts are TCP ports probed during LAN discovery.
var DefaultFingerprintPorts = []int{22, 80, 443, 554, 3389, 4370, 9100}

// DiscoveryScanner performs rate-limited LAN discovery (1 concurrent scan per site).
type DiscoveryScanner struct {
	running atomic.Bool
	sem     chan struct{}
}

// NewDiscoveryScanner creates a scanner bounded by MaxConcurrentPolls.
func NewDiscoveryScanner() *DiscoveryScanner {
	return &DiscoveryScanner{
		sem: make(chan struct{}, MaxConcurrentPolls),
	}
}

// ExpandSubnet enumerates usable host IPs inside prefix, capped at maxHosts.
func ExpandSubnet(prefix netip.Prefix, maxHosts int) []netip.Addr {
	if !prefix.IsValid() || maxHosts <= 0 {
		return nil
	}
	masked := prefix.Masked()
	if !masked.Addr().Is4() {
		return nil
	}
	var out []netip.Addr
	addr := masked.Addr().Next()
	for masked.Contains(addr) && len(out) < maxHosts {
		next := addr.Next()
		// Skip network and broadcast addresses for prefixes smaller than /31.
		if masked.Bits() < 31 && !masked.Contains(next) {
			break
		}
		out = append(out, addr)
		addr = next
	}
	return out
}

// ScanSubnets runs a rate-limited (<= 50 pps) discovery scan across allowedSubnets.
// Returns an error immediately if another scan is already running for this site.
func (d *DiscoveryScanner) ScanSubnets(
	ctx context.Context,
	allowedSubnets []netip.Prefix,
	allowCgnat bool,
	creds []*CredentialProfile,
) ([]DiscoveryCandidate, error) {
	if !d.running.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("descoberta de rede ja esta em execucao para este site")
	}
	defer d.running.Store(false)

	var targets []netip.Addr
	for _, sub := range allowedSubnets {
		hosts := ExpandSubnet(sub, MaxDiscoveryHosts-len(targets))
		targets = append(targets, hosts...)
		if len(targets) >= MaxDiscoveryHosts {
			break
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}

	// Rate limiter: strictly <= MaxDiscoveryPPS probes/sec.
	interval := time.Second / MaxDiscoveryPPS
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var (
		mu         sync.Mutex
		wg         sync.WaitGroup
		candidates []DiscoveryCandidate
	)

	for _, ip := range targets {
		select {
		case <-ctx.Done():
			wg.Wait()
			return candidates, ctx.Err()
		case <-ticker.C:
		}

		// Fail-closed validation before any packet is sent.
		if err := netproxy.ValidateProbeTarget(ip, defaultSNMPPort, allowedSubnets, allowCgnat); err != nil {
			continue
		}

		select {
		case d.sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return candidates, ctx.Err()
		}

		wg.Add(1)
		go func(target netip.Addr) {
			defer wg.Done()
			defer func() { <-d.sem }()

			cand, ok := d.probeHost(ctx, target, allowedSubnets, allowCgnat, creds)
			if !ok {
				return
			}
			mu.Lock()
			candidates = append(candidates, cand)
			mu.Unlock()
		}(ip)
	}

	wg.Wait()
	return candidates, nil
}

func (d *DiscoveryScanner) probeHost(
	ctx context.Context,
	ip netip.Addr,
	allowedSubnets []netip.Prefix,
	allowCgnat bool,
	creds []*CredentialProfile,
) (DiscoveryCandidate, bool) {
	cand := DiscoveryCandidate{
		IPAddress:        ip.String(),
		DetectedCategory: "Other",
	}

	// 1) TCP fingerprinting ports
	var openPorts []int
	dialer := net.Dialer{Timeout: 350 * time.Millisecond}
	for _, port := range DefaultFingerprintPorts {
		if err := netproxy.ValidateProbeTarget(ip, port, allowedSubnets, allowCgnat); err != nil {
			continue
		}
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(port)))
		if err == nil {
			_ = conn.Close()
			openPorts = append(openPorts, port)
		}
	}
	cand.OpenPorts = openPorts

	// 2) SNMP sysObjectID / sysDescr fingerprinting (strictly read-only)
	for _, cred := range creds {
		if cred == nil {
			continue
		}
		// Pass nil sem: ScanSubnets already acquired one slot from d.sem for this goroutine.
		client, err := NewReadOnlySNMPClient(ip.String(), cred, allowedSubnets, allowCgnat, nil)
		if err != nil {
			continue
		}
		pdus, err := client.Get(ctx, []string{OIDSysObjectID, OIDSysDescr, OIDSysName})
		_ = client.Close()
		if err != nil || len(pdus) == 0 {
			continue
		}
		cand.SnmpReachable = true
		for _, pdu := range pdus {
			switch pdu.Name {
			case OIDSysObjectID:
				cand.SysObjectID = PDUToString(pdu)
			case OIDSysDescr:
				cand.SysDescr = PDUToString(pdu)
			case OIDSysName:
				cand.Hostname = PDUToString(pdu)
			}
		}
		_, cat, vendor := DetectProfile(cand.SysObjectID, cand.SysDescr)
		cand.DetectedCategory = cat
		cand.Vendor = vendor
		break
	}

	if !cand.SnmpReachable && len(cand.OpenPorts) == 0 {
		// Fallback ICMP/UDP ping probe (works unprivileged on Linux via UDP/33434)
		if pingReachable(ctx, ip, allowedSubnets, allowCgnat) {
			return cand, true
		}
		return cand, false
	}

	if !cand.SnmpReachable {
		cand.DetectedCategory = inferCategoryFromPorts(cand.OpenPorts)
	}
	return cand, true
}

func inferCategoryFromPorts(ports []int) string {
	for _, p := range ports {
		switch p {
		case 9100:
			return "Printer"
		case 554:
			return "Camera"
		case 3389:
			return "ServerAgentless"
		}
	}
	return "Other"
}

// pingReachable performs a lightweight unprivileged UDP reachability check
// fallback for environments without CAP_NET_RAW ICMP privileges.
// Always gated by netproxy.ValidateProbeTarget.
func pingReachable(ctx context.Context, ip netip.Addr, allowedSubnets []netip.Prefix, allowCgnat bool) bool {
	const udpProbePort = 33434
	if err := netproxy.ValidateProbeTarget(ip, udpProbePort, allowedSubnets, allowCgnat); err != nil {
		return false
	}
	dialer := net.Dialer{Timeout: 250 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "udp", net.JoinHostPort(ip.String(), strconv.Itoa(udpProbePort)))
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(250 * time.Millisecond))
	if _, err := conn.Write([]byte{0}); err != nil {
		return false
	}
	var buf [1]byte
	_, readErr := conn.Read(buf[:])
	if readErr == nil {
		return true
	}
	// An active host returning ICMP port unreachable surfaces as connection refused.
	if opErr, ok := readErr.(*net.OpError); ok && opErr.Err != nil {
		msg := opErr.Err.Error()
		if msg == "connection refused" || msg == "wsarecv: An existing connection was forcibly closed by the remote host." {
			return true
		}
	}
	return false
}
