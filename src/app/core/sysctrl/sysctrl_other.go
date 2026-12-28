//go:build !windows && !linux

package sysctrl

import "fmt"

type ProcessInfo struct {
	PID           uint32  `json:"pid"`
	ParentPID     uint32  `json:"parentPid"`
	Name          string  `json:"name"`
	User          string  `json:"user,omitempty"`
	CommandLine   string  `json:"commandLine,omitempty"`
	Threads       uint32  `json:"threads"`
	PriorityBasis int32   `json:"priorityBase"`
	CpuPercent    float64 `json:"cpuPercent"`
	MemoryBytes   uint64  `json:"memoryBytes"`
	IoReadBps     float64 `json:"ioReadBps"`
	IoWriteBps    float64 `json:"ioWriteBps"`
	Connections   uint32  `json:"connections"`
}

type ServiceInfo struct {
	Name        string  `json:"name"`
	DisplayName string  `json:"displayName"`
	State       string  `json:"state"`
	StartType   string  `json:"startType"`
	BinaryPath  string  `json:"binaryPath,omitempty"`
	PID         uint32  `json:"pid,omitempty"`
	CpuPercent  float64 `json:"cpuPercent"`
	MemoryBytes uint64  `json:"memoryBytes"`
	IoReadBps   float64 `json:"ioReadBps"`
	IoWriteBps  float64 `json:"ioWriteBps"`
	Connections uint32  `json:"connections"`
}

type ServiceAction string

const (
	ActionStart   ServiceAction = "start"
	ActionStop    ServiceAction = "stop"
	ActionRestart ServiceAction = "restart"
)

func ParseServiceAction(_ string) (ServiceAction, bool) { return "", false }
func DetectProductType() string                           { return "unknown" }

type ServiceGuardDecision struct {
	Allowed     bool
	ServiceName string
	MatchedList string
	Reason      string
}

type ServiceActionResult struct {
	Executed bool
	Decision ServiceGuardDecision
	Err      error
}

func ApplyServiceAction(serviceName string, _ ServiceAction, _ string) ServiceActionResult {
	return ServiceActionResult{
		Decision: ServiceGuardDecision{
			Allowed:     false,
			ServiceName: serviceName,
			MatchedList: "unsupported",
			Reason:      "controle de serviços não suportado nesta plataforma",
		},
	}
}

func ListProcesses() ([]ProcessInfo, error) { return nil, fmt.Errorf("não suportado nesta plataforma") }
func KillProcess(_ uint32) error            { return fmt.Errorf("não suportado nesta plataforma") }
func KillProcessSignal(_ uint32, _ bool) error {
	return fmt.Errorf("não suportado nesta plataforma")
}
func ListServices() ([]ServiceInfo, error) { return nil, fmt.Errorf("não suportado nesta plataforma") }
func EnableService(_ string) error         { return fmt.Errorf("não suportado nesta plataforma") }
func DisableService(_ string) error        { return fmt.Errorf("não suportado nesta plataforma") }
