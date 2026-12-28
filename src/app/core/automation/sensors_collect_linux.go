//go:build linux

package automation

// Coletores nativos de sensores para Linux.
//
// Paridade de contrato com sensors_collect_windows.go:
//   - Script (catálogo e inline via sensors_script_linux.go)
//   - Rede: Ping, TcpPort, HttpProbe, DnsLatency, CertificateExpiry (remoto)
//   - Sistema: Cpu (/proc/stat), Memory (/proc/meminfo), DiskSpace (Statfs),
//     Uptime (/proc/uptime), Service (systemctl), Process (/proc),
//     FileAge, FolderSize
//   - Tipos exclusivos do Windows devolvem erro descritivo contendo ErrUnsupportedOS.
//
// Nenhum limiar é avaliado aqui: o coletor devolve EVIDÊNCIA e o servidor
// decide status/severidade.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

// ErrUnsupportedOS indica que o tipo de sensor não é suportado no Linux.
var ErrUnsupportedOS = errors.New("sistema operacional nao suportado para este tipo de sensor")

const (
	linuxSensorHTTPProbeMaxBodyBytes = 4 * 1024 * 1024
	linuxSensorDefaultCertPort       = 443
	linuxSensorDefaultMaxFolderFiles = 250000
	linuxSensorDefaultRestartWaitMs  = 5000
	linuxSensorMaxRestartWaitMs      = 30000
)

var (
	linuxSensorICMPSeq atomic.Uint32

	linuxCPUMu       sync.Mutex
	linuxCPUPrevIdle uint64
	linuxCPUPrevTot  uint64
	linuxCPUHasPrev  bool
)

// collectSensorWithService encaminha para collectSensor no Linux.
func collectSensorWithService(ctx context.Context, _ *Service, cfg *SensorConfig) []sensorCollection {
	return collectSensor(ctx, cfg)
}

// collectSensor despacha a coleta do sensor no Linux.
func collectSensor(ctx context.Context, cfg *SensorConfig) []sensorCollection {
	if cfg == nil {
		return []sensorCollection{{Err: "sensor invalido"}}
	}
	switch cfg.Policy.SensorType {
	case SensorTypeScript:
		return []sensorCollection{runSensorScript(ctx, cfg)}
	case SensorTypePing:
		return []sensorCollection{collectLinuxPingSample(ctx, cfg)}
	case SensorTypeTcpPort:
		return []sensorCollection{collectLinuxTCPPortSample(ctx, cfg)}
	case SensorTypeHTTPProbe:
		return []sensorCollection{collectLinuxHTTPProbeSample(ctx, cfg)}
	case SensorTypeDNSLatency:
		return []sensorCollection{collectLinuxDNSLatencySample(ctx, cfg)}
	case SensorTypeCertificate:
		return []sensorCollection{collectLinuxCertificateExpirySample(ctx, cfg)}
	case SensorTypeCpu:
		return []sensorCollection{collectLinuxCPUSample(ctx)}
	case SensorTypeMemory:
		return []sensorCollection{collectLinuxMemorySample()}
	case SensorTypeDiskSpace:
		return collectLinuxDiskSpace(cfg)
	case SensorTypeUptime:
		return []sensorCollection{collectLinuxUptimeSample()}
	case SensorTypeService:
		return []sensorCollection{collectLinuxServiceSample(ctx, cfg)}
	case SensorTypeProcess:
		return []sensorCollection{collectLinuxProcessSample(cfg)}
	case SensorTypeFileAge:
		return []sensorCollection{collectLinuxFileAgeSample(cfg)}
	case SensorTypeFolderSize:
		return []sensorCollection{collectLinuxFolderSizeSample(ctx, cfg)}
	case SensorTypeADConsistency,
		SensorTypeDefenderStatus,
		SensorTypeBitLocker,
		SensorTypeWindowsUpdateStatus,
		SensorTypeScheduledTaskStatus,
		SensorTypeEventLogRate:
		return []sensorCollection{{Err: fmt.Sprintf("%s: sensor %s e exclusivo do Windows", ErrUnsupportedOS, cfg.Policy.SensorType)}}
	case SensorTypeHTTPThroughput,
		SensorTypeBandwidth,
		SensorTypeDiskIO,
		SensorTypeSmartStatus:
		return []sensorCollection{{Err: fmt.Sprintf("%s: coleta do sensor %s nao implementada no Linux", ErrUnsupportedOS, cfg.Policy.SensorType)}}
	default:
		return []sensorCollection{{Err: fmt.Sprintf("%s: sensor tipo %q nao suportado no Linux", ErrUnsupportedOS, cfg.Policy.SensorType)}}
	}
}

func roundLinuxPercent(value float64) float64 {
	return math.Round(value*100) / 100
}

func roundLinuxMs(value time.Duration) float64 {
	return math.Round(float64(value)/float64(time.Millisecond)*100) / 100
}

func linuxSensorTimeout(cfg *SensorConfig, fallback time.Duration) time.Duration {
	timeout := fallback
	if cfg != nil && cfg.Timeout > 0 {
		timeout = cfg.Timeout
	}
	if timeout <= 0 || timeout > sensorMaxTimeout {
		timeout = sensorMaxTimeout
	}
	return timeout
}

// ── CPU (/proc/stat) ──

func parseProcStatCPU(data string) (idle uint64, total uint64, ok bool) {
	scanner := bufio.NewScanner(strings.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			return 0, 0, false
		}
		var vals []uint64
		limit := len(fields) - 1
		if limit > 8 {
			limit = 8 // user..steal (indices 0..7); exclui guest (8) e guest_nice (9)
		}
		for _, f := range fields[1 : 1+limit] {
			v, err := strconv.ParseUint(f, 10, 64)
			if err != nil {
				return 0, 0, false
			}
			vals = append(vals, v)
			total += v
		}
		idle = vals[3]
		if len(vals) > 4 {
			idle += vals[4] // iowait
		}
		return idle, total, total > 0
	}
	return 0, 0, false
}

