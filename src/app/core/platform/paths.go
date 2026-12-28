// Package platform centraliza resolução de caminhos de diretórios e arquivos
// usados por toda a aplicação, eliminando duplicação de os.Getenv e filepath.Join.
package platform

import (
	"discovery/app/core/envutil"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// ─── Diretórios Base ───────────────────────────────────────────────

// DataDir retorna o diretório de dados principal.
// Windows: ProgramData\Discovery
// Linux (root/daemon): /var/lib/discovery-rmm (padrão FHS)
// Outros / usuário não-root: $HOME/.discovery
func DataDir() string {
	if runtime.GOOS == "windows" {
		pd := envutil.ProgramData()
		if pd == "" {
			pd = `C:\ProgramData`
		}
		return filepath.Join(pd, "Discovery")
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		return "/var/lib/discovery-rmm"
	}
	if home := envutil.HomeDir(); home != "" {
		return filepath.Join(home, ".discovery")
	}
	return "."
}

// ConfigDir retorna o diretório de configuração.
// Linux (root/daemon): /etc/discovery-rmm (padrão FHS)
// Demais casos: DataDir()
func ConfigDir() string {
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		return "/etc/discovery-rmm"
	}
	return DataDir()
}

// UIDataDir retorna o diretório gravável por usuário para o processo companion UI
// (WebView2 UDF, logs e stack dumps da UI), isolado de %ProgramData%\Discovery.
// No Windows usa %LOCALAPPDATA%\Discovery (fallback UserCacheDir, depois DataDir).
func UIDataDir() string {
	if runtime.GOOS == "windows" {
		if lad := envutil.LocalAppData(); lad != "" {
			return filepath.Join(lad, "Discovery")
		}
		if cacheDir, err := os.UserCacheDir(); err == nil && strings.TrimSpace(cacheDir) != "" {
			return filepath.Join(strings.TrimSpace(cacheDir), "Discovery")
		}
	}
	return DataDir()
}

// UIWebView2Root retorna o diretório raiz de perfis WebView2 da UI do usuário.
func UIWebView2Root() string {
	return filepath.Join(UIDataDir(), "WebView2")
}

// UILogDir retorna o diretório de logs gravável pelo processo UI não-elevado.
func UILogDir() string {
	return filepath.Join(UIDataDir(), "logs")
}

// UILogDBPath retorna o caminho do banco de logs do processo UI.
func UILogDBPath() string {
	return filepath.Join(UILogDir(), "logs.db")
}

// UIChatDBPath retorna o caminho do banco de chat quando aberto pelo processo UI.
func UIChatDBPath() string {
	return filepath.Join(UILogDir(), "chat.db")
}

// UILogFilePath retorna o caminho do arquivo de log textual do processo UI.
func UILogFilePath() string {
	if logFile := envutil.LogFile(); logFile != "" {
		return logFile
	}
	return filepath.Join(UILogDir(), "agent.log")
}

// TempDir retorna o diretório temporário do Discovery.
// Windows: %WINDIR%\Temp\Discovery
// Outros: <DataDir>/Temp
func TempDir() string {
	if runtime.GOOS == "windows" {
		windowsDir := envutil.WindowsDir()
		return filepath.Join(windowsDir, "Temp", "Discovery")
	}
	return filepath.Join(DataDir(), "Temp")
}

// P2PTempDir retorna o diretório para arquivos temporários P2P.
func P2PTempDir() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(envutil.WindowsDir(), "Temp", "Discovery", "P2P_Temp")
	}
	return filepath.Join(DataDir(), "TempP2P")
}

// ensureTempDirACLOnce aplica a ACL compartilhada do staging uma vez por
// processo (o icacls é um spawn de processo — não pode rodar por chamada).
var ensureTempDirACLOnce sync.Once

