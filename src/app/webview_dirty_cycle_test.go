package app

import (
	"strings"
	"testing"
)

// ── Testes do encerramento limpo do WebView2 (ciclo sujo) ───────────────────
//
// O que precisa ficar provado, porque é o que separa "corrigido" de "achismo":
//
//  1. um browser do NOSSO perfil é reconhecido pelo --user-data-dir;
//  2. um browser de TERCEIRO (Teams/Edge) NUNCA é reconhecido — a trava do
//     incidente de 22/10 (que fechou o Teams do usuário) continua valendo;
//  3. --user-data-dir vazio/ilegível é fail-safe (não mata);
//  4. o prefixo do caminho é por DIRETÓRIO, não por substring solta
//     ("WebView2Backup" não pode casar com "WebView2").

const (
	dirtyOurUDD   = `C:\Users\p\AppData\Local\Discovery\WebView2\session-1\EBWebView`
	dirtyRoot     = `C:\Users\p\AppData\Local\Discovery\WebView2`
	dirtyTeamsUDD = `C:\Users\p\AppData\Local\Packages\MSTeams_8wekyb3d8bbwe\LocalCache\EBWebView`
)

func browserProc(pid uint32, name, udd string) procRecord {
	rec := procRecord{pid: pid, name: name}
	if udd != "" {
		rec.cmdline = `--user-data-dir="` + udd + `"`
	}
	return rec
}

// TestAgentBrowserPIDsReconheceNossoPerfil prova o caso feliz: o browser do
// nosso perfil é encontrado e devolvido para encerramento.
func TestAgentBrowserPIDsReconheceNossoPerfil(t *testing.T) {
	procs := []procRecord{
		browserProc(100, webviewOrphanName, dirtyOurUDD),
	}

	got := agentBrowserPIDs(procs, dirtyRoot)
	if len(got) != 1 || got[0] != 100 {
		t.Fatalf("agentBrowserPIDs = %v, quer [100]", got)
	}
}

// TestAgentBrowserPIDsNuncaTocaTerceiros é a REGRESSÃO do incidente de 22/10:
// o usuário abriu o agent pelo Menu Iniciar e o MICROSOFT TEAMS fechou, porque
// webviews de terceiros foram classificados como órfãos nossos. A identidade
// por --user-data-dir é o que impede isso.
func TestAgentBrowserPIDsNuncaTocaTerceiros(t *testing.T) {
	procs := []procRecord{
		browserProc(200, webviewOrphanName, dirtyTeamsUDD),
		browserProc(201, webviewOrphanName, `C:\Program Files\Kaspersky\EBWebView`),
		browserProc(202, webviewOrphanName, `C:\Users\p\AppData\Local\Temp\Other\EBWebView`),
	}

	if got := agentBrowserPIDs(procs, dirtyRoot); len(got) != 0 {
		t.Fatalf("agentBrowserPIDs tocou terceiros: %v (esperado vazio)", got)
	}
}

// TestAgentBrowserPIDsEhFailSafeSemCommandLine: sem CommandLine legível não há
// prova de que o perfil é nosso. A decisão correta é NÃO matar — deixar um
// órfão nosso vivo é menos grave do que fechar o app de um terceiro.
func TestAgentBrowserPIDsEhFailSafeSemCommandLine(t *testing.T) {
	procs := []procRecord{
		{pid: 300, name: webviewOrphanName},        // sem cmdline
		browserProc(301, webviewOrphanName, ""),    // cmdline sem a flag
		browserProc(302, webviewOrphanName, `   `), // só espaços
	}

	if got := agentBrowserPIDs(procs, dirtyRoot); len(got) != 0 {
		t.Fatalf("agentBrowserPIDs decidiu sem prova: %v (esperado vazio)", got)
	}
}

// TestAgentBrowserPIDsIgnoraNaoWebview: só msedgewebview2.exe entra. O próprio
// discovery-agent.exe (que também tem a flag na linha de comando) nunca pode
// ser encerrado por este caminho.
func TestAgentBrowserPIDsIgnoraNaoWebview(t *testing.T) {
	procs := []procRecord{
		browserProc(400, agentUIExecutableName, dirtyOurUDD),
	}

	if got := agentBrowserPIDs(procs, dirtyRoot); len(got) != 0 {
		t.Fatalf("agentBrowserPIDs pegou a UI: %v (esperado vazio)", got)
	}
}

// TestAgentBrowserPIDsPrefixoEhDeDiretorio: comparar por substring solta faria
// "...\\WebView2Backup" ou "...\\WebView2-evil" casarem com a raiz e o
// encerramento pegaria processo errado. O limite tem de cair num separador.
func TestAgentBrowserPIDsPrefixoEhDeDiretorio(t *testing.T) {
	procs := []procRecord{
		browserProc(500, webviewOrphanName, dirtyRoot+`Backup\EBWebView`),
		browserProc(501, webviewOrphanName, dirtyRoot+`-evil\EBWebView`),
	}

	if got := agentBrowserPIDs(procs, dirtyRoot); len(got) != 0 {
		t.Fatalf("prefixo casou por substring, não por diretório: %v (esperado vazio)", got)
	}
}

