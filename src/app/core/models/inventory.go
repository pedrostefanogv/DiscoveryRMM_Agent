package models

type InventoryReport struct {
	CollectedAt    string              `json:"collectedAt"`
	Source         string              `json:"source"`
	Hardware       HardwareInfo        `json:"hardware"`
	OS             OperatingSystem     `json:"os"`
	LoggedInUsers  []LoggedInUser      `json:"loggedInUsers"`
	Battery        []BatteryInfo       `json:"battery"`
	BitLocker      []BitLockerInfo     `json:"bitLocker"`
	CPUInfo        []CPUInfo           `json:"cpuInfo"`
	CPUFeatures    []CPUFeature        `json:"cpuFeatures"`
	MemoryModules  []MemoryModule      `json:"memoryModules"`
	Monitors       []MonitorInfo       `json:"monitors"`
	GPUs           []GPUInfo           `json:"gpus"`
	Volumes        []DiskInfo          `json:"volumes"`
	PhysicalDisks  []DiskInfo          `json:"physicalDisks"`
	Disks          []DiskInfo          `json:"disks"`
	Networks       []NetworkInfo       `json:"networks"`
	ListeningPorts []ListeningPortInfo `json:"listeningPorts"`
	OpenSockets    []OpenSocketInfo    `json:"openSockets"`
	Printers       []PrinterInfo       `json:"printers"`
	Software       []SoftwareItem      `json:"software"`
	StartupItems   []StartupItem       `json:"startupItems"`
	ScheduledTasks []ScheduledTaskInfo `json:"scheduledTasks"`
	Autoexec       []AutoexecItem      `json:"autoexec"`
	UpdateStatus   *UpdateStatus       `json:"updateStatus,omitempty"`
}

// PendingUpdate represents a package upgrade available on the host (e.g. apt,
// dnf, yum or zypper on Linux).
type PendingUpdate struct {
	Name             string `json:"name"`
	CurrentVersion   string `json:"currentVersion,omitempty"`
	AvailableVersion string `json:"availableVersion"`
	Repository       string `json:"repository,omitempty"`
	Source           string `json:"source"`
}

// UpdateStatus summarizes pending reboot state and available package updates.
type UpdateStatus struct {
	PendingReboot bool            `json:"pendingReboot"`
	RebootReason  string          `json:"rebootReason,omitempty"`
	Updates       []PendingUpdate `json:"updates,omitempty"`
	Source        string          `json:"source,omitempty"`
}

type NetworkConnectionsReport struct {
	CollectedAt    string              `json:"collectedAt"`
	Source         string              `json:"source"`
	ListeningPorts []ListeningPortInfo `json:"listeningPorts"`
	OpenSockets    []OpenSocketInfo    `json:"openSockets"`
}

type LoggedInUser struct {
	User     string `json:"user"`
	Type     string `json:"type"`
	TTY      string `json:"tty"`
	Host     string `json:"host"`
	PID      int    `json:"pid"`
	SID      string `json:"sid"`
	Registry string `json:"registry"`
	Time     int64  `json:"time"`
}

type HardwareInfo struct {
	Hostname     string  `json:"hostname"`
	Manufacturer string  `json:"manufacturer"`
	Model        string  `json:"model"`
	SerialNumber string  `json:"serialNumber"`
	CPU          string  `json:"cpu"`
	LogicalCores int     `json:"logicalCores"`
	Cores        int     `json:"cores"`
	MemoryGB     float64 `json:"memoryGB"`

	MotherboardManufacturer string `json:"motherboardManufacturer"`
	MotherboardModel        string `json:"motherboardModel"`
	MotherboardSerial       string `json:"motherboardSerial"`
	BIOSVendor              string `json:"biosVendor"`
	BIOSVersion             string `json:"biosVersion"`
	BIOSReleaseDate         string `json:"biosReleaseDate"`
	BIOSSerial              string `json:"biosSerial"`
	MemoryModulesCount      int    `json:"memoryModulesCount"`

	// ── Formato físico da máquina (notebook × desktop × tablet × servidor) ──
	//
	// IsLaptop/ChassisType/PCSystemType/HasBattery são PONTEIROS de propósito:
	// nil = "não foi possível ler" e NUNCA "não é notebook". O servidor guarda
	// colunas nullable com a mesma convenção, então VM/agente antigo não vira
	// "desktop" por omissão no painel.
	IsLaptop     *bool  `json:"isLaptop,omitempty"`
	MachineType  string `json:"machineType,omitempty"`
	ChassisType  *int   `json:"chassisType,omitempty"`
	PCSystemType *int   `json:"pcSystemType,omitempty"`
	HasBattery   *bool  `json:"hasBattery,omitempty"`
}