// EnsureTempDir garante que o diretório temporário do Discovery (TempDir)
// exista e retorna o caminho dele. Chame antes de criar arquivos ou
// subdiretórios temporários com base em TempDir (os.MkdirTemp/os.CreateTemp)
// — ambos falham quando o diretório base não existe. Centraliza a convenção:
// TODO temporário do agente vive em %WINDIR%/Temp/Discovery (Windows), nunca
// na temp genérica do processo (os.TempDir).
//
// ACL compartilhada (best-effort, 1x por processo — modelo C7/M13 do staging
// P2P): SYSTEM/Administrators Full e Everyone RX, de modo que arquivos
// escritos pelo serviço (ex.: instaladores, scripts .ps1) sejam legíveis por
// processos em contexto de usuário. Falha de ACL é não-fatal: não elevado
// (standalone) ou icacls indisponível degradam graciosamente.
func EnsureTempDir() (string, error) {
	dir := TempDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		ensureTempDirACLOnce.Do(func() {
			_ = EnsureSharedStagingAccess(dir) // best-effort; herança replica nos filhos
		})
	}
	return dir, nil
}

// ─── Caminhos de Arquivos de Configuração ──────────────────────────

// ConfigPathCandidates retorna caminhos candidatos para config.json.
// Ordem: ProgramData → dir do exe → ~/.discovery → .
func ConfigPathCandidates() []string {
	return collectPathCandidates("config.json")
}

// InstallerOverridePathCandidates retorna caminhos candidatos para installer.json.
func InstallerOverridePathCandidates() []string {
	return collectPathCandidates("installer.json")
}

// SharedConfigPath retorna o caminho primário para a configuração compartilhada.
// Windows: %ProgramData%\Discovery\config.json
// Linux (root): /etc/discovery-rmm/config.json
func SharedConfigPath() string {
	if runtime.GOOS == "windows" {
		if pd := envutil.ProgramData(); pd != "" {
			return filepath.Join(pd, "Discovery", "config.json")
		}
	}
	return filepath.Join(ConfigDir(), "config.json")
}

// LogFilePath retorna o caminho para o arquivo de log do agente.
// Prioridade:
//  1. DISCOVERY_LOG_FILE (env var)
//  2. %ProgramData%\Discovery\logs\agent.log (default Windows)
//  3. Vazio (não Windows)
func LogFilePath() string {
	if logFile := envutil.LogFile(); logFile != "" {
		return logFile
	}
	if runtime.GOOS == "windows" {
		if pd := envutil.ProgramData(); pd != "" {
			return filepath.Join(pd, "Discovery", "logs", "agent.log")
		}
	}
	return ""
}

// InstallerLogPath retorna o caminho para o log do instalador NSIS.
// Usado pelo self-updater para correlacionar execuções do instalador.
// Retorna vazio em plataformas não-Windows.
func InstallerLogPath() string {
	if runtime.GOOS == "windows" {
		if pd := envutil.ProgramData(); pd != "" {
			return filepath.Join(pd, "Discovery", "logs", "installer.log")
		}
	}
	return ""
}

// ServiceLogFilePath retorna o caminho para o log do agente em modo serviço
// (PLANO_AGENT_SERVICE_SYSTEM.md, Fase 0). Separado do agent.log da UI para
// facilitar diagnóstico do processo SYSTEM.
// Retorna vazio em plataformas não-Windows.
func ServiceLogFilePath() string {
	if runtime.GOOS == "windows" {
		if pd := envutil.ProgramData(); pd != "" {
			return filepath.Join(pd, "Discovery", "logs", "agent-service.log")
		}
	}
	return ""
}

// LogDir retorna o diretório de logs do agente.
// Windows: %ProgramData%\Discovery\logs · Outros: <DataDir>/logs.
func LogDir() string {
	return filepath.Join(DataDir(), "logs")
}

// LogDBPath retorna o banco unificado de logs do agente/serviço (log_entries).
// É um arquivo só em repouso (journal_mode=DELETE) — copiável para debug.
func LogDBPath() string { return filepath.Join(LogDir(), "logs.db") }

// ChatDBPath retorna o banco das interações de chat (chat_entries). Fica
// separado de propósito: coletar logs do agente não expõe conversas.
func ChatDBPath() string { return filepath.Join(LogDir(), "chat.db") }

// ─── Caminhos do Chat Config ────────────────────────────────────────

// ChatConfigPathCandidates retorna caminhos candidatos para o arquivo de config do chat.
func ChatConfigPathCandidates(filename string) []string {
	return collectPathCandidates(filename)
}

// ─── Caminhos do Mesh Central ───────────────────────────────────────

