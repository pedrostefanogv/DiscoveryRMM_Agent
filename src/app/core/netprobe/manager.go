package netprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"discovery/app/core/netproxy"

	"github.com/gosnmp/gosnmp"
)

const (
	defaultLeaseRefreshInterval = 30 * time.Second
	defaultPollInterval         = 300 * time.Second
	minPollInterval             = 60 * time.Second
)

// Manager runs the lease-controlled network probe polling loop.
// Credentials live STRICTLY in RAM inside m.creds and are zeroed immediately
// when the probe loses its lease, is demoted, or stops.
type Manager struct {
	mu             sync.RWMutex
	siteID         string
	active         bool
	leaseExpiresAt time.Time
	allowedSubnets []netip.Prefix
	allowCgnat     bool
	pollInterval   time.Duration
	creds          map[string]*CredentialProfile
	devices        []NetworkDeviceTarget

	outbox      *Outbox
	scanner     *DiscoveryScanner
	sem         chan struct{}
	httpClient  *http.Client
	baseURL     string
	baseURLFunc func() string
	authHeader  func() string
	agentID     func() string
	logf        func(string)
	fetchPolicy func(ctx context.Context) (*ProbePolicy, error)
}

// Config configures a network probe Manager.
type Config struct {
	BaseURL     string
	BaseURLFunc func() string
	HTTPClient  *http.Client
	AuthHeader  func() string
	AgentID     func() string
	Logf        func(string)
}

// NewManager creates a disabled-by-default probe Manager (no credentials stored).
func NewManager(cfg Config) *Manager {
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	logFn := cfg.Logf
	if logFn == nil {
		logFn = func(string) {}
	}
	outbox := NewOutbox(cfg.BaseURL, hc, cfg.AuthHeader)
	outbox.baseURLFunc = cfg.BaseURLFunc
	outbox.SetAgentIDFunc(cfg.AgentID)

	m := &Manager{
		pollInterval: defaultPollInterval,
		creds:        make(map[string]*CredentialProfile),
		outbox:       outbox,
		scanner:      NewDiscoveryScanner(),
		sem:          make(chan struct{}, MaxConcurrentPolls),
		httpClient:   hc,
		baseURL:      strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		baseURLFunc:  cfg.BaseURLFunc,
		authHeader:   cfg.AuthHeader,
		agentID:      cfg.AgentID,
		logf:         logFn,
	}
	m.fetchPolicy = m.defaultFetchPolicy
	return m
}

func (m *Manager) resolveBaseURL() string {
	if m.baseURLFunc != nil {
		if u := strings.TrimRight(strings.TrimSpace(m.baseURLFunc()), "/"); u != "" {
			return u
		}
	}
	return m.baseURL
}

// ApplyPolicy updates RAM state from an ephemeral ProbePolicy.
// If the probe is no longer active or its lease expired, all SNMP credentials
// are immediately zeroed and dropped from memory.
func (m *Manager) ApplyPolicy(policy *ProbePolicy, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if policy == nil || !policy.IsActiveProbe || (!policy.LeaseExpiresAt.IsZero() && !policy.LeaseExpiresAt.After(now)) {
		m.clearStateLocked()
		return
	}

	// Replace credentials cleanly: zero old ones first.
	m.clearCredentialsLocked()

	m.siteID = policy.SiteID
	m.active = true
	m.leaseExpiresAt = policy.LeaseExpiresAt
	m.allowedSubnets = parsePrefixes(policy.AllowedSubnets)
	m.allowCgnat = policy.AllowCgnat
	if policy.DefaultPollIntervalS >= int(minPollInterval.Seconds()) {
		m.pollInterval = time.Duration(policy.DefaultPollIntervalS) * time.Second
	} else {
		m.pollInterval = defaultPollInterval
	}

	newCreds := make(map[string]*CredentialProfile, len(policy.Credentials))
	for i := range policy.Credentials {
		wc := &policy.Credentials[i]
		cp := &CredentialProfile{
			ID:              wc.ID,
			Protocol:        wc.Protocol,
			Port:            wc.Port,
			V2cCommunity:    []byte(wc.V2cCommunity),
			V3Username:      wc.V3Username,
			V3SecurityLevel: wc.V3SecurityLevel,
			V3AuthProtocol:  wc.V3AuthProtocol,
			V3AuthPass:      []byte(wc.V3AuthPass),
			V3PrivProtocol:  wc.V3PrivProtocol,
			V3PrivPass:      []byte(wc.V3PrivPass),
		}
		// Wipe wire copies immediately.
		wc.V2cCommunity = ""
		wc.V3AuthPass = ""
		wc.V3PrivPass = ""
		newCreds[cp.ID] = cp
	}
	m.creds = newCreds

	m.devices = make([]NetworkDeviceTarget, len(policy.Devices))
	copy(m.devices, policy.Devices)
}