// Valores canônicos de MachineProfile.MachineType. O vocabulário é fechado e
// compartilhado com a API (.NET) e com o painel: qualquer valor fora dele é
// normalizado para MachineTypeUnknown pelo servidor.
const (
	MachineTypeNotebook = "notebook"
	MachineTypeDesktop  = "desktop"
	MachineTypeTablet   = "tablet"
	MachineTypeServer   = "server"
	MachineTypeUnknown  = "unknown"
)

// MachineProfile descreve o formato físico da máquina e se há bateria.
//
// Produzido pelos coletores nativos (ver core/inventory/native). Os campos
// anuláveis seguem a convenção do pacote power: nil = desconhecido.
type MachineProfile struct {
	IsLaptop     *bool
	MachineType  string
	ChassisType  *int
	PCSystemType *int
	HasBattery   *bool
}

// ApplyMachineProfile copia o perfil para o HardwareInfo. Existe para que o
// provider não precise repetir a mesma atribuição em todos os caminhos de
// coleta (nativo e osquery).
func (h *HardwareInfo) ApplyMachineProfile(p MachineProfile) {
	h.IsLaptop = p.IsLaptop
	h.MachineType = p.MachineType
	h.ChassisType = p.ChassisType
	h.PCSystemType = p.PCSystemType
	h.HasBattery = p.HasBattery
}

type MemoryModule struct {
	Handle              string  `json:"handle"`
	ArrayHandle         string  `json:"arrayHandle"`
	FormFactor          string  `json:"formFactor"`
	TotalWidth          int     `json:"totalWidth"`
	DataWidth           int     `json:"dataWidth"`
	SizeMB              int     `json:"sizeMB"`
	Set                 int     `json:"set"`
	Slot                string  `json:"slot"`
	Bank                string  `json:"bank"`
	MemoryTypeDetails   string  `json:"memoryTypeDetails"`
	MaxSpeedMTs         int     `json:"maxSpeedMTs"`
	Manufacturer        string  `json:"manufacturer"`
	PartNumber          string  `json:"partNumber"`
	Serial              string  `json:"serial"`
	AssetTag            string  `json:"assetTag"`
	SizeGB              float64 `json:"sizeGB"`
	SpeedMHz            int     `json:"speedMHz"`
	Type                string  `json:"type"`
	MinVoltageMV        int     `json:"minVoltageMV"`
	MaxVoltageMV        int     `json:"maxVoltageMV"`
	ConfiguredVoltageMV int     `json:"configuredVoltageMV"`
}

type BatteryInfo struct {
	Manufacturer string `json:"manufacturer"`
	Model        string `json:"model"`
	SerialNumber string `json:"serialNumber"`
	CycleCount   int    `json:"cycleCount"`
	State        string `json:"state"`
	Charging     bool   `json:"charging"`
	Charged      bool   `json:"charged"`
	// OnAC indica se a máquina estava NA TOMADA no momento da coleta.
	// Ponteiro: nil = não reportado (agente antigo / SO não soube informar).
	OnAC *bool `json:"onAc,omitempty"`
	// Present indica presença física da bateria (false em desktop/VM, nil
	// quando o SO não soube dizer).
	Present              *bool  `json:"present,omitempty"`
	DesignedCapacityMAh  int    `json:"designedCapacityMAh"`
	MaxCapacityMAh       int    `json:"maxCapacityMAh"`
	CurrentCapacityMAh   int    `json:"currentCapacityMAh"`
	PercentRemaining     int    `json:"percentRemaining"`
	AmperageMA           int    `json:"amperageMA"`
	VoltageMV            int    `json:"voltageMV"`
	MinutesUntilEmpty    int    `json:"minutesUntilEmpty"`
	MinutesToFullCharge  int    `json:"minutesToFullCharge"`
	Chemistry            string `json:"chemistry"`
	Health               string `json:"health"`
	Condition            string `json:"condition"`
	ManufactureDateEpoch int64  `json:"manufactureDateEpoch"`
}

type BitLockerInfo struct {
	DeviceID            string `json:"deviceId"`
	DriveLetter         string `json:"driveLetter"`
	PersistentVolumeID  string `json:"persistentVolumeId"`
	ConversionStatus    int    `json:"conversionStatus"`
	ProtectionStatus    int    `json:"protectionStatus"`
	EncryptionMethod    string `json:"encryptionMethod"`
	Version             int    `json:"version"`
	PercentageEncrypted int    `json:"percentageEncrypted"`
	LockStatus          int    `json:"lockStatus"`
}

