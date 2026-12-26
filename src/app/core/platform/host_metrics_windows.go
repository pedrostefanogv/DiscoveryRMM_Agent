//go:build windows

package platform

import (
	"sync"
	"time"
	"unsafe"
)

// ─── Samplers de "poder da máquina" para a semente/escada do modo AUTO ────
// CPU via GetSystemTimes (janela deslizante com estado próprio) e memória
// via GlobalMemoryStatusEx. Ambos nativos (kernel32), sem subprocessos.

var (
	hostSampleMu                 sync.Mutex
	hostCPUSampler               = NewCPUSampler()
	hostCPUWarmed                bool
	procGlobalMemoryStatusExHost = modkernel32CPU.NewProc("GlobalMemoryStatusEx")
)

func init() {
	// Pré-aquece o baseline de CPU em background no boot do processo para que
	// SeedAutoImageQuality() já receba uma leitura real (>= 0) em vez de -1.
	go func() {
		WarmupCPUSampler(250 * time.Millisecond)
	}()
}

// WarmupCPUSampler garante que hostCPUSampler tenha pelo menos uma amostra
// válida (baseline + intervalo >= wait) antes de SeedAutoImageQuality().
func WarmupCPUSampler(wait time.Duration) {
	hostSampleMu.Lock()
	if hostCPUWarmed {
		hostSampleMu.Unlock()
		return
	}
	// Coleta baseline inicial sem segurar lock durante o sleep.
	_ = hostCPUSampler.Sample()
	hostSampleMu.Unlock()

	if wait > 0 {
		time.Sleep(wait)
	}

	hostSampleMu.Lock()
	if !hostCPUWarmed {
		if v := hostCPUSampler.Sample(); v >= 0 {
			hostCPUWarmed = true
		}
	}
	hostSampleMu.Unlock()
}

type memoryStatusExHost struct {
	cbSize                  uint32
	dwMemoryLoad            uint32
	ullTotalPhys            uint64
	ullAvailPhys            uint64
	ullTotalPageFile        uint64
	ullAvailPageFile        uint64
	ullTotalVirtual         uint64
	ullAvailVirtual         uint64
	ullAvailExtendedVirtual uint64
}

// SampleCPUPercent retorna o uso de CPU total (0-100) desde a última chamada.
// Retorna -1 na primeira chamada (sem baseline) ou em caso de erro.
func SampleCPUPercent() float64 {
	hostSampleMu.Lock()
	defer hostSampleMu.Unlock()
	return hostCPUSampler.Sample()
}

// SampleMemoryPercent retorna o percentual de memória física em uso (0-100).
// Retorna -1 em caso de erro.
func SampleMemoryPercent() float64 {
	var ms memoryStatusExHost
	ms.cbSize = uint32(unsafe.Sizeof(ms))
	r, _, _ := procGlobalMemoryStatusExHost.Call(uintptr(unsafe.Pointer(&ms)))
	if r == 0 || ms.ullTotalPhys == 0 {
		return -1
	}
	return float64(ms.ullTotalPhys-ms.ullAvailPhys) * 100.0 / float64(ms.ullTotalPhys)
}