func readProcStatCPU() (uint64, uint64, bool) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	return parseProcStatCPU(string(raw))
}

func collectLinuxCPUSample(ctx context.Context) sensorCollection {
	idle, total, ok := readProcStatCPU()
	if !ok {
		return sensorCollection{Err: "nao foi possivel ler /proc/stat para amostrar a CPU"}
	}

	linuxCPUMu.Lock()
	hasPrev := linuxCPUHasPrev
	prevIdle := linuxCPUPrevIdle
	prevTot := linuxCPUPrevTot
	linuxCPUPrevIdle = idle
	linuxCPUPrevTot = total
	linuxCPUHasPrev = true
	linuxCPUMu.Unlock()

	if !hasPrev || total <= prevTot {
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return sensorCollection{Measure: SensorMeasure{TimedOut: true}, Err: "tempo esgotado ao amostrar a CPU"}
		case <-timer.C:
		}
		idle2, total2, ok2 := readProcStatCPU()
		if !ok2 || total2 <= total {
			return sensorCollection{Err: "nao foi possivel amostrar delta de CPU"}
		}
		prevIdle, prevTot = idle, total
		idle, total = idle2, total2
		linuxCPUMu.Lock()
		linuxCPUPrevIdle = idle2
		linuxCPUPrevTot = total2
		linuxCPUHasPrev = true
		linuxCPUMu.Unlock()
	}

	totalDelta := float64(total - prevTot)
	var idleDelta float64
	if idle >= prevIdle {
		idleDelta = float64(idle - prevIdle)
	}
	used := (totalDelta - idleDelta) * 100 / totalDelta
	if used < 0 {
		used = 0
	}
	if used > 100 {
		used = 100
	}
	return sensorCollection{Measure: SensorMeasure{UsedPercent: sensorFloat(roundLinuxPercent(used))}}
}

// ── Memory (/proc/meminfo) ──

func parseProcMeminfo(data string) (totalBytes uint64, availableBytes uint64, ok bool) {
	var memTotalKB, memAvailableKB, memFreeKB, buffersKB, cachedKB uint64
	var hasTotal, hasAvailable bool

	scanner := bufio.NewScanner(strings.NewReader(data))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch key {
		case "MemTotal":
			memTotalKB = val
			hasTotal = true
		case "MemAvailable":
			memAvailableKB = val
			hasAvailable = true
		case "MemFree":
			memFreeKB = val
		case "Buffers":
			buffersKB = val
		case "Cached":
			cachedKB = val
		}
	}
	if !hasTotal || memTotalKB == 0 {
		return 0, 0, false
	}
	if !hasAvailable {
		memAvailableKB = memFreeKB + buffersKB + cachedKB
	}
	if memAvailableKB > memTotalKB {
		memAvailableKB = memTotalKB
	}
	return memTotalKB * 1024, memAvailableKB * 1024, true
}

func collectLinuxMemorySample() sensorCollection {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return sensorCollection{Err: fmt.Sprintf("nao foi possivel ler /proc/meminfo: %v", err)}
	}
	totalBytes, availBytes, ok := parseProcMeminfo(string(raw))
	if !ok || totalBytes == 0 {
		return sensorCollection{Err: "nao foi possivel interpretar /proc/meminfo"}
	}
	usedPct := float64(totalBytes-availBytes) * 100 / float64(totalBytes)
	return sensorCollection{Measure: SensorMeasure{
		UsedPercent: sensorFloat(roundLinuxPercent(usedPct)),
		TotalBytes:  sensorFloat(float64(totalBytes)),
		FreeBytes:   sensorFloat(float64(availBytes)),
	}}
}

// ── DiskSpace (syscall.Statfs + /proc/mounts) ──

var linuxPseudoFSTypes = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true,
	"tmpfs": true, "cgroup": true, "cgroup2": true, "pstore": true,
	"securityfs": true, "debugfs": true, "tracefs": true, "fusectl": true,
	"configfs": true, "hugetlbfs": true, "mqueue": true, "binfmt_misc": true,
	"autofs": true, "efivarfs": true, "squashfs": true, "overlay": true,
	"nsfs": true, "ramfs": true, "bpf": true, "rpc_pipefs": true,
}

var linuxSkippedMountPrefixes = []string{
	"/proc",
	"/sys",
	"/dev",
	"/run",
	"/snap",
	"/var/lib/docker",
	"/var/lib/containers",
}

func isLinuxSkippedMount(mountPoint string) bool {
	for _, p := range linuxSkippedMountPrefixes {
		if mountPoint == p || strings.HasPrefix(mountPoint, p+"/") {
			return true
		}
	}
	return false
}

func parseProcMounts(data string) []string {
	seenMount := make(map[string]bool)
	seenDevice := make(map[string]bool)
	var mounts []string
	scanner := bufio.NewScanner(strings.NewReader(data))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 {
			continue
		}
		device := fields[0]
		mountPoint := unescapeProcMountField(fields[1])
		fsType := fields[2]
		if linuxPseudoFSTypes[fsType] {
			continue
		}
		if isLinuxSkippedMount(mountPoint) {
			continue
		}
		if strings.HasPrefix(device, "/dev/") {
			if seenDevice[device] {
				continue
			}
			seenDevice[device] = true
		}
		if seenMount[mountPoint] {
			continue
		}
		seenMount[mountPoint] = true
		mounts = append(mounts, mountPoint)
	}
	return mounts
}

