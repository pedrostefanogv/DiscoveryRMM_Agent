package netprobe

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
)

// Common MIB-II system OIDs used for fingerprinting.
const (
	OIDSysDescr    = ".1.3.6.1.2.1.1.1.0"
	OIDSysObjectID = ".1.3.6.1.2.1.1.2.0"
	OIDSysUpTime   = ".1.3.6.1.2.1.1.3.0"
	OIDSysName     = ".1.3.6.1.2.1.1.5.0"
)

// IF-MIB 64-bit OIDs (prefixes).
const (
	OIDIfAdminStatus = ".1.3.6.1.2.1.2.2.1.7"
	OIDIfOperStatus  = ".1.3.6.1.2.1.2.2.1.8"
	OIDIfInErrors    = ".1.3.6.1.2.1.2.2.1.14"
	OIDIfOutErrors   = ".1.3.6.1.2.1.2.2.1.20"
	OIDIfName        = ".1.3.6.1.2.1.31.1.1.1.1"
	OIDIfHCInOctets  = ".1.3.6.1.2.1.31.1.1.1.6"
	OIDIfHCOutOctets = ".1.3.6.1.2.1.31.1.1.1.10"
	OIDIfHighSpeed   = ".1.3.6.1.2.1.31.1.1.1.15"
)

// RFC 3805 Printer-MIB OIDs.
const (
	OIDPrtMarkerLifeCount     = ".1.3.6.1.2.1.43.10.2.1.4.1.1"
	OIDPrtMarkerSuppliesDescr = ".1.3.6.1.2.1.43.11.1.1.6"
	OIDPrtMarkerSuppliesMax   = ".1.3.6.1.2.1.43.11.1.1.8"
	OIDPrtMarkerSuppliesLevel = ".1.3.6.1.2.1.43.11.1.1.9"
	OIDPrtInputCurrentLevel   = ".1.3.6.1.2.1.43.8.2.1.10"
	OIDPrtInputMaxCapacity    = ".1.3.6.1.2.1.43.8.2.1.9"
	OIDPrtAlertDescription    = ".1.3.6.1.2.1.43.18.1.1.8"
)

// RFC 1628 UPS-MIB & APC enterprise OIDs.
const (
	OIDUpsBatteryStatus      = ".1.3.6.1.2.1.33.1.2.1.0"
	OIDUpsEstMinutesRemain   = ".1.3.6.1.2.1.33.1.2.3.0"
	OIDUpsEstChargeRemaining = ".1.3.6.1.2.1.33.1.2.4.0"
	OIDUpsBatteryVoltage     = ".1.3.6.1.2.1.33.1.2.5.0" // 0.1 V
	OIDUpsBatteryTemp        = ".1.3.6.1.2.1.33.1.2.7.0" // deg C
	OIDUpsInputVoltage       = ".1.3.6.1.2.1.33.1.3.3.1.3.1"
	OIDUpsOutputVoltage      = ".1.3.6.1.2.1.33.1.4.4.1.2.1"
	OIDUpsOutputPercentLoad  = ".1.3.6.1.2.1.33.1.4.4.1.5.1"

	OIDApcBatteryCapacity = ".1.3.6.1.4.1.318.1.1.1.2.2.1.0"
	OIDApcBatteryTemp     = ".1.3.6.1.4.1.318.1.1.1.2.2.2.0"
	OIDApcRuntimeRemain   = ".1.3.6.1.4.1.318.1.1.1.2.2.3.0"
	OIDApcInputVoltage    = ".1.3.6.1.4.1.318.1.1.1.3.2.1.0"
	OIDApcOutputVoltage   = ".1.3.6.1.4.1.318.1.1.1.4.2.1.0"
	OIDApcOutputLoadPct   = ".1.3.6.1.4.1.318.1.1.1.4.2.3.0"
)

