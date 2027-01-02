package netprobe

import (
	"net/netip"
	"time"
)

// CredentialProtocol identifies the SNMP protocol version for a profile.
type CredentialProtocol string

const (
	ProtocolSnmpV3  CredentialProtocol = "SnmpV3"
	ProtocolSnmpV2c CredentialProtocol = "SnmpV2c"
)

// CredentialProfile holds ephemeral SNMP credentials strictly in RAM.
// Passphrases/communities use []byte so they can be zeroed immediately on
// lease loss/demotion. Struct tags omit JSON serialization on secrets.
type CredentialProfile struct {
	ID              string             `json:"id"`
	Protocol        CredentialProtocol `json:"protocol"`
	Port            int                `json:"snmpPort"`
	V2cCommunity    []byte             `json:"-"`
	V3Username      string             `json:"v3Username,omitempty"`
	V3SecurityLevel string             `json:"v3SecurityLevel,omitempty"` // AuthPriv | AuthNoPriv
	V3AuthProtocol  string             `json:"v3AuthProtocol,omitempty"`  // SHA256 | SHA512 | SHA
	V3AuthPass      []byte             `json:"-"`
	V3PrivProtocol  string             `json:"v3PrivProtocol,omitempty"` // AES256 | AES128
	V3PrivPass      []byte             `json:"-"`
}

// WireCredentialProfile is used solely for ephemeral HTTP policy decoding in RAM
// and immediately converted into CredentialProfile and cleared.
type WireCredentialProfile struct {
	ID              string             `json:"id"`
	Protocol        CredentialProtocol `json:"protocol"`
	Port            int                `json:"snmpPort"`
	V2cCommunity    string             `json:"v2cCommunity,omitempty"`
	V3Username      string             `json:"v3Username,omitempty"`
	V3SecurityLevel string             `json:"v3SecurityLevel,omitempty"`
	V3AuthProtocol  string             `json:"v3AuthProtocol,omitempty"`
	V3AuthPass      string             `json:"v3AuthPassphrase,omitempty"`
	V3PrivProtocol  string             `json:"v3PrivProtocol,omitempty"`
	V3PrivPass      string             `json:"v3PrivPassphrase,omitempty"`
}

// Clone returns a deep copy of the credential profile with independent byte
// slices so goroutines never race against concurrent ApplyPolicy/Zero calls.
func (c *CredentialProfile) Clone() *CredentialProfile {
	if c == nil {
		return nil
	}
	dup := &CredentialProfile{
		ID:              c.ID,
		Protocol:        c.Protocol,
		Port:            c.Port,
		V3Username:      c.V3Username,
		V3SecurityLevel: c.V3SecurityLevel,
		V3AuthProtocol:  c.V3AuthProtocol,
		V3PrivProtocol:  c.V3PrivProtocol,
	}
	if len(c.V2cCommunity) > 0 {
		dup.V2cCommunity = make([]byte, len(c.V2cCommunity))
		copy(dup.V2cCommunity, c.V2cCommunity)
	}
	if len(c.V3AuthPass) > 0 {
		dup.V3AuthPass = make([]byte, len(c.V3AuthPass))
		copy(dup.V3AuthPass, c.V3AuthPass)
	}
	if len(c.V3PrivPass) > 0 {
		dup.V3PrivPass = make([]byte, len(c.V3PrivPass))
		copy(dup.V3PrivPass, c.V3PrivPass)
	}
	return dup
}

// Zero wipes all sensitive credential material in place.
func (c *CredentialProfile) Zero() {
	if c == nil {
		return
	}
	zeroBytes(c.V2cCommunity)
	zeroBytes(c.V3AuthPass)
	zeroBytes(c.V3PrivPass)
	c.V2cCommunity = nil
	c.V3AuthPass = nil
	c.V3PrivPass = nil
	c.V3Username = ""
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// NetworkDeviceTarget represents a single monitored device in the probe policy.
type NetworkDeviceTarget struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	IPAddress           string   `json:"ipAddress"`
	ProfileKey          string   `json:"profileKey"`
	CredentialProfileID string   `json:"credentialProfileId,omitempty"`
	PollIntervalSeconds int      `json:"pollIntervalSeconds"`
	IcmpEnabled         bool     `json:"icmpEnabled"`
	TCPPorts            []int    `json:"tcpPorts,omitempty"`
	MonitoredIfIndexes  []int    `json:"monitoredIfIndexes,omitempty"`
}

