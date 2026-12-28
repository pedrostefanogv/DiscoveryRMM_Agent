//go:build linux

package remotesession

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"

	"discovery/app/core/terminal"
)

const (
	linuxTermProtocolVersion = 1
	linuxTermMaxInputSize    = 32 * 1024
	linuxTermReplayMaxBytes  = 512 * 1024
	linuxTermMinCols         = 20
	linuxTermMaxCols         = 500
	linuxTermMinRows         = 5
	linuxTermMaxRows         = 200
)

func clampLinuxTermDims(cols, rows int) (int, int) {
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 40
	}
	if cols < linuxTermMinCols {
		cols = linuxTermMinCols
	}
	if cols > linuxTermMaxCols {
		cols = linuxTermMaxCols
	}
	if rows < linuxTermMinRows {
		rows = linuxTermMinRows
	}
	if rows > linuxTermMaxRows {
		rows = linuxTermMaxRows
	}
	return cols, rows
}

type linuxTermFrame struct {
	seq     int64
	payload []byte
}

type linuxTermReplayRing struct {
	mu     sync.Mutex
	frames []linuxTermFrame
	bytes  int
	max    int
}

func newLinuxTermReplayRing(maxBytes int) *linuxTermReplayRing {
	return &linuxTermReplayRing{max: maxBytes}
}

func (r *linuxTermReplayRing) add(seq int64, payload []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := make([]byte, len(payload))
	copy(cp, payload)
	r.frames = append(r.frames, linuxTermFrame{seq: seq, payload: cp})
	r.bytes += len(cp)
	for r.bytes > r.max && len(r.frames) > 1 {
		r.bytes -= len(r.frames[0].payload)
		r.frames = r.frames[1:]
	}
}

func (r *linuxTermReplayRing) since(fromSeq int64) ([]linuxTermFrame, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.frames) == 0 {
		return nil, true
	}
	// Viewer inicia com lastSeq=-1 (nunca viu nada); nossos seqs começam em 1.
	effectiveFrom := fromSeq
	if effectiveFrom < 0 {
		effectiveFrom = 0
	}
	if effectiveFrom < r.frames[0].seq-1 {
		return nil, false
	}
	var out []linuxTermFrame
	for _, f := range r.frames {
		if f.seq > effectiveFrom {
			out = append(out, f)
		}
	}
	return out, true
}

// SessionTerminalLinux gerencia uma sessão de terminal PTY real no Linux via NATS,
// seguindo o mesmo protocolo JSON/base64 do console Windows (session_terminal.go / useTerminalStream.ts).
type SessionTerminalLinux struct {
	sessionID  string
	shellKind  string
	natsStream *NatsStreamHandler

	mu       sync.Mutex
	shell    *terminal.Shell
	cols     int
	rows     int
	avail    []string
	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}

	outMu      sync.Mutex
	seq        atomic.Int64
	replay     *linuxTermReplayRing
	webrtcSend func([]byte) bool
}

// SetWebRtcSend registra o callback de envio pelo DataChannel WebRTC ("terminal").
// Quando retorna false (canal fechado ou congestionado), cai automaticamente para NATS.
func (st *SessionTerminalLinux) SetWebRtcSend(fn func([]byte) bool) {
	if st == nil {
		return
	}
	st.outMu.Lock()
	st.webrtcSend = fn
	st.outMu.Unlock()
}

// HandleWebRtcInput processa uma mensagem recebida pelo DataChannel WebRTC ("terminal").
func (st *SessionTerminalLinux) HandleWebRtcInput(raw []byte) {
	if st == nil || len(raw) == 0 {
		return
	}
	st.handleInput(raw)
}

func NewSessionTerminalLinux(sessionID string, natsStream *NatsStreamHandler, shellKind string) *SessionTerminalLinux {
	sk := strings.ToLower(strings.TrimSpace(shellKind))
	if sk == "" || sk == "powershell" || sk == "pwsh" || sk == "cmd" {
		sk = "bash"
	}
	return &SessionTerminalLinux{
		sessionID:  sessionID,
		shellKind:  sk,
		natsStream: natsStream,
		cols:       120,
		rows:       40,
		stopCh:     make(chan struct{}),
		doneCh:     make(chan struct{}),
		replay:     newLinuxTermReplayRing(linuxTermReplayMaxBytes),
	}
}