func unescapeProcMountField(s string) string {
	r := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	return r.Replace(s)
}

func collectLinuxDiskSpace(cfg *SensorConfig) []sensorCollection {
	target := strings.TrimSpace(cfg.Policy.Target)
	var mounts []string

	if target != "" {
		target = filepath.Clean(target)
		mounts = []string{target}
	} else {
		raw, err := os.ReadFile("/proc/mounts")
		if err != nil {
			return []sensorCollection{{Err: fmt.Sprintf("nao foi possivel ler /proc/mounts: %v", err)}}
		}
		mounts = parseProcMounts(string(raw))
		if len(mounts) == 0 {
			mounts = []string{"/"}
		}
	}

	out := make([]sensorCollection, 0, len(mounts))
	for _, mount := range mounts {
		var stat syscall.Statfs_t
		if err := syscall.Statfs(mount, &stat); err != nil {
			if target != "" {
				if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) {
					// Alvo explícito ausente: medida vazia (servidor decide Failing).
					return []sensorCollection{{TargetKey: mount}}
				}
				return []sensorCollection{{TargetKey: mount, Err: fmt.Sprintf("erro ao consultar espaco em disco de %q: %v", mount, err)}}
			}
			continue
		}
		blockSize := uint64(stat.Frsize)
		if stat.Frsize <= 0 {
			blockSize = uint64(stat.Bsize)
		}
		totalBytes := float64(stat.Blocks) * float64(blockSize)
		if totalBytes <= 0 {
			continue
		}
		freeBytes := float64(stat.Bavail) * float64(blockSize)
		freePct := freeBytes * 100 / totalBytes
		out = append(out, sensorCollection{
			TargetKey: mount,
			Measure: SensorMeasure{
				FreePercent: sensorFloat(roundLinuxPercent(freePct)),
				UsedPercent: sensorFloat(roundLinuxPercent(100 - freePct)),
				TotalBytes:  sensorFloat(totalBytes),
				FreeBytes:   sensorFloat(freeBytes),
			},
		})
	}
	if len(out) == 0 {
		return []sensorCollection{{Err: "nenhum filesystem valido encontrado no host"}}
	}
	return out
}

// ── Uptime (/proc/uptime) ──

func parseProcUptime(data string) (float64, bool) {
	fields := strings.Fields(strings.TrimSpace(data))
	if len(fields) == 0 {
		return 0, false
	}
	sec, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || sec < 0 {
		return 0, false
	}
	return math.Round(sec*10) / 10, true
}

func collectLinuxUptimeSample() sensorCollection {
	raw, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return sensorCollection{Err: fmt.Sprintf("nao foi possivel ler /proc/uptime: %v", err)}
	}
	seconds, ok := parseProcUptime(string(raw))
	if !ok {
		return sensorCollection{Err: "nao foi possivel interpretar /proc/uptime"}
	}
	return sensorCollection{Measure: SensorMeasure{UptimeSeconds: sensorFloat(seconds)}}
}

// ── Service (systemctl) ──

func mapSystemdState(activeState, loadState string) (state string, running bool) {
	ls := strings.ToLower(strings.TrimSpace(loadState))
	if ls == "not-found" {
		return "NotFound", false
	}
	switch strings.ToLower(strings.TrimSpace(activeState)) {
	case "active":
		return "Running", true
	case "activating", "reloading":
		return "StartPending", false
	case "inactive", "deactivating", "failed":
		return "Stopped", false
	default:
		if ls == "" && strings.TrimSpace(activeState) == "" {
			return "NotFound", false
		}
		return "Stopped", false
	}
}

func parseSystemdShowOutput(stdout string) (activeState, loadState string) {
	scanner := bufio.NewScanner(strings.NewReader(stdout))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "ActiveState":
			activeState = strings.TrimSpace(v)
		case "LoadState":
			loadState = strings.TrimSpace(v)
		}
	}
	return activeState, loadState
}

func queryLinuxServiceState(ctx context.Context, name string) (string, bool, error) {
	systemctl, err := exec.LookPath("systemctl")
	if err != nil {
		return "", false, fmt.Errorf("systemctl nao encontrado neste host Linux")
	}
	stdout, stderr, runErr := runLinuxCommandSplit(ctx, 10*time.Second, systemctl, "show", "-p", "ActiveState", "-p", "LoadState", "--", name)
	if ctx.Err() != nil {
		return "", false, fmt.Errorf("tempo esgotado ao consultar servico %q: %w", name, ctx.Err())
	}
	if runErr != nil {
		detail := strings.TrimSpace(stderr)
		if detail == "" {
			detail = runErr.Error()
		}
		return "", false, fmt.Errorf("falha ao consultar servico %q via systemctl: %s", name, detail)
	}
	activeOut, loadOut := parseSystemdShowOutput(stdout)
	if activeOut == "" && loadOut == "" {
		detail := strings.TrimSpace(stderr)
		if detail == "" {
			detail = "saida vazia de systemctl show"
		}
		return "", false, fmt.Errorf("nao foi possivel determinar estado do servico %q: %s", name, detail)
	}
	state, running := mapSystemdState(activeOut, loadOut)
	return state, running, nil
}