// ProbePolicy is the ephemeral policy returned by /api/v1/agent-auth/network-probe/policy.
type ProbePolicy struct {
	SiteID               string                  `json:"siteId"`
	IsActiveProbe        bool                    `json:"isActiveProbe"`
	LeaseExpiresAt       time.Time               `json:"leaseExpiresAt"`
	AllowedSubnets       []string                `json:"allowedSubnets"`
	AllowCgnat           bool                    `json:"allowCgnatOverride"`
	DefaultPollIntervalS int                     `json:"defaultPollIntervalSeconds"`
	Credentials          []WireCredentialProfile `json:"credentials,omitempty"`
	Devices              []NetworkDeviceTarget   `json:"devices,omitempty"`
}

func parsePrefixes(cidrs []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, s := range cidrs {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			continue
		}
		out = append(out, p.Masked())
	}
	return out
}

// MetricSample is a single collected numeric metric (zero credentials).
type MetricSample struct {
	NetworkDeviceID string    `json:"networkDeviceId"`
	InterfaceIndex  *int      `json:"interfaceIndex,omitempty"`
	MetricKey       string    `json:"metricKey"`
	Value           float64   `json:"valueDouble"`
	CollectedAt     time.Time `json:"collectedAt"`
}

// InterfaceStatusReport carries polled interface state/counters for top-level
// upsert into network_device_interfaces via AgentAuthNetworkProbeController.
type InterfaceStatusReport struct {
	NetworkDeviceID string `json:"networkDeviceId"`
	IfIndex         int    `json:"ifIndex"`
	Name            string `json:"name,omitempty"`
	Alias           string `json:"alias,omitempty"`
	MACAddress      string `json:"macAddress,omitempty"`
	SpeedMbps       *int64 `json:"speedMbps,omitempty"`
	AdminStatus     string `json:"adminStatus,omitempty"`
	OperStatus      string `json:"operStatus,omitempty"`
	LastInBps       int64  `json:"lastInBps,omitempty"`
	LastOutBps      int64  `json:"lastOutBps,omitempty"`
	LastErrorsIn    int64  `json:"lastErrorsIn,omitempty"`
	LastErrorsOut   int64  `json:"lastErrorsOut,omitempty"`
}

// DeviceStatusReport carries reachability, scalar metric map (used by
// NetworkAlertEvaluationService), and summary telemetry for a device.
type DeviceStatusReport struct {
	NetworkDeviceID string             `json:"networkDeviceId"`
	IsReachable     bool               `json:"isReachable"`
	LatencyMs       float64            `json:"latencyMs,omitempty"`
	PacketLossPct   float64            `json:"packetLossPct,omitempty"`
	UptimeSeconds   int64              `json:"uptimeSeconds,omitempty"`
	SummaryJSON     string             `json:"summaryJson,omitempty"`
	Metrics         map[string]float64 `json:"metrics,omitempty"`
}

// DeviceEvent records a state transition or alert condition.
type DeviceEvent struct {
	NetworkDeviceID string    `json:"networkDeviceId"`
	Severity        string    `json:"severity"` // Info | Warning | Critical
	EventType       string    `json:"eventType"`
	Message         string    `json:"message"`
	OccurredAt      time.Time `json:"occurredAt"`
}

// DiscoveryCandidate represents an auto-discovered LAN device awaiting approval.
type DiscoveryCandidate struct {
	IPAddress        string `json:"ipAddress"`
	MACAddress       string `json:"macAddress,omitempty"`
	Hostname         string `json:"hostname,omitempty"`
	Vendor           string `json:"vendor,omitempty"`
	SysObjectID      string `json:"sysObjectId,omitempty"`
	SysDescr         string `json:"sysDescr,omitempty"`
	DetectedCategory string `json:"detectedCategory"`
	OpenPorts        []int  `json:"openPorts,omitempty"`
	SnmpReachable    bool   `json:"snmpReachable"`
}

// IngestBatch is the gzip-compressed payload posted to /api/v1/agent-auth/network-probe/ingest.
// It strictly contains telemetry and discovery candidates — never credentials.
type IngestBatch struct {
	SiteID         string                  `json:"siteId"`
	SentAt         time.Time               `json:"sentAt"`
	Samples        []MetricSample          `json:"samples,omitempty"`
	DeviceStatuses []DeviceStatusReport    `json:"deviceStatuses,omitempty"`
	Interfaces     []InterfaceStatusReport `json:"interfaces,omitempty"`
	Events         []DeviceEvent           `json:"events,omitempty"`
	Candidates     []DiscoveryCandidate    `json:"candidates,omitempty"`
}
