package netprobe

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"discovery/app/core/netproxy"

	"github.com/gosnmp/gosnmp"
)

const (
	// MaxConcurrentPolls caps active SNMP/probe operations to protect CPU/RAM.
	MaxConcurrentPolls = 16
	defaultSNMPTimeout = 2 * time.Second
	defaultSNMPRetries = 1
	defaultSNMPPort    = 161
)

// ReadOnlySNMPClient is the strictly read-only SNMP contract.
// Set operations are intentionally absent by construction.
type ReadOnlySNMPClient interface {
	Get(ctx context.Context, oids []string) ([]gosnmp.SnmpPDU, error)
	GetBulk(ctx context.Context, oids []string, nonRepeaters uint8, maxRepetitions uint32) ([]gosnmp.SnmpPDU, error)
	BulkWalk(ctx context.Context, rootOID string) ([]gosnmp.SnmpPDU, error)
	Close() error
}

// SNMPClient wraps github.com/gosnmp/gosnmp with strictly read-only operations,
// short timeouts, and fail-closed target validation via netproxy.ValidateProbeTarget.
type SNMPClient struct {
	target         netip.Addr
	port           int
	allowedSubnets []netip.Prefix
	allowCgnat     bool
	conn           *gosnmp.GoSNMP
	sem            chan struct{}
}

// NewReadOnlySNMPClient validates the target IP/port against the fail-closed
// probe allowlist and opens a read-only gosnmp session.
func NewReadOnlySNMPClient(
	targetIP string,
	cred *CredentialProfile,
	allowedSubnets []netip.Prefix,
	allowCgnat bool,
	sem chan struct{},
) (*SNMPClient, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(targetIP))
	if err != nil {
		return nil, fmt.Errorf("IP SNMP invalido %q: %w", targetIP, err)
	}
	port := defaultSNMPPort
	if cred != nil && cred.Port > 0 {
		port = cred.Port
	}
	if err := netproxy.ValidateProbeTarget(addr, port, allowedSubnets, allowCgnat); err != nil {
		return nil, err
	}
	if cred == nil {
		return nil, fmt.Errorf("credencial SNMP obrigatoria")
	}

	g := &gosnmp.GoSNMP{
		Target:  addr.Unmap().String(),
		Port:    uint16(port),
		Timeout: defaultSNMPTimeout,
		Retries: defaultSNMPRetries,
		MaxOids: 60,
	}

	switch cred.Protocol {
	case ProtocolSnmpV2c:
		g.Version = gosnmp.Version2c
		g.Community = string(cred.V2cCommunity)
	case ProtocolSnmpV3:
		g.Version = gosnmp.Version3
		g.SecurityModel = gosnmp.UserSecurityModel
		params := &gosnmp.UsmSecurityParameters{
			UserName: cred.V3Username,
		}
		if strings.EqualFold(cred.V3SecurityLevel, "AuthNoPriv") {
			g.MsgFlags = gosnmp.AuthNoPriv
		} else {
			g.MsgFlags = gosnmp.AuthPriv
			params.PrivacyProtocol = mapPrivProtocol(cred.V3PrivProtocol)
			params.PrivacyPassphrase = string(cred.V3PrivPass)
		}
		params.AuthenticationProtocol = mapAuthProtocol(cred.V3AuthProtocol)
		params.AuthenticationPassphrase = string(cred.V3AuthPass)
		g.SecurityParameters = params
	default:
		return nil, fmt.Errorf("protocolo SNMP nao suportado: %q", cred.Protocol)
	}

	if err := g.Connect(); err != nil {
		return nil, fmt.Errorf("falha ao conectar SNMP em %s:%d: %w", addr, port, err)
	}

	return &SNMPClient{
		target:         addr.Unmap(),
		port:           port,
		allowedSubnets: allowedSubnets,
		allowCgnat:     allowCgnat,
		conn:           g,
		// sem may be nil when the caller already holds a concurrency slot;
		// never allocate/re-acquire inside the client to prevent self-deadlocks.
		sem: sem,
	}, nil
}

func mapAuthProtocol(p string) gosnmp.SnmpV3AuthProtocol {
	switch strings.ToUpper(strings.TrimSpace(p)) {
	case "SHA512":
		return gosnmp.SHA512
	case "SHA":
		return gosnmp.SHA
	default:
		return gosnmp.SHA256
	}
}

func mapPrivProtocol(p string) gosnmp.SnmpV3PrivProtocol {
	switch strings.ToUpper(strings.TrimSpace(p)) {
	case "AES128":
		return gosnmp.AES
	default:
		return gosnmp.AES256
	}
}

func (c *SNMPClient) acquire(ctx context.Context) error {
	if c.sem == nil {
		return nil
	}
	select {
	case c.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *SNMPClient) release() {
	if c.sem == nil {
		return
	}
	<-c.sem
}

// Get executes a read-only SNMP GET request.
func (c *SNMPClient) Get(ctx context.Context, oids []string) ([]gosnmp.SnmpPDU, error) {
	if err := netproxy.ValidateProbeTarget(c.target, c.port, c.allowedSubnets, c.allowCgnat); err != nil {
		return nil, err
	}
	if err := c.acquire(ctx); err != nil {
		return nil, err
	}
	defer c.release()

	c.conn.Context = ctx
	pkt, err := c.conn.Get(oids)
	if err != nil {
		return nil, err
	}
	if pkt == nil {
		return nil, nil
	}
	return pkt.Variables, nil
}

// GetBulk executes a read-only SNMP GETBULK request.
func (c *SNMPClient) GetBulk(ctx context.Context, oids []string, nonRepeaters uint8, maxRepetitions uint32) ([]gosnmp.SnmpPDU, error) {
	if err := netproxy.ValidateProbeTarget(c.target, c.port, c.allowedSubnets, c.allowCgnat); err != nil {
		return nil, err
	}
	if err := c.acquire(ctx); err != nil {
		return nil, err
	}
	defer c.release()

	c.conn.Context = ctx
	pkt, err := c.conn.GetBulk(oids, nonRepeaters, maxRepetitions)
	if err != nil {
		return nil, err
	}
	if pkt == nil {
		return nil, nil
	}
	return pkt.Variables, nil
}

// BulkWalk executes a read-only SNMP BULKWALK under rootOID.
func (c *SNMPClient) BulkWalk(ctx context.Context, rootOID string) ([]gosnmp.SnmpPDU, error) {
	if err := netproxy.ValidateProbeTarget(c.target, c.port, c.allowedSubnets, c.allowCgnat); err != nil {
		return nil, err
	}
	if err := c.acquire(ctx); err != nil {
		return nil, err
	}
	defer c.release()

	c.conn.Context = ctx
	return c.conn.BulkWalkAll(rootOID)
}

// Close releases the underlying UDP socket.
func (c *SNMPClient) Close() error {
	if c == nil || c.conn == nil || c.conn.Conn == nil {
		return nil
	}
	return c.conn.Conn.Close()
}