func collectLinuxServiceSample(ctx context.Context, cfg *SensorConfig) sensorCollection {
	name := strings.TrimSpace(cfg.Policy.Target)
	if name == "" {
		return sensorCollection{Err: "sensor de servico sem alvo (nome da unidade systemd)"}
	}
	state, running, err := queryLinuxServiceState(ctx, name)
	if err != nil {
		return sensorCollection{Err: err.Error()}
	}
	if !running && state == "Stopped" && cfg.Options.Bool(false, "restartIfStopped", "restart", "autoRestart") {
		measure := SensorMeasure{RestartAttempted: sensorBool(true)}
		if systemctl, lookErr := exec.LookPath("systemctl"); lookErr == nil {
			_, _ = runLinuxCommand(ctx, 15*time.Second, systemctl, "start", "--", name)
		}
		waitMs := cfg.Options.Int(linuxSensorDefaultRestartWaitMs, "restartWaitMs", "restartWait", "waitMs")
		if waitMs < 0 {
			waitMs = 0
		}
		if waitMs > linuxSensorMaxRestartWaitMs {
			waitMs = linuxSensorMaxRestartWaitMs
		}
		deadline := time.Now().Add(time.Duration(waitMs) * time.Millisecond)
		finalState, finalRunning := "Stopped", false
		for {
			if s, r, qErr := queryLinuxServiceState(ctx, name); qErr == nil {
				finalState, finalRunning = s, r
			}
			if finalRunning || !time.Now().Before(deadline) || ctx.Err() != nil {
				break
			}
			timer := time.NewTimer(500 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				goto waitDone
			case <-timer.C:
			}
		}
	waitDone:
		measure.ServiceState = sensorString(finalState)
		measure.Running = sensorBool(finalRunning)
		measure.RestartSucceeded = sensorBool(finalRunning)
		return sensorCollection{Measure: measure}
	}
	return sensorCollection{Measure: SensorMeasure{
		ServiceState: sensorString(state),
		Running:      sensorBool(running),
	}}
}

// ── Process (/proc) ──

func parseProcStatus(data string) (rssBytes uint64, isZombie bool) {
	scanner := bufio.NewScanner(strings.NewReader(data))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "State:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[1] == "Z" {
				isZombie = true
			}
			continue
		}
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
					rssBytes = kb * 1024
				}
			}
		}
	}
	return rssBytes, isZombie
}

func parseProcStatusVmRSSBytes(data string) uint64 {
	rss, _ := parseProcStatus(data)
	return rss
}

func matchLinuxProcessName(wanted, comm, exeLink string, cmdline []byte) bool {
	if strings.ToLower(strings.TrimSpace(comm)) == wanted {
		return true
	}
	if cleanedExe := strings.TrimSuffix(strings.TrimSpace(exeLink), " (deleted)"); cleanedExe != "" {
		if strings.ToLower(filepath.Base(cleanedExe)) == wanted {
			return true
		}
	}
	if len(cmdline) > 0 {
		argv0 := cmdline
		if idx := bytes.IndexByte(cmdline, 0); idx >= 0 {
			argv0 = cmdline[:idx]
		}
		if arg0 := strings.TrimSpace(string(argv0)); arg0 != "" {
			if strings.ToLower(filepath.Base(arg0)) == wanted {
				return true
			}
		}
	}
	return false
}

func collectLinuxProcessSample(cfg *SensorConfig) sensorCollection {
	target := strings.TrimSpace(cfg.Policy.Target)
	if target == "" {
		return sensorCollection{Err: "sensor de processo sem alvo (nome do executavel)"}
	}
	wanted := strings.ToLower(target)

	entries, err := os.ReadDir("/proc")
	if err != nil {
		return sensorCollection{Err: fmt.Sprintf("falha ao enumerar /proc: %v", err)}
	}

	count := 0
	var workingSet uint64
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		pidDir := filepath.Join("/proc", entry.Name())
		commBytes, _ := os.ReadFile(filepath.Join(pidDir, "comm"))
		matched := matchLinuxProcessName(wanted, string(commBytes), "", nil)
		if !matched {
			exeLink, _ := os.Readlink(filepath.Join(pidDir, "exe"))
			cmdlineBytes, _ := os.ReadFile(filepath.Join(pidDir, "cmdline"))
			matched = matchLinuxProcessName(wanted, "", exeLink, cmdlineBytes)
		}
		if !matched {
			continue
		}
		if statusBytes, sErr := os.ReadFile(filepath.Join(pidDir, "status")); sErr == nil {
			rss, isZombie := parseProcStatus(string(statusBytes))
			if isZombie {
				continue
			}
			workingSet += rss
		}
		count++
	}

	state := "Stopped"
	if count > 0 {
		state = "Running"
	}
	measure := SensorMeasure{
		Running:      sensorBool(count > 0),
		ProcessCount: sensorInt(count),
		ProcessState: sensorString(state),
	}
	if count > 0 && workingSet > 0 {
		measure.WorkingSetBytes = sensorFloat(float64(workingSet))
	}
	return sensorCollection{Measure: measure}
}

// ── Ping (ICMP raw / udp4 sem privilégio com fallback para `ping -c`) ──

var linuxICMPTimePattern = regexp.MustCompile(`(?i)(?:time|tempo|tiempo)[=<]\s*(\d+(?:[.,]\d+)?)\s*ms`)

