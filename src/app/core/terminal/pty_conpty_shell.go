//go:build windows

package terminal

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// conptyCloseWaitTimeout limita a espera pelo reap do processo em Close
// (goroutine+timer: o Close nunca bloqueia indefinidamente no Process.Wait).
const conptyCloseWaitTimeout = 5 * time.Second

// ConPTYShell representa um terminal interativo usando a API ConPTY do Windows.
// Usa CreatePseudoConsole para fornecer um PTY real, suportando aplicativos TUI
// (nano, vim, htop), cores ANSI/sequencias VT e redimensionamento dinamico.
type ConPTYShell struct {
	hpc HPCON
	cmd *exec.Cmd

	// Run-as: token primário do usuário (0 = identidade herdada) e o Job
	// Object com KILL_ON_JOB_CLOSE que garante a limpeza dos filhos do shell.
	// tok é propriedade do CACHE de tokens (ver runas_windows.go) — o shell
	// NÃO o fecha; o job é fechado em Close().
	tok       windows.Token
	job       *jobObject
	runAs     RunAs
	runAsInfo RunAsEffectiveInfo

	stdinPipe  *os.File // escrita: dados enviados ao processo filho
	stdoutPipe *os.File // leitura: saida do processo filho

	// Fila de input drenada por goroutine dedicada: a escrita no pipe do
	// ConPTY pode BLOQUEAR quando o buffer de input do ConPTY enche (filho
	// travado/não lendo). Escrever direto em WriteStdin (sob s.mu) travava
	// Resize/Dimensions/Close da sessão inteira até o pipe destravar.
	stdinQueue chan string

	shell ShellKind
	cols  int
	rows  int

	mu       sync.Mutex
	closed   bool
	onOutput func(string)
	waitOnce sync.Once
}

// NewConPTYShell cria um novo shell interativo usando ConPTY, herdando a
// identidade do processo do agente (comportamento original).
func NewConPTYShell(shell ShellKind, cols, rows int, onOutput func(string)) (*ConPTYShell, error) {
	return NewConPTYShellRunAs(shell, cols, rows, onOutput, RunAsInherit)
}

// NewConPTYShellRunAs cria um shell ConPTY usando o modo RunAs informado.
func NewConPTYShellRunAs(shell ShellKind, cols, rows int, onOutput func(string), runAs RunAs) (*ConPTYShell, error) {
	return NewConPTYShellRunAsOpts(shell, cols, rows, onOutput, runAs, nil)
}

