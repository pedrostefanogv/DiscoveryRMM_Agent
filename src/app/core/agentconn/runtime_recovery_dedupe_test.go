package agentconn

import "testing"

// Recovery NÃO pode virar resultado terminal no dedupe, pela mesma razão do
// descomissionamento: o handler responde exitCode=0 ANTES de o serviço
// reiniciar. Se o reinício falhar (spawn recusado, serviço não sobe), um
// sucesso cacheado faria a reentrega apenas republicar "ok" e o operador
// ficaria com a máquina em estado limpo mas SEM serviço rodando.
func TestShouldCacheCommandResult_RecoveryNuncaEhTerminal(t *testing.T) {
	cases := []struct {
		name     string
		cmdType  string
		exitCode int
		want     bool
	}{
		{"recovery com sucesso nao e terminal (restart e assincrono)", agentRecoveryWireType, 0, false},
		{"recovery com falha precisa poder tentar de novo", agentRecoveryWireType, 1, false},
		{"recovery com payload invalido tambem reexecuta", agentRecoveryWireType, 2, false},
		{"descomissionamento segue nao-terminal", agentDecommissionWireType, 0, false},
		{"outro comando com sucesso continua terminal", "softwareuninstall", 0, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldCacheCommandResult(tc.cmdType, tc.exitCode); got != tc.want {
				t.Fatalf("shouldCacheCommandResult(%q, %d) = %v, queria %v", tc.cmdType, tc.exitCode, got, tc.want)
			}
		})
	}
}

// Recovery NÃO é comando de energia: o handler responde rápido, o ack acontece
// normalmente e NÃO deve haver confirmação antecipada (que existe para o reboot
// não gerar laço de reentregas). Se Recovery entrasse nesta lista, o resultado
// final deixaria de corrigir o estado no servidor.
func TestIsPowerActionWireType_RecoveryNaoEhEnergia(t *testing.T) {
	if isPowerActionWireType(agentRecoveryWireType) {
		t.Fatal("recovery nao pode ser tratado como comando de energia (sem confirmacao antecipada)")
	}
	// Guarda de regressão: os comandos de energia reais continuam na lista.
	for _, cmdType := range []string{"restart", "reboot", "shutdown", "poweraction"} {
		if !isPowerActionWireType(cmdType) {
			t.Fatalf("%q deveria continuar sendo comando de energia", cmdType)
		}
	}
}

// O wire value precisa casar com o que a API envia e com o que a camada app
// reconhece — um typo aqui deixaria o comando cair no fallback de "tipo
// desconhecido" sem nenhum erro visível.
func TestRecoveryWireTypeValorCanonico(t *testing.T) {
	if agentRecoveryWireType != "recovery" {
		t.Fatalf("wire value do recovery = %q, queria \"recovery\"", agentRecoveryWireType)
	}
}

// A reentrega do Recovery PRECISA reexecutar (mesmo mecanismo do decommission).
func TestReleaseCommandDedupePermiteReentregaDoRecovery(t *testing.T) {
	var deleted []string
	r := NewRuntime(Options{
		DeleteCommandDedupe: func(key string) error {
			deleted = append(deleted, key)
			return nil
		},
	})

	key := agentCommandDedupeKey(natsCommandEnvelope{CommandID: "cmd-recovery"})
	if _, shouldExecute := r.reserveFanoutDispatch(key, commandAgentDedupeTTL); !shouldExecute {
		t.Fatal("primeira entrega deve executar")
	}
	if _, shouldExecute := r.reserveFanoutDispatch(key, commandAgentDedupeTTL); shouldExecute {
		t.Fatal("reentrega durante a execucao nao pode reexecutar")
	}

	r.releaseCommandDedupe(key)
	if len(deleted) != 1 || deleted[0] != key {
		t.Fatalf("a copia persistida deve ser removida, veio %+v", deleted)
	}
	if _, shouldExecute := r.reserveFanoutDispatch(key, commandAgentDedupeTTL); !shouldExecute {
		t.Fatal("apos liberar o dedupe a reentrega PRECISA reexecutar o recovery")
	}
}
