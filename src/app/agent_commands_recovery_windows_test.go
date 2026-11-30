//go:build windows

package app

import (
	"strings"
	"testing"
)

// O script de reinício é o ÚNICO ponto que efetivamente para e sobe o serviço.
// Um erro aqui deixaria o agente parado até o próximo boot da máquina (o
// serviço é start=auto, então ele volta — mas só no boot).
func TestBuildAgentServiceRestartScript_StopWaitStart(t *testing.T) {
	script := buildAgentServiceRestartScript("C:\\Program Files\\Discovery\\discovery-service.exe")

	must := []string{
		"sc.exe stop %SVC%",
		"sc.exe start %SVC%",
		"timeout /t 5 /nobreak",
		"set SVC=DiscoveryAgent",
	}
	for _, want := range must {
		if !strings.Contains(script, want) {
			t.Fatalf("o script precisa conter %q", want)
		}
	}

	// O stop PRECISA vir antes do start, senão o serviço nunca para.
	if strings.Index(script, "sc.exe stop") > strings.Index(script, "sc.exe start") {
		t.Fatal("o stop deve preceder o start no script")
	}

	// Deve haver uma segunda tentativa de start (o stop pode estar drenando).
	if strings.Count(script, "sc.exe start %SVC%") < 2 {
		t.Fatal("esperada uma segunda tentativa de start no script")
	}

	// O script se remove ao final.
	if !strings.Contains(script, "%~f0") {
		t.Fatal("o script deveria se auto-remover")
	}
}

// O serviço é identificado pelo nome NT correto — um typo faria o comando
// falhar silenciosamente em produção.
func TestAgentServiceNameCanonico(t *testing.T) {
	if agentServiceName != "DiscoveryAgent" {
		t.Fatalf("nome do servico = %q, queria DiscoveryAgent", agentServiceName)
	}
} // O caminho do executável entra em uma linha "rem" — nunca em um comando
// executável. O teste garante que CR/LF do caminho NÃO criam uma linha nova
// (seria injeção de comando em um script executado como SYSTEM).
func TestBuildAgentServiceRestartScript_SanitizaCaminhoNoComentario(t *testing.T) {
	malicioso := "C:\\evil\r\nsc.exe delete DiscoveryAgent"
	script := buildAgentServiceRestartScript(malicioso)

	for _, line := range strings.Split(strings.ReplaceAll(script, "\r\n", "\n"), "\n") {
		if !strings.Contains(line, "evil") {
			continue
		}
		// A linha que carrega o caminho PRECISA ser um comentário: se o CR/LF
		// tivesse sobrevivido, "sc.exe delete" estaria em uma linha própria e
		// executável.
		if !strings.HasPrefix(strings.TrimSpace(line), "rem ") {
			t.Fatalf("o caminho apareceu fora de uma linha rem: %q", line)
		}
	}

	// Nenhuma linha do script pode ser um "sc.exe delete" executável.
	for _, line := range strings.Split(strings.ReplaceAll(script, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "sc.exe delete") {
			t.Fatalf("o caminho injetou um comando executavel: %q", line)
		}
	}
}
