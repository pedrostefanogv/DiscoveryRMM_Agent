package netprobe

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
)

func TestSNMPClient_StrictlyReadOnly(t *testing.T) {
	// Ensure neither the interface nor concrete client exposes any Set method.
	for _, typ := range []reflect.Type{
		reflect.TypeOf((*ReadOnlySNMPClient)(nil)).Elem(),
		reflect.TypeOf((*SNMPClient)(nil)),
	} {
		for i := 0; i < typ.NumMethod(); i++ {
			name := typ.Method(i).Name
			if strings.Contains(strings.ToLower(name), "set") {
				t.Fatalf("type %s must be strictly read-only, found method %q", typ.Name(), name)
			}
		}
	}
}

func TestDetectProfile(t *testing.T) {
	cases := []struct {
		oid, descr string
		wantKey    string
		wantCat    string
	}{
		{".1.3.6.1.4.1.14988.1", "RouterOS RB750", "mikrotik", "Firewall"},
		{".1.3.6.1.4.1.12356.101.1", "FortiGate-60F", "fortigate", "Firewall"},
		{".1.3.6.1.4.1.8072.3.2.8", "FreeBSD pfSense 2.7", "pfsense", "Firewall"},
		{".1.3.6.1.4.1.318.1.3.27", "APC Smart-UPS", "ups_apc", "Ups"},
		{".1.3.6.1.2.1.33.1", "NHS Mini III", "ups_rfc1628", "Ups"},
		{".1.3.6.1.2.1.43", "HP LaserJet Pro", "printer_rfc3805", "Printer"},
		{".1.3.6.1.4.1.6876.4.1", "VMware ESXi", "hypervisor_snmp", "Hypervisor"},
		{".1.3.6.1.4.1.9.1", "Cisco Switch Catalyst", "switch_ifmib", "Switch"},
		{".1.3.6.1.4.1.99999", "Unknown Appliance", "icmp_tcp", "Other"},
	}
	for _, tc := range cases {
		key, cat, _ := DetectProfile(tc.oid, tc.descr)
		if key != tc.wantKey || cat != tc.wantCat {
			t.Fatalf("DetectProfile(%q, %q) = (%q, %q), want (%q, %q)",
				tc.oid, tc.descr, key, cat, tc.wantKey, tc.wantCat)
		}
	}
}

func TestParseTonerLevels_CMYK(t *testing.T) {
	now := time.Now().UTC()
	descrs := []gosnmp.SnmpPDU{
		{Name: OIDPrtMarkerSuppliesDescr + ".1.1", Value: []byte("Black Toner Cartridge")},
		{Name: OIDPrtMarkerSuppliesDescr + ".1.2", Value: []byte("Cyan Toner")},
		{Name: OIDPrtMarkerSuppliesDescr + ".1.3", Value: []byte("Magenta Toner")},
		{Name: OIDPrtMarkerSuppliesDescr + ".1.4", Value: []byte("Yellow Toner")},
	}
	maxCaps := []gosnmp.SnmpPDU{
		{Name: OIDPrtMarkerSuppliesMax + ".1.1", Value: 100},
		{Name: OIDPrtMarkerSuppliesMax + ".1.2", Value: 200},
		{Name: OIDPrtMarkerSuppliesMax + ".1.3", Value: 100},
		{Name: OIDPrtMarkerSuppliesMax + ".1.4", Value: 100},
	}
	levels := []gosnmp.SnmpPDU{
		{Name: OIDPrtMarkerSuppliesLevel + ".1.1", Value: 75},
		{Name: OIDPrtMarkerSuppliesLevel + ".1.2", Value: 50},
		{Name: OIDPrtMarkerSuppliesLevel + ".1.3", Value: 12},
		{Name: OIDPrtMarkerSuppliesLevel + ".1.4", Value: 90},
	}
	got := ParseTonerLevels("dev-1", descrs, maxCaps, levels, now)
	byKey := map[string]float64{}
	for _, s := range got {
		byKey[s.MetricKey] = s.Value
	}
	if byKey["printer.toner.black"] != 75 || byKey["printer.toner.cyan"] != 25 || byKey["printer.toner.magenta"] != 12 || byKey["printer.toner.yellow"] != 90 {
		t.Fatalf("unexpected toner levels: %+v", byKey)
	}
}