// Profile defines the day-1 OID template for a device family.
type Profile struct {
	Key        string
	Category   string
	ScalarOIDs map[string]string // metric_key -> OID
	WalkOIDs   []string
}

// DayOneProfiles contains all built-in read-only MIB/OID profiles using
// normalized metric keys aligned with NetworkAlertEvaluationService.
var DayOneProfiles = map[string]Profile{
	"mikrotik": {
		Key:      "mikrotik",
		Category: "Firewall",
		ScalarOIDs: map[string]string{
			"uptime_ticks":          OIDSysUpTime,
			"device.cpu_pct":        ".1.3.6.1.2.1.25.3.3.1.2.1",
			"mem_total_kb":          ".1.3.6.1.2.1.25.2.3.1.5.65536",
			"mem_used_kb":           ".1.3.6.1.2.1.25.2.3.1.6.65536",
			"device.temperature_c":  ".1.3.6.1.4.1.14988.1.1.3.10.0", // tenths of C
			"ppp_active_count":      ".1.3.6.1.4.1.9.9.150.1.1.1.0",
		},
		WalkOIDs: []string{OIDIfName, OIDIfAdminStatus, OIDIfOperStatus, OIDIfHCInOctets, OIDIfHCOutOctets, OIDIfInErrors, OIDIfOutErrors},
	},
	"fortigate": {
		Key:      "fortigate",
		Category: "Firewall",
		ScalarOIDs: map[string]string{
			"uptime_ticks":    OIDSysUpTime,
			"device.cpu_pct":  ".1.3.6.1.4.1.12356.101.4.1.3.0",
			"device.mem_pct":  ".1.3.6.1.4.1.12356.101.4.1.4.0",
			"active_sessions": ".1.3.6.1.4.1.12356.101.4.1.8.0",
			"ha_state":        ".1.3.6.1.4.1.12356.101.13.1.1.0",
		},
		WalkOIDs: []string{OIDIfName, OIDIfAdminStatus, OIDIfOperStatus, OIDIfHCInOctets, OIDIfHCOutOctets},
	},
	"pfsense": {
		Key:      "pfsense",
		Category: "Firewall",
		ScalarOIDs: map[string]string{
			"uptime_ticks":   OIDSysUpTime,
			"pf_state_count": ".1.3.6.1.4.1.12325.1.200.1.3.1.0",
			"cpu_idle_pct":   ".1.3.6.1.4.1.2021.11.11.0",
			"mem_avail_kb":   ".1.3.6.1.4.1.2021.4.6.0",
			"mem_total_kb":   ".1.3.6.1.4.1.2021.4.5.0",
		},
		WalkOIDs: []string{OIDIfName, OIDIfAdminStatus, OIDIfOperStatus, OIDIfHCInOctets, OIDIfHCOutOctets},
	},
	"switch_ifmib": {
		Key:      "switch_ifmib",
		Category: "Switch",
		ScalarOIDs: map[string]string{
			"uptime_ticks": OIDSysUpTime,
		},
		WalkOIDs: []string{OIDIfName, OIDIfAdminStatus, OIDIfOperStatus, OIDIfHCInOctets, OIDIfHCOutOctets, OIDIfInErrors, OIDIfOutErrors},
	},
	"printer_rfc3805": {
		Key:      "printer_rfc3805",
		Category: "Printer",
		ScalarOIDs: map[string]string{
			"uptime_ticks":       OIDSysUpTime,
			"total_page_counter": OIDPrtMarkerLifeCount,
		},
		WalkOIDs: []string{OIDPrtMarkerSuppliesDescr, OIDPrtMarkerSuppliesMax, OIDPrtMarkerSuppliesLevel, OIDPrtInputCurrentLevel, OIDPrtInputMaxCapacity, OIDPrtAlertDescription},
	},
	"ups_rfc1628": {
		Key:      "ups_rfc1628",
		Category: "Ups",
		ScalarOIDs: map[string]string{
			"uptime_ticks":        OIDSysUpTime,
			"ups.battery_status":  OIDUpsBatteryStatus,
			"ups.runtime_min":     OIDUpsEstMinutesRemain,
			"ups.battery_pct":     OIDUpsEstChargeRemaining,
			"ups.battery_voltage": OIDUpsBatteryVoltage,
			"ups.temperature_c":   OIDUpsBatteryTemp,
			"ups.voltage_in":      OIDUpsInputVoltage,
			"ups.voltage_out":     OIDUpsOutputVoltage,
			"ups.load_pct":        OIDUpsOutputPercentLoad,
		},
	},
	"ups_apc": {
		Key:      "ups_apc",
		Category: "Ups",
		ScalarOIDs: map[string]string{
			"uptime_ticks":      OIDSysUpTime,
			"ups.battery_pct":   OIDApcBatteryCapacity,
			"ups.temperature_c": OIDApcBatteryTemp,
			"ups.runtime_min":   OIDApcRuntimeRemain,
			"ups.voltage_in":    OIDApcInputVoltage,
			"ups.voltage_out":   OIDApcOutputVoltage,
			"ups.load_pct":      OIDApcOutputLoadPct,
		},
	},
	"hypervisor_snmp": {
		Key:      "hypervisor_snmp",
		Category: "Hypervisor",
		ScalarOIDs: map[string]string{
			"uptime_ticks": OIDSysUpTime,
			"cpu_idle_pct": ".1.3.6.1.4.1.2021.11.11.0",
			"load_1m":      ".1.3.6.1.4.1.2021.10.1.3.1",
			"mem_total_kb": ".1.3.6.1.4.1.2021.4.5.0",
			"mem_avail_kb": ".1.3.6.1.4.1.2021.4.6.0",
		},
		WalkOIDs: []string{OIDIfName, OIDIfAdminStatus, OIDIfOperStatus, OIDIfHCInOctets, OIDIfHCOutOctets},
	},
}

