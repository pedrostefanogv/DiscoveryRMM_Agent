//go:build windows

package screen

import (
	"fmt"
	"log"
	"reflect"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"discovery/app/core/winui"
)

// ── Emenda das janelas do agente na captura GDI (só na tela física) ──
//
// Problema real (Win10/VM, DESKTOP-DH608V7): o Windows recusa TODOS os valores
// de SetWindowDisplayAffinity para a janela do banner com
// ERROR_NOT_ENOUGH_MEMORY (8) — não há compositor/GDI que isole a janela da
// captura. Sem afinidade, o cartão "Sessão remota em andamento" vazava para o
// stream do operador, embora a intenção seja que ele exista apenas na tela
// FÍSICA do usuário acessado. No Win11 o mesmo vale para o aviso da bandeja:
// ele é desenhado pelo explorer e não tem HWND nosso para receber afinidade
// (por isso o aviso virou janela própria, session_tray_balloon_windows.go).
//
// Solução: o próprio pipeline de captura contorna a área de TODAS as janelas
// registradas do agente (banner + aviso da bandeja, via registerBannerCapture/
// registerCapturaExtra).
//
//  1. Antes de cada BitBlt, o capturer pergunta a cada janela qual retângulo
//     está de fato visível (winui.VisibleRect — respeita WS_VISIBLE, o recorte
//     do cliente e a janela dona).
//  2. Dois modos de montagem do quadro (planoBannerMulti):
//     • Modo conservador (padrão, janela NÃO atravessa as duas bordas laterais):
//     um único BitBlt do quadro inteiro; em seguida a área de cada janela é
//     SOBRESCRITA com o quadro anterior (histórico de 1 quadro). O cartão nunca
//     chega ao viewer e a captura custa exatamente o mesmo que a original.
//     • Modo faixas (alguma janela atravessa as duas bordas laterais): copia só
//     as faixas acima/abaixo do intervalo de linhas coberto e completa o resto
//     com o quadro anterior. Aí o GDI copia menos pixels, mas o resultado
//     visível é o mesmo.
//  3. O buraco é sempre preenchido com o quadro anterior, nunca com preto: o
//     player continua recebendo 100% dos pixels (a área vem do passado) e não
//     há salto visível.
//
// A tela física NÃO é alterada em momento algum: nada de esconder/reexibir o
// cartão por frame (não pisca, não rouba foco, o SetTimer de refresh continua
// válido). A emenda não mexe no contrato de cor: as faixas vêm da mesma DIB
// section 32bpp (BGRA canônico) que o pipeline já consome.

var (
	// capturerAtual guarda o capturer GDI que está capturando agora (weak
	// referência: o pipeline é o dono do objeto). Serve para o banner saber se
	// vale a pena escolher a emenda em vez de depender de SetWindowDisplayAffinity.
	capturerAtualMu sync.Mutex
	capturerAtual   Capturer

	// bannerCaptureTarget guarda o HWND do banner ativo (0 = nenhum).
	bannerCaptureTarget atomic.Uintptr
	// capturaExtrasMu/capturaExtras guardam outras janelas do agente que também
	// precisam ficar fora do stream — hoje o aviso da bandeja
	// (session_tray_balloon). São cartões desenhados por NÓS justamente para
	// poderem ser emendados: o balloon do explorer não tem HWND nosso e vazava
	// para o stream no Win11.
	capturaExtrasMu sync.Mutex
	janelasExtras   []uintptr
	// bannerCapturePrimed liga a emenda: só quando já existe um quadro anterior
	// completo (o primeiro frame depois de registrar o banner é sempre inteiro).
	bannerCapturePrimed atomic.Bool
	// bannerModoDecidido indica que o banner ativo já escolheu como se esconder
	// da captura. O listener de troca de capturer só age depois disso — antes,
	// quem decide é o próprio NewSessionBanner (evita aplicar afinidade no meio
	// da criação da janela).
	bannerModoDecidido atomic.Bool

	// capturerGeracao invalida reavaliações pendentes: cada SetCapturerAtual
	// incrementa; o callback agendado só age se ainda for a última troca.
	capturerGeracao atomic.Uint64
	// reavaliarAtraso é o debounce da reavaliação (0 desliga — usado em teste).
	reavaliarAtraso = 250 * time.Millisecond

	// emendaConhecida guarda a capacidade do ÚLTIMO capturer criado no processo.
	// O banner nasce ANTES do capturer da sessão (manager.CreateSession), então
	// no instante da consulta o registry pode estar vazio; sem esta memória o
	// Win10 cairia sempre na escada do SetWindowDisplayAffinity (que falha com
	// errno=8) e o log diria "sem exclusão" mesmo com a emenda funcionando.
	emendaConhecida atomic.Bool

	// bannerCaptureMu serializa banner e captura: register/unregister não podem
	// trocar o alvo no meio de um AcquireNextFrame (o capturer tem um único dono,
	// mas o banner nasce e morre na thread da UI da sessão).
	bannerCaptureMu sync.Mutex
)

// registerBannerCapture marca hwnd como a janela a contornar na captura.
//
// O histórico NÃO é invalidado aqui de propósito: os cartões do agente (banner e
// aviso da bandeja) são mostrados depois e o invalidador é o
// registerCapturaExtra, chamado na hora de exibi-los. Invalidar no registro
// faria todo quadro depois de uma recriação de capturer cair no caminho caro.
func registerBannerCapture(hwnd uintptr) {
	bannerCaptureMu.Lock()
	bannerCaptureTarget.Store(hwnd)
	// Banner novo ainda NÃO decidiu o modo: o listener de troca de capturer não
	// pode agir no meio da criação (respawn com o processo já "quente").
	bannerModoDecidido.Store(false)
	bannerCaptureMu.Unlock()
	// O handle pode ter sido reciclado de um cartão anterior cuja máscara foi
	// descartada em vida: um cartão NOVO tem direito à máscara própria.
	esquecerMascaraDescartada(hwnd)
}

// unregisterBannerCapture desmarca hwnd (janela destruída / fim da sessão).
// Aceita tanto o banner quanto qualquer janela extra registrada.
func unregisterBannerCapture(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	bannerCaptureMu.Lock()
	if bannerCaptureTarget.Load() == hwnd {
		bannerCaptureTarget.Store(0)
		bannerCapturePrimed.Store(false)
		// Sem banner ativo não há modo a reavaliar na troca de capturer.
		bannerModoDecidido.Store(false)
	}
	bannerCaptureMu.Unlock()
	removerCapturaExtra(hwnd)
	removerMascara(hwnd)
}

// registerCapturaExtra registra uma janela do agente (além do banner) cuja área
// precisa sair do stream — hoje o aviso da bandeja.
//
// NÃO invalida o histórico de propósito: o quadro anterior foi capturado ANTES
// da janela aparecer, então ele é justamente o conteúdo limpo que a emenda
// precisa para cobrir a área desde o primeiro quadro (sem flash de 1 frame).
// Invalidar faria o quadro seguinte ir inteiro (com a janela) para o stream.
func registerCapturaExtra(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	capturaExtrasMu.Lock()
	for _, atual := range janelasExtras {
		if atual == hwnd {
			capturaExtrasMu.Unlock()
			return
		}
	}
	janelasExtras = append(janelasExtras, hwnd)
	capturaExtrasMu.Unlock()
}

// removerCapturaExtra tira a janela da lista de exclusão (idempotente).
func removerCapturaExtra(hwnd uintptr) {
	capturaExtrasMu.Lock()
	defer capturaExtrasMu.Unlock()
	for i, atual := range janelasExtras {
		if atual == hwnd {
			janelasExtras = append(janelasExtras[:i], janelasExtras[i+1:]...)
			return
		}
	}
}

// capturaExtras devolve uma cópia da lista de janelas extras (fora do lock).
func capturaExtras() []uintptr {
	capturaExtrasMu.Lock()
	defer capturaExtrasMu.Unlock()
	if len(janelasExtras) == 0 {
		return nil
	}
	out := make([]uintptr, len(janelasExtras))
	copy(out, janelasExtras)
	return out
}

// ── Máscara de região: o quadro limpo anterior ao cartão ──
//
// A emenda do GDI (acima) só existe porque o capturer GDI monta o quadro a
// partir do BitBlt e pode preencher o buraco com o quadro anterior. O DXGI
// (Desktop Duplication) não dá esse controle: o frame chega pronto do
// compositor e, com WDA_EXCLUDEFROMCAPTURE/WDA_MONITOR, a área do cartão vem
// PRETA — o operador via um retângulo preto no topo da tela (regressão de
// 2026-11-03, máquina com GPU onde o capturer é go-d3d/DXGI).
//
// Solução: guardar, ANTES de o cartão aparecer, os pixels da área dele na tela
// física (BitBlt de uma DIB pequena) e reescrever essa área em TODO frame, de
// QUALQUER capturer. O cartão continua 100% visível na tela física e o stream
// recebe o conteúdo que estava ali antes dele — sem preto e sem o cartão.
//
// O conteúdo da região fica congelado enquanto o cartão existir (mesmo
// comportamento da emenda do GDI). Ao fechar o cartão a máscara é descartada e
// a área volta a ser capturada ao vivo.