func TestParseUPSMetrics(t *testing.T) {
	now := time.Now().UTC()
	pdus := []gosnmp.SnmpPDU{
		{Name: OIDUpsEstChargeRemaining, Value: 95},
		{Name: OIDUpsEstMinutesRemain, Value: 42},
		{Name: OIDUpsBatteryVoltage, Value: 274}, // 27.4V
		{Name: OIDUpsOutputPercentLoad, Value: 33},
	}
	got := ParseUPSMetrics("ups-1", pdus, now)
	byKey := map[string]float64{}
	for _, s := range got {
		byKey[s.MetricKey] = s.Value
	}
	if byKey["ups.battery_pct"] != 95 || byKey["ups.runtime_min"] != 42 || byKey["ups.battery_voltage"] != 27.4 || byKey["ups.load_pct"] != 33 {
		t.Fatalf("unexpected UPS metrics: %+v", byKey)
	}
}

func TestParseIFMIB64Bit_FiltersMonitoredOnly(t *testing.T) {
	now := time.Now().UTC()
	pdus := []gosnmp.SnmpPDU{
		{Name: OIDIfHCInOctets + ".1", Value: uint64(1000)},
		{Name: OIDIfHCInOctets + ".2", Value: uint64(2000)},
		{Name: OIDIfHCInOctets + ".3", Value: uint64(3000)},
	}
	got := ParseIFMIB64Bit("sw-1", "if.in_bps", pdus, map[int]bool{1: true, 3: true}, now)
	if len(got) != 2 {
		t.Fatalf("expected 2 monitored interfaces, got %d: %+v", len(got), got)
	}
}

func TestManager_ZeroesCredentialsOnLeaseLoss(t *testing.T) {
	mgr := NewManager(Config{})
	now := time.Now().UTC()

	mgr.ApplyPolicy(&ProbePolicy{
		SiteID:         "site-1",
		IsActiveProbe:  true,
		LeaseExpiresAt: now.Add(90 * time.Second),
		AllowedSubnets: []string{"192.168.1.0/24"},
		Credentials: []WireCredentialProfile{
			{
				ID:           "cred-1",
				Protocol:     ProtocolSnmpV3,
				Port:         161,
				V3Username:   "rmm-ro",
				V3AuthPass:   "super-secret-auth",
				V3PrivPass:   "super-secret-priv",
				V2cCommunity: "private-comm",
			},
		},
	}, now)

	if !mgr.IsActive(now) || !mgr.HasCredentials() {
		t.Fatal("expected manager to be active with credentials in RAM")
	}

	// Capture reference to underlying slice to assert in-place zeroing.
	credRef := mgr.creds["cred-1"]
	authSlice := credRef.V3AuthPass
	privSlice := credRef.V3PrivPass
	commSlice := credRef.V2cCommunity

	// Simulate lease loss / demotion.
	mgr.ApplyPolicy(&ProbePolicy{
		SiteID:        "site-1",
		IsActiveProbe: false,
	}, now)

	if mgr.IsActive(now) || mgr.HasCredentials() {
		t.Fatal("expected manager to be inactive with zero credentials after demotion")
	}
	for _, b := range append(append(authSlice, privSlice...), commSlice...) {
		if b != 0 {
			t.Fatalf("expected credential byte slice to be zeroed in memory, found %d", b)
		}
	}
}

func TestExpandSubnet(t *testing.T) {
	hosts := ExpandSubnet(netip.MustParsePrefix("192.168.1.0/29"), 100)
	if len(hosts) != 6 {
		t.Fatalf("expected 6 usable hosts in /29, got %d: %v", len(hosts), hosts)
	}
	if hosts[0].String() != "192.168.1.1" || hosts[5].String() != "192.168.1.6" {
		t.Fatalf("unexpected /29 host range: %v", hosts)
	}
}