// NewConPTYShellRunAsOpts cria um shell ConPTY com identidade RunAs e credenciais
// opcionais (quando runAs == RunAsCustom).
func NewConPTYShellRunAsOpts(shell ShellKind, cols, rows int, onOutput func(string), runAs RunAs, creds *RunAsCredentials) (*ConPTYShell, error) {
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 40
	}

	exePath, exeArgs := resolveShellCommand(shell)
	fullPath, err := exec.LookPath(exePath)
	if err != nil {
		// Shell inexistente (ex.: PowerShell ausente) — tenta o shell
		// alternativo (cmd) antes de falhar.
		resolvedKind, resolvedPath := ResolveShell(shell)
		if resolvedKind == shell || resolvedPath == "" {
			return nil, fmt.Errorf("shell %q nao encontrado: %w", exePath, err)
		}
		exePath, exeArgs = resolveShellCommand(resolvedKind)
		fullPath = resolvedPath
	}

	// Run-as (F13, fail-closed): resolve a identidade ANTES de abrir
	// pipes/pseudoconsole. runAs=user sem usuário logado (console/RDP) FALHA
	// a criação — nunca nasce como SYSTEM para "não falhar".
	ra, raerr := resolveRunAsWithCreds(runAs, creds)
	if raerr != nil {
		return nil, raerr
	}
	if ra.closeTok != nil {
		defer ra.closeTok()
	}

	stdinRead, stdinWrite, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("criar pipe stdin: %w", err)
	}

	stdoutRead, stdoutWrite, err := os.Pipe()
	if err != nil {
		stdinRead.Close()
		stdinWrite.Close()
		return nil, fmt.Errorf("criar pipe stdout: %w", err)
	}

	size := COORD{X: int16(cols), Y: int16(rows)}
	hpc, err := CreatePseudoConsole(
		size,
		syscall.Handle(stdinRead.Fd()),
		syscall.Handle(stdoutWrite.Fd()),
	)
	if err != nil {
		stdinRead.Close()
		stdinWrite.Close()
		stdoutRead.Close()
		stdoutWrite.Close()
		return nil, fmt.Errorf("CreatePseudoConsole: %w", err)
	}

	cmdLine := buildCommandLine(fullPath, exeArgs)

	var envBlock unsafe.Pointer
	if ra.tok != 0 {
		if b, eerr := userEnvironmentBlock(ra.tok); eerr == nil {
			envBlock = b
		} else {
			// Sem ambiente do usuário, o shell herdaria %USERPROFILE% do
			// serviço — herdamos o env do serviço em vez de falhar, mas o
			// aviso registra o sintoma (cd ~ vai para systemprofile).
			stdLog("[terminal] CreateEnvironmentBlock falhou (env do usuário indisponível): %v", eerr)
		}
	}

	// Job Object: filhos do shell morrem junto com o Close (KILL_ON_JOB_CLOSE).
	job := newKillOnCloseJob()

	// Diretório inicial (pedido 2026-10-27): runAs=user → perfil do usuário;
	// SYSTEM → mantém system32. Falha do perfil mantém o cwd herdado.
	var startDirPtr *uint16
	if dir := resolveShellStartDir(ra.tok); dir != "" {
		startDirPtr = windows.StringToUTF16Ptr(dir)
		stdLog("[terminal] shell inicia em %s (requested=%s)", dir, string(runAs))
	}

	var pi procInfo
	err = createProcessConPTY(cmdLine, hpc, &pi, ra.tok, envBlock, startDirPtr)
	if envBlock != nil {
		// O bloco não é mais necessário após a chamada.
		destroyEnvironmentBlock(envBlock)
	}
	if err != nil {
		job.close()
		ClosePseudoConsole(hpc)
		stdinRead.Close()
		stdinWrite.Close()
		stdoutRead.Close()
		stdoutWrite.Close()
		return nil, fmt.Errorf("CreateProcess: %w", err)
	}

	stdinRead.Close()
	stdoutWrite.Close()

	// Associa o shell ao job ANTES de fechar o handle original do
	// CreateProcessW (AssignProcessToJobObject precisa de um handle — o
	// FindProcess abaixo reabre por PID e pode falhar por acesso).
	job.assign(syscall.Handle(pi.Process))

	syscall.CloseHandle(syscall.Handle(pi.Thread))

	// os.FindProcess espera um PID, nao um HANDLE. pi.Process guarda o HANDLE
	// retornado pelo CreateProcessW; o PID correto esta em pi.ProcessId.
	process, err := os.FindProcess(int(pi.ProcessId))
	if err != nil {
		// NÃO deixar o shell órfão: o CreateProcessW já criou o processo, então
		// matamos pelo handle ORIGINAL antes de fechá-lo (o FindProcess pode
		// falhar por acesso, mas o processo está vivo e sem dono).
		_ = syscall.TerminateProcess(syscall.Handle(pi.Process), 1)
		syscall.CloseHandle(syscall.Handle(pi.Process))
		job.close()
		ClosePseudoConsole(hpc)
		stdinWrite.Close()
		stdoutRead.Close()
		return nil, fmt.Errorf("FindProcess: %w", err)
	}
	// O os.FindProcess abre um handle proprio (OpenProcess) a partir do PID,
	// portanto o handle original do CreateProcessW pode (e deve) ser fechado
	// aqui para evitar vazamento.
	syscall.CloseHandle(syscall.Handle(pi.Process))

	s := &ConPTYShell{
		hpc:        hpc,
		cmd:        &exec.Cmd{Process: process},
		stdinPipe:  stdinWrite,
		stdoutPipe: stdoutRead,
		stdinQueue: make(chan string, 256),
		shell:      shell,
		cols:       cols,
		rows:       rows,
		onOutput:   onOutput,
		tok:        ra.tok,
		job:        job,
		runAs:      runAs,
		runAsInfo:  ra.info(),
	}
	if ra.closeTok != nil {
		// Token de sessão custom não pertence ao cache e foi fechado no defer;
		// zera o campo para não manter referência a handle fechado.
		s.tok = 0
	}
	if ra.effectiveRunAs != "" {
		s.runAs = RunAs(ra.effectiveRunAs)
	}
	stdLog("[terminal] ConPTY shell spawnado como %s (requested=%s effective=%s elevated=%t)", ra.identity, string(runAs), ra.effectiveRunAs, ra.elevated)

	go s.readLoop(stdoutRead)
	go s.stdinWriterLoop()

	return s, nil
}