// mascaraRegiao guarda os pixels da área de uma janela do agente, lidos antes
// de ela ser exibida. `ativa` controla se a máscara entra no frame. Ela fica
// ATIVA sempre que a captura funcionou, inclusive no modo
// WDA_EXCLUDEFROMCAPTURE: o Desktop Duplication (DXGI) IGNORA a afinidade, então
// sem a máscara o cartão apareceria no viewer (medido em
// banner_exclusion_capture_windows_test.go).
type mascaraRegiao struct {
	hwnd  uintptr
	rect  winui.Rect // coordenadas físicas do desktop virtual
	px    []byte     // BGRA top-down, rect.W*4 por linha
	ativa bool
	// falhasConsecutivas conta refreshes seguidos que não conseguiram capturar
	// conteúdo ao vivo. Depois de mascaraFalhasParaDescartar o refresh descarta a
	// máscara em vez de manter o quadro congelado para sempre (rede de segurança
	// contra fantasma permanente em casos não previstos).
	falhasConsecutivas int

	// versao identifica a GERAÇÃO do conteúdo de px. Incrementada a cada troca
	// do buffer de pixels (copy-on-write do refresh). O cache do patcher usa
	// este contador — e não o endereço do slice — porque o alocador reusa
	// endereços de buffers do mesmo tamanho, que é exatamente o caso do refresh.
	// Endereço reusado com contador seria invisível ao cache (snapshot obsoleto);
	// com o contador a troca é sempre detectada.
	versao uint64
}

// mascaraMaxPixels limita a área da máscara (4 MP ≈ 16 MB de BGRA). O banner
// tem ~620x68; o teto existe só como defesa contra handle reciclado.
const mascaraMaxPixels = 4_000_000

var (
	mascarasMu sync.Mutex
	mascaras   = map[uintptr]*mascaraRegiao{}
	// mascaraVisivel diz se o cartão ainda está na tela. Var para os testes
	// poderem usar HWNDs sintéticos (sem janela real).
	mascaraVisivel = func(hwnd uintptr) bool {
		_, ok := winui.VisibleRect(hwnd)
		return ok
	}

	// ── Cache do snapshot do patcher (Fase 3 da otimização do acesso remoto) ──
	//
	// PatchFrameBannerAt roda EM TODO FRAME do stream de tela. A versão
	// anterior montava um []mascaraSnapshot novo (make + append) e pegava
	// mascarasMu a cada frame — alocação e contenção de lock no caminho mais
	// quente do pipeline, mesmo quando NÃO havia cartão nenhum na tela.
	//
	// Aqui o snapshot é montado UMA vez por mudança do conjunto de máscaras e
	// reutilizado enquanto o estado não muda. A validade é decidida por
	// fingerprintDoMapaMascaras (abaixo), que deriva um identificador do ESTADO
	// REAL do mapa a cada frame.
	//
	// Por que fingerprint, e não um contador incrementado nas mutações: o mapa é
	// mexido de vários lugares (captura, remoção, refresh). Um único caminho
	// esquecido deixaria o patcher com um snapshot obsoleto — e snapshot
	// obsoleto aqui significa o cartão do operador VAZANDO para o stream, o pior
	// modo de falha deste arquivo. Derivar o identificador do conteúdo elimina
	// essa classe de erro por construção.
	//
	// Nota de segurança: mascaraSnapshot guarda o cabeçalho do slice de pixels,
	// e o refresh troca esse slice inteiro (copy-on-write). Um snapshot antigo
	// segue lendo um buffer imutável — nunca corrompe; no pior caso mostra um
	// frame de atraso, o mesmo comportamento do código anterior.
	mascaraGeracaoDetectada uint64
	mascaraSnapMu           sync.Mutex
	// mascaraSnapCache é o snapshot PUBLICADO no momento — imutável após a
	// publicação (nunca escrito de novo; a reconstrução aloca array novo).
	mascaraSnapCache []mascaraSnapshot
	mascaraSnapInit  bool
)

// fingerprintDoMapaMascaras deriva um identificador do estado ATUAL do mapa de
// máscaras. DEVE ser chamada com mascarasMu em mãos.
//
// Por que fingerprint e não um contador incrementado nas mutações: o mapa é
// mexido de vários lugares (captura, remoção, refresh, testes). Exigir que todo
// chamador lembre de incrementar um contador é frágil — um único caminho
// esquecido deixa o patcher com um snapshot obsoleto, o que significa o cartão
// do operador VAZANDO para o stream (o pior modo de falha deste arquivo).
// Derivar o identificador do próprio conteúdo elimina essa classe de erro:
// qualquer mutação, de qualquer chamador, muda o fingerprint.
//
// O que entra no fingerprint: hwnd, retângulo, flag ativa, tamanho do buffer,
// o ENDEREÇO do slice de pixels E um CONTADOR DE VERSÃO (mascaraRegiao.versao).
//
// Por que os DOIS, e não um só — cada um cobre a falha do outro:
//
//   - ENDEREÇO sozinho falha por REUSO DO ALOCADOR: o refresh troca o buffer a
//     cada ciclo e o alocador reusa endereços de buffers do mesmo tamanho (que é
//     exatamente o caso do refresh: mesma faixa, mesmo tamanho). Endereço
//     reusado -> fingerprint inalterado -> snapshot obsoleto -> cartão do
//     operador vazando para o stream.
//
//   - VERSÃO sozinha falha por DISCIPLINA DO CHAMADOR: depende de todo caminho
//     que troque `px` lembrar de incrementar. Um caminho esquecido (código novo,
//     teste, refactor) deixa o cache obsoleto em silêncio.
//
// Com os dois, qualquer troca de buffer altera o endereço OU a versão (na
// prática, os dois), e o cache só sobrevive quando NADA mudou de fato.
func fingerprintDoMapaMascaras() uint64 {
	// FNV-1a sobre os campos que o patcher usa.
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	mix := func(v uint64) {
		for i := 0; i < 8; i++ {
			h ^= v & 0xFF
			h *= prime64
			v >>= 8
		}
	}
	mix(uint64(len(mascaras)))
	for _, m := range mascaras {
		if m == nil {
			continue
		}
		mix(uint64(m.hwnd))
		mix(uint64(uint32(m.rect.X)))
		mix(uint64(uint32(m.rect.Y)))
		mix(uint64(uint32(m.rect.W)))
		mix(uint64(uint32(m.rect.H)))
		if m.ativa {
			mix(1)
		} else {
			mix(2)
		}
		mix(uint64(len(m.px)))
		// Endereço do buffer: pega trocas que o chamador esqueceu de versionar.
		if len(m.px) > 0 {
			mix(uint64(uintptr(unsafe.Pointer(&m.px[0]))))
		}
		// Versão do conteúdo: pega reuso de endereço pelo alocador.
		mix(m.versao)
	}
	return h
}

// snapshotMascaras devolve a lista imutável de máscaras ATIVAS para o patcher.
//
// Reutiliza o cache entre frames: só RECONSTRÓI o slice quando o fingerprint do
// mapa muda. O que se economiza por frame não é o lock (o fingerprint é lido sob
// mascarasMu a cada frame, porque é preciso ler o mapa para saber se mudou), e
// sim a ALOCAÇÃO: a versão anterior fazia make + append de um slice novo em todo
// frame, o que gerava pressão de GC constante durante a sessão inteira.
//
// Sem máscaras ativas o resultado é vazio e o caller sai imediatamente — é o
// caso da esmagadora maioria dos frames (o cartão do agente só existe enquanto
// há uma sessão de suporte com o aviso visível).
func snapshotMascaras() []mascaraSnapshot {
	mascaraSnapMu.Lock()
	defer mascaraSnapMu.Unlock()

	mascarasMu.Lock()
	fp := fingerprintDoMapaMascaras()
	if mascaraSnapInit && fp == mascaraGeracaoDetectada {
		// Nada mudou desde o último frame: devolve o snapshot já montado.
		// Este é o caminho quente (todo frame de toda sessão de tela).
		//
		// Custo do caminho cacheado: o fingerprint (O(nº de máscaras), tipicamente
		// 1-2) — contra um make + append de slice por frame na versão anterior.
		lista := mascaraSnapCache
		mascarasMu.Unlock()
		return lista
	}

	// Reconstrução: aloca um ARRAY NOVO, sempre.
	//
	// POR QUE NÃO reutilizar o array do cache anterior (a versão intermediária
	// desta função fazia mascaraSnapCache[:0] + append): o slice devolvido ESCAPA
	// daqui — o patcher itera-o FORA do lock. Pode haver MAIS DE UMA sessão de
	// tela simultânea (teto por kind = 5 no servidor), cada uma com seu loop de
	// captura chamando snapshotMascaras. Se A está iterando o array enquanto B
	// reconstrói sobre ele (append reescreve elemento a elemento), A lê uma
	// MISTURA de duas gerações — corrida de dados no sentido do Go memory model
	// e, no pior caso prático, A patcheia o retângulo da máscara X com os pixels
	// da máscara Y. Array imutável por geração elimina a classe inteira: quem já
	// tem um snapshot continua lendo o seu, que ninguém mais escreve.
	lista := make([]mascaraSnapshot, 0, len(mascaras))
	for _, m := range mascaras {
		if m.ativa {
			lista = append(lista, mascaraSnapshot{hwnd: m.hwnd, rect: m.rect, px: m.px})
		}
	}
	mascarasMu.Unlock()

	mascaraSnapCache = lista
	mascaraGeracaoDetectada = fp
	mascaraSnapInit = true
	return lista
}

