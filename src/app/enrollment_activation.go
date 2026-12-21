package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"discovery/app/core/platform"
	"discovery/app/enrollment"
)

func removeOpenedEnrollmentFile(path string) {
	p := strings.TrimSpace(path)
	if p == "" {
		return
	}
	if _, err := enrollment.RemoveSourceFile(p, nil); err != nil {
		fmt.Fprintf(os.Stderr, "[enrollment] aviso: falha ao apagar arquivo de provisionamento %s: %v\n", p, err)
	}
}

// HandleEnrollmentActivation processa uma superfície de convite passada na
// linha de comando: /ENROLL=<code>, --enroll=<code>, --enroll-file=<path>,
// --enroll-uri=<uri>, uma URI discovery-agent://enroll?... ou um arquivo
// .dagent posicional. Devolve handled=false quando não há convite (startup
// normal do agente).
//
// O processo não elevado relança a si mesmo via UAC; o elevado grava o convite
// pendente (texto puro com ACL restrita) e reinicia o serviço DiscoveryAgent.
// O registro em si é feito pelo serviço no próximo bootstrap (debug.Service).
// O auxiliar nunca fala com a rede.
//
// Sempre que um arquivo de provisionamento (.dagent) é aberto pelo agente,
// ele é apagado do disco ao concluir a abertura, independentemente de sucesso
// ou falha na validação, elevação, lock ou registro junto ao servidor.
func HandleEnrollmentActivation(args []string) (handled bool, exitCode int) {
	parsed, found, err := enrollment.ParseCLIArgs(args)
	if !found {
		return false, 0
	}
	if err != nil {
		removeOpenedEnrollmentFile(parsed.SourceFile)
		fmt.Fprintf(os.Stderr, "[enrollment] convite invalido: %v\n", err)
		return true, 1
	}

	if !platform.IsElevated() {
		elevArgs := []string{"--enroll=" + parsed.Code()}
		if parsed.SourceFile != "" {
			abs, aerr := filepath.Abs(parsed.SourceFile)
			if aerr != nil {
				removeOpenedEnrollmentFile(parsed.SourceFile)
				fmt.Fprintf(os.Stderr, "[enrollment] nao foi possivel resolver o caminho do convite: %v\n", aerr)
				return true, 1
			}
			// Apaga o .dagent mesmo que o UAC seja cancelado ou a elevacao falhe;
			// se o processo elevado ja o tiver removido, RemoveSourceFile e idempotente.
			defer removeOpenedEnrollmentFile(abs)
			elevArgs = []string{"--enroll-file=" + abs}
		} else {
			// Nao reenviar o segredo no argv do processo elevado: qualquer usuario
			// local consegue ler CommandLine. Grava o code num arquivo temporario
			// do proprio usuario e eleva apenas o caminho (como no .dagent).
			tmp, terr := os.CreateTemp("", "discovery-enroll-*.dagent")
			if terr != nil {
				fmt.Fprintf(os.Stderr, "[enrollment] nao foi possivel preparar o convite para elevacao: %v\n", terr)
				return true, 1
			}
			_, werr := tmp.WriteString(parsed.Code())
			cerr := tmp.Close()
			abs, aerr := filepath.Abs(tmp.Name())
			if werr != nil || cerr != nil || aerr != nil {
				_ = os.Remove(tmp.Name())
				fmt.Fprintln(os.Stderr, "[enrollment] nao foi possivel gravar o convite temporario para elevacao")
				return true, 1
			}
			defer os.Remove(abs)
			elevArgs = []string{"--enroll-file=" + abs}
		}
		code, eerr := elevateEnrollmentProcess(elevArgs)
		if eerr != nil {
			fmt.Fprintf(os.Stderr, "[enrollment] falha ao executar o auxiliar elevado: %v\n", eerr)
			return true, 1
		}
		return true, code
	}

	// Processo elevado: o arquivo .dagent ja foi lido e deve ser removido ao sair,
	// independentemente de lock existente, erro ao gravar pending ou resultado do registro.
	defer removeOpenedEnrollmentFile(parsed.SourceFile)

	locked, lerr := enrollment.LockExists()
	if lerr != nil {
		fmt.Fprintf(os.Stderr, "[enrollment] falha ao verificar vinculo persistente: %v\n", lerr)
		return true, 1
	}
	if locked {
		fmt.Fprintf(os.Stderr, "[enrollment] %v\n", enrollment.ErrLocked)
		return true, 1
	}

	if err := deliverPendingEnrollment(parsed); err != nil {
		fmt.Fprintf(os.Stderr, "[enrollment] %v\n", err)
		return true, 1
	}
	if err := restartAgentServiceForEnrollment(); err != nil {
		fmt.Fprintf(os.Stderr, "[enrollment] aviso: nao foi possivel reiniciar o servico DiscoveryAgent (%v); o convite sera processado na proxima inicializacao\n", err)
		return true, 0
	}
	fmt.Fprintln(os.Stderr, "[enrollment] convite entregue ao servico DiscoveryAgent; o vinculo sera processado na inicializacao")
	return true, 0
}

// deliverPendingEnrollment grava o convite pendente e o caminho do .dagent
// original (quando houver) para o serviço consumir.
func deliverPendingEnrollment(parsed enrollment.ParsedInvite) error {
	if err := enrollment.WritePendingInvite(enrollment.DefaultPendingPath(), parsed.Code(), parsed.SourceFile); err != nil {
		return fmt.Errorf("gravar convite pendente: %w", err)
	}
	return nil
}