// SetInitialSize configura as dimensões iniciais do PTY antes de Start().
func (st *SessionTerminalLinux) SetInitialSize(cols, rows int) {
	c, r := clampLinuxTermDims(cols, rows)
	st.mu.Lock()
	st.cols = c
	st.rows = r
	st.mu.Unlock()
}

func (st *SessionTerminalLinux) nextSeq() int64 {
	return st.seq.Add(1)
}

func (st *SessionTerminalLinux) publishTermFrame(seq int64, payload []byte, recordInReplay bool) {
	st.outMu.Lock()
	if recordInReplay && st.replay != nil {
		st.replay.add(seq, payload)
	}
	sentWebRtc := st.webrtcSend != nil && st.webrtcSend(payload)
	if !sentWebRtc && st.natsStream != nil {
		if err := st.natsStream.PublishTermOutput(st.sessionID, payload); err != nil {
			log.Printf("[session-term-linux] erro ao publicar term.out: %v", err)
		}
	}
	st.outMu.Unlock()
}

func (st *SessionTerminalLinux) publishError(code, reason string, seq int64) {
	payload, err := json.Marshal(map[string]any{
		"error":  true,
		"code":   code,
		"reason": reason,
		"seq":    seq,
	})
	if err != nil {
		return
	}
	st.publishTermFrame(seq, payload, seq > 0)
}

func (st *SessionTerminalLinux) publishReady(sh *terminal.Shell) {
	if st.natsStream == nil || sh == nil {
		return
	}
	st.mu.Lock()
	cols, rows := st.cols, st.rows
	avail := make([]string, len(st.avail))
	copy(avail, st.avail)
	st.mu.Unlock()

	_ = st.natsStream.PublishTermReady(st.sessionID, map[string]any{
		"status":                  "ready",
		"consoleId":               "main",
		"shells":                  avail,
		"shell":                   string(sh.ShellKind()),
		"shellKind":               string(sh.ShellKind()),
		"shellPath":               sh.ShellPath(),
		"backend":                 "pty",
		"capabilitiesVersion":     1,
		"supportsVt":              true,
		"supportsResize":          true,
		"supportsCompletionQuery": false,
		"encoding":                "utf-8",
		"termCols":                cols,
		"termRows":                rows,
		"platform":                "linux",
	})
}

func (st *SessionTerminalLinux) Start(ctx context.Context) error {
	defer close(st.doneCh)

	avail := terminal.AvailableShellKinds()
	availStr := make([]string, 0, len(avail))
	for _, k := range avail {
		availStr = append(availStr, string(k))
	}
	st.mu.Lock()
	st.avail = availStr
	initCols, initRows := clampLinuxTermDims(st.cols, st.rows)
	st.cols, st.rows = initCols, initRows
	st.mu.Unlock()

	sh, err := terminal.NewShell(st.shellKind, func(out string) {
		if len(out) == 0 {
			return
		}
		seq := st.nextSeq()
		payload, merr := json.Marshal(map[string]any{
			"data": base64.StdEncoding.EncodeToString([]byte(out)),
			"seq":  seq,
		})
		if merr != nil {
			return
		}
		st.publishTermFrame(seq, payload, true)
	})
	if err != nil {
		st.publishError("terminal_start_failed", err.Error(), 0)
		return fmt.Errorf("iniciar PTY Linux: %w", err)
	}
	_ = sh.Resize(initCols, initRows)

	st.mu.Lock()
	st.shell = sh
	st.mu.Unlock()
	defer func() {
		_ = sh.Close()
	}()

	sub, err := st.natsStream.SubscribeToTermInput(st.sessionID, func(raw []byte) {
		st.handleInput(raw)
	})
	if err != nil {
		st.publishError("terminal_subscribe_failed", err.Error(), 0)
		return fmt.Errorf("subscribe term.in: %w", err)
	}
	defer sub.Unsubscribe()

	st.publishReady(sh)

	log.Printf("[session-term-linux] sessão PTY iniciada para %s (shell=%s cols=%d rows=%d)",
		st.sessionID, sh.ShellKind(), initCols, initRows)

	exitCh := make(chan error, 1)
	go func() {
		exitCh <- sh.Wait()
	}()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-st.stopCh:
		return nil
	case waitErr := <-exitCh:
		exitMsg := "shell encerrado"
		if waitErr != nil {
			exitMsg = waitErr.Error()
		}
		exitSeq := st.nextSeq()
		if payload, merr := json.Marshal(map[string]any{
			"data":   "",
			"seq":    exitSeq,
			"exit":   true,
			"reason": exitMsg,
		}); merr == nil {
			st.publishTermFrame(exitSeq, payload, false)
		}
		return nil
	}
}