// TestAgentBrowserPIDsAceitaSemAspas: o Chromium aceita --user-data-dir sem
// aspas. O caminho não tem espaço, então extrair até o 1º espaço é correto.
func TestAgentBrowserPIDsAceitaSemAspas(t *testing.T) {
	rec := procRecord{
		pid:     600,
		name:    webviewOrphanName,
		cmdline: "--embedded-browser-webview=1 --user-data-dir=" + dirtyOurUDD + " --no-sandbox",
	}

	got := agentBrowserPIDs([]procRecord{rec}, dirtyRoot)
	if len(got) != 1 || got[0] != 600 {
		t.Fatalf("agentBrowserPIDs = %v, quer [600]", got)
	}
}

// TestAgentBrowserPIDsVariosBrowsersDoMesmoPerfil: o WebView2 sobe VÁRIOS
// processos (browser + renderers/gpu) apontando para o mesmo user-data-dir.
// Todos precisam ser encerrados: qualquer um que sobreviva mantém o perfil
// preso — e é exatamente isso que faz a próxima UI congelar.
func TestAgentBrowserPIDsVariosBrowsersDoMesmoPerfil(t *testing.T) {
	procs := []procRecord{
		browserProc(700, webviewOrphanName, dirtyOurUDD),
		browserProc(701, webviewOrphanName, dirtyOurUDD),
		browserProc(702, webviewOrphanName, dirtyOurUDD),
		browserProc(703, webviewOrphanName, dirtyTeamsUDD),
	}

	got := agentBrowserPIDs(procs, dirtyRoot)
	if len(got) != 3 {
		t.Fatalf("agentBrowserPIDs = %v (len=%d), quer 3 pids do nosso perfil", got, len(got))
	}
	for _, pid := range got {
		if pid == 703 {
			t.Fatal("agentBrowserPIDs incluiu o browser de terceiro (703)")
		}
	}
}

// TestAgentBrowserPIDsSnapshotVazio não pode entrar em pânico nem devolver lixo
// quando a enumeração de processos falha (o caminho real devolve nil).
func TestAgentBrowserPIDsSnapshotVazio(t *testing.T) {
	if got := agentBrowserPIDs(nil, dirtyRoot); len(got) != 0 {
		t.Fatalf("agentBrowserPIDs(nil) = %v, quer vazio", got)
	}
}

// TestCloseWebView2OnShutdownNaoDependeDaMainThread é o teste de INTENÇÃO da
// correção. O defeito original: o os.Exit(2) matava a UI sem encerrar o
// WebView2, e a próxima UI congelava. O encerramento NÃO pode passar por
// InvokeSync (o app.Quit() do Wails faz isso e travaria na main thread presa).
//
// Este teste guarda a decisão contra uma "refatoração" futura que troque o
// caminho nativo por app.Quit().
func TestCloseWebView2OnShutdownNaoDependeDaMainThread(t *testing.T) {
	src := readFileString(t, "webview_dirty_cycle.go")

	// Não pode chamar Quit/InvokeSync: ambos bloqueiam na main thread presa.
	for _, proibido := range []string{"a.app.Quit()", "uiInvokeSync(", "InvokeSync("} {
		if strings.Contains(src, proibido) {
			t.Fatalf("closeWebView2OnShutdown usa %q, que bloqueia na main thread presa "+
				"(o próprio defeito que a correção elimina)", proibido)
		}
	}

	// Tem de encerrar os browsers do nosso perfil — é o que libera o EBWebView.
	// Não pode usar killAgentWebviewOrphans(), que exige host morto e portanto
	// mata 0 processos enquanto a UI ainda está viva antes do os.Exit(2).
	if !strings.Contains(src, "killAgentBrowserProcesses(") {
		t.Fatal("closeWebView2OnShutdown não encerra os browsers do nosso perfil via killAgentBrowserProcesses()")
	}
	if strings.Contains(src, "killAgentWebviewOrphans()") {
		t.Fatal("closeWebView2OnShutdown não pode usar killAgentWebviewOrphans(): com a UI ainda viva antes do os.Exit(2), ele mata 0 browsers")
	}
}

// TestAgentBrowserPIDsIsolaSessao garante que, quando o escopo é a pasta da
// sessão atual (session-1), browsers de outra sessão (session-2) do mesmo
// usuário não são incluídos.
func TestAgentBrowserPIDsIsolaSessao(t *testing.T) {
	session1 := dirtyRoot + `\session-1\EBWebView`
	session2 := dirtyRoot + `\session-2\EBWebView`
	procs := []procRecord{
		browserProc(801, webviewOrphanName, session1),
		browserProc(802, webviewOrphanName, session2),
	}

	got := agentBrowserPIDs(procs, session1)
	if len(got) != 1 || got[0] != 801 {
		t.Fatalf("agentBrowserPIDs com escopo de sessão = %v, quer [801]", got)
	}
}

// TestMainWatchdogEncerraWebViewAntesDoExit: o os.Exit(2) do main-watchdog é o
// ponto exato onde o ciclo sujo nascia. A ordem importa — a limpeza precisa vir
// ANTES do exit, senão nunca roda.
func TestMainWatchdogEncerraWebViewAntesDoExit(t *testing.T) {
	src := readFileString(t, "main_thread_watchdog.go")

	iLimpa := strings.Index(src, "closeWebView2OnShutdown(")
	iExit := strings.Index(src, "os.Exit(2)")
	if iLimpa < 0 {
		t.Fatal("main-watchdog não chama closeWebView2OnShutdown antes do os.Exit(2): o ciclo sujo volta")
	}
	if iExit < 0 {
		t.Fatal("main-watchdog não tem mais os.Exit(2) — revisar este teste")
	}
	if iLimpa > iExit {
		t.Fatal("closeWebView2OnShutdown vem DEPOIS do os.Exit(2): nunca executaria")
	}
}