// capturarMascaraRegiao lê os pixels da área da janela na tela física e guarda
// como máscara. DEVE ser chamada com a janela ainda NÃO visível (antes de
// ShowWindow): é isso que garante que a máscara contenha o conteúdo de baixo,
// não o próprio cartão.
func capturarMascaraRegiao(hwnd uintptr) error {
	rect, ok := winui.WindowRect(hwnd)
	if !ok {
		return fmt.Errorf("janela sem retângulo válido")
	}
	// Defensivo: área absurda é sinal de handle reciclado — e um teto de pixels
	// evita alocação gigante (a DIB é W*H*4 bytes).
	if rect.W <= 0 || rect.H <= 0 || rect.W*rect.H > mascaraMaxPixels {
		return fmt.Errorf("área da janela inválida (%dx%d)", rect.W, rect.H)
	}
	// ── As duas travas que impedem a máscara de conter o PRÓPRIO CARTÃO ──
	//
	// O BitBlt abaixo lê a tela FÍSICA. Se o cartão já estiver desenhado nela, o
	// que for gravado como "conteúdo de baixo" é o próprio cartão — e o pipeline
	// o reescreve em TODO frame, vazando-o para o operador. Como o cartão é o
	// dado mais sensível da sessão (nome do operador), a checagem é dupla e as
	// duas precisam passar:
	//
	// 1. A janela tem de estar OCULTA agora. É a garantia REAL da invariante
	//    "capturar antes do ShowWindow" que o comentário desta função sempre
	//    afirmou — antes ele afirmava sem que nada no código verificasse. Como
	//    IsWindowVisible é consultado no INSTANTE da captura, a checagem vale
	//    mesmo que um chamador futuro reative a máscara de um cartão em tela.
	// 2. A janela não pode ter tido a máscara descartada em vida (ver
	//    removerMascara). Um descarte significa que o refresh já desistiu de
	//    manter aquela área viva; recapturar por outro caminho reabriria o
	//    buraco que o descarte fechou.
	//
	// A ordem importa para o diagnóstico: a visibilidade é a causa mais provável
	// (e mais fácil de entender no log) quando alguém tentar recapturar com o
	// cartão na tela.
	if visivel, _, _ := procIsWindowVisible.Call(hwnd); visivel != 0 {
		return fmt.Errorf("janela já visível: a captura leria o próprio cartão")
	}
	if mascaraFoiDescartada(hwnd) {
		return fmt.Errorf("máscara já descartada para esta janela (recaptura reabriria o fantasma)")
	}
	px, err := lerPixelsTelaRegiaoEstavel(rect)
	if err != nil {
		return err
	}
	// BitBlt que devolve tudo preto costuma ser captura bloqueada (UAC/lock,
	// overlay de vídeo). Usar essa máscara pintaria um retângulo PRETO no stream
	// — exatamente o sintoma que ela veio corrigir. MAS uma área escura legítima
	// (app de fundo preto, vídeo, tema escuro) também é "toda preta": para não
	// jogar o banner no recuo preto sem necessidade, sonda uma faixa fora da
	// janela; se a tela toda estiver preta é bloqueio, se só a área for preta é
	// conteúdo legítimo e a máscara é aceita.
	if regiaoTodaPreta(px) && telaTambemPreta(rect) {
		return fmt.Errorf("captura da máscara saiu toda preta (tela bloqueada?)")
	}
	mascarasMu.Lock()
	mascaras[hwnd] = &mascaraRegiao{hwnd: hwnd, rect: rect, px: px}
	mascarasMu.Unlock()
	return nil
}

// mascaraSeedTentativasBranca/mascaraSeedEsperaBranca definem a tolerância da
// captura da máscara a um desktop ainda NÃO PINTADO. No início de uma sessão
// (VM recém-acessada, logon em curso, console retomado) a tela física pode
// estar branca por inteiro por 1-2s antes de o compositor desenhar o wallpaper.
// Capturar a máscara NESSA janela congela o branco na região do cartão — o
// "retângulo branco bugado" que o operador vê no visualizador por toda a
// sessão, porque a máscara é reescrita em TODO frame.
const (
	mascaraSeedTentativasBranca = 5
	mascaraSeedEsperaBranca     = 250 * time.Millisecond
)

// lerPixelsTelaRegiaoEstavel lê os pixels da região tolerando esse instante de
// carga: quando a região E a sonda externa estão todas brancas, re-ler a cada
// 250ms até o desktop pintar (ou esgotar as tentativas). Se a tela for
// legitimamente branca (app em tela cheia), a última leitura é aceita — o
// conteúdo de baixo realmente é branco. A captura preta bloqueada continua
// sendo tratada pelo chamador (regiaoTodaPreta/telaTambemPreta).
func lerPixelsTelaRegiaoEstavel(rect winui.Rect) ([]byte, error) {
	px, err := lerPixelsTela(rect)
	if err != nil {
		return nil, err
	}
	if !regiaoTodaBranca(px) || !telaTambemBranca(rect) {
		return px, nil
	}
	for tentativa := 0; tentativa < mascaraSeedTentativasBranca; tentativa++ {
		time.Sleep(mascaraSeedEsperaBranca)
		novo, errNovo := lerPixelsTela(rect)
		if errNovo != nil {
			// Uma leitura que funcionou vale mais que abortar a máscara por
			// uma falha transitória: mantém a primeira.
			return px, nil
		}
		px = novo
		if !regiaoTodaBranca(px) || !telaTambemBranca(rect) {
			break
		}
	}
	return px, nil
}

// lerPixelsTela é var (padrão de injeção do pacote): o caminho BitBlt do
// refresh (banner_mask_refresh_windows.go) fica testável com leitura fake.
// Valor de produção: lerPixelsTelaWin32.
var lerPixelsTela = lerPixelsTelaWin32

// lerPixelsTelaWin32 copia os pixels de uma região da tela física para um
// buffer BGRA top-down. Usa DIB section (pixels em memória de sistema) para
// não depender de GetDIBits, que já falhou em campo (ver capturer_gdi.go).
func lerPixelsTelaWin32(r winui.Rect) ([]byte, error) {
	if r.Empty() {
		return nil, fmt.Errorf("região vazia")
	}
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, fmt.Errorf("GetDC falhou")
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC falhou")
	}
	defer procDeleteDC.Call(memDC)

	// BITMAPINFO de 40 bytes, biHeight negativo = top-down (mesma ordem do
	// Frame entregue ao pipeline).
	var bi [40]byte
	bi[0] = 40
	*(*int32)(unsafe.Pointer(&bi[4])) = int32(r.W)
	*(*int32)(unsafe.Pointer(&bi[8])) = -int32(r.H)
	*(*uint16)(unsafe.Pointer(&bi[12])) = 1
	*(*uint16)(unsafe.Pointer(&bi[14])) = 32
	*(*uint32)(unsafe.Pointer(&bi[16])) = BI_RGB

	var bits unsafe.Pointer
	hbm, _, _ := procCreateDIBSection.Call(
		screenDC,
		uintptr(unsafe.Pointer(&bi[0])),
		DIB_RGB_COLORS,
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	if hbm == 0 || bits == nil {
		return nil, fmt.Errorf("CreateDIBSection falhou (%dx%d)", r.W, r.H)
	}
	prev, _, _ := procSelectObject.Call(memDC, hbm)
	ret, _, _ := procBitBlt.Call(
		memDC, 0, 0,
		uintptr(r.W), uintptr(r.H),
		screenDC, uintptr(r.X), uintptr(r.Y),
		SRCCOPY,
	)
	procGdiFlush.Call()
	out := make([]byte, r.W*r.H*4)
	if ret != 0 {
		copy(out, unsafe.Slice((*byte)(bits), len(out)))
	}
	procSelectObject.Call(memDC, prev)
	procDeleteObject.Call(hbm)
	if ret == 0 {
		return nil, fmt.Errorf("BitBlt da máscara falhou (%dx%d em %d,%d)", r.W, r.H, r.X, r.Y)
	}
	return out, nil
}