// ScaleScalarMetric normalizes vendor-specific raw SNMP units (e.g. tenths of
// °C on MikroTik and tenths of V on RFC 1628 UPS battery voltage).
func ScaleScalarMetric(profileKey, metricKey string, raw float64) float64 {
	if profileKey == "mikrotik" && metricKey == "device.temperature_c" {
		return raw / 10.0
	}
	if metricKey == "ups.battery_voltage" {
		return raw / 10.0
	}
	return raw
}

// DetectProfile classifies a device into one of the day-1 profiles using
// sysObjectID and sysDescr.
func DetectProfile(sysObjectID, sysDescr string) (profileKey, category, vendor string) {
	oid := strings.TrimSpace(sysObjectID)
	descr := strings.ToLower(strings.TrimSpace(sysDescr))

	switch {
	case strings.HasPrefix(oid, ".1.3.6.1.4.1.14988") || strings.Contains(descr, "routeros") || strings.Contains(descr, "mikrotik"):
		return "mikrotik", "Firewall", "MikroTik"
	case strings.HasPrefix(oid, ".1.3.6.1.4.1.12356") || strings.Contains(descr, "fortigate") || strings.Contains(descr, "fortinet"):
		return "fortigate", "Firewall", "Fortinet"
	case strings.Contains(descr, "pfsense") || strings.Contains(descr, "opnsense"):
		return "pfsense", "Firewall", "pfSense/OPNsense"
	case strings.HasPrefix(oid, ".1.3.6.1.4.1.318"):
		return "ups_apc", "Ups", "APC"
	case strings.HasPrefix(oid, ".1.3.6.1.2.1.33") || strings.Contains(descr, "nhs") || strings.Contains(descr, "sms nobreak"):
		return "ups_rfc1628", "Ups", "UPS"
	case strings.HasPrefix(oid, ".1.3.6.1.2.1.43") || strings.Contains(descr, "laserjet") || strings.Contains(descr, "printer") || strings.Contains(descr, "brother") || strings.Contains(descr, "epson") || strings.Contains(descr, "kyocera"):
		return "printer_rfc3805", "Printer", "Printer"
	case strings.HasPrefix(oid, ".1.3.6.1.4.1.6876") || strings.Contains(descr, "esxi") || strings.Contains(descr, "proxmox"):
		return "hypervisor_snmp", "Hypervisor", "Hypervisor"
	case strings.Contains(descr, "switch") || strings.Contains(descr, "cisco") || strings.Contains(descr, "ubiquiti") || strings.Contains(descr, "tp-link"):
		return "switch_ifmib", "Switch", "Switch"
	default:
		return "icmp_tcp", "Other", ""
	}
}