func collectLinuxPingSample(ctx context.Context, cfg *SensorConfig) sensorCollection {
	target := strings.TrimSpace(cfg.Policy.Target)
	if target == "" {
		return sensorCollection{Err: "sensor de ping sem alvo"}
	}
	count := cfg.Options.Int(4, "count", "packets", "repetitions")
	if count <= 0 || count > 20 {
		count = 4
	}
	perTryMs := cfg.Options.Int(1000, "timeoutMs", "timeout", "timeoutMillis")
	if perTryMs <= 0 {
		perTryMs = 1000
	}
	perTry := time.Duration(perTryMs) * time.Millisecond
	if perTry > 5*time.Second {
		perTry = 5 * time.Second
	}

	address := resolveLinuxSensorIPv4(ctx, target)
	if address == nil {
		return sensorCollection{Err: fmt.Sprintf("nao foi possivel resolver %q em IPv4", target)}
	}

	isUDP := false
	conn, err := icmp.ListenPacket("ip4:icmp", "0.0.0.0")
	if err != nil {
		conn, err = icmp.ListenPacket("udp4", "0.0.0.0")
		if err != nil {
			return collectLinuxPingWithExecutable(ctx, target, count, perTry)
		}
		isUDP = true
	}
	defer conn.Close()

	var dst net.Addr = &net.IPAddr{IP: address}
	if isUDP {
		dst = &net.UDPAddr{IP: address}
	}

	identifier := int(((uint32(os.Getpid()) & 0x00ff) << 8) | (linuxSensorICMPSeq.Add(1) & 0x00ff))
	rtts := make([]time.Duration, 0, count)
	buffer := make([]byte, 1500)
	sent := 0
	for attempt := 1; attempt <= count; attempt++ {
		if ctx.Err() != nil {
			break
		}
		message := icmp.Message{
			Type: ipv4.ICMPTypeEcho,
			Code: 0,
			Body: &icmp.Echo{
				ID:   identifier,
				Seq:  attempt,
				Data: []byte(fmt.Sprintf("discovery-sensor-%d-%d", identifier, attempt)),
			},
		}
		payload, marshalErr := message.Marshal(nil)
		if marshalErr != nil {
			continue
		}
		deadline := time.Now().Add(perTry)
		if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
			deadline = ctxDeadline
		}
		_ = conn.SetDeadline(deadline)
		started := time.Now()
		if _, writeErr := conn.WriteTo(payload, dst); writeErr != nil {
			sent++
			continue
		}
		sent++

		for {
			readBytes, peer, readErr := conn.ReadFrom(buffer)
			if readErr != nil {
				break
			}
			switch p := peer.(type) {
			case *net.IPAddr:
				if p.IP != nil && !p.IP.Equal(address) {
					continue
				}
			case *net.UDPAddr:
				if p.IP != nil && !p.IP.Equal(address) {
					continue
				}
			}
			reply, parseErr := icmp.ParseMessage(1, buffer[:readBytes])
			if parseErr != nil {
				continue
			}
			echo, ok := reply.Body.(*icmp.Echo)
			if !ok || reply.Type != ipv4.ICMPTypeEchoReply {
				continue
			}
			if (!isUDP && echo.ID != identifier) || echo.Seq != attempt {
				continue
			}
			rtts = append(rtts, time.Since(started))
			break
		}
	}

	return buildLinuxPingCollection(sent, rtts)
}

func collectLinuxPingWithExecutable(ctx context.Context, target string, count int, perTry time.Duration) sensorCollection {
	waitSec := int(math.Ceil(perTry.Seconds()))
	if waitSec <= 0 {
		waitSec = 1
	}
	perTryEffective := perTry
	if perTryEffective < time.Second {
		perTryEffective = time.Second
	}
	totalTimeout := perTryEffective*time.Duration(count) + 5*time.Second
	output, _ := runLinuxCommand(ctx, totalTimeout, "ping", "-c", strconv.Itoa(count), "-W", strconv.Itoa(waitSec), target)
	rtts := make([]time.Duration, 0, count)
	for _, match := range linuxICMPTimePattern.FindAllStringSubmatch(output, -1) {
		if len(match) < 2 {
			continue
		}
		value, ok := parseLooseFloat(match[1])
		if !ok {
			continue
		}
		rtts = append(rtts, time.Duration(value*float64(time.Millisecond)))
	}
	if len(rtts) == 0 && strings.TrimSpace(output) == "" {
		return sensorCollection{Err: "falha ao executar ping (nem ICMP nativo nem comando ping disponiveis)"}
	}
	return buildLinuxPingCollection(count, rtts)
}

func buildLinuxPingCollection(sent int, rtts []time.Duration) sensorCollection {
	if sent <= 0 {
		sent = len(rtts)
	}
	if sent == 0 {
		return sensorCollection{Err: "nenhum pacote ICMP enviado"}
	}
	replies := len(rtts)
	measure := SensorMeasure{
		Sent:        sensorInt(sent),
		Replies:     sensorInt(replies),
		LossPercent: sensorFloat(roundLinuxPercent(float64(sent-replies) * 100 / float64(sent))),
	}
	if replies == 0 {
		return sensorCollection{Measure: measure}
	}
	minimum := rtts[0]
	maximum := rtts[0]
	var sum time.Duration
	for _, rtt := range rtts {
		if rtt < minimum {
			minimum = rtt
		}
		if rtt > maximum {
			maximum = rtt
		}
		sum += rtt
	}
	average := sum / time.Duration(replies)
	var jitter float64
	if replies > 1 {
		var totalDiff float64
		for i := 1; i < replies; i++ {
			diff := rtts[i] - rtts[i-1]
			if diff < 0 {
				diff = -diff
			}
			totalDiff += float64(diff) / float64(time.Millisecond)
		}
		jitter = totalDiff / float64(replies-1)
	}
	measure.AvgRTTMs = sensorFloat(roundLinuxMs(average))
	measure.LatencyMinMs = sensorFloat(roundLinuxMs(minimum))
	measure.LatencyMaxMs = sensorFloat(roundLinuxMs(maximum))
	measure.JitterMs = sensorFloat(roundLinuxPercent(jitter))
	return sensorCollection{Measure: measure}
}