// EffectiveRunAsInfo retorna a identidade e elevação efetivas deste shell.
func (s *ConPTYShell) EffectiveRunAsInfo() RunAsEffectiveInfo {
	return s.runAsInfo
}

// stdinWriterLoop drena a fila de input para o pipe do ConPTY em goroutine
// dedicada (WriteStdin apenas enfileira — nunca bloqueia o chamador).
func (s *ConPTYShell) stdinWriterLoop() {
	for data := range s.stdinQueue {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			continue // shell fechado — descarta o restante da fila
		}
		s.mu.Unlock()
		if _, err := s.stdinPipe.Write([]byte(data)); err != nil {
			log.Printf("[terminal] stdin write falhou (shell=%s): %v", s.shell, err)
		}
	}
}

func resolveShellCommand(shell ShellKind) (exe string, args []string) {
	if IsWSL(shell) {
		distro := strings.TrimSpace(ShellKindToWSLDistro(shell))
		if distro == "" {
			return "wsl.exe", nil
		}
		// A14: distro vem do servidor (campo shell da sessão) sem validação
		// e antes era concatenada na command line ("wsl:Ubuntu --exec cmd
		// /c whoami" → RCE). Camadas de defesa:
		//   1) charset restrito (IsValidWSLDistro) — rejeita flags/metas;
		//   2) quando a lista de distros instaladas está disponível, aceita
		//      apenas distros existentes na máquina;
		//   3) quoting do argumento em buildCommandLine (espaços legítimos).
		if !IsValidWSLDistro(distro) {
			return "wsl.exe", nil // fallback seguro: distribuição default
		}
		if _, installed := IsWSLAvailable(); len(installed) > 0 && !containsFold(installed, distro) {
			return "wsl.exe", nil // distro não instalada → default
		}
		return "wsl.exe", []string{"-d", distro}
	}

	switch shell {
	case ShellPowerShell:
		// PowerShell 7+ quando presente (mesma política do ResolveShell). O
		// init da integração OSC 633 vai EMBUTIDO no command line
		// (-EncodedCommand): nunca é digitado no ConPTY, logo nunca aparece
		// no viewer — o método antigo (digitar o script + Clear-Host) ficava
		// visível quando o operador cancelava a linha com Ctrl+C.
		if p, err := exec.LookPath("pwsh.exe"); err == nil {
			return p, powerShellStartupArgs()
		}
		return "powershell.exe", powerShellStartupArgs()
	case ShellZsh:
		// zsh do PATH ou de Git/MSYS2/Cygwin; sem executável o startup falha
		// com erro claro (o shell não é oferecido sem zsh instalado).
		if p, ok := ZshExecutable(); ok {
			return p, nil
		}
		return "zsh.exe", nil
	case ShellCmd:
		return "cmd.exe", nil
	case ShellWSL:
		return "wsl.exe", nil
	default:
		return "powershell.exe", powerShellStartupArgs()
	}
}

