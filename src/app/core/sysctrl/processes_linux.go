//go:build linux

package sysctrl

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// ProcessInfo representa um processo em execução no host.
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

var uidCache sync.Map

func resolveUsername(uidStr string) string {
	if name, ok := uidCache.Load(uidStr); ok {
		if s, ok := name.(string); ok {
			return s
		}
	}
	u, err := user.LookupId(uidStr)
	if err == nil && u.Username != "" {
		uidCache.Store(uidStr, u.Username)
		return u.Username
	}
	return uidStr
}

// ListProcesses lista os processos ativos via /proc.
func ListProcesses() ([]ProcessInfo, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("readdir /proc: %w", err)
	}

	pageSize := uint64(os.Getpagesize())
	procs := make([]ProcessInfo, 0, len(entries))

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid64, err := strconv.ParseUint(e.Name(), 10, 32)
		if err != nil || pid64 == 0 {
			continue
		}
		pid := uint32(pid64)
		base := filepath.Join("/proc", e.Name())

		statRaw, err := os.ReadFile(filepath.Join(base, "stat"))
		if err != nil {
			continue
		}
		pi, ok := parseProcStat(pid, statRaw, pageSize)
		if !ok {
			continue
		}

		if cmdRaw, err := os.ReadFile(filepath.Join(base, "cmdline")); err == nil && len(cmdRaw) > 0 {
			parts := bytes.Split(bytes.TrimRight(cmdRaw, "\x00"), []byte{0})
			strParts := make([]string, 0, len(parts))
			for _, p := range parts {
				if len(p) > 0 {
					strParts = append(strParts, string(p))
				}
			}
			pi.CommandLine = strings.Join(strParts, " ")
		}

		if statusRaw, err := os.ReadFile(filepath.Join(base, "status")); err == nil {
			for _, line := range strings.Split(string(statusRaw), "\n") {
				if strings.HasPrefix(line, "Uid:") {
					fields := strings.Fields(line)
					if len(fields) >= 2 {
						pi.User = resolveUsername(fields[1])
					}
					break
				}
			}
		}

		procs = append(procs, pi)
	}

	return procs, nil
}

func parseProcStat(pid uint32, raw []byte, pageSize uint64) (ProcessInfo, bool) {
	s := string(raw)
	openIdx := strings.IndexByte(s, '(')
	closeIdx := strings.LastIndexByte(s, ')')
	if openIdx < 0 || closeIdx <= openIdx || closeIdx+2 >= len(s) {
		return ProcessInfo{}, false
	}
	name := s[openIdx+1 : closeIdx]
	fields := strings.Fields(s[closeIdx+2:])
	// fields[0]=state, [1]=ppid, [15]=priority, [17]=num_threads, [21]=rss (pages)
	if len(fields) < 22 {
		return ProcessInfo{}, false
	}
	ppid, _ := strconv.ParseUint(fields[1], 10, 32)
	prio, _ := strconv.ParseInt(fields[15], 10, 32)
	threads, _ := strconv.ParseUint(fields[17], 10, 32)
	rssPages, _ := strconv.ParseUint(fields[21], 10, 64)

	return ProcessInfo{
		PID:           pid,
		ParentPID:     uint32(ppid),
		Name:          name,
		Threads:       uint32(threads),
		PriorityBasis: int32(prio),
		MemoryBytes:   rssPages * pageSize,
	}, true
}

func isProtectedProcessName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.TrimSuffix(n, " (deleted)")
	switch n {
	case "systemd", "init", "kthreadd", "sshd", "dbus-daemon", "dbus-broker",
		"systemd-journald", "systemd-journal",
		"systemd-udevd", "systemd-logind",
		"systemd-networkd", "systemd-network",
		"networkmanager",
		"discovery-agent", "discovery-service", "discovery-servi":
		return true
	default:
		return false
	}
}

// KillProcess encerra um processo via SIGTERM (padrão).
func KillProcess(pid uint32) error {
	return KillProcessSignal(pid, false)
}

// KillProcessSignal encerra um processo via SIGTERM (force=false) ou SIGKILL (force=true).
func KillProcessSignal(pid uint32, force bool) error {
	// CRÍTICO: rejeitar pid <= 1 OU pid > math.MaxInt32 antes de syscall.Kill.
	// Em Linux, sys_kill(pid_t, sig) usa int32: uint32 > MaxInt32 vira negativo
	// (ex.: 0xFFFFFFFF -> -1 -> kill(-1, SIGKILL) mata TODOS os processos!).
	if pid <= 1 || pid > math.MaxInt32 {
		return fmt.Errorf("recusado: PID %d inválido ou protegido do sistema", pid)
	}
	if int(pid) == os.Getpid() {
		return fmt.Errorf("recusado: não é permitido encerrar o próprio agente")
	}
	if comm, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); err == nil {
		commName := strings.TrimSpace(string(comm))
		if isProtectedProcessName(commName) {
			return fmt.Errorf("recusado: processo %q (PID %d) é protegido", commName, pid)
		}
	}
	// Verifica também o basename de /proc/<pid>/exe (não sofre truncamento de 15 chars do comm).
	if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil {
		exeBase := strings.TrimSuffix(filepath.Base(strings.TrimSpace(exe)), " (deleted)")
		if isProtectedProcessName(exeBase) {
			return fmt.Errorf("recusado: processo %q (PID %d) é protegido", exeBase, pid)
		}
	}
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	if err := syscall.Kill(int(pid), sig); err != nil {
		return fmt.Errorf("kill(%d, %s): %w", pid, sig, err)
	}
	return nil
}
