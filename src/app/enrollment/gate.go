package enrollment

import "sync"

// registrationGate serializa TODOS os caminhos de registro dentro do processo
// (convite/arquivo/URI, bootstrap legado e zero-touch). O lock persistente so
// nasce depois do commit; sem esta secao critica, o zero-touch poderia iniciar
// enquanto o POST do convite ainda esta em andamento e criar um segundo agente.
var registrationGate sync.Mutex

// AcquireRegistrationGate bloqueia ate obter a exclusao mutua de registro e
// devolve a funcao de liberacao. Quem chama deve revalidar o lock persistente
// DEPOIS de obter o gate, pois outro fluxo pode te-lo gravado enquanto esperava.
func AcquireRegistrationGate() func() {
	registrationGate.Lock()
	return registrationGate.Unlock
}