// Demote immediately clears active state and zeroes all SNMP credentials in RAM.
func (m *Manager) Demote() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clearStateLocked()
}

func (m *Manager) clearStateLocked() {
	m.clearCredentialsLocked()
	m.active = false
	m.siteID = ""
	m.leaseExpiresAt = time.Time{}
	m.allowedSubnets = nil
	m.allowCgnat = false
	m.devices = nil
	m.pollInterval = defaultPollInterval
}

func (m *Manager) clearCredentialsLocked() {
	for id, cp := range m.creds {
		cp.Zero()
		delete(m.creds, id)
	}
	m.creds = make(map[string]*CredentialProfile)
}

// HasCredentials reports whether any SNMP credentials are currently held in RAM.
func (m *Manager) HasCredentials() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.creds) > 0
}

// IsActive reports whether this agent currently holds a valid active probe lease.
func (m *Manager) IsActive(now time.Time) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.active {
		return false
	}
	if !m.leaseExpiresAt.IsZero() && !m.leaseExpiresAt.After(now) {
		return false
	}
	return true
}

func (m *Manager) currentPollInterval() time.Duration {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.pollInterval >= minPollInterval {
		return m.pollInterval
	}
	return defaultPollInterval
}

// Run fetches the policy immediately on startup, then runs the lease refresh
// and polling loop until ctx is canceled. All credentials are zeroed on exit.
func (m *Manager) Run(ctx context.Context) {
	defer m.Demote()

	// Fetch policy immediately on startup (don't wait 30s).
	if policy, err := m.fetchPolicy(ctx); err == nil {
		m.ApplyPolicy(policy, time.Now().UTC())
		if m.IsActive(time.Now().UTC()) {
			m.pollOnce(ctx)
		}
	}

	leaseTicker := time.NewTicker(defaultLeaseRefreshInterval)
	defer leaseTicker.Stop()

	activeInterval := m.currentPollInterval()
	pollTicker := time.NewTicker(activeInterval)
	defer pollTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-leaseTicker.C:
			policy, err := m.fetchPolicy(ctx)
			if err != nil {
				m.Demote()
				continue
			}
			m.ApplyPolicy(policy, time.Now().UTC())
			if next := m.currentPollInterval(); next != activeInterval {
				activeInterval = next
				pollTicker.Reset(activeInterval)
			}
		case <-pollTicker.C:
			if !m.IsActive(time.Now().UTC()) {
				m.Demote()
				continue
			}
			m.pollOnce(ctx)
		}
	}
}