func (st *SessionTerminalLinux) handleInput(raw []byte) {
	st.mu.Lock()
	sh := st.shell
	st.mu.Unlock()
	if sh == nil {
		return
	}

	var req struct {
		Data    string `json:"data"`
		Cols    int    `json:"cols"`
		Rows    int    `json:"rows"`
		Hello   bool   `json:"hello"`
		LastSeq *int64 `json:"lastSeq"`
		Pv      int    `json:"pv"`
		Type    string `json:"type"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		log.Printf("[session-term-linux] term.in JSON inválido (descartado): %v", err)
		return
	}

	if req.Pv > linuxTermProtocolVersion {
		log.Printf("[session-term-linux] versão de protocolo incompatível: viewer pv=%d agente pv=%d (sessão %s)",
			req.Pv, linuxTermProtocolVersion, st.sessionID)
		if payload, err := json.Marshal(map[string]any{
			"error":  true,
			"code":   "protocol_version_mismatch",
			"reason": fmt.Sprintf("viewer protocol v%d is newer than agent v%d; update the agent", req.Pv, linuxTermProtocolVersion),
			"pv":     linuxTermProtocolVersion,
		}); err == nil {
			st.publishTermFrame(0, payload, false)
		}
		return
	}

	if strings.EqualFold(strings.TrimSpace(req.Type), "close") {
		st.Stop()
		return
	}

	isResize := req.Cols > 0 && req.Rows > 0
	isHello := req.Hello || (req.Data == "" && !isResize && req.Type == "")

	if isResize {
		c, r := clampLinuxTermDims(req.Cols, req.Rows)
		if err := sh.Resize(c, r); err != nil {
			log.Printf("[session-term-linux] resize falhou: %v", err)
		} else {
			st.mu.Lock()
			st.cols = c
			st.rows = r
			st.mu.Unlock()
		}
	}

	if isHello {
		st.publishReady(sh)
		if req.LastSeq != nil && st.replay != nil && st.natsStream != nil {
			st.outMu.Lock()
			frames, ok := st.replay.since(*req.LastSeq)
			if ok {
				for _, f := range frames {
					if err := st.natsStream.PublishTermOutput(st.sessionID, f.payload); err != nil {
						log.Printf("[session-term-linux] erro ao reenviar term.out no replay: %v", err)
					}
				}
			} else {
				if resetPayload, merr := json.Marshal(map[string]any{
					"reset":         true,
					"requestedFrom": *req.LastSeq,
				}); merr == nil {
					_ = st.natsStream.PublishTermOutput(st.sessionID, resetPayload)
				}
			}
			st.outMu.Unlock()
		}
	}

	if req.Data == "" {
		return
	}

	decoded, err := base64.StdEncoding.DecodeString(req.Data)
	if err != nil {
		log.Printf("[session-term-linux] term.in base64 inválido (descartado): %v", err)
		return
	}
	if len(decoded) > linuxTermMaxInputSize {
		log.Printf("[session-term-linux] term.in acima do limite: %d bytes (max %d)", len(decoded), linuxTermMaxInputSize)
		st.publishError("input_too_large",
			fmt.Sprintf("entrada de %d bytes excede o limite de %d", len(decoded), linuxTermMaxInputSize),
			st.nextSeq())
		return
	}
	if err := sh.WriteStdin(string(decoded)); err != nil {
		log.Printf("[session-term-linux] WriteStdin falhou: %v", err)
		st.publishError("stdin_rejected", err.Error(), st.nextSeq())
	}
}

func (st *SessionTerminalLinux) Stop() {
	st.stopOnce.Do(func() {
		close(st.stopCh)
	})
}