// removerMascara descarta a máscara de uma janela (idempotente).
//
// POR QUE UMA MÁSCARA DESCARTADA NÃO PODE VOLTAR: quem descarta (o refresh, ao
// achar a faixa do cartão parcialmente coberta, ou ao esgotar as falhas de
// captura) o faz justamente porque não consegue mais manter aquela área com
// conteúdo vivo. Recapturar depois seria lido da tela FÍSICA — onde o cartão
// está desenhado — e a máscara passaria a conter o PRÓPRIO CARTÃO, que então
// seria reescrito em todo frame: o cartão vazando para o operador. A área volta
// a ser capturada ao vivo e, sem máscara, quem protege o stream é a escada de
// afinidade (garantirProtecaoSemMascara/applyDisplayAffinity) e a emenda do
// capturer GDI. Por isso existe o registro de descartadas abaixo.
func removerMascara(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	mascarasMu.Lock()
	delete(mascaras, hwnd)
	restantes := len(mascaras)
	mascarasMu.Unlock()
	marcarMascaraDescartada(hwnd)
	if restantes == 0 {
		// Sem máscara não há o que atualizar: encerra o loop de refresh.
		pararRefreshMascaras()
	}
	// Último passo, e FORA de todos os locks: o hook pode chamar
	// SetWindowDisplayAffinity (e, no futuro, capturar) — segurar mascarasMu
	// aqui travaria o patcher por frame e poderia deadlockar.
	//
	// O retorno (modo efetivo) é ignorado de propósito: ver o comentário da var.
	if aoDescartarMascara != nil {
		_ = aoDescartarMascara(hwnd)
	}
}

// aoDescartarMascara é chamado DEPOIS que uma máscara é descartada em runtime.
//
// Existe para o recuo de afinidade: sem máscara, a área do cartão volta a ser
// capturada ao vivo e o Desktop Duplication (que ignora o WDA) mostraria o
// cartão no stream. session_banner_windows.go preenche este hook com
// reaplicarProtecaoAposDescarteMascara, que rebaixa a janela para WDA_MONITOR
// (área preta) quando não há emenda do capturer. Nil = nenhum tratamento.
//
// POR QUE O HOOK DEVOLVE bannerCaptureMode E AQUI O RETORNO É IGNORADO: o modo
// efetivo (EXCLUDE mantido, MONITOR aplicado, ou nada) só é conhecido por quem
// conhece a escada de afinidade — isto é, pelo preenchedor do hook, que também é
// quem LOGa esse valor no ponto em que a informação nasce. Devolver o modo e não
// usá-lo aqui mantém este arquivo alheio à escada de afinidade: o descarte só
// precisa notificar "esta janela perdeu a máscara", e o que fazer com isso é
// decisão de session_banner_windows.go.
var aoDescartarMascara func(hwnd uintptr) bannerCaptureMode

// podeDescartarMascara é consultado ANTES de descartar uma máscara em runtime
// (falhas consecutivas de refresh, cobertura parcial). Descartar devolve a
// área à captura ao vivo — e, quando NÃO há proteção alternativa (emenda do
// capturer GDI ou recuo de afinidade para WDA_MONITOR), o cartão APARECE no
// stream com o nome do operador. Nesse caso o descarte é RECUSADO e a máscara
// congelada é mantida: vazamento > fantasma. Nil = decide o chamador (comporta-
// mento antigo).
var podeDescartarMascara func(hwnd uintptr) bool

// descarteRecusadoLog deduplica o log do descarte recusado (por janela): sem
// isso o refresh recusaria o descarte a cada ciclo e inundaria o log.
var (
	descarteRecusadoMu   sync.Mutex
	descarteRecusadoLoga = map[uintptr]bool{}
)

// logarDescarteRecusado registra o motivo do descarte recusado uma única vez
// por janela (e de novo quando o motivo muda — simplificação: só a 1ª vez).
func logarDescarteRecusado(hwnd uintptr, motivo string) {
	descarteRecusadoMu.Lock()
	primeiro := !descarteRecusadoLoga[hwnd]
	descarteRecusadoLoga[hwnd] = true
	descarteRecusadoMu.Unlock()
	if primeiro {
		log.Printf("[session-banner] descarte da máscara recusado (%s) — sem proteção alternativa, mantendo o quadro congelado (privacidade > fantasma)", motivo)
	}
}

// mascarasDescartadas guarda os HWNDs cuja máscara foi DESCARTADA em vida (não
// removida por fim de sessão). É um conjunto pequeno (um por cartão do agente) e
// serve de trava de segurança para capturarMascaraRegiao: sem ela, uma segunda
// captura da MESMA janela — que já está na tela, com o cartão pintado — gravaria
// o cartão dentro da máscara e o pipeline o reescreveria em todo frame.
var (
	mascarasDescartadasMu sync.Mutex
	mascarasDescartadas   = map[uintptr]bool{}
)

func marcarMascaraDescartada(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	mascarasDescartadasMu.Lock()
	mascarasDescartadas[hwnd] = true
	mascarasDescartadasMu.Unlock()
}

func mascaraFoiDescartada(hwnd uintptr) bool {
	mascarasDescartadasMu.Lock()
	defer mascarasDescartadasMu.Unlock()
	return mascarasDescartadas[hwnd]
}

// esquecerMascaraDescartada libera a trava quando a janela é REGISTRADA de novo
// (registerBannerCapture). O Windows recicla HWNDs: sem o esquecimento, um
// cartão novo que herdasse o handle de um cartão antigo nasceria sem máscara e
// cairia na escada de afinidade — degradação gratuita e difícil de diagnosticar.
func esquecerMascaraDescartada(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	mascarasDescartadasMu.Lock()
	delete(mascarasDescartadas, hwnd)
	mascarasDescartadasMu.Unlock()
}

// RegionMaskAvailable informa se existe máscara ATIVA pronta para reescrever a
// área de algum cartão do agente no frame. A máscara fica ativa sempre que foi
// capturada (o Desktop Duplication ignora o WDA — ver mascaraAtivaPara em
// session_banner_windows.go).
func RegionMaskAvailable() bool {
	mascarasMu.Lock()
	defer mascarasMu.Unlock()
	for _, m := range mascaras {
		if m.ativa {
			return true
		}
	}
	return false
}

// telaTambemPreta sonda uma faixa FORA da área do cartão para distinguir
// captura bloqueada (tela inteira preta) de área escura legítima (app/vídeo de
// fundo preto). Sem sonda confiável devolve true (comportamento conservador).
func telaTambemPreta(area winui.Rect) bool {
	return telaSondaUniforme(area, false)
}

// telaTambemBranca é o espelho do telaTambemPreta para BRANCO: a tela toda
// branca no instante da sessão é o sinal do desktop ainda não pintado (e não
// necessariamente conteúdo legítimo) — ver lerPixelsTelaRegiaoEstavel.
func telaTambemBranca(area winui.Rect) bool {
	return telaSondaUniforme(area, true)
}

// telaSondaUniforme sonda uma faixa fora da área informada e devolve se ela é
// toda preta (branca=false) ou toda branca (branca=true).
func telaSondaUniforme(area winui.Rect, branca bool) bool {
	sonda := winui.Rect{X: 0, Y: 0, W: 480, H: 270}
	if !sonda.Intersect(area).Empty() {
		if area.Y >= 278 {
			sonda = winui.Rect{X: area.X, Y: area.Y - 278, W: 480, H: 270}
		} else {
			sonda = winui.Rect{X: area.X, Y: area.Bottom() + 8, W: 480, H: 270}
		}
	}
	px, err := lerPixelsTela(sonda)
	if err != nil {
		return true
	}
	if branca {
		return regiaoTodaBranca(px)
	}
	return regiaoTodaPreta(px)
}

// regiaoTodaPreta informa se o buffer é totalmente preto (amostragem).
func regiaoTodaPreta(px []byte) bool {
	return regiaoTodaCorUnica(px, 0, 0, 0)
}

// regiaoTodaBranca informa se o buffer é totalmente branco (amostragem). É o
// sinal de "desktop ainda não pintou" no início de uma sessão — o caso que
// congelava o retângulo branco bugado na região do cartão.
func regiaoTodaBranca(px []byte) bool {
	return regiaoTodaCorUnica(px, 0xFF, 0xFF, 0xFF)
}

