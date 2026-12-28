//go:build linux

package terminal

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Shell representa uma sessão PTY real em Linux (/dev/ptmx + TIOCSWINSZ).
// Implementação em Go puro (CGO_ENABLED=0, sem dependências externas).
type Shell struct {
	cmd       *exec.Cmd
	ptmx      *os.File
	shell     string
	shellPath string
	mu        sync.Mutex
	closed    bool
	onOutput  func(string)

	done    chan struct{}
	waitErr error
}

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

// AvailableShellKinds detecta os shells interativos disponíveis no host Linux.
func AvailableShellKinds() []ShellKind {
	candidates := []struct {
		kind ShellKind
		path string
		bin  string
	}{
		{ShellBash, "/bin/bash", "bash"},
		{ShellZsh, "/bin/zsh", "zsh"},
		{ShellKind("sh"), "/bin/sh", "sh"},
	}
	out := make([]ShellKind, 0, len(candidates))
	for _, c := range candidates {
		if _, err := os.Stat(c.path); err == nil {
			out = append(out, c.kind)
			continue
		}
		if _, err := exec.LookPath(c.bin); err == nil {
			out = append(out, c.kind)
		}
	}
	if len(out) == 0 {
		out = append(out, ShellKind("sh"))
	}
	return out
}

func resolveLinuxShellPath(kind string) (ShellKind, string) {
	switch kind {
	case "bash", "":
		if p, err := exec.LookPath("bash"); err == nil {
			return ShellBash, p
		}
	case "zsh":
		if p, err := exec.LookPath("zsh"); err == nil {
			return ShellZsh, p
		}
	case "sh":
		return ShellKind("sh"), "/bin/sh"
	}
	if p, err := exec.LookPath("bash"); err == nil {
		return ShellBash, p
	}
	return ShellKind("sh"), "/bin/sh"
}

func openPTY() (ptmx *os.File, pts *os.File, err error) {
	ptmx, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	// unlockpt
	var u int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&u))); errno != 0 {
		_ = ptmx.Close()
		return nil, nil, errno
	}
	// ptsname
	var n uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&n))); errno != 0 {
		_ = ptmx.Close()
		return nil, nil, errno
	}
	ptsPath := "/dev/pts/" + strconv.Itoa(int(n))
	pts, err = os.OpenFile(ptsPath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = ptmx.Close()
		return nil, nil, err
	}
	return ptmx, pts, nil
}

// NewShell abre uma sessão PTY interativa Linux.
func NewShell(shell string, onOutput func(string)) (*Shell, error) {
	kind, path := resolveLinuxShellPath(shell)
	ptmx, pts, err := openPTY()
	if err != nil {
		return nil, fmt.Errorf("open PTY: %w", err)
	}

	cmd := exec.Command(path)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	cmd.Stdin = pts
	cmd.Stdout = pts
	cmd.Stderr = pts
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = pts.Close()
		_ = ptmx.Close()
		return nil, err
	}
	_ = pts.Close()

	s := &Shell{
		cmd:       cmd,
		ptmx:      ptmx,
		shell:     string(kind),
		shellPath: path,
		onOutput:  onOutput,
		done:      make(chan struct{}),
	}
	_ = s.Resize(120, 32)

	// Única goroutine responsável por chamar cmd.Wait(): elimina a race de
	// duplo Wait entre Close() e Wait().
	go func() {
		s.waitErr = cmd.Wait()
		close(s.done)
	}()

	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 && s.onOutput != nil {
				s.onOutput(string(buf[:n]))
			}
			if err != nil {
				return
			}
		}
	}()

	return s, nil
}

func (s *Shell) WriteStdin(data string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ptmx == nil {
		return fmt.Errorf("terminal fechado")
	}
	_, err := s.ptmx.WriteString(data)
	return err
}

func (s *Shell) Resize(cols, rows int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ptmx == nil || cols <= 0 || rows <= 0 {
		return nil
	}
	if cols > 65535 {
		cols = 65535
	}
	if rows > 65535 {
		rows = 65535
	}
	ws := winsize{Row: uint16(rows), Col: uint16(cols)}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, s.ptmx.Fd(), syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&ws)))
	if errno != 0 {
		return errno
	}
	return nil
}

func (s *Shell) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	ptmx := s.ptmx
	cmd := s.cmd
	done := s.done
	s.mu.Unlock()

	// Encerra todo o grupo de processos da sessão PTY (Setsid=true torna o PID
	// do shell o líder de grupo/sessão), evitando processos filhos órfãos.
	if cmd != nil && cmd.Process != nil && cmd.Process.Pid > 0 {
		pid := cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = cmd.Process.Kill()
	}
	if ptmx != nil {
		_ = ptmx.Close()
	}
	// Aguarda a goroutine única de cmd.Wait() colher o processo sem chamar
	// cmd.Process.Wait() concorrentemente.
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
	return nil
}

func (s *Shell) ShellKind() ShellKind {
	return ShellKind(s.shell)
}

func (s *Shell) ShellPath() string {
	return s.shellPath
}

func (s *Shell) Alive() bool {
	if s.done != nil {
		select {
		case <-s.done:
			return false
		default:
		}
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed || s.cmd == nil || s.cmd.Process == nil {
		return false
	}
	return s.cmd.Process.Signal(syscall.Signal(0)) == nil
}

func (s *Shell) Wait() error {
	if s.done == nil {
		return nil
	}
	<-s.done
	return s.waitErr
}