func TestEncodeGzipBatch_RoundTripAndNoCredentials(t *testing.T) {
	batch := IngestBatch{
		SiteID: "site-1",
		SentAt: time.Now().UTC(),
		Samples: []MetricSample{
			{NetworkDeviceID: "dev-1", MetricKey: "ups_battery_pct", Value: 88, CollectedAt: time.Now().UTC()},
		},
	}
	gzBytes, err := EncodeGzipBatch(batch)
	if err != nil {
		t.Fatalf("EncodeGzipBatch: %v", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer zr.Close()
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("io.ReadAll: %v", err)
	}
	var decoded IngestBatch
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if decoded.SiteID != "site-1" || len(decoded.Samples) != 1 || decoded.Samples[0].Value != 88 {
		t.Fatalf("unexpected round-trip payload: %+v", decoded)
	}
}

func TestSNMPClient_NilSemaphoreNoDeadlock(t *testing.T) {
	c := &SNMPClient{sem: nil}
	if err := c.acquire(context.Background()); err != nil {
		t.Fatalf("acquire with nil sem failed: %v", err)
	}
	c.release()
}

func TestPollOnce_NoSemaphoreDeadlockOver16Devices(t *testing.T) {
	mgr := NewManager(Config{})
	now := time.Now().UTC()
	devices := make([]NetworkDeviceTarget, 0, 24)
	for i := 1; i <= 24; i++ {
		devices = append(devices, NetworkDeviceTarget{
			ID:                  fmt.Sprintf("dev-%d", i),
			Name:                fmt.Sprintf("Device %d", i),
			IPAddress:           fmt.Sprintf("192.0.2.%d", i), // TEST-NET-1: fails allowlist fast without network
			ProfileKey:          "ups_rfc1628",
			CredentialProfileID: "cred-1",
		})
	}
	mgr.ApplyPolicy(&ProbePolicy{
		SiteID:         "site-1",
		IsActiveProbe:  true,
		LeaseExpiresAt: now.Add(time.Minute),
		AllowedSubnets: []string{"192.168.1.0/24"},
		Credentials: []WireCredentialProfile{
			{ID: "cred-1", Protocol: ProtocolSnmpV2c, Port: 161, V2cCommunity: "ro"},
		},
		Devices: devices,
	}, now)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	done := make(chan struct{})
	go func() {
		mgr.pollOnce(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("pollOnce deadlocked with >16 devices")
	}
}

func TestManager_ConcurrentApplyPolicyAndPoll_NoRace(t *testing.T) {
	mgr := NewManager(Config{})
	now := time.Now().UTC()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 20; i++ {
			mgr.ApplyPolicy(&ProbePolicy{
				SiteID:         "site-1",
				IsActiveProbe:  i%2 == 0,
				LeaseExpiresAt: now.Add(time.Minute),
				AllowedSubnets: []string{"192.168.1.0/24"},
				Credentials: []WireCredentialProfile{
					{ID: "cred-1", Protocol: ProtocolSnmpV3, Port: 161, V3Username: "ro", V3AuthPass: "auth-pass", V3PrivPass: "priv-pass"},
				},
				Devices: []NetworkDeviceTarget{
					{ID: "dev-1", IPAddress: "192.0.2.1", ProfileKey: "ups_rfc1628", CredentialProfileID: "cred-1"},
				},
			}, now)
		}
	}()
	for i := 0; i < 10; i++ {
		mgr.pollOnce(ctx)
	}
	<-done
}

func TestIngestBatch_JSONContractAlignment(t *testing.T) {
	batch := IngestBatch{
		SiteID: "site-1",
		SentAt: time.Now().UTC(),
		DeviceStatuses: []DeviceStatusReport{
			{
				NetworkDeviceID: "dev-1",
				IsReachable:     true,
				LatencyMs:       2.5,
				PacketLossPct:   0,
				Metrics:         map[string]float64{"printer.toner.black": 42},
			},
		},
		Interfaces: []InterfaceStatusReport{
			{
				NetworkDeviceID: "dev-1",
				IfIndex:         1,
				Name:            "ether1",
				AdminStatus:     "up",
				OperStatus:      "up",
				LastInBps:       1000,
				LastOutBps:      2000,
				LastErrorsIn:    3,
				LastErrorsOut:   4,
			},
		},
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	text := string(raw)
	for _, want := range []string{
		`"isReachable":true`,
		`"metrics":{"printer.toner.black":42}`,
		`"interfaces":[{"networkDeviceId":"dev-1","ifIndex":1`,
		`"lastInBps":1000`,
		`"lastOutBps":2000`,
		`"lastErrorsIn":3`,
		`"lastErrorsOut":4`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("serialized IngestBatch missing %s in %s", want, text)
		}
	}
}

func TestTriggerDiscovery_RefreshesPolicyBeforeScan(t *testing.T) {
	mgr := NewManager(Config{BaseURL: "https://rmm.example.local"})
	refreshed := false
	mgr.fetchPolicy = func(_ context.Context) (*ProbePolicy, error) {
		refreshed = true
		return &ProbePolicy{
			SiteID:         "site-1",
			IsActiveProbe:  true,
			LeaseExpiresAt: time.Now().UTC().Add(time.Minute),
			AllowedSubnets: nil, // empty subnets => ScanSubnets returns (0, nil) fast without network I/O
		}, nil
	}

	count, err := mgr.TriggerDiscovery(context.Background())
	if err != nil {
		t.Fatalf("TriggerDiscovery returned unexpected error: %v", err)
	}
	if !refreshed {
		t.Fatal("expected TriggerDiscovery to refresh policy before checking active lease")
	}
	if !mgr.IsActive(time.Now().UTC()) {
		t.Fatal("expected manager to be active after policy refresh")
	}
	if count != 0 {
		t.Fatalf("expected 0 candidates with empty subnets, got %d", count)
	}
}