// MeshAgentPathCandidates retorna candidatos para MeshAgent.exe.
func MeshAgentPathCandidates() []string {
	paths := []string{
		`C:\Program Files\Mesh Agent\MeshAgent.exe`,
		`C:\Program Files (x86)\Mesh Agent\MeshAgent.exe`,
		`C:\ProgramData\Mesh Agent\MeshAgent.exe`,
	}
	if pd := envutil.ProgramData(); pd != "" {
		paths = append(paths,
			filepath.Join(pd, "Mesh Agent", "MeshAgent.exe"),
			filepath.Join(pd, "Mesh Agent", "MeshAgent.msh"),
		)
	}
	return paths
}

// MeshNodeIDPathCandidates retorna candidatos para MeshAgent.msh (contém node ID).
func MeshNodeIDPathCandidates() []string {
	paths := []string{
		`C:\Program Files\Mesh Agent\MeshAgent.msh`,
		`C:\Program Files (x86)\Mesh Agent\MeshAgent.msh`,
		`C:\ProgramData\Mesh Agent\MeshAgent.msh`,
	}
	if pd := envutil.ProgramData(); pd != "" {
		paths = append(paths, filepath.Join(pd, "Mesh Agent", "MeshAgent.msh"))
	}
	return paths
}

// ─── Caminhos do osquery ────────────────────────────────────────────

// OsquerySocketPath retorna o caminho do socket osquery.
func OsquerySocketPath() string {
	return filepath.Join(envutil.HomeDir(), ".osquery", "shell.em")
}

// ─── Caminhos de Fontes PDF ─────────────────────────────────────────

// PDFFontPath retorna DISCOVERY_PDF_FONT_PATH.
func PDFFontPath() string {
	return strings.TrimSpace(os.Getenv("DISCOVERY_PDF_FONT_PATH"))
}

// PDFFontConfigDir retorna DISCOVERY_PDF_FONT_CONFIG_DIR.
func PDFFontConfigDir() string {
	return strings.TrimSpace(os.Getenv("DISCOVERY_PDF_FONT_CONFIG_DIR"))
}

// ─── Locale ─────────────────────────────────────────────────────────

// Locale retorna o valor da variável de locale detectada.
func Locale() string {
	return envutil.LocaleEnv()
}

// WindowFrame retorna o modo de frame da janela.
func WindowFrame() string {
	return envutil.WindowFrame()
}

// ─── Segurança TLS ──────────────────────────────────────────────────

// AllowInsecureTLS retorna true se TLS inseguro estiver permitido via env.
func AllowInsecureTLS() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("DISCOVERY_ALLOW_INSECURE_TLS")))
	return v == "1" || v == "true" || v == "yes"
}

// AllowInsecureTransport retorna true se transporte inseguro estiver permitido via env.
func AllowInsecureTransport() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("DISCOVERY_ALLOW_INSECURE_TRANSPORT")))
	return v == "1" || v == "true" || v == "yes"
}

// ─── Helpers Internos ────────────────────────────────────────────────

// collectPathCandidates constrói a lista canônica de candidatos de path para um arquivo.
// Windows: ProgramData\Discovery\<file> (exclusivo).
// Outros: exeDir\<file> → ~/.discovery/<file> → ./<file>
func collectPathCandidates(filename string) []string {
	paths := make([]string, 0, 4)

	if runtime.GOOS == "windows" {
		pd := envutil.ProgramData()
		if pd == "" {
			pd = `C:\ProgramData`
		}
		return []string{filepath.Join(pd, "Discovery", filename)}
	}

	if runtime.GOOS == "linux" {
		paths = append(paths, filepath.Join(ConfigDir(), filename))
		if dataDir := DataDir(); dataDir != ConfigDir() {
			paths = append(paths, filepath.Join(dataDir, filename))
		}
		if home := envutil.HomeDir(); home != "" {
			paths = append(paths, filepath.Join(home, ".discovery", filename))
		}
		paths = append(paths, filepath.Join(".", filename))
		return paths
	}

	if exeDir := envutil.ExeDir(); exeDir != "" {
		paths = append(paths, filepath.Join(exeDir, filename))
	}

	if home := envutil.HomeDir(); home != "" {
		paths = append(paths, filepath.Join(home, ".discovery", filename))
	}

	paths = append(paths, filepath.Join(".", filename))
	return paths
}
