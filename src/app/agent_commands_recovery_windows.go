//go:build windows

package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"discovery/app/core/platform"
	"discovery/app/core/selfupdate"
)

// agentServiceName é o nome NT do serviço do núcleo do agente (gravado pelo
// instalador NSIS como LocalSystem, start= auto).
const agentServiceName = "DiscoveryAgent"

// agentServiceRestartScriptName é o nome do script de reinício.
const agentServiceRestartScriptName = "discovery-service-restart.cmd"

// launchAgentServiceRestart reinicia o serviço do agente por um processo
// INDEPENDENTE.
//
// Por que NÃO usar sysctrl.RestartService:
//   - o guard de serviços (core/sysctrl) RECUSA parar "discoveryagent" de
//     propósito — parar o próprio agente interrompe o canal de comando;
//   - mesmo se autorizado, svc.Control(SERVICE_CONTROL_STOP) é SÍNCRONO e
//     executado DENTRO deste processo: o serviço não termina enquanto este
//     handler não retornar, e o resultado do comando nunca sairia no NATS.
//
// A solução espelha o descomissionamento: um .cmd destacado
// (CREATE_BREAKAWAY_FROM_JOB + DETACHED_PROCESS) que sobrevive ao nosso
// encerramento e executa stop -> espera -> start.
//
// O serviço é start= auto, então mesmo que o "sc start" falhe ele volta no
// próximo boot; o start explícito existe para o agente reconectar em
// segundos, não no próximo reinício da máquina.
func launchAgentServiceRestart() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolver o executável do agente: %w", err)
	}
	if strings.TrimSpace(exe) == "" {
		return fmt.Errorf("executável do agente não resolvido")
	}
	dir, err := platform.EnsureTempDir()
	if err != nil {
		return fmt.Errorf("preparar diretório temporário: %w", err)
	}

	scriptPath := filepath.Join(dir, agentServiceRestartScriptName)
	// O script é reescrito a cada chamada: um resíduo de uma versão anterior
	// não pode reintroduzir passos removidos.
	if err := os.WriteFile(scriptPath, []byte(buildAgentServiceRestartScript(exe)), 0o700); err != nil {
		return fmt.Errorf("gravar script de reinício: %w", err)
	}

	// O .cmd é lançado pelo cmd.exe com /c: o processo destacado é o cmd, que
	// executa o script e sai. Sem o /c o cmd ficaria aberto esperando input.
	cmdExe := filepath.Join(system32Dir(), "cmd.exe")
	args := "/c \"" + scriptPath + "\""
	pi, err := selfupdate.LaunchDetachedCreateProcess(cmdExe, args)
	if err != nil {
		return fmt.Errorf("lançar reinício do serviço: %w", err)
	}

	// Handles desnecessários: o processo é independente e continua vivo.
	windows.CloseHandle(pi.Thread)
	windows.CloseHandle(pi.Process)
	return nil
}

// system32Dir resolve %SystemRoot%/System32 para lançar o cmd.exe pelo
// caminho absoluto (o PATH do serviço SYSTEM não é confiável para isto).
func system32Dir() string {
	root := strings.TrimSpace(os.Getenv("SystemRoot"))
	if root == "" {
		root = "C:\\Windows"
	}
	return filepath.Join(root, "System32")
}

// buildAgentServiceRestartScript monta o .cmd de reinício.
//
// Passos:
//  1. stop do serviço (timeout curto); se o SCM recusar, o start abaixo resolve;
//  2. espera a janela de parada (o serviço tem grace de encerramento);
//  3. start explícito para o agente voltar em segundos;
//  4. segunda tentativa do start (o stop pode ainda estar drenando no SCM);
//  5. auto-remoção do script.
//
// execPath entra apenas como diagnóstico em uma linha "rem": o script NÃO
// relança o executável — quem sobe o processo é o SCM.
func buildAgentServiceRestartScript(execPath string) string {
	var b strings.Builder
	b.WriteString("@echo off\r\n")
	b.WriteString("rem Reinicio do servico do Discovery Agent (acao Recovery).\r\n")
	b.WriteString("rem Gerado automaticamente; removido ao final.\r\n")
	b.WriteString("setlocal\r\n")
	b.WriteString("set SVC=" + agentServiceName + "\r\n")
	fmt.Fprintf(&b, "rem agente: %s\r\n", sanitizeScriptComment(execPath))
	b.WriteString("sc.exe stop %SVC% >nul 2>&1\r\n")
	b.WriteString("timeout /t 5 /nobreak >nul 2>&1\r\n")
	b.WriteString("sc.exe start %SVC% >nul 2>&1\r\n")
	b.WriteString("timeout /t 5 /nobreak >nul 2>&1\r\n")
	b.WriteString("sc.exe start %SVC% >nul 2>&1\r\n")
	b.WriteString("del /f /q \"%~f0\" >nul 2>&1\r\n")
	b.WriteString("endlocal\r\n")
	return b.String()
}

// sanitizeScriptComment remove caracteres que quebrariam a linha "rem" do
// .cmd. O caminho vem do próprio executável e nunca é interpolado em um
// comando executável, mas o % é escapado por rigor.
func sanitizeScriptComment(value string) string {
	replacer := strings.NewReplacer("\r", " ", "\n", " ", "%", "%%")
	return replacer.Replace(strings.TrimSpace(value))
}
