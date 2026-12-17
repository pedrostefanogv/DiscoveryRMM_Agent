//go:build windows

package app

import (
	"fmt"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// ── Encerramento limpo do WebView2 antes de matar a UI ──────────────────────
//
// CICLO SUJO (causa raiz dos congelamentos de 19/11, 25/11 e 30/11/2026):
//
// Quando a UI morre SEM encerrar o WebView2 — `os.Exit(2)` do main-watchdog,
// taskkill do ui-watchdog do serviço, instalador do self-update — o processo
// msedgewebview2 dela sobrevive como órfão e mantém o perfil EBWebView com
// estado sujo. A UI seguinte nasce "apenas no tray" (--startup-minimized, com
// a janela ADIADA) e só toca o WebView2 minutos depois, quando o usuário clica
// no ícone: é aí que a main thread entra na criação do ambiente/controller do
// WebView2 e fica presa SEM PRAZO dentro do EmbeddedBrowserWebView.dll.
//
// PROVA (dumps ui-freeze-20261130_145950 e _150133): a main thread (tid 22916)
// tem 21 frames que resolvem para EmbeddedBrowserWebView.dll, com o topo em
// ntdll!ZwRemoveIoCompletion — espera de IOCP sem timeout, fora de código Go.
// Nos dois casos "janela principal criada sob demanda" NUNCA foi logado: a
// factory nunca retornou.
//
// MEDIÇÃO no perfil desta máquina: variations_crash_streak = 24 e
// exited_cleanly = false. É essa contagem que mede o ciclo sujo.
//
// O QUE ESTE ARQUIVO FAZ: antes de o processo morrer por decisão do watchdog,
// encerra os msedgewebview2 do NOSSO perfil, que é o que realmente libera o
// perfil EBWebView para a próxima UI. Não depende da main thread — que é
// justamente a thread presa.
//
// POR QUE NÃO `app.Quit()`: o destroy() do Wails v3.1.0 passa inteiro por
// InvokeSync (application.go:1002-1006 → destroy:966,974). Com a main thread
// presa, qualquer InvokeSync bloqueia — `Quit()` travaria o watchdog em vez de
// encerrar a UI. Por isso o caminho aqui é nativo e fora da fila de mensagens.

// dirtyCycleBrowserWait é quanto esperamos os browsers do nosso perfil saírem
// depois do pedido, antes de seguir para o encerramento do processo.
const dirtyCycleBrowserWait = 2 * time.Second

// closeWebView2OnShutdown deixa o perfil do WebView2 em estado LIMPO antes de o
// processo morrer. Best-effort: nunca impede o encerramento.
//
// A identidade dos processos é provada pelo --user-data-dir dentro da raiz do
// agent (ver agentWebviewOrphans), então webviews de TERCEIROS (Teams, Edge,
// WhatsApp) nunca são tocados — essa trava existe desde o incidente de 22/10 e
// é reusada aqui de propósito.
func (a *App) closeWebView2OnShutdown(reason string) {
	if reason == "" {
		reason = "encerramento"
	}
	if a == nil {
		return
	}

	// Sem browsers nossos vivos não há nada a limpar: o caminho comum (UI que
	// nunca tocou o WebView2, porque a janela foi adiada) sai por aqui e não
	// paga custo nenhum.
	pids := a.liveAgentBrowserProcesses()
	if len(pids) == 0 {
		return
	}

	killed := killAgentBrowserProcesses(pids)
	if killed > 0 {
		a.Logs.Append("[webview2-shutdown] " + fmt.Sprintf(
			"%d browser(s) do WebView2 encerrado(s) no shutdown (%s) — perfil EBWebView liberado para a proxima UI",
			killed, reason))
	} else {
		a.Logs.Append("[webview2-shutdown] browsers do WebView2 ainda vivos e nenhum pode ser encerrado (" + reason + ")")
	}

	// Espera curta e confirma o desfecho: é esta linha que diz, no próximo
	// incidente, se o perfil ficou limpo ou não.
	deadline := time.Now().Add(dirtyCycleBrowserWait)
	for time.Now().Before(deadline) {
		if len(a.liveAgentBrowserProcesses()) == 0 {
			a.Logs.Append("[webview2-shutdown] perfil liberado; nenhum browser restante (" + reason + ")")
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	if rest := len(a.liveAgentBrowserProcesses()); rest > 0 {
		a.Logs.Append("[webview2-shutdown] " + fmt.Sprintf(
			"%d browser(s) do WebView2 resistiram ao encerramento (%s) — o perfil pode ir sujo para a proxima UI",
			rest, reason))
	}
}

// shutdownWebView2Scope devolve o diretório de dados da sessão atual quando
// disponível, isolando o shutdown de outras sessões do mesmo usuário (ex.: RDP
// + console). Caso contrário, usa a raiz comum do WebView2 do agent.
func shutdownWebView2Scope() string {
	if sessionDir := WebView2UserDataPath(); sessionDir != "" {
		return sessionDir
	}
	return agentWebView2Root()
}

// liveAgentBrowserProcesses devolve os msedgewebview2 vivos do NOSSO perfil.
func (a *App) liveAgentBrowserProcesses() []uint32 {
	procs, err := processSnapshotWithCommandLine()
	if err != nil {
		return nil
	}
	return agentBrowserPIDs(procs, shutdownWebView2Scope())
}

// killAgentBrowserProcesses encerra os msedgewebview2 vivos passados em pids
// (com ou sem host vivo), preservando a trava de --user-data-dir usada para
// coletar esses PIDs. Diferente de killAgentWebviewOrphans, funciona antes do
// os.Exit(2) quando o processo da UI ainda está vivo.
func killAgentBrowserProcesses(pids []uint32) int {
	killed := 0
	for _, pid := range pids {
		h, openErr := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
		if openErr != nil {
			continue
		}
		if termErr := windows.TerminateProcess(h, 1); termErr == nil {
			killed++
		}
		windows.CloseHandle(h)
	}
	return killed
}

// agentBrowserPIDs é o núcleo testável: devolve os pids de msedgewebview2 cujo
// --user-data-dir está DENTRO da raiz informada. Função PURA (sem I/O).
//
// Diferente de agentWebviewOrphans, NÃO exige linhagem quebrada: no shutdown
// queremos TODOS os browsers do nosso perfil, inclusive os que ainda têm um
// host nosso vivo — é justamente esse host que vai morrer em seguida.
func agentBrowserPIDs(procs []procRecord, webView2Root string) []uint32 {
	var out []uint32
	for _, p := range procs {
		if !isOurBrowserProcess(p, webView2Root) {
			continue
		}
		out = append(out, p.pid)
	}
	return out
}

// isOurBrowserProcess informa se o registro é um msedgewebview2 nosso: o nome
// bate E o --user-data-dir está dentro da raiz do agent.
//
// A checagem de --user-data-dir é a MESMA trava do incidente de 22/10 (que
// fechou o Teams do usuário ao matar webviews de terceiros): sem ela, um
// snapshot com elo de linhagem ausente classificaria processo alheio como
// nosso. A linhagem não é consultada aqui de propósito — no shutdown o host
// nosso está prestes a morrer, então "órfão" não é o critério.
func isOurBrowserProcess(p procRecord, webView2Root string) bool {
	if !strings.EqualFold(p.name, webviewOrphanName) {
		return false
	}
	dir, ok := extrairUserDataDir(p.cmdline)
	if !ok {
		return false
	}
	return pathHasDirPrefix(dir, webView2Root)
}