// containsFold compara ignorando case (helper local para a allowlist WSL).
func containsFold(list []string, want string) bool {
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), strings.TrimSpace(want)) {
			return true
		}
	}
	return false
}

// buildCommandLine monta a command line para CreateProcessW. Argumentos que
// contêm espaço, tab ou aspas são entre aspas (A14: a distro WSL pode ter
// espaço legítimo, ex.: "Ubuntu 22.04 LTS", e não pode virar dois argumentos).
// Aspas EMBUTIDAS são dobradas conforme a regra do CommandLineToArgvW:
// dentro de um argumento entre aspas, "" vira uma aspa literal — uma aspa
// solta encerraria o argumento antes da hora (injeção de argumento no shell
// spawnado pelo ConPTY).
func buildCommandLine(exePath string, args []string) *uint16 {
	var b strings.Builder
	fmt.Fprintf(&b, `%s`, "\""+exePath+"\"")
	for _, a := range args {
		b.WriteString(" ")
		if strings.ContainsAny(a, " \t\"") {
			b.WriteString("\"")
			b.WriteString(strings.ReplaceAll(a, "\"", "\"\""))
			b.WriteString("\"")
		} else {
			b.WriteString(a)
		}
	}
	return syscall.StringToUTF16Ptr(b.String())
}

// ── CreateProcess via CreateProcessW ──

type procInfo struct {
	Process   uintptr
	Thread    uintptr
	ProcessId uint32
}

func createProcessConPTY(cmdLine *uint16, hpc HPCON, pi *procInfo, tok windows.Token, env unsafe.Pointer, currentDir *uint16) error {
	si := &startupInfoEx{}

	// cb deve ser o tamanho de STARTUPINFOEXW (STARTUPINFOW + lpAttributeList),
	// ou seja 112 bytes em 64-bit. Usar 104 (só STARTUPINFOW) faz o
	// CreateProcessW falhar com ERROR_INVALID_PARAMETER.
	si.cb = startupInfoExSize
	// SEM ISTO O CONPTY NÃO FUNCIONA: o pseudoconsole só é aplicado ao filho
	// quando lpStartupInfo pede os std handles (ver startupInfoFlagUseStdHandles).
	si.dwFlags = startupInfoFlagUseStdHandles
	si.lpAttributeList = nil

	// Monta a PROC_THREAD_ATTRIBUTE_LIST via API oficial. A estrutura possui um
	// cabeçalho interno (Flags/Size/Count/Reserved) que o CreateProcessW valida;
	// montá-la manualmente (como na implementação anterior) produz
	// ERROR_INVALID_PARAMETER mesmo com cb correto.
	var attrSize uintptr
	// 1) Descobre o tamanho necessário (espera-se retorno false com *size preenchido).
	_ = initializeProcThreadAttributeList(nil, 1, 0, &attrSize)
	if attrSize == 0 {
		return fmt.Errorf("InitializeProcThreadAttributeList (tamanho) retornou 0")
	}

	attrBuf := make([]byte, attrSize)
	// 2) Inicializa a lista no buffer.
	if err := initializeProcThreadAttributeList(unsafe.Pointer(&attrBuf[0]), 1, 0, &attrSize); err != nil {
		return fmt.Errorf("InitializeProcThreadAttributeList: %v", err)
	}
	defer deleteProcThreadAttributeList(unsafe.Pointer(&attrBuf[0]))

	// 3) Adiciona o atributo PSEUDOCONSOLE (lpValue = HPCON, cbSize = sizeof(HPCON)).
	if err := updateProcThreadAttribute(
		unsafe.Pointer(&attrBuf[0]),
		0,
		PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		uintptr(hpc),
		unsafe.Sizeof(hpc),
		nil,
		nil,
	); err != nil {
		return fmt.Errorf("UpdateProcThreadAttribute: %v", err)
	}

	si.lpAttributeList = unsafe.Pointer(&attrBuf[0])

	var piNative procInfoNative
	// hToken != 0 → CreateProcessAsUserW (o shell roda como o usuário). Com
	// token, lpEnvironment é o bloco do usuário (CreateEnvironmentBlock) — sem
	// ele o filho herdaria o ambiente do serviço. env nil → herda o atual.
	var hToken uintptr
	if tok != 0 {
		hToken = uintptr(tok)
	}
	var envPtr *uint16
	if env != nil {
		envPtr = (*uint16)(env)
	}
	err := createProcessW(
		hToken, nil, cmdLine,
		nil, nil,
		false,
		extendedStartupinfoPresent|syscall.CREATE_UNICODE_ENVIRONMENT,
		envPtr, currentDir,
		si,
		&piNative,
	)
	if err != nil {
		return err
	}

	pi.Process = uintptr(piNative.Process)
	pi.Thread = uintptr(piNative.Thread)
	pi.ProcessId = piNative.ProcessId
	return nil
}