func resolveLinuxSensorIPv4(ctx context.Context, host string) net.IP {
	if ip := net.ParseIP(host); ip != nil {
		return ip.To4()
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil
	}
	for _, addr := range addresses {
		if v4 := addr.IP.To4(); v4 != nil {
			return v4
		}
	}
	return nil
}

// ── TcpPort ──

func collectLinuxTCPPortSample(ctx context.Context, cfg *SensorConfig) sensorCollection {
	target := strings.TrimSpace(cfg.Policy.Target)
	if target == "" {
		return sensorCollection{Err: "sensor de porta TCP sem alvo"}
	}
	var address string
	if _, _, err := net.SplitHostPort(target); err == nil {
		address = target
	} else {
		port := cfg.Options.Int(0, "port", "porta")
		if port <= 0 || port > 65535 {
			return sensorCollection{Err: fmt.Sprintf("porta TCP invalida no alvo %q (use host:porta ou optionsJson com port)", target)}
		}
		address = net.JoinHostPort(strings.Trim(target, "[]"), strconv.Itoa(port))
	}

	timeout := linuxSensorTimeout(cfg, sensorMaxTimeout)
	dialer := net.Dialer{Timeout: timeout}
	started := time.Now()
	conn, dialErr := dialer.DialContext(ctx, "tcp", address)
	elapsedMs := float64(time.Since(started).Microseconds()) / 1000
	if dialErr != nil {
		if ctx.Err() != nil {
			return sensorCollection{Measure: SensorMeasure{TimedOut: true, Running: sensorBool(false)}, Err: "tempo esgotado ao conectar"}
		}
		return sensorCollection{Measure: SensorMeasure{Running: sensorBool(false)}}
	}
	_ = conn.Close()
	return sensorCollection{Measure: SensorMeasure{
		Running:   sensorBool(true),
		ConnectMs: sensorFloat(math.Round(elapsedMs*100) / 100),
	}}
}

// ── HttpProbe ──

func collectLinuxHTTPProbeSample(ctx context.Context, cfg *SensorConfig) sensorCollection {
	target := strings.TrimSpace(cfg.Policy.Target)
	if target == "" {
		return sensorCollection{Err: "sensor HTTP sem alvo (URL)"}
	}
	endpoint := target
	if !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	method := strings.ToUpper(cfg.Options.String("method", "verb"))
	if method == "" {
		method = http.MethodGet
	}
	insecureSkipVerify := cfg.Options.Bool(false, "insecureSkipVerify", "skipTlsVerify", "ignoreTlsErrors")
	followRedirects := cfg.Options.Bool(true, "followRedirects")
	expectedBodyContains := cfg.Options.String("expectedBodyContains", "bodyContains")
	customHeaders := cfg.Options.StringMap("headers")

	var (
		traceMu                   sync.Mutex
		dnsStart, dnsDone         time.Time
		connectStart, connectDone time.Time
		tlsStart, tlsDone         time.Time
		firstByte                 time.Time
	)
	trace := &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) {
			traceMu.Lock()
			dnsStart = time.Now()
			traceMu.Unlock()
		},
		DNSDone: func(httptrace.DNSDoneInfo) {
			traceMu.Lock()
			dnsDone = time.Now()
			traceMu.Unlock()
		},
		ConnectStart: func(string, string) {
			traceMu.Lock()
			connectStart = time.Now()
			traceMu.Unlock()
		},
		ConnectDone: func(string, string, error) {
			traceMu.Lock()
			connectDone = time.Now()
			traceMu.Unlock()
		},
		TLSHandshakeStart: func() {
			traceMu.Lock()
			tlsStart = time.Now()
			traceMu.Unlock()
		},
		TLSHandshakeDone: func(tls.ConnectionState, error) {
			traceMu.Lock()
			tlsDone = time.Now()
			traceMu.Unlock()
		},
		GotFirstResponseByte: func() {
			traceMu.Lock()
			firstByte = time.Now()
			traceMu.Unlock()
		},
	}

	timeout := linuxSensorTimeout(cfg, sensorMaxTimeout)
	transport := &http.Transport{
		Proxy:             http.ProxyFromEnvironment,
		ForceAttemptHTTP2: true,
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: insecureSkipVerify}, //nolint:gosec // controlado por opção explícita do sensor
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: timeout}
	if !followRedirects {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}

	requestCtx, cancel := context.WithTimeout(httptrace.WithClientTrace(ctx, trace), timeout)
	defer cancel()

	started := time.Now()
	request, err := http.NewRequestWithContext(requestCtx, method, endpoint, nil)
	if err != nil {
		return sensorCollection{Err: fmt.Sprintf("URL invalida para o sensor HTTP: %v", err)}
	}
	request.Header.Set("User-Agent", "DiscoveryAgent-Sensor/1.0")
	for k, v := range customHeaders {
		if strings.TrimSpace(k) != "" {
			request.Header.Set(k, v)
		}
	}

	response, err := client.Do(request)
	totalMs := float64(time.Since(started).Microseconds()) / 1000
	if err != nil {
		if requestCtx.Err() != nil || ctx.Err() != nil {
			return sensorCollection{Measure: SensorMeasure{TimedOut: true}, Err: "tempo esgotado na sonda HTTP"}
		}
		return sensorCollection{Err: fmt.Sprintf("falha na sonda HTTP: %v", err)}
	}
	defer response.Body.Close()

	var written int64
	var bodyMatched *bool
	limitedReader := io.LimitReader(response.Body, linuxSensorHTTPProbeMaxBodyBytes)
	if expectedBodyContains != "" {
		bodyBytes, _ := io.ReadAll(limitedReader)
		written = int64(len(bodyBytes))
		matched := strings.Contains(string(bodyBytes), expectedBodyContains)
		bodyMatched = sensorBool(matched)
	} else {
		written, _ = io.Copy(io.Discard, limitedReader)
	}
	if written == 0 && response.ContentLength > 0 {
		written = response.ContentLength
	}

	measure := SensorMeasure{
		StatusCode:  sensorInt(response.StatusCode),
		TotalMs:     sensorFloat(math.Round(totalMs*100) / 100),
		BodyMatched: bodyMatched,
	}
	if written > 0 {
		measure.Bytes = sensorFloat(float64(written))
	}
	traceMu.Lock()
	dStart, dDone := dnsStart, dnsDone
	cStart, cDone := connectStart, connectDone
	tStart, tDone := tlsStart, tlsDone
	fByte := firstByte
	traceMu.Unlock()

	if !dStart.IsZero() && !dDone.IsZero() {
		measure.DNSMs = sensorFloat(roundLinuxMs(dDone.Sub(dStart)))
	}
	if !cStart.IsZero() && !cDone.IsZero() {
		measure.ConnectMs = sensorFloat(roundLinuxMs(cDone.Sub(cStart)))
	}
	if !tStart.IsZero() && !tDone.IsZero() {
		measure.TLSMs = sensorFloat(roundLinuxMs(tDone.Sub(tStart)))
	}
	if !fByte.IsZero() {
		measure.TTFBMs = sensorFloat(roundLinuxMs(fByte.Sub(started)))
	}
	return sensorCollection{Measure: measure}
}