func (m *Manager) defaultFetchPolicy(ctx context.Context) (*ProbePolicy, error) {
	baseURL := m.resolveBaseURL()
	if baseURL == "" {
		return nil, fmt.Errorf("baseURL de rede nao configurado")
	}
	var authVal, agentIDVal string
	if m.authHeader != nil {
		authVal = strings.TrimSpace(m.authHeader())
	}
	if m.agentID != nil {
		agentIDVal = strings.TrimSpace(m.agentID())
	}
	// Skip HTTP call on un-enrolled agents to avoid spamming 401s every 30s.
	if authVal == "" || agentIDVal == "" {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+PolicyPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cache-Control", "no-store")
	req.Header.Set("Authorization", authVal)
	req.Header.Set("X-Agent-ID", agentIDVal)
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusForbidden {
		return nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("policy de rede retornou HTTP %d", resp.StatusCode)
	}
	var policy ProbePolicy
	if err := json.NewDecoder(resp.Body).Decode(&policy); err != nil {
		return nil, err
	}
	return &policy, nil
}

// TriggerDiscovery executes a rate-limited LAN discovery scan using the active
// site lease's allowed subnets and deep-cloned RAM-only credentials.
// Refreshes policy first when configured so newly saved subnets/credentials or
// recently granted leases take effect immediately.
func (m *Manager) TriggerDiscovery(ctx context.Context) (int, error) {
	if m.fetchPolicy != nil && m.resolveBaseURL() != "" {
		if p, err := m.fetchPolicy(ctx); err == nil && p != nil {
			m.ApplyPolicy(p, time.Now().UTC())
		}
	}

	m.mu.RLock()
	if !m.active {
		m.mu.RUnlock()
		return 0, fmt.Errorf("agente nao e o probe ativo do site")
	}
	siteID := m.siteID
	subnets := append([]netip.Prefix(nil), m.allowedSubnets...)
	allowCgnat := m.allowCgnat
	creds := make([]*CredentialProfile, 0, len(m.creds))
	for _, c := range m.creds {
		creds = append(creds, c.Clone())
	}
	m.mu.RUnlock()
	defer func() {
		for _, c := range creds {
			c.Zero()
		}
	}()

	cands, err := m.scanner.ScanSubnets(ctx, subnets, allowCgnat, creds)
	if err != nil {
		return 0, err
	}
	if len(cands) > 0 && m.outbox != nil {
		_ = m.outbox.Send(ctx, IngestBatch{
			SiteID:     siteID,
			SentAt:     time.Now().UTC(),
			Candidates: cands,
		})
	}
	return len(cands), nil
}

func (m *Manager) pollOnce(ctx context.Context) {
	m.mu.RLock()
	siteID := m.siteID
	subnets := append([]netip.Prefix(nil), m.allowedSubnets...)
	allowCgnat := m.allowCgnat
	devices := append([]NetworkDeviceTarget(nil), m.devices...)
	// Deep-clone credentials under RLock to eliminate races with ApplyPolicy/Zero.
	creds := make(map[string]*CredentialProfile, len(m.creds))
	for k, v := range m.creds {
		creds[k] = v.Clone()
	}
	m.mu.RUnlock()
	defer func() {
		for _, c := range creds {
			c.Zero()
		}
	}()

	if len(devices) == 0 {
		return
	}

	now := time.Now().UTC()
	var (
		mu         sync.Mutex
		wg         sync.WaitGroup
		samples    []MetricSample
		statuses   []DeviceStatusReport
		interfaces []InterfaceStatusReport
		events     []DeviceEvent
	)

	for _, dev := range devices {
		select {
		case m.sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		go func(d NetworkDeviceTarget) {
			defer wg.Done()
			defer func() { <-m.sem }()

			status, devSamples, devIfaces, devEvents := pollSingleDevice(ctx, d, creds[d.CredentialProfileID], subnets, allowCgnat, now)
			mu.Lock()
			statuses = append(statuses, status)
			samples = append(samples, devSamples...)
			interfaces = append(interfaces, devIfaces...)
			events = append(events, devEvents...)
			mu.Unlock()
		}(dev)
	}
	wg.Wait()

	if (len(samples) > 0 || len(statuses) > 0 || len(interfaces) > 0 || len(events) > 0) && m.outbox != nil {
		_ = m.outbox.Send(ctx, IngestBatch{
			SiteID:         siteID,
			SentAt:         now,
			Samples:        samples,
			DeviceStatuses: statuses,
			Interfaces:     interfaces,
			Events:         events,
		})
	}
}

func pollSingleDevice(
	ctx context.Context,
	d NetworkDeviceTarget,
	cred *CredentialProfile,
	subnets []netip.Prefix,
	allowCgnat bool,
	now time.Time,
) (DeviceStatusReport, []MetricSample, []InterfaceStatusReport, []DeviceEvent) {
	status := DeviceStatusReport{
		NetworkDeviceID: d.ID,
		IsReachable:     false,
		PacketLossPct:   100,
		Metrics:         make(map[string]float64),
	}
	var devSamples []MetricSample
	var devIfaces []InterfaceStatusReport
	var devEvents []DeviceEvent

	addr, parseErr := netip.ParseAddr(strings.TrimSpace(d.IPAddress))
	if parseErr != nil {
		return status, nil, nil, nil
	}

	// 1) TCP/UDP reachability check (works for both icmp_tcp and SNMP devices).
	start := time.Now()
	if d.IcmpEnabled || d.ProfileKey == "icmp_tcp" || cred == nil {
		reachable := false
		for _, port := range d.TCPPorts {
			if err := netproxy.ValidateProbeTarget(addr, port, subnets, allowCgnat); err != nil {
				continue
			}
			dialer := net.Dialer{Timeout: 500 * time.Millisecond}
			conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(addr.String(), strconv.Itoa(port)))
			if err == nil {
				_ = conn.Close()
				reachable = true
				break
			}
		}
		if !reachable && pingReachable(ctx, addr, subnets, allowCgnat) {
			reachable = true
		}
		if reachable {
			lat := float64(time.Since(start).Microseconds()) / 1000.0
			status.IsReachable = true
			status.LatencyMs = lat
			status.PacketLossPct = 0
			status.Metrics["icmp.latency_ms"] = lat
			status.Metrics["icmp.packet_loss_pct"] = 0
			devSamples = append(devSamples,
				MetricSample{NetworkDeviceID: d.ID, MetricKey: "icmp.latency_ms", Value: lat, CollectedAt: now},
				MetricSample{NetworkDeviceID: d.ID, MetricKey: "icmp.packet_loss_pct", Value: 0, CollectedAt: now},
			)
		}
	}

	// 2) SNMP polling when credential and MIB profile are configured.
	if cred == nil || d.ProfileKey == "icmp_tcp" {
		return status, devSamples, devIfaces, devEvents
	}
	profile, ok := DayOneProfiles[d.ProfileKey]
	if !ok {
		return status, devSamples, devIfaces, devEvents
	}

	// Pass nil sem: caller already holds one slot from m.sem.
	client, err := NewReadOnlySNMPClient(d.IPAddress, cred, subnets, allowCgnat, nil)
	if err != nil {
		return status, devSamples, devIfaces, devEvents
	}
	defer func() { _ = client.Close() }()

	summary := make(map[string]any)
	var oids []string
	keyByOID := make(map[string]string, len(profile.ScalarOIDs))
	for k, oid := range profile.ScalarOIDs {
		oids = append(oids, oid)
		keyByOID[oid] = k
	}
	if len(oids) > 0 {
		pdus, getErr := client.Get(ctx, oids)
		if getErr != nil {
			devEvents = append(devEvents, DeviceEvent{
				NetworkDeviceID: d.ID,
				Severity:        "Warning",
				EventType:       "snmp_timeout",
				Message:         "SNMP timeout",
				OccurredAt:      now,
			})
			return status, devSamples, devIfaces, devEvents
		}
		status.IsReachable = true
		status.PacketLossPct = 0

		if d.ProfileKey == "ups_rfc1628" || d.ProfileKey == "ups_apc" {
			upsSamples := ParseUPSMetrics(d.ID, pdus, now)
			devSamples = append(devSamples, upsSamples...)
			for _, s := range upsSamples {
				summary[s.MetricKey] = s.Value
				status.Metrics[s.MetricKey] = s.Value
			}
			for _, pdu := range pdus {
				if strings.TrimSpace(pdu.Name) == OIDSysUpTime {
					if ticks, okT := PDUToFloat(pdu); okT {
						status.UptimeSeconds = int64(ticks / 100.0)
					}
					break
				}
			}
		} else {
			for _, pdu := range pdus {
				if key, found := keyByOID[pdu.Name]; found {
					if val, okNum := PDUToFloat(pdu); okNum {
						scaled := ScaleScalarMetric(d.ProfileKey, key, val)
						if key == "uptime_ticks" {
							status.UptimeSeconds = int64(scaled / 100.0)
							continue
						}
						devSamples = append(devSamples, MetricSample{
							NetworkDeviceID: d.ID,
							MetricKey:       key,
							Value:           scaled,
							CollectedAt:     now,
						})
						summary[key] = scaled
						status.Metrics[key] = scaled
					}
				}
			}
		}
	}

	// 3) BulkWalk tables for printers (CMYK toner) and switches/firewalls (IF-MIB 64-bit).
	if len(profile.WalkOIDs) > 0 {
		walked := make(map[string][]gosnmp.SnmpPDU, len(profile.WalkOIDs))
		for _, rootOID := range profile.WalkOIDs {
			pdus, walkErr := client.BulkWalk(ctx, rootOID)
			if walkErr == nil {
				walked[rootOID] = pdus
			}
		}

		if d.ProfileKey == "printer_rfc3805" {
			toners := ParseTonerLevels(
				d.ID,
				walked[OIDPrtMarkerSuppliesDescr],
				walked[OIDPrtMarkerSuppliesMax],
				walked[OIDPrtMarkerSuppliesLevel],
				now,
			)
			devSamples = append(devSamples, toners...)
			for _, s := range toners {
				summary[s.MetricKey] = s.Value
				status.Metrics[s.MetricKey] = s.Value
			}
		} else {
			monitored := make(map[int]bool, len(d.MonitoredIfIndexes))
			for _, idx := range d.MonitoredIfIndexes {
				monitored[idx] = true
			}
			inSamples := ParseIFMIB64Bit(d.ID, "if.in_bps", walked[OIDIfHCInOctets], monitored, now)
			outSamples := ParseIFMIB64Bit(d.ID, "if.out_bps", walked[OIDIfHCOutOctets], monitored, now)
			inErrSamples := ParseIFMIB64Bit(d.ID, "if.errors_in", walked[OIDIfInErrors], monitored, now)
			outErrSamples := ParseIFMIB64Bit(d.ID, "if.errors_out", walked[OIDIfOutErrors], monitored, now)
			devSamples = append(devSamples, inSamples...)
			devSamples = append(devSamples, outSamples...)
			devSamples = append(devSamples, inErrSamples...)
			devSamples = append(devSamples, outErrSamples...)

			inByIdx := indexSuffixFloat(walked[OIDIfHCInOctets])
			outByIdx := indexSuffixFloat(walked[OIDIfHCOutOctets])
			errInByIdx := indexSuffixFloat(walked[OIDIfInErrors])
			errOutByIdx := indexSuffixFloat(walked[OIDIfOutErrors])
			ifNames := indexSuffixString(walked[OIDIfName])
			ifAdmins := indexSuffixFloat(walked[OIDIfAdminStatus])
			ifOpers := indexSuffixFloat(walked[OIDIfOperStatus])
			for idxStr, name := range ifNames {
				idx, convErr := strconv.Atoi(idxStr)
				if convErr != nil {
					continue
				}
				if len(monitored) > 0 && !monitored[idx] {
					continue
				}
				adminStr := "unknown"
				if v, okA := ifAdmins[idxStr]; okA {
					if int(v) == 1 {
						adminStr = "up"
					} else {
						adminStr = "down"
					}
				}
				operStr := "unknown"
				if v, okO := ifOpers[idxStr]; okO {
					if int(v) == 1 {
						operStr = "up"
					} else {
						operStr = "down"
					}
				}
				devIfaces = append(devIfaces, InterfaceStatusReport{
					NetworkDeviceID: d.ID,
					IfIndex:         idx,
					Name:            name,
					AdminStatus:     adminStr,
					OperStatus:      operStr,
					LastInBps:       int64(inByIdx[idxStr]),
					LastOutBps:      int64(outByIdx[idxStr]),
					LastErrorsIn:    int64(errInByIdx[idxStr]),
					LastErrorsOut:   int64(errOutByIdx[idxStr]),
				})
			}
		}
	}

	if len(status.Metrics) == 0 {
		status.Metrics = nil
	}
	if len(summary) > 0 {
		if raw, mErr := json.Marshal(summary); mErr == nil {
			status.SummaryJSON = string(raw)
		}
	}
	return status, devSamples, devIfaces, devEvents
}
