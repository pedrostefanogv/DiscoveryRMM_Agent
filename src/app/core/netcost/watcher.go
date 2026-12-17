package netcost

import (
	"context"
	"sync"
	"time"
)

const defaultWatcherInterval = 20 * time.Second

// Watcher monitora periodicamente o custo da rede e notifica transições relevantes.
type Watcher struct {
	interval time.Duration
	readFn   func() (Status, bool)

	mu      sync.RWMutex
	current Status
	hasInit bool
}

// NewWatcher cria um Watcher com o intervalo informado (default 20s se <= 0).
func NewWatcher(interval time.Duration) *Watcher {
	if interval <= 0 {
		interval = defaultWatcherInterval
	}
	return &Watcher{
		interval: interval,
		readFn:   ReadFresh,
	}
}

// Current devolve o último estado observado (ou lê sob demanda se ainda não iniciou).
func (w *Watcher) Current() Status {
	if w == nil {
		st, _ := Read()
		return st
	}
	w.mu.RLock()
	hasInit := w.hasInit
	cur := w.current
	w.mu.RUnlock()
	if hasInit {
		return cur
	}
	st, _ := Read()
	return st
}

// Run executa o loop de monitoramento até ctx ser cancelado.
// Só invoca onChange quando há mudança de Metered, Severity, CostType ou Known.
func (w *Watcher) Run(ctx context.Context, onChange func(prev, curr Status)) {
	if w == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	readFn := w.readFn
	if readFn == nil {
		readFn = ReadFresh
	}

	// Leitura inicial (não dispara onChange, apenas estabelece baseline).
	initial, _ := readFn()
	w.mu.Lock()
	w.current = initial
	w.hasInit = true
	w.mu.Unlock()

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			curr, _ := readFn()
			w.mu.Lock()
			prev := w.current
			changed := statusChanged(prev, curr)
			w.current = curr
			w.hasInit = true
			w.mu.Unlock()

			if changed && onChange != nil {
				onChange(prev, curr)
			}
		}
	}
}

func statusChanged(prev, curr Status) bool {
	return prev.Metered != curr.Metered ||
		prev.Severity != curr.Severity ||
		prev.CostType != curr.CostType ||
		prev.Known != curr.Known
}