// regiaoTodaCorUnica informa se o buffer tem RGB único (amostragem).
func regiaoTodaCorUnica(px []byte, b, g, r byte) bool {
	if len(px) < 4 {
		return true
	}
	passo := len(px) / 4 / 1024
	if passo < 1 {
		passo = 1
	}
	for i := 0; i+3 < len(px); i += passo * 4 {
		if px[i] != b || px[i+1] != g || px[i+2] != r {
			return false
		}
	}
	return true
}

// mascaraDisponivel informa se ESTA janela tem máscara capturada. Diferente de
// RegionMaskAvailable (qualquer janela), é o que o banner precisa consultar: a
// máscara do aviso da bandeja não protege a área do banner.
func mascaraDisponivel(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	mascarasMu.Lock()
	defer mascarasMu.Unlock()
	_, ok := mascaras[hwnd]
	return ok
}

// emendaDoCapturerDisponivel informa se o capturer ATIVO contorna a região por
// conta própria (hoje só o GDI), sem depender de máscara.
func emendaDoCapturerDisponivel() bool {
	capturerAtualMu.Lock()
	atual := capturerAtual
	capturerAtualMu.Unlock()
	if atual != nil && !capturerNulo(atual) {
		return capturerSupportsBannerPatching(atual)
	}
	// Sem capturer ativo agora (banner criado antes do capturer da sessão):
	// usa a capacidade do último capturer do processo.
	return emendaConhecida.Load()
}

// ativarMascara liga a aplicação da máscara no frame (idempotente).
//
// Se a máscara desta janela foi DESCARTADA em vida (ver removerMascara), a
// ativação solta a trava e tenta recapturar os pixels UMA vez: um cartão sem
// reescrita vaza para o operador.
//
// A recaptura NÃO depende da boa vontade do chamador — capturarMascaraRegiao
// recusa a captura quando a janela está VISÍVEL (checa IsWindowVisible no
// instante do BitBlt) e quando a trava de descarte está posta. Com a janela em
// tela, que é o caso em que a captura leria o próprio cartão, a recaptura falha,
// a trava é recolocada e a área segue protegida pela afinidade (ver
// aoDescartarMascara, o recuo de afinidade disparado no próprio descarte).
//
// Nota histórica: este comentário já disse que a recaptura servia ao "cartão
// reafirmado no topo pelo SetWindowPos do topmost, no timer de 1s". Isso é
// FALSO — reafirmarBannerTopmost só chama SetWindowPos e nunca reexibe a janela
// nem chama ativarMascara. A frase foi removida para não induzir a erro em campo.
// sem máscara e com afinidade indisponível ele vazaria para o operador. A
// recaptura aqui é legítima porque capturaMascaraRegiao exige a janela OCULTA,
// e o cartão acabou de voltar a ser ocultado (hideBannerFromCapture).
//
// Quando não há máscara nenhuma para o handle, nada acontece: quem protege o
// stream nesse caso é a afinidade (garantirProtecaoSemMascara).
func ativarMascara(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	if mascaraFoiDescartada(hwnd) {
		// Solta a trava e tenta recapturar. Se a janela NÃO estiver oculta (o caso
		// perigoso: o cartão já está pintado na tela) ou se a captura falhar, a
		// trava volta e a área segue sem máscara — protegida pela afinidade.
		esquecerMascaraDescartada(hwnd)
		if err := capturarMascaraRegiao(hwnd); err != nil {
			log.Printf("[session-banner] recaptura da máscara falhou (%v) — a área do cartão volta a depender da afinidade", err)
			marcarMascaraDescartada(hwnd)
		}
	}
	mascarasMu.Lock()
	ativou := false
	if m := mascaras[hwnd]; m != nil {
		m.ativa = true
		ativou = true
	}
	mascarasMu.Unlock()
	if ativou {
		// Conteúdo ao vivo atrás do cartão (PrintWindow), em vez de congelado.
		iniciarRefreshMascaras()
	}
}

// PatchFrameBanner reescreve, no frame, as áreas dos cartões do agente com a
// máscara capturada antes de eles aparecerem. É o equivalente DXGI da emenda do
// GDI: o cartão fica na tela física e o stream recebe o conteúdo de baixo.
//
// Só atua em frame BGRA 32bpp (o contrato do pipeline). Frame HDR
// (R16G16B16A16_FLOAT) é ignorado: a máscara é BGRA e converter aqui duplicaria
// o tone mapping. Em sessão HDR o pipeline chama PatchFrameBannerAt DEPOIS do
// tone mapping, passando a origem física guardada antes da conversão.
func PatchFrameBanner(frame *Frame) {
	if frame == nil {
		return
	}
	PatchFrameBannerAt(frame, frame.OriginX, frame.OriginY)
}

// PatchFrameBannerAt é PatchFrameBanner com a origem física EXPLÍCITA. Existe
// porque o tone mapping HDR (ToneMapHDRToSDR) recria o Frame e zera
// OriginX/OriginY: sem passar a origem original, a máscara cairia no canto
// errado em monitor secundário.
func PatchFrameBannerAt(frame *Frame, originX, originY int) {
	if frame == nil || frame.Width <= 0 || frame.Height <= 0 || len(frame.Data) == 0 {
		return
	}
	if frame.ColorSpace != 0 {
		return
	}
	stride := frame.Stride
	if stride <= 0 {
		stride = frame.Width * 4
	}
	if stride < frame.Width*4 {
		return
	}
	altura := len(frame.Data) / stride
	if altura > frame.Height {
		altura = frame.Height
	}
	if altura <= 0 {
		return
	}

	// Snapshot do patcher — CACHEADO por geração (ver snapshotMascaras).
	//
	// O refresh troca o slice de pixels por um novo (copy-on-write), então o
	// cabeçalho do slice guardado aqui continua apontando para um buffer
	// imutável: não há corrida entre a escrita do refresh e a leitura do frame.
	//
	// Sem máscaras ativas (o caso comum: só existe cartão quando há sessão de
	// suporte) isto devolve nil e a função sai antes de qualquer trabalho.
	lista := snapshotMascaras()
	if len(lista) == 0 {
		return
	}

	quadro := winui.Rect{X: originX, Y: originY, W: frame.Width, H: altura}
	for _, m := range lista {
		// Cartão oculto (fim de sessão, desktop bloqueado, janela escondida):
		// não reescreve nada — a área deve voltar a ser capturada ao vivo.
		if !mascaraVisivel(m.hwnd) {
			continue
		}
		inter := quadro.Intersect(m.rect)
		if inter.Empty() {
			continue
		}
		mx := inter.X - m.rect.X
		my := inter.Y - m.rect.Y
		fx := inter.X - originX
		fy := inter.Y - originY
		bytesLinha := inter.W * 4
		for y := 0; y < inter.H; y++ {
			offM := (my+y)*m.rect.W*4 + mx*4
			offF := (fy+y)*stride + fx*4
			if offM+bytesLinha > len(m.px) || offF+bytesLinha > len(frame.Data) {
				break
			}
			copy(frame.Data[offF:offF+bytesLinha], m.px[offM:offM+bytesLinha])
		}
	}
}

type d3d11Box struct {
	Left   uint32
	Top    uint32
	Front  uint32
	Right  uint32
	Bottom uint32
	Back   uint32
}

// patchGPUFrameBanner aplica as máscaras de banner ativas diretamente sobre a
// textura D3D11 (D3D11_USAGE_DEFAULT, B8G8R8A8_UNORM) via UpdateSubresource,
// mantendo o caminho zero-copy GPU ativo mesmo com banner local visível.
func patchGPUFrameBanner(d3dContext, gpuTex unsafe.Pointer, width, height, originX, originY int) {
	if d3dContext == nil || gpuTex == nil || width <= 0 || height <= 0 {
		return
	}
	lista := snapshotMascaras()
	if len(lista) == 0 {
		return
	}

	quadro := winui.Rect{X: originX, Y: originY, W: width, H: height}
	for _, m := range lista {
		if !mascaraVisivel(m.hwnd) {
			continue
		}
		inter := quadro.Intersect(m.rect)
		if inter.Empty() {
			continue
		}
		mx := inter.X - m.rect.X
		my := inter.Y - m.rect.Y
		fx := inter.X - originX
		fy := inter.Y - originY
		rowPitch := m.rect.W * 4
		offStart := my*rowPitch + mx*4
		lastRowEnd := (my+inter.H-1)*rowPitch + (mx+inter.W)*4
		if offStart < 0 || lastRowEnd > len(m.px) || offStart >= len(m.px) {
			continue
		}
		box := d3d11Box{
			Left:   uint32(fx),
			Top:    uint32(fy),
			Front:  0,
			Right:  uint32(fx + inter.W),
			Bottom: uint32(fy + inter.H),
			Back:   1,
		}
		comCall(d3dContext, slotCtxUpdateSubresource,
			uintptr(gpuTex),
			0,
			uintptr(unsafe.Pointer(&box)),
			uintptr(unsafe.Pointer(&m.px[offStart])),
			uintptr(rowPitch),
			0,
		)
	}
}