// ── DnsLatency ──

func collectLinuxDNSLatencySample(ctx context.Context, cfg *SensorConfig) sensorCollection {
	target := strings.TrimSpace(cfg.Policy.Target)
	if target == "" {
		return sensorCollection{Err: "sensor de DNS sem alvo (hostname)"}
	}
	host := strings.Trim(target, "[]")
	if h, p, err := net.SplitHostPort(target); err == nil && h != "" && p != "" {
		if _, convErr := strconv.Atoi(p); convErr == nil {
			host = h
		}
	}

	samples := cfg.Options.Int(3, "samples", "count", "queries")
	if samples <= 0 {
		samples = 3
	}
	if samples > 10 {
		samples = 10
	}
	timeout := linuxSensorTimeout(cfg, sensorMaxTimeout)
	lookupCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var total time.Duration
	completed := 0
	for i := 0; i < samples; i++ {
		if lookupCtx.Err() != nil {
			break
		}
		started := time.Now()
		_, err := net.DefaultResolver.LookupHost(lookupCtx, host)
		elapsed := time.Since(started)
		if err != nil {
			if lookupCtx.Err() != nil || ctx.Err() != nil {
				return sensorCollection{Measure: SensorMeasure{TimedOut: true}, Err: fmt.Sprintf("tempo esgotado ao resolver %q", host)}
			}
			return sensorCollection{Err: fmt.Sprintf("falha ao resolver %q: %v", host, err)}
		}
		total += elapsed
		completed++
	}
	if completed == 0 {
		return sensorCollection{Measure: SensorMeasure{TimedOut: true}, Err: fmt.Sprintf("tempo esgotado ao resolver %q", host)}
	}
	avgMs := float64(total) / float64(completed) / float64(time.Millisecond)
	return sensorCollection{Measure: SensorMeasure{ResolveMs: sensorFloat(math.Round(avgMs*1000) / 1000)}}
}

// ── CertificateExpiry (remoto TLS) ──

func collectLinuxCertificateExpirySample(ctx context.Context, cfg *SensorConfig) sensorCollection {
	target := strings.TrimSpace(cfg.Policy.Target)
	lower := strings.ToLower(target)
	if target == "" || lower == "local" || lower == "-" {
		return sensorCollection{Err: fmt.Sprintf("%s: store local de certificados nao suportado no Linux (informe host ou host:porta)", ErrUnsupportedOS)}
	}

	var address string
	if host, port, err := net.SplitHostPort(target); err == nil && host != "" && port != "" {
		if _, convErr := strconv.Atoi(port); convErr != nil {
			return sensorCollection{Err: fmt.Sprintf("porta invalida no alvo %q", target)}
		}
		address = target
	} else {
		host = strings.Trim(target, "[]")
		port := cfg.Options.Int(linuxSensorDefaultCertPort, "port", "porta")
		if port <= 0 || port > 65535 {
			return sensorCollection{Err: fmt.Sprintf("porta TLS invalida no optionsJson: %d", port)}
		}
		address = net.JoinHostPort(host, strconv.Itoa(port))
	}

	timeout := linuxSensorTimeout(cfg, 20*time.Second)
	host, _, _ := net.SplitHostPort(address)
	dialer := &net.Dialer{Timeout: timeout}
	tlsCfg := &tls.Config{
		ServerName:         host,
		InsecureSkipVerify: true, //nolint:gosec // sensor de validade, sem validacao de cadeia
		MinVersion:         tls.VersionTLS10,
	}
	rawConn, dialErr := (&tls.Dialer{NetDialer: dialer, Config: tlsCfg}).DialContext(ctx, "tcp", address)
	if dialErr != nil {
		if ctx.Err() != nil {
			return sensorCollection{TargetKey: address, Measure: SensorMeasure{TimedOut: true}, Err: fmt.Sprintf("tempo esgotado ao conectar em %s", address)}
		}
		return sensorCollection{TargetKey: address, Err: fmt.Sprintf("falha ao conectar em %s: %v", address, dialErr)}
	}
	defer rawConn.Close()

	tlsConn, ok := rawConn.(*tls.Conn)
	if !ok {
		return sensorCollection{TargetKey: address, Err: fmt.Sprintf("conexao inesperada ao consultar certificado de %s", address)}
	}
	state := tlsConn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return sensorCollection{TargetKey: address, Err: fmt.Sprintf("%s nao apresentou certificado no handshake", address)}
	}
	leaf := state.PeerCertificates[0]
	daysToExpiry := time.Until(leaf.NotAfter).Hours() / 24
	return sensorCollection{TargetKey: address, Measure: SensorMeasure{
		DaysToExpiry:       sensorFloat(roundLinuxPercent(daysToExpiry)),
		ExpiresAt:          sensorString(leaf.NotAfter.UTC().Format(time.RFC3339)),
		CertificateSubject: sensorString(leaf.Subject.String()),
	}}
}