const (
	// STARTUPINFOW tem 104 bytes (64-bit); STARTUPINFOEXW adiciona o campo
	// lpAttributeList (8 bytes), totalizando 112 — ver startupInfoEx abaixo.

	// EXTENDED_STARTUPINFO_PRESENT not in Go's syscall package
	extendedStartupinfoPresent = 0x00080000

	// STARTF_USESTDHANDLES (wingdi.h) = 0x00000100. É OBRIGATÓRIO com
	// pseudoconsole: sem este flag o Windows NÃO aplica os handles do ConPTY ao
	// processo filho. O filho passa a rodar no console do PAI (a saída vaza
	// para o stdout do agente), morre no boot com STATUS_DLL_INIT_FAILED
	// (0xC0000142) e o pseudoconsole nunca recebe um byte — era exatamente isso
	// que fazia o ConPTY "sempre falhar" e o terminal cair para o modo
	// compatibilidade. Confirmado por bisseção: sem o flag, 0 bytes e processo
	// morto; com o flag, a saída volta pelo pseudoconsole e o shell permanece
	// vivo.
	// CUIDADO: não confundir com STARTF_USESHOWWINDOW (0x1), que é o valor
	// errado mais fácil de escrever aqui.
	startupInfoFlagUseStdHandles = 0x00000100
)

// startupInfoEx espelha STARTUPINFOEXW (x64) campo a campo — ordem e tamanho
// importam para o CreateProcessW. STARTUPINFOW = 104 bytes + lpAttributeList.
// O layout é validado por test (startup_info_layout_windows_test.go).
type startupInfoEx struct {
	cb              uint32
	lpReserved      uintptr
	lpDesktop       uintptr
	lpTitle         uintptr
	dwX             uint32
	dwY             uint32
	dwXSize         uint32
	dwYSize         uint32
	dwXCountChars   uint32
	dwYCountChars   uint32
	dwFillAttribute uint32
	dwFlags         uint32
	wShowWindow     uint16
	cbReserved2     uint16
	lpReserved2     uintptr
	hStdInput       uintptr
	hStdOutput      uintptr
	hStdError       uintptr
	lpAttributeList unsafe.Pointer
}

// startupInfoExSize é o cb do STARTUPINFOEXW (112 em x64).
var startupInfoExSize = uint32(unsafe.Sizeof(startupInfoEx{}))

type procInfoNative struct {
	Process   syscall.Handle
	Thread    syscall.Handle
	ProcessId uint32
	ThreadId  uint32
}