// mascaraSnapshot é uma cópia imutável do que o patcher precisa de uma máscara.
// O slice de pixels é trocado inteiro pelo refresh (copy-on-write), então este
// snapshot continua válido mesmo que a máscara seja atualizada no meio do frame.
type mascaraSnapshot struct {
	hwnd uintptr
	rect winui.Rect
	px   []byte
}

// PatchFrameBannerIfNeeded aplica a máscara apenas quando o capturer NÃO faz a
// emenda por conta própria. Hoje só o GDI contorna a região durante o BitBlt
// (SupportsBannerPatch); DXGI (go-d3d e manual) entrega o frame pronto e precisa
// desta reescrita.
func PatchFrameBannerIfNeeded(c Capturer, frame *Frame) {
	if frame == nil {
		return
	}
	PatchFrameBannerIfNeededAt(c, frame, frame.OriginX, frame.OriginY)
}

// PatchFrameBannerIfNeededAt é PatchFrameBannerIfNeeded com origem explícita
// (usado depois do tone mapping HDR, que zera OriginX/OriginY).
func PatchFrameBannerIfNeededAt(c Capturer, frame *Frame, originX, originY int) {
	if c != nil && capturerSupportsBannerPatching(c) {
		return
	}
	if na, ok := c.(NativeAffinityExcluder); ok && na.RespectsWindowDisplayAffinity() && bannerAffinityExcluded() {
		return
	}
	PatchFrameBannerAt(frame, originX, originY)
}

var bannerAffinityExcludedFlag atomic.Bool

func setBannerAffinityExcluded(excluded bool) {
	bannerAffinityExcludedFlag.Store(excluded)
}

func bannerAffinityExcluded() bool {
	return bannerAffinityExcludedFlag.Load()
}

// BannerDirtyRectsOnly retorna true quando todos os dirty rects informados
// estão contidos dentro da área do banner de sessão ativa (com margem de 2px),
// permitindo suprimir frames ociosos causados apenas pelo relógio do banner.
func BannerDirtyRectsOnly(rects []DirtyRect, originX, originY, width, height int) bool {
	if len(rects) == 0 {
		return false
	}
	hwnd := bannerCaptureTarget.Load()
	if hwnd == 0 {
		return false
	}
	br, ok := bannerRectScreen(hwnd, originX, originY, width, height)
	if !ok {
		return false
	}
	return rectsContainedInBanner(rects, br, width, height)
}

// BannerIntersectsRects retorna true quando algum dos rects informados
// intersecta o banner ou janelas extras registradas do agente.
func BannerIntersectsRects(rects []DirtyRect, originX, originY, width, height int) bool {
	if len(rects) == 0 {
		return true
	}
	var areas []winui.Rect
	if hwnd := bannerCaptureTarget.Load(); hwnd != 0 {
		if br, ok := bannerRectScreen(hwnd, originX, originY, width, height); ok {
			areas = append(areas, br)
		}
	}
	capturaExtrasMu.Lock()
	extras := append([]uintptr(nil), janelasExtras...)
	capturaExtrasMu.Unlock()
	for _, h := range extras {
		if er, ok := bannerRectScreen(h, originX, originY, width, height); ok {
			areas = append(areas, er)
		}
	}
	return rectsIntersectAny(rects, areas)
}

func rectsContainedInBanner(rects []DirtyRect, br winui.Rect, frameW, frameH int) bool {
	if len(rects) == 0 || br.Empty() {
		return false
	}
	padded := br.Inflate(2, 2).Intersect(winui.Rect{X: 0, Y: 0, W: frameW, H: frameH})
	if padded.Empty() {
		return false
	}
	for _, r := range rects {
		if r.Width <= 0 || r.Height <= 0 {
			continue
		}
		wr := winui.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}
		if !padded.ContainsRect(wr) {
			return false
		}
	}
	return true
}

func rectsIntersectAny(rects []DirtyRect, areas []winui.Rect) bool {
	if len(areas) == 0 || len(rects) == 0 {
		return false
	}
	for _, r := range rects {
		if r.Width <= 0 || r.Height <= 0 {
			continue
		}
		wr := winui.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}
		for _, a := range areas {
			if !wr.Intersect(a).Empty() {
				return true
			}
		}
	}
	return false
}

// CaptureExclusionSupported informa se o caminho de captura ATUAL sabe manter o
// banner fora do stream sem SetWindowDisplayAffinity. Nesse caso o banner
// prefere esse degrau: fica íntegro na tela física (o operador não vê o cartão,
// e o usuário local continua sabendo que está sendo acessado).
//
// Não basta haver um capturer construído: o pipeline pode descartar e recriar o
// capturer no meio da sessão (ver incidente GDI/DXGI em capturer_gdi.go), por
// isso a resposta considera apenas o capturer ATIVO no momento da consulta.
func CaptureExclusionSupported() bool {
	// Máscara de região pronta: o pipeline reescreve a área do cartão em
	// QUALQUER capturer (ver PatchFrameBannerIfNeeded). É o caminho preferido
	// porque não depende de SetWindowDisplayAffinity — que no DXGI deixa a área
	// PRETA no stream.
	if RegionMaskAvailable() {
		return true
	}
	return emendaDoCapturerDisponivel()
}

// SetCapturerAtual registra o capturer que o pipeline está usando (aceita nil
// quando ele é descartado). Vem do registry de capturers para não acoplar
// banner e pipeline.
func SetCapturerAtual(c Capturer) {
	if c != nil && !capturerNulo(c) {
		// Memoriza a capacidade antes de publicar: o banner pode consultar em
		// outra goroutine logo depois.
		emendaConhecida.Store(capturerSupportsBannerPatching(c))
	}
	capturerAtualMu.Lock()
	capturerAtual = c
	capturerAtualMu.Unlock()

	// Descarte (Close de capturer) não é troca: nada a reavaliar.
	if c == nil || capturerNulo(c) {
		return
	}
	// O capturer pode trocar no meio da sessão (fallback GDI↔DXGI, troca de
	// desktop, recriação por falha). O modo de exclusão do banner foi decidido
	// no nascimento; reavaliar aqui evita o cartão vazar VISÍVEL quando o
	// capturer novo não sabe emendar e nenhuma afinidade foi aplicada.
	//
	// DEBOUNCE: o registry é global e também recebe capturers TRANSITÓRIOS
	// (print de tela, calibração de ordem de canais). Reavaliar na hora faria o
	// fechamento de um print aplicar afinidade num banner que estava em modo
	// região. Só reavalia se este capturer continuar sendo o ativo depois do
	// atraso.
	geracao := capturerGeracao.Add(1)
	if reavaliarAtraso <= 0 {
		reavaliarBannerNoCapturer()
		return
	}
	time.AfterFunc(reavaliarAtraso, func() {
		if capturerGeracao.Load() != geracao {
			return
		}
		reavaliarBannerNoCapturer()
	})
}

// reavaliarBannerNoCapturer reaplica a escada de afinidade quando o capturer
// ativo muda e o banner ficaria sem proteção.
//
// Só age quando TODAS as condições valem:
//   - o banner já decidiu o modo (bannerModoDecidido);
//   - não existe máscara de região (a máscara vale para qualquer capturer);
//   - o capturer novo NÃO emenda por conta própria (DXGI);
//   - a janela está sem afinidade (WDA_NONE) — se já há EXCLUDE/MONITOR, nada a
//     fazer (e reaplicar EXCLUDE depois de MONITOR não é permitido pela API).
func reavaliarBannerNoCapturer() {
	if !bannerModoDecidido.Load() {
		return
	}
	hwnd := bannerCaptureTarget.Load()
	if hwnd == 0 || mascaraDisponivel(hwnd) {
		return
	}
	capturerAtualMu.Lock()
	atual := capturerAtual
	capturerAtualMu.Unlock()
	// Capturer descartado (Close) não é troca: não mexe na afinidade.
	if atual == nil || capturerNulo(atual) {
		return
	}
	if capturerSupportsBannerPatching(atual) {
		return
	}
	// Só reaplica quando a leitura confirma WDA_NONE. Se GetWindowDisplayAffinity
	// falhar, não sabemos o estado — mexer às cegas poderia rebaixar um EXCLUDE.
	afinidade, ok := displayAffinityAtual(hwnd)
	if !ok || afinidade != wdaNone {
		return
	}
	mode, err := applyDisplayAffinity(hwnd)
	if err != nil {
		log.Printf("[session-banner] capturer trocado (%s) e sem máscara: afinidade indisponível (%v) — cartão pode aparecer no stream",
			capturerName(atual), err)
		return
	}
	// O DDA (DXGI) ignora o WDA: com EXCLUDE aceito e SEM máscara o cartão
	// apareceria inteiro. Recua para MONITOR (preto) — mesmo recuo de
	// garantirProtecaoSemMascara no nascimento do banner.
	if mode == bannerCaptureExcluded {
		mode = garantirProtecaoSemMascara(hwnd, mode, fmt.Errorf("sem máscara de região"))
	}
	log.Printf("[session-banner] capturer trocado (%s): modo efetivo %s (afinidade=%s)",
		capturerName(atual), bannerCaptureModeName(mode), afinidadeParaLog(hwnd))
}