type CPUInfo struct {
	DeviceID                 string `json:"deviceId"`
	Model                    string `json:"model"`
	Manufacturer             string `json:"manufacturer"`
	ProcessorType            string `json:"processorType"`
	CPUStatus                int    `json:"cpuStatus"`
	NumberOfCores            int    `json:"numberOfCores"`
	LogicalProcessors        int    `json:"logicalProcessors"`
	AddressWidth             int    `json:"addressWidth"`
	CurrentClockSpeed        int    `json:"currentClockSpeed"`
	MaxClockSpeed            int    `json:"maxClockSpeed"`
	SocketDesignation        string `json:"socketDesignation"`
	Availability             string `json:"availability"`
	LoadPercentage           int    `json:"loadPercentage"`
	NumberOfEfficiencyCores  int    `json:"numberOfEfficiencyCores"`
	NumberOfPerformanceCores int    `json:"numberOfPerformanceCores"`
}

type CPUFeature struct {
	Feature        string `json:"feature"`
	Value          string `json:"value"`
	OutputRegister string `json:"outputRegister"`
	OutputBit      int    `json:"outputBit"`
	InputEAX       string `json:"inputEAX"`
}

type MonitorInfo struct {
	Name         string `json:"name"`
	Manufacturer string `json:"manufacturer"`
	Serial       string `json:"serial"`
	Resolution   string `json:"resolution"`
	Status       string `json:"status"`
}

type GPUInfo struct {
	Name          string  `json:"name"`
	Manufacturer  string  `json:"manufacturer"`
	DriverVersion string  `json:"driverVersion"`
	VRAMGB        float64 `json:"vramGB"`
	Status        string  `json:"status"`
}

type OperatingSystem struct {
	Name           string `json:"name"`
	Edition        string `json:"edition,omitempty"`
	Version        string `json:"version"`
	DisplayVersion string `json:"displayVersion,omitempty"`
	Build          string `json:"build"`
	Architecture   string `json:"architecture"`

	// IsServer indica Windows Server (membro ou controlador de domínio).
	// Derivado de ProductType, não de string de exibição.
	IsServer bool `json:"isServer,omitempty"`
	// ProductType é o tipo de produto canônico do Windows
	// (HKLM\SYSTEM\CurrentControlSet\Control\ProductOptions\ProductType):
	// "WinNT" (cliente) | "ServerNT" (servidor membro) | "LanmanNT" (DC)
	// | "unknown" (não foi possível ler). Ver native.ProductType*.
	ProductType string `json:"productType,omitempty"`
	// Domain é o domínio (AD/Entra) ao qual a máquina pertence. Fica vazio
	// em máquinas fora de domínio — nesse caso o nome vai em Workgroup.
	Domain string `json:"domain,omitempty"`
	// Workgroup é o grupo de trabalho, preenchido apenas fora de domínio.
	Workgroup string `json:"workgroup,omitempty"`
	// PartOfDomain indica se a máquina é membro de um domínio.
	PartOfDomain bool `json:"partOfDomain,omitempty"`
}

type SoftwareItem struct {
	Name          string `json:"name"`
	Version       string `json:"version"`
	Publisher     string `json:"publisher"`
	InstallID     string `json:"installId"`
	Serial        string `json:"serial"`
	Source        string `json:"source"`
	InstallDate   string `json:"installDate"`
	InstallSource string `json:"installSource"`
}

// InstalledPackage representa um aplicativo instalado reconhecido pelo
// gerenciador de pacotes (saída de "winget list"), com o Id do pacote. É usado
// para correlacionar o inventário de registro com os updates pendentes pelo Id
// real do winget, em vez de depender só do nome de exibição.
type InstalledPackage struct {
	Name    string `json:"name"`
	ID      string `json:"id"`
	Version string `json:"version"`
	// Source identifica o gerenciador que reconheceu o pacote (winget|chocolatey).
	Source string `json:"source,omitempty"`
}

type StartupItem struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Args     string `json:"args"`
	Type     string `json:"type"`   // registry | folder | service
	Source   string `json:"source"` // ex.: "HKLM Run", "HKCU RunOnce", "Pasta Startup (Usuário)", "Serviço"
	Status   string `json:"status"` // enabled | disabled
	Username string `json:"username"`
	// Detail descreve o modo de inicialização (ex.: serviços: "Automático",
	// "Automático (Atrasado)") ou outro contexto auxiliar de exibição.
	Detail string `json:"detail,omitempty"`
	// Hive identifica o hive/conta do item, usado para habilitar/desabilitar:
	// "HKLM", "HKCU" ou "HKU:<SID>" (itens de outros usuários, quando o
	// serviço roda como SYSTEM e o HKCU do processo é o do próprio SYSTEM).
	Hive string `json:"hive,omitempty"`
}