func createProcessW(
	hToken uintptr,
	appName, cmdLine *uint16,
	procAttr, threadAttr *syscall.SecurityAttributes,
	inheritHandles bool,
	creationFlags uint32,
	env, currentDir *uint16,
	startupInfo *startupInfoEx,
	procInfo *procInfoNative,
) error {
	var inherit uint32
	if inheritHandles {
		inherit = 1
	}
	// Com token: CreateProcessAsUserW (advapi32) — assinatura idêntica ao
	// CreateProcessW com hToken no 1º parâmetro. Sem token: CreateProcessW
	// (comportamento original, herda o processo atual).
	if hToken != 0 {
		r1, _, e1 := procCreateProcessAsUserW.Call(
			hToken,
			uintptr(unsafe.Pointer(appName)),
			uintptr(unsafe.Pointer(cmdLine)),
			uintptr(unsafe.Pointer(procAttr)),
			uintptr(unsafe.Pointer(threadAttr)),
			uintptr(inherit),
			uintptr(creationFlags),
			uintptr(unsafe.Pointer(env)),
			uintptr(unsafe.Pointer(currentDir)),
			uintptr(unsafe.Pointer(startupInfo)),
			uintptr(unsafe.Pointer(procInfo)),
		)
		if r1 == 0 {
			return fmt.Errorf("CreateProcessAsUserW: %w", e1)
		}
		return nil
	}
	r1, _, e1 := procCreateProcessW.Call(
		uintptr(unsafe.Pointer(appName)),
		uintptr(unsafe.Pointer(cmdLine)),
		uintptr(unsafe.Pointer(procAttr)),
		uintptr(unsafe.Pointer(threadAttr)),
		uintptr(inherit),
		uintptr(creationFlags),
		uintptr(unsafe.Pointer(env)),
		uintptr(unsafe.Pointer(currentDir)),
		uintptr(unsafe.Pointer(startupInfo)),
		uintptr(unsafe.Pointer(procInfo)),
	)
	if r1 == 0 {
		return fmt.Errorf("CreateProcessW: %w", e1)
	}
	return nil
}

var procCreateProcessW = kernel32.NewProc("CreateProcessW")

// procCreateProcessAsUserW (advapi32): CreateProcessW com token — usado pelo
// run-as=user do terminal. Também aceita STARTUPINFOEX com o atributo
// PSEUDOCONSOLE (o atributo é aplicado ao novo processo pelo kernel).
var procCreateProcessAsUserW = advapi32.NewProc("CreateProcessAsUserW")

// ── Metodos publicos ──

// WriteStdin enfileira o input (não-bloqueante). A escrita real acontece na
// goroutine stdinWriterLoop — ver comentário no campo stdinQueue.
func (s *ConPTYShell) WriteStdin(data string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("shell fechado")
	}
	select {
	case s.stdinQueue <- data:
		return nil
	default:
		return fmt.Errorf("fila de input cheia (%d/%d)", len(s.stdinQueue), cap(s.stdinQueue))
	}
}

func (s *ConPTYShell) Resize(cols, rows int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("shell fechado")
	}
	if cols <= 0 || rows <= 0 {
		return fmt.Errorf("dimensoes invalidas: %dx%d", cols, rows)
	}
	if err := ResizePseudoConsole(s.hpc, COORD{X: int16(cols), Y: int16(rows)}); err != nil {
		return err
	}
	s.cols = cols
	s.rows = rows
	return nil
}

func (s *ConPTYShell) Dimensions() (cols, rows int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cols, s.rows
}

func (s *ConPTYShell) ShellKind() ShellKind {
	return s.shell
}

// Alive reporta se o processo shell ainda está em execução, sem consumir o
// Wait() (que é guardado por sync.Once e reservado ao monitor de exit da
// sessão). Usado para detecção de morte prematura no startup.
func (s *ConPTYShell) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.cmd == nil || s.cmd.Process == nil {
		return false
	}
	return processAlive(s.cmd.Process.Pid)
}