// capturerName devolve o nome do capturer para log (vazio quando nil).
func capturerName(c Capturer) string {
	if c == nil || capturerNulo(c) {
		return "nenhum"
	}
	return c.Name()
}

// atualCapturerEh informa se c ainda é o capturer publicado como ativo.
func atualCapturerEh(c Capturer) bool {
	capturerAtualMu.Lock()
	defer capturerAtualMu.Unlock()
	return capturerAtual == c
}

// capturerSupportsBannerPatching reconhece os capturers que implementam a emenda
// por região. Hoje só o GDI: o DXGI duplica a saída do desktop e ignora tanto a
// emenda quanto, em muitos drivers, o WDA_MONITOR.
func capturerSupportsBannerPatching(c Capturer) bool {
	if c == nil || capturerNulo(c) {
		return false
	}
	if supp, ok := c.(interface{ SupportsBannerPatch() bool }); ok {
		return supp.SupportsBannerPatch()
	}
	return false
}

// capturerNulo detecta um valor NÃO-nulo de interface carregando um ponteiro
// nil (ex.: var c *gdiCapturer = nil devolvido como Capturer). Sem esta checagem
// o type assertion acima funcionaria e o método rodaria com receiver nil.
//
// O registry só recebe capturers construídos, mas Close() de um deles pode
// zerar o registro em corrida com a criação do banner; um panic dentro do
// wndproc derrubaria o processo responsável pela sessão inteira.
func capturerNulo(c Capturer) bool {
	return reflect.ValueOf(c).Kind() == reflect.Ptr && reflect.ValueOf(c).IsNil()
}

// bannerRectScreen devolve o retângulo visível do banner em coordenadas de tela
// física, relativo ao monitor capturado.
//
// Só devolve ok quando o banner está INTEIRO dentro da área capturada: um banner
// parcialmente fora exigiria emendar duas regiões e o ganho não justifica o
// risco de artefato (não há artefato nenhum, mas o teste fica mais claro).
func bannerRectScreen(banner uintptr, offX, offY, width, height int) (winui.Rect, bool) {
	if banner == 0 || width <= 0 || height <= 0 {
		return winui.Rect{}, false
	}
	visivel, ok := winui.VisibleRect(banner)
	if !ok || visivel.Empty() {
		return winui.Rect{}, false
	}
	// Defensivo: um HWND reciclado pelo Windows nunca cobre a tela com essas
	// dimensões; área absurda é sinal de handle reaproveitado.
	if visivel.W > 32768 || visivel.H > 32768 {
		return winui.Rect{}, false
	}

	rel := winui.Rect{X: visivel.X - offX, Y: visivel.Y - offY, W: visivel.W, H: visivel.H}
	area := winui.Rect{X: 0, Y: 0, W: width, H: height}
	if rel.Empty() || !area.ContainsRect(rel) {
		return winui.Rect{}, false
	}
	return rel, true
}

// bannerPlan é o plano de captura de um quadro com janelas do agente em tela.
type bannerPlan struct {
	// copiar: regiões a capturar da tela (modo faixas: as faixas acima/abaixo;
	// modo conservador: o quadro inteiro).
	copiar  [2]winui.Rect
	nCopiar int
	// buracos: áreas do quadro a preencher com o histórico (uma por janela no
	// modo conservador, uma faixa de linhas no modo faixas). Sempre disjuntos ou
	// sobrepostos — preencher duas vezes da mesma origem é inofensivo.
	buracos  [4]winui.Rect
	nBuracos int
}

// planoBanner calcula como capturar o quadro contornando UMA janela do agente.
// É o caso de uma janela só; o pipeline usa planoBannerMulti, que generaliza
// esta mesma lógica (e é o que os testes cobrem).
//
//	modo A (faixas, banner atravessando as duas bordas laterais): copia só a faixa
//	    acima e a abaixo do cartão; o buraco é a coluna de linhas do banner.
//	    Aqui copiado + buraco == área do quadro (verificado no teste).
//	modo B (conservador, caso real do cartão flutuante): copia o quadro inteiro e
//	    trata o retângulo do banner como buraco, que será sobrescrito pelo quadro
//	    anterior. O buraco está DENTRO do que foi copiado, então a soma acima não
//	    vale — copiado já é o quadro inteiro.
//
// devolve ok=false quando não há interseção (nada a esconder) ou quando o banner
// cobre o monitor inteiro.
func planoBanner(frame, banner winui.Rect) (bannerPlan, bool) {
	return planoBannerMulti(frame, []winui.Rect{banner})
}

// regioesForaDaCaptura devolve, em coordenadas do quadro, todas as áreas do
// agente que precisam sair do stream: o banner e as janelas extras (aviso da
// bandeja). Retângulos vazios/fora do monitor são descartados.
//
// Duas janelas sobrepostas entram como dois retângulos: o plano já lida com
// buracos que se sobrepõem (modo B copia o quadro inteiro e recorta cada um).
func (c *gdiCapturer) regioesForaDaCaptura(alvo uintptr) []winui.Rect {
	var out []winui.Rect
	if alvo != 0 {
		if r, ok := bannerRectScreen(alvo, c.offsetX, c.offsetY, c.width, c.height); ok {
			out = append(out, r)
		}
	}
	for _, extra := range capturaExtras() {
		if extra == alvo {
			continue
		}
		if r, ok := bannerRectScreen(extra, c.offsetX, c.offsetY, c.width, c.height); ok {
			out = append(out, r)
		}
	}
	return out
}

// captureFrameAvoidingBanner captura o monitor inteiro exceto as áreas das
// janelas do agente (banner e aviso da bandeja), compondo o restante com o
// quadro anterior. A DIB fica 100% preenchida.
//
// O chamador já passou por ensureDIB (memDC e dibBits válidos).
func (c *gdiCapturer) captureFrameAvoidingBanner(screenDC uintptr) error {
	frame := winui.Rect{X: 0, Y: 0, W: c.width, H: c.height}

	bannerCaptureMu.Lock()
	defer bannerCaptureMu.Unlock()

	alvo := bannerCaptureTarget.Load()
	if alvo == 0 && len(capturaExtras()) == 0 {
		// Nenhuma janela do agente em tela: caminho original, sem custo extra.
		return c.bitbltFullFrame(screenDC)
	}
	if !bannerCapturePrimed.Load() || c.semBannerHistorico() {
		// Primeira captura depois de uma janela aparecer (ou histórico de outro
		// tamanho): quadro completo. A máscara é aplicada ANTES de o quadro
		// virar histórico — sem isso o cartão entrava no histórico e a emenda o
		// repetia para sempre (vazamento de 1 quadro que, na prática, era
		// permanente quando o banner nascia antes do capturer).
		return c.bitbltFullFrameComMascara(screenDC)
	}

	regioes := c.regioesForaDaCaptura(alvo)
	if len(regioes) == 0 {
		// Janelas invisíveis agora (minimizadas, tela bloqueada, monitor
		// trocado): nada a esconder neste quadro.
		return c.bitbltFullFrameComMascara(screenDC)
	}

	plano, ok := planoBannerMulti(frame, regioes)
	if !ok {
		// Janelas cobrindo o monitor inteiro ou fora dele: não há caminho sem
		// elas. Mantém o histórico atualizado para a próxima emenda.
		return c.bitbltFullFrameComMascara(screenDC)
	}

	procGdiFlush.Call()
	for i := 0; i < plano.nCopiar; i++ {
		r := plano.copiar[i]
		if err := c.bitbltRegion(screenDC, r, r.X, r.Y); err != nil {
			return err
		}
	}
	procGdiFlush.Call()

	for i := 0; i < plano.nBuracos; i++ {
		c.fillBannerHole(plano.buracos[i])
	}
	// Cinto e suspensório: a máscara (quando ativa) garante a área do cartão
	// limpa mesmo que o histórico esteja contaminado por um quadro antigo.
	c.aplicarMascaraNoDIB()
	c.rememberFrame()
	return nil
}