type AutoexecItem struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	Source string `json:"source"`
}

// ScheduledTaskInfo representa uma tarefa agendada do Windows coletada
// pelo agente (Task Scheduler). State distingue o estado da tarefa
// (enabled/disabled), Status o runtime atual (Ready/Running/...).
type ScheduledTaskInfo struct {
	TaskPath    string `json:"taskPath"`
	TaskName    string `json:"taskName"`
	State       string `json:"state"`  // enabled | disabled
	Status      string `json:"status"` // Ready | Running | Queued | ...
	Author      string `json:"author"`
	ActionPath  string `json:"actionPath"`
	ActionArgs  string `json:"actionArgs"`
	TriggerType string `json:"triggerType"` // boot | logon | daily | weekly | once | idle | event | other
	TriggerDesc string `json:"triggerDesc"` // descrição amigável ("Diário às 03:00")
	NextRunTime string `json:"nextRunTime"`
	LastRunTime string `json:"lastRunTime"`
	LastResult  int64  `json:"lastResult"`
}

type DiskInfo struct {
	Device        string  `json:"device"`
	Label         string  `json:"label"`
	FileSystem    string  `json:"fileSystem"`
	Type          string  `json:"type"`
	MediaType     string  `json:"mediaType"`
	SizeGB        float64 `json:"sizeGB"`
	FreeGB        float64 `json:"freeGB"`
	FreeKnown     bool    `json:"freeKnown"`
	BootPartition bool    `json:"bootPartition"`

	Manufacturer string `json:"manufacturer"`
	Model        string `json:"model"`
	Serial       string `json:"serial"`
	Partitions   int    `json:"partitions"`
	Description  string `json:"description"`

	// ── Saúde SMART (opcional; preenchido quando o Windows expõe os dados) ──
	// smartStatus: "OK" | "Falha prevista" | "Indisponível"
	SmartStatus        string `json:"smartStatus,omitempty"`
	TemperatureC       *int   `json:"temperatureC,omitempty"`
	PowerOnHours       *int   `json:"powerOnHours,omitempty"`
	ReallocatedSectors *int   `json:"reallocatedSectors,omitempty"`

	// ── Inodes (opcional; preenchido no Linux via Statfs) ──
	InodesTotal *uint64 `json:"inodesTotal,omitempty"`
	InodesFree  *uint64 `json:"inodesFree,omitempty"`
}

type NetworkInfo struct {
	Interface        string `json:"interface"`
	FriendlyName     string `json:"friendlyName"`
	MAC              string `json:"mac"`
	IPv4             string `json:"ipv4"`
	IPv6             string `json:"ipv6"`
	Gateway          string `json:"gateway"`
	Type             string `json:"type"`
	MTU              int    `json:"mtu"`
	LinkSpeedMbps    int    `json:"linkSpeedMbps"`
	ConnectionStatus string `json:"connectionStatus"`
	Enabled          bool   `json:"enabled"`
	PhysicalAdapter  bool   `json:"physicalAdapter"`
	DHCPEnabled      bool   `json:"dhcpEnabled"`
	DNSServers       string `json:"dnsServers"`
	Description      string `json:"description"`
	Manufacturer     string `json:"manufacturer"`
}

type ListeningPortInfo struct {
	ProcessName string `json:"processName"`
	ProcessID   int    `json:"processId"`
	ProcessPath string `json:"processPath"`
	Protocol    string `json:"protocol"`
	Address     string `json:"address"`
	Port        int    `json:"port"`
}

type OpenSocketInfo struct {
	ProcessName   string `json:"processName"`
	ProcessID     int    `json:"processId"`
	ProcessPath   string `json:"processPath"`
	LocalAddress  string `json:"localAddress"`
	LocalPort     int    `json:"localPort"`
	RemoteAddress string `json:"remoteAddress"`
	RemotePort    int    `json:"remotePort"`
	Protocol      string `json:"protocol"`
	Family        string `json:"family"`
	State         string `json:"state,omitempty"`
}

type PrinterInfo struct {
	Name             string `json:"name"`
	DriverName       string `json:"driverName"`
	PortName         string `json:"portName"`
	PrinterStatus    string `json:"printerStatus"`
	IsDefault        bool   `json:"isDefault"`
	IsNetworkPrinter bool   `json:"isNetworkPrinter"`
	Shared           bool   `json:"shared"`
	ShareName        string `json:"shareName"`
	Location         string `json:"location"`
}