func (s *ConPTYShell) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true

	// Fecha a fila primeiro: a goroutine stdinWriterLoop descarta o restante
	// (checa s.closed) e sai. Escritas em andamento/pós-close no pipe falham
	// graciosamente (os.File.Write em handle fechado retorna erro, sem panic).
	close(s.stdinQueue)
	s.stdinPipe.Close()
	ClosePseudoConsole(s.hpc)
	// Fecha o Job Object (KILL_ON_JOB_CLOSE): TERMINA os filhos do shell que
	// sobreviveram ao Kill do processo direto.
	s.job.close()
	cmd := s.cmd
	s.mu.Unlock()

	// Kill/Wait FORA do mutex: se o Kill não matar o processo (raro, mas
	// possível com handle/injetor), Wait bloqueia indefinidamente — e com o
	// mutex travado Resize/Dimensions/Alive/Close ficariam presos, travando o
	// encerramento da sessão inteira.
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		// Reaproveita o mesmo sync.Once do Wait() para não chamar
		// Process.Wait() duas vezes (a goroutine de exit já pode tê-lo feito).
		// Teto de espera (5s): se o Kill não matar o processo (handle/injetor),
		// Wait bloqueava INDEFINIDAMENTE e o encerramento da sessão inteira
		// travava (inclusive closeTerminalLocked com st.mu preso). O reap
		// continua em background; quem desistir do Close segue adiante.
		reaped := make(chan struct{})
		go func() {
			s.waitOnce.Do(func() {
				_, _ = cmd.Process.Wait()
			})
			close(reaped)
		}()
		select {
		case <-reaped:
		case <-time.After(conptyCloseWaitTimeout):
			log.Printf("[conpty] timeout (%v) aguardando o processo shell encerrar após close", conptyCloseWaitTimeout)
		}
	}

	s.stdoutPipe.Close()
	return nil
}

func (s *ConPTYShell) readLoop(r io.Reader) {
	buf := make([]byte, 32*1024) // 32KB — menos syscalls e menos mensagens NATS
	for {
		n, err := r.Read(buf)
		if n > 0 {
			output := string(buf[:n])
			// Captura o callback sob o mutex e o INVOCA fora dele: onOutput
			// encadeia até um publish NATS (que pode bloquear). Chamá-lo com
			// s.mu travado prendia Resize/Dimensions/Close/Alive — inclusive a
			// sonda de morte prematura do startup.
			s.mu.Lock()
			cb := s.onOutput
			closed := s.closed
			s.mu.Unlock()
			if cb != nil && !closed {
				cb(output)
			}
		}
		if err != nil {
			return
		}
	}
}

// ExitCodeNow devolve o exit code corrente do processo do shell (sem consumir
// o Wait()) — diagnóstico de morte prematura no startup (0xC0000142 etc).
func (s *ConPTYShell) ExitCodeNow() (int, bool) {
	s.mu.Lock()
	pid := 0
	if s.cmd != nil && s.cmd.Process != nil {
		pid = s.cmd.Process.Pid
	}
	s.mu.Unlock()
	if pid <= 0 {
		return 0, false
	}
	return processExitCodeNow(pid)
}

// Wait aguarda o processo shell terminar e retorna o erro de saida.
// Retorna nil se o shell saiu normalmente (exit code 0).
// Thread-safe e seguro para chamadas multiplas (sync.Once).
func (s *ConPTYShell) Wait() error {
	var waitErr error
	s.waitOnce.Do(func() {
		if s.cmd == nil || s.cmd.Process == nil {
			waitErr = fmt.Errorf("processo nao inicializado")
			return
		}
		state, err := s.cmd.Process.Wait()
		if err != nil {
			waitErr = fmt.Errorf("shell exit error: %w", err)
			return
		}
		if code := state.ExitCode(); code != 0 {
			waitErr = fmt.Errorf("shell exit code: %d", code)
		}
	})
	return waitErr
}