// aplicarMascaraNoDIB reescreve as áreas mascaradas direto na DIB do capturer.
// Chamado com bannerCaptureMu tomado (mesma ordem de lock do unregister).
func (c *gdiCapturer) aplicarMascaraNoDIB() {
	if c.dibBits == nil || c.width <= 0 || c.height <= 0 {
		return
	}
	frame := &Frame{
		Data:    unsafe.Slice((*byte)(c.dibBits), c.width*c.height*4),
		Width:   c.width,
		Height:  c.height,
		Stride:  c.width * 4,
		OriginX: c.offsetX,
		OriginY: c.offsetY,
	}
	PatchFrameBanner(frame)
}

// bitbltFullFrameComMascara copia o quadro inteiro, aplica a máscara e só então
// registra o histórico — o cartão nunca entra no histórico da emenda.
func (c *gdiCapturer) bitbltFullFrameComMascara(screenDC uintptr) error {
	if err := c.bitbltRegion(
		screenDC,
		winui.Rect{X: 0, Y: 0, W: c.width, H: c.height},
		0, 0,
	); err != nil {
		return err
	}
	procGdiFlush.Call()
	c.aplicarMascaraNoDIB()
	c.rememberFrame()
	return nil
}

// planoBannerMulti é o planoBanner para VÁRIAS janelas: modo faixas quando
// alguma atravessa as duas bordas laterais (aí as faixas copiadas já excluem
// todas, desde que se recorte pelo retângulo mais alto/mais baixo); modo
// conservador caso contrário, com um buraco por janela.
func planoBannerMulti(frame winui.Rect, regioes []winui.Rect) (bannerPlan, bool) {
	var plano bannerPlan
	var validas []winui.Rect
	for _, regiao := range regioes {
		inter := frame.Intersect(regiao)
		if inter.Empty() {
			continue
		}
		cobreTudo := inter.X <= frame.X && inter.Right() >= frame.Right() &&
			inter.Y <= frame.Y && inter.Bottom() >= frame.Bottom()
		if cobreTudo {
			return bannerPlan{}, false
		}
		validas = append(validas, inter)
	}
	if len(validas) == 0 {
		return bannerPlan{}, false
	}
	// Mais janelas do que buracos disponíveis: funde todas em um único retângulo
	// (união). Preferimos esconder uma área maior do que deixar uma janela vazar
	// silenciosamente por falta de espaço no plano.
	if len(validas) > len(plano.buracos) {
		uniao := validas[0]
		for _, inter := range validas[1:] {
			x1, y1 := min(uniao.X, inter.X), min(uniao.Y, inter.Y)
			x2, y2 := max(uniao.Right(), inter.Right()), max(uniao.Bottom(), inter.Bottom())
			uniao = winui.Rect{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}
		}
		if uniao.X <= frame.X && uniao.Right() >= frame.Right() &&
			uniao.Y <= frame.Y && uniao.Bottom() >= frame.Bottom() {
			return bannerPlan{}, false
		}
		validas = []winui.Rect{uniao}
	}

	// Modo faixas: qualquer janela atravessando as DUAS bordas laterais obriga a
	// cortar as linhas inteiras (as faixas acima/abaixo do topo mais alto e da
	// base mais baixa).
	atravessa := false
	for _, inter := range validas {
		if inter.X <= frame.X && inter.Right() >= frame.Right() {
			atravessa = true
			break
		}
	}
	if atravessa {
		topo, base := validas[0].Y, validas[0].Bottom()
		for _, inter := range validas[1:] {
			if inter.Y < topo {
				topo = inter.Y
			}
			if inter.Bottom() > base {
				base = inter.Bottom()
			}
		}
		acima := winui.Rect{X: frame.X, Y: frame.Y, W: frame.W, H: topo - frame.Y}
		abaixo := winui.Rect{X: frame.X, Y: base, W: frame.W, H: frame.Bottom() - base}
		if acima.H > 0 {
			plano.copiar[plano.nCopiar] = acima
			plano.nCopiar++
		}
		if abaixo.H > 0 {
			plano.copiar[plano.nCopiar] = abaixo
			plano.nCopiar++
		}
		if plano.nCopiar == 0 {
			return bannerPlan{}, false
		}
		plano.buracos[0] = winui.Rect{
			X: 0,
			Y: topo - frame.Y,
			W: frame.W,
			H: base - topo,
		}
		plano.nBuracos = 1
		return plano, true
	}

	// Modo conservador: um único BitBlt do quadro inteiro e cada janela vira um
	// buraco recortado no quadro.
	plano.copiar[0] = frame
	plano.nCopiar = 1
	for _, inter := range validas {
		if plano.nBuracos == len(plano.buracos) {
			break
		}
		plano.buracos[plano.nBuracos] = winui.Rect{
			X: inter.X - frame.X,
			Y: inter.Y - frame.Y,
			W: inter.W,
			H: inter.H,
		}
		plano.nBuracos++
	}
	return plano, true
}

// fillBannerHole preenche a área do banner com o quadro anterior (memcpy: a DIB
// está em memória de sistema, top-down, stride = largura*4).
func (c *gdiCapturer) fillBannerHole(buraco winui.Rect) {
	if buraco.Empty() || c.bannerPrev == nil || c.dibBits == nil {
		return
	}
	stride := c.width * 4
	rowBytes := buraco.W * 4
	dst := unsafe.Slice((*byte)(c.dibBits), c.width*c.height*4)
	for y := 0; y < buraco.H; y++ {
		off := (buraco.Y+y)*stride + buraco.X*4
		// Histórico é quadro completo, com o próprio buraco já "limpo" da versão
		// anterior — mas o último registro pode ser do quadro atual (parcial),
		// então copiamos dele a cada preenchimento (ver rememberFrame).
		if off+rowBytes > len(dst) || off+rowBytes > len(c.bannerPrev) {
			return
		}
		copy(dst[off:off+rowBytes], c.bannerPrev[off:off+rowBytes])
	}
}

// semBannerHistorico indica que não há histórico reutilizável do tamanho atual.
func (c *gdiCapturer) semBannerHistorico() bool {
	necessario := c.width * c.height * 4
	return c.bannerPrev == nil || len(c.bannerPrev) != necessario
}

// ensureBannerHistorico garante o histórico de um quadro do tamanho atual. O
// buffer é alocado 1× por geometria (fora do caminho por frame).
func (c *gdiCapturer) ensureBannerHistorico() {
	necessario := c.width * c.height * 4
	if necessario <= 0 || (c.bannerPrev != nil && len(c.bannerPrev) == necessario) {
		return
	}
	c.bannerPrev = make([]byte, necessario)
	bannerCapturePrimed.Store(false)
}

// bitbltFullFrame copia o monitor inteiro para a DIB.
func (c *gdiCapturer) bitbltFullFrame(screenDC uintptr) error {
	if err := c.bitbltRegion(
		screenDC,
		winui.Rect{X: 0, Y: 0, W: c.width, H: c.height},
		0, 0,
	); err != nil {
		return err
	}
	procGdiFlush.Call()
	c.rememberFrame()
	return nil
}

// capturaAtiva informa se existe alguma janela do agente para esconder (banner
// ou aviso da bandeja). O histórico só é mantido nesse caso.
func capturaAtiva() bool {
	if bannerCaptureTarget.Load() != 0 {
		return true
	}
	return len(capturaExtras()) != 0
}

// rememberFrame guarda a DIB atual como quadro anterior da emenda. Chamado
// sempre com bannerCaptureMu tomado.
//
// A condição é "existe janela registrada", não "existe banner": uma sessão com
// o aviso da bandeja em tela e sem banner (banner fechado antes do aviso) também
// precisa de histórico — sem ele a emenda nunca liga e o aviso vaza para o
// stream em todos os quadros.
func (c *gdiCapturer) rememberFrame() {
	c.ensureBannerHistorico()
	if c.bannerPrev == nil || c.dibBits == nil || !capturaAtiva() {
		return
	}
	origem := unsafe.Slice((*byte)(c.dibBits), len(c.bannerPrev))
	copy(c.bannerPrev, origem)
	bannerCapturePrimed.Store(true)
}

// bitbltRegion copia uma região do monitor para a mesma posição da DIB.
func (c *gdiCapturer) bitbltRegion(screenDC uintptr, r winui.Rect, dstX, dstY int) error {
	if r.W <= 0 || r.H <= 0 {
		return nil
	}
	ret, _, _ := procBitBlt.Call(
		c.memDC,
		uintptr(dstX), uintptr(dstY),
		uintptr(r.W), uintptr(r.H),
		screenDC,
		uintptr(c.offsetX+r.X), uintptr(c.offsetY+r.Y),
		SRCCOPY,
	)
	if ret == 0 {
		return fmt.Errorf("BitBlt falhou (%dx%d em %d,%d)", r.W, r.H, r.X, r.Y)
	}
	return nil
}

// SupportsBannerPatch indica que este capturer mantém o banner fora do stream
// pela emenda por região (ver cabeçalho deste arquivo).
func (c *gdiCapturer) SupportsBannerPatch() bool { return true }