// ── FileAge ──

func collectLinuxFileAgeSample(cfg *SensorConfig) sensorCollection {
	return collectLinuxFileAgeSampleAt(cfg.Policy.Target, time.Now())
}

func collectLinuxFileAgeSampleAt(rawTarget string, now time.Time) sensorCollection {
	target := strings.TrimSpace(rawTarget)
	if target == "" {
		return sensorCollection{Err: "sensor FileAge sem alvo (caminho ou glob)"}
	}
	var candidates []string
	if strings.ContainsAny(target, "*?[") {
		matches, err := filepath.Glob(target)
		if err != nil {
			return sensorCollection{TargetKey: target, Err: fmt.Sprintf("padrao glob invalido %q: %v", target, err)}
		}
		candidates = matches
	} else {
		candidates = []string{target}
	}

	var (
		foundCount int
		newestMod  time.Time
		newestSize int64
	)
	for _, path := range candidates {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		foundCount++
		if newestMod.IsZero() || info.ModTime().After(newestMod) {
			newestMod = info.ModTime()
			newestSize = info.Size()
		}
	}
	if foundCount == 0 {
		return sensorCollection{
			TargetKey: target,
			Measure: SensorMeasure{
				FileExists: sensorBool(false),
				FileCount:  sensorInt(0),
			},
		}
	}
	ageMinutes := now.Sub(newestMod).Minutes()
	if ageMinutes < 0 {
		ageMinutes = 0
	}
	return sensorCollection{
		TargetKey: target,
		Measure: SensorMeasure{
			FileExists:     sensorBool(true),
			FileAgeMinutes: sensorFloat(roundLinuxPercent(ageMinutes)),
			FileSizeBytes:  sensorFloat(float64(newestSize)),
			FileCount:      sensorInt(foundCount),
		},
	}
}

// ── FolderSize ──

func collectLinuxFolderSizeSample(ctx context.Context, cfg *SensorConfig) sensorCollection {
	target := strings.TrimSpace(cfg.Policy.Target)
	maxDepth := cfg.Options.Int(0, "maxDepth", "depth")
	maxFiles := cfg.Options.Int(linuxSensorDefaultMaxFolderFiles, "maxFiles", "limit")
	if maxFiles <= 0 {
		maxFiles = linuxSensorDefaultMaxFolderFiles
	}
	return collectLinuxFolderSizeSampleWith(ctx, target, maxDepth, maxFiles)
}

func collectLinuxFolderSizeSampleWith(ctx context.Context, rawTarget string, maxDepth, maxFiles int) sensorCollection {
	target := strings.TrimSpace(rawTarget)
	if target == "" {
		return sensorCollection{Err: "sensor FolderSize sem alvo (caminho da pasta)"}
	}
	rootInfo, err := os.Stat(target)
	if err != nil {
		return sensorCollection{TargetKey: target, Err: fmt.Sprintf("pasta inacessivel %q: %v", target, err)}
	}
	if !rootInfo.IsDir() {
		return sensorCollection{TargetKey: target, Err: fmt.Sprintf("alvo %q nao e uma pasta", target)}
	}

	cleanRoot := filepath.Clean(target)
	var totalBytes int64
	var fileCount int
	walkErr := filepath.WalkDir(cleanRoot, func(path string, entry fs.DirEntry, err error) error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if maxDepth > 0 && path != cleanRoot {
				rel, relErr := filepath.Rel(cleanRoot, path)
				if relErr == nil {
					depth := strings.Count(rel, string(filepath.Separator)) + 1
					if depth > maxDepth {
						return filepath.SkipDir
					}
				}
			}
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		totalBytes += info.Size()
		fileCount++
		if maxFiles > 0 && fileCount >= maxFiles {
			return fs.SkipAll
		}
		return nil
	})
	if walkErr != nil && walkErr != fs.SkipAll {
		if ctx != nil && ctx.Err() != nil {
			return sensorCollection{TargetKey: target, Measure: SensorMeasure{TimedOut: true}, Err: fmt.Sprintf("tempo esgotado ao percorrer pasta %q", target)}
		}
		return sensorCollection{TargetKey: target, Err: fmt.Sprintf("erro ao percorrer pasta %q: %v", target, walkErr)}
	}
	return sensorCollection{
		TargetKey: target,
		Measure: SensorMeasure{
			FolderSizeBytes: sensorFloat(float64(totalBytes)),
			FileCount:       sensorInt(fileCount),
		},
	}
}

// ── Utilidades ──

func runLinuxCommandSplit(ctx context.Context, timeout time.Duration, executable string, args ...string) (string, string, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, executable, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String()), err
}

func runLinuxCommand(ctx context.Context, timeout time.Duration, executable string, args ...string) (string, error) {
	stdout, stderr, err := runLinuxCommandSplit(ctx, timeout, executable, args...)
	combined := stdout
	if stderr != "" {
		if combined != "" {
			combined += "\n"
		}
		combined += stderr
	}
	return combined, err
}
