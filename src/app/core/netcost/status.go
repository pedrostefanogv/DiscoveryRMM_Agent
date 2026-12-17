// Package netcost expõe o estado de custo da conexão de rede do Windows
// (rede ilimitada vs rede limitada / metered, roaming, franquia excedida)
// via COM INetworkCostManager::GetCost, sem subprocessos.
//
// Este arquivo é livre de build tag: tipos, mapeamento puro, cache TTL e
// override de ambiente vivem aqui e são testáveis em qualquer plataforma.
// Apenas a chamada COM vive em status_windows.go / status_other.go.
package netcost

import (
	"os"
	"strings"
	"sync"
	"time"
)

// Constantes NLM_CONNECTION_COST (netlistmgr.h).
const (
	CostUnknown              uint32 = 0x0
	CostUnrestricted         uint32 = 0x1
	CostFixed                uint32 = 0x2
	CostVariable             uint32 = 0x4
	CostOverDataLimit        uint32 = 0x10000
	CostCongested            uint32 = 0x20000
	CostRoaming              uint32 = 0x40000
	CostApproachingDataLimit uint32 = 0x80000
)

// Tipos canônicos de custo.
const (
	CostTypeUnknown      = "unknown"
	CostTypeUnrestricted = "unrestricted"
	CostTypeFixed        = "fixed"
	CostTypeVariable     = "variable"
)

// Níveis de severidade para decisão e telemetria.
const (
	SeverityNone     = "none"
	SeverityMetered  = "metered"
	SeverityHigh     = "high"
	SeverityCritical = "critical"
)

// EnvOverride é a variável de ambiente opcional para testes/diagnóstico local.
// Valores aceitos: unrestricted | fixed | variable | roaming | over_limit | approaching_limit.
const EnvOverride = "DISCOVERY_METERED_NETWORK_OVERRIDE"

const defaultCacheTTL = 15 * time.Second

// Status representa o estado normalizado de custo da rede.
type Status struct {
	Known                bool   `json:"known"`
	RawCost              uint32 `json:"rawCost"`
	CostType             string `json:"costType"`
	Metered              bool   `json:"metered"`
	Roaming              bool   `json:"roaming"`
	OverDataLimit        bool   `json:"overDataLimit"`
	ApproachingDataLimit bool   `json:"approachingDataLimit"`
	Congested            bool   `json:"congested"`
	Severity             string `json:"severity"`
	Reason               string `json:"reason"`
}

// MapRawCost converte o bitmask NLM_CONNECTION_COST em Status normalizado (função pura).
func MapRawCost(raw uint32) Status {
	if raw == CostUnknown {
		return Status{
			Known:    false,
			RawCost:  raw,
			CostType: CostTypeUnknown,
			Metered:  false,
			Severity: SeverityNone,
		}
	}

	roaming := (raw & CostRoaming) != 0
	overLimit := (raw & CostOverDataLimit) != 0
	approaching := (raw & CostApproachingDataLimit) != 0
	congested := (raw & CostCongested) != 0

	costType := CostTypeUnknown
	switch {
	case (raw & CostVariable) != 0:
		costType = CostTypeVariable
	case (raw & CostFixed) != 0:
		costType = CostTypeFixed
	case (raw & CostUnrestricted) != 0:
		costType = CostTypeUnrestricted
	}

	metered := (raw&CostFixed) != 0 ||
		(raw&CostVariable) != 0 ||
		overLimit ||
		roaming ||
		approaching

	severity := SeverityNone
	switch {
	case overLimit || roaming:
		severity = SeverityCritical
	case (raw&CostVariable) != 0 || approaching:
		severity = SeverityHigh
	case (raw & CostFixed) != 0:
		severity = SeverityMetered
	}

	reason := buildReason(costType, metered, roaming, overLimit, approaching)

	return Status{
		Known:                true,
		RawCost:              raw,
		CostType:             costType,
		Metered:              metered,
		Roaming:              roaming,
		OverDataLimit:        overLimit,
		ApproachingDataLimit: approaching,
		Congested:            congested,
		Severity:             severity,
		Reason:               reason,
	}
}

func buildReason(costType string, metered, roaming, overLimit, approaching bool) string {
	if !metered {
		return ""
	}
	switch {
	case overLimit && roaming:
		return "rede limitada em roaming (franquia excedida)"
	case overLimit:
		return "rede limitada (franquia excedida)"
	case roaming:
		return "rede limitada em roaming"
	case approaching:
		return "rede limitada (próxima do limite)"
	case costType == CostTypeVariable:
		return "rede limitada (tarifação variável)"
	case costType == CostTypeFixed:
		return "rede limitada (franquia fixa)"
	default:
		return "rede limitada"
	}
}

// hook testável para leitura de custo no SO.
var readRawCostFn = readRawCostOS

var (
	cacheMu  sync.Mutex
	cachedAt time.Time
	cachedSt Status
	cachedOK bool
	cacheTTL = defaultCacheTTL
	nowFn    = time.Now
)

// InvalidateCache limpa o cache de leitura do custo de rede.
func InvalidateCache() {
	cacheMu.Lock()
	cachedAt = time.Time{}
	cachedSt = Status{}
	cachedOK = false
	cacheMu.Unlock()
}

// Read retorna o estado de custo da rede usando cache curto (15s).
// Em caso de falha da API do SO, retorna (Status{Known:false, ...}, false) — fail-open.
func Read() (Status, bool) {
	if st, ok := readEnvOverride(); ok {
		return st, true
	}

	now := nowFn()
	cacheMu.Lock()
	if !cachedAt.IsZero() && now.Sub(cachedAt) < cacheTTL {
		st, ok := cachedSt, cachedOK
		cacheMu.Unlock()
		return st, ok
	}
	cacheMu.Unlock()

	return ReadFresh()
}

// ReadFresh ignora o cache e consulta diretamente o sistema operacional (ou override).
func ReadFresh() (Status, bool) {
	if st, ok := readEnvOverride(); ok {
		return st, true
	}

	raw, ok := readRawCostFn()
	var st Status
	if ok {
		st = MapRawCost(raw)
		if !st.Known {
			ok = false
		}
	} else {
		st = MapRawCost(CostUnknown)
	}

	cacheMu.Lock()
	cachedAt = nowFn()
	cachedSt = st
	cachedOK = ok
	cacheMu.Unlock()

	return st, ok
}

// IsMetered informa de forma conservadora (fail-open) se a rede atual é limitada.
func IsMetered() (bool, Status) {
	st, ok := Read()
	if !ok || !st.Known {
		return false, st
	}
	return st.Metered, st
}

func readEnvOverride() (Status, bool) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(EnvOverride)))
	if raw == "" {
		return Status{}, false
	}
	switch raw {
	case "unrestricted", "false", "0", "none":
		return MapRawCost(CostUnrestricted), true
	case "fixed", "metered", "true", "1":
		return MapRawCost(CostFixed), true
	case "variable":
		return MapRawCost(CostVariable), true
	case "roaming":
		return MapRawCost(CostVariable | CostRoaming), true
	case "over_limit", "overlimit":
		return MapRawCost(CostFixed | CostOverDataLimit), true
	case "approaching_limit", "approaching":
		return MapRawCost(CostFixed | CostApproachingDataLimit), true
	default:
		return Status{}, false
	}
}