// PDUToFloat extracts a numeric float64 value from a gosnmp PDU.
func PDUToFloat(pdu gosnmp.SnmpPDU) (float64, bool) {
	switch v := pdu.Value.(type) {
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint64:
		return float64(v), true
	case float32:
		return float64(v), true
	case float64:
		return v, true
	case *big.Int:
		if v == nil {
			return 0, false
		}
		f, _ := new(big.Float).SetInt(v).Float64()
		return f, true
	case []byte:
		f, err := strconv.ParseFloat(strings.TrimSpace(string(v)), 64)
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

// PDUToString extracts a trimmed string representation from a gosnmp PDU.
func PDUToString(pdu gosnmp.SnmpPDU) string {
	switch v := pdu.Value.(type) {
	case []byte:
		return strings.TrimSpace(string(v))
	case string:
		return strings.TrimSpace(v)
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", v))
	}
}

// ParseTonerLevels calculates CMYK toner percentages from RFC 3805 supplies PDUs.
func ParseTonerLevels(deviceID string, descrs, maxCaps, levels []gosnmp.SnmpPDU, now time.Time) []MetricSample {
	descMap := indexSuffixString(descrs)
	maxMap := indexSuffixFloat(maxCaps)
	lvlMap := indexSuffixFloat(levels)

	var samples []MetricSample
	for idx, desc := range descMap {
		maxVal, okMax := maxMap[idx]
		lvlVal, okLvl := lvlMap[idx]
		if !okMax || !okLvl || maxVal <= 0 || lvlVal < 0 {
			continue
		}
		color := classifyTonerColor(desc)
		if color == "" {
			continue
		}
		pct := (lvlVal / maxVal) * 100
		if pct > 100 {
			pct = 100
		}
		samples = append(samples, MetricSample{
			NetworkDeviceID: deviceID,
			MetricKey:       "printer.toner." + color,
			Value:           pct,
			CollectedAt:     now,
		})
	}
	return samples
}

func classifyTonerColor(descr string) string {
	d := strings.ToLower(descr)
	switch {
	case strings.Contains(d, "cyan") || strings.Contains(d, "ciano"):
		return "cyan"
	case strings.Contains(d, "magenta"):
		return "magenta"
	case strings.Contains(d, "yellow") || strings.Contains(d, "amarelo"):
		return "yellow"
	case strings.Contains(d, "black") || strings.Contains(d, "preto") || strings.Contains(d, "toner"):
		return "black"
	default:
		return ""
	}
}

// ParseUPSMetrics extracts normalized UPS metrics from RFC 1628 / APC scalar PDUs.
func ParseUPSMetrics(deviceID string, pdus []gosnmp.SnmpPDU, now time.Time) []MetricSample {
	var samples []MetricSample
	for _, pdu := range pdus {
		val, ok := PDUToFloat(pdu)
		if !ok {
			continue
		}
		oid := strings.TrimSpace(pdu.Name)
		switch oid {
		case OIDUpsBatteryStatus:
			samples = append(samples, MetricSample{NetworkDeviceID: deviceID, MetricKey: "ups.battery_status", Value: val, CollectedAt: now})
			onBattery := 0.0
			if int(val) == 3 || int(val) == 4 { // batteryLow(3) or batteryDepleted(4)
				onBattery = 1.0
			}
			samples = append(samples, MetricSample{NetworkDeviceID: deviceID, MetricKey: "ups.on_battery", Value: onBattery, CollectedAt: now})
		case OIDUpsEstChargeRemaining, OIDApcBatteryCapacity:
			samples = append(samples, MetricSample{NetworkDeviceID: deviceID, MetricKey: "ups.battery_pct", Value: val, CollectedAt: now})
		case OIDUpsEstMinutesRemain, OIDApcRuntimeRemain:
			samples = append(samples, MetricSample{NetworkDeviceID: deviceID, MetricKey: "ups.runtime_min", Value: val, CollectedAt: now})
		case OIDUpsBatteryVoltage:
			samples = append(samples, MetricSample{NetworkDeviceID: deviceID, MetricKey: "ups.battery_voltage", Value: val / 10.0, CollectedAt: now})
		case OIDUpsBatteryTemp, OIDApcBatteryTemp:
			samples = append(samples, MetricSample{NetworkDeviceID: deviceID, MetricKey: "ups.temperature_c", Value: val, CollectedAt: now})
		case OIDUpsInputVoltage, OIDApcInputVoltage:
			samples = append(samples, MetricSample{NetworkDeviceID: deviceID, MetricKey: "ups.voltage_in", Value: val, CollectedAt: now})
		case OIDUpsOutputVoltage, OIDApcOutputVoltage:
			samples = append(samples, MetricSample{NetworkDeviceID: deviceID, MetricKey: "ups.voltage_out", Value: val, CollectedAt: now})
		case OIDUpsOutputPercentLoad, OIDApcOutputLoadPct:
			samples = append(samples, MetricSample{NetworkDeviceID: deviceID, MetricKey: "ups.load_pct", Value: val, CollectedAt: now})
		}
	}
	return samples
}

// ParseIFMIB64Bit extracts 64-bit counter samples for explicitly monitored interface indexes.
func ParseIFMIB64Bit(deviceID string, metricKey string, pdus []gosnmp.SnmpPDU, monitored map[int]bool, now time.Time) []MetricSample {
	var samples []MetricSample
	for _, pdu := range pdus {
		ifIdx, ok := lastOIDIndex(pdu.Name)
		if !ok {
			continue
		}
		if len(monitored) > 0 && !monitored[ifIdx] {
			continue
		}
		val, ok := PDUToFloat(pdu)
		if !ok {
			continue
		}
		idxCopy := ifIdx
		samples = append(samples, MetricSample{
			NetworkDeviceID: deviceID,
			InterfaceIndex:  &idxCopy,
			MetricKey:       metricKey,
			Value:           val,
			CollectedAt:     now,
		})
	}
	return samples
}

func indexSuffixString(pdus []gosnmp.SnmpPDU) map[string]string {
	m := make(map[string]string, len(pdus))
	for _, pdu := range pdus {
		m[suffixAfterLastDot(pdu.Name)] = PDUToString(pdu)
	}
	return m
}

func indexSuffixFloat(pdus []gosnmp.SnmpPDU) map[string]float64 {
	m := make(map[string]float64, len(pdus))
	for _, pdu := range pdus {
		if f, ok := PDUToFloat(pdu); ok {
			m[suffixAfterLastDot(pdu.Name)] = f
		}
	}
	return m
}

func suffixAfterLastDot(oid string) string {
	s := strings.TrimSpace(oid)
	if i := strings.LastIndex(s, "."); i >= 0 && i+1 < len(s) {
		return s[i+1:]
	}
	return s
}

func lastOIDIndex(oid string) (int, bool) {
	n, err := strconv.Atoi(suffixAfterLastDot(oid))
	if err != nil {
		return 0, false
	}
	return n, true
}
