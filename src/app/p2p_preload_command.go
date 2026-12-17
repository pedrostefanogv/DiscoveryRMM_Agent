package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"discovery/app/appstore"
	"discovery/app/core/automation"
)

// preloadInFlight guarda o context.CancelFunc por chave canônica de pacote
// ("winget:<key>" ou "custom:<key>") para deduplicar pré-cargas concorrentes e
// permitir cancelamento real via action="cancel".
var preloadInFlight sync.Map

// ─── Comando p2ppreload (servidor → agent) ──────────────────────────────────
//
// O servidor solicita pré-carga P2P de packages (Winget ou Custom). Ao receber
// o comando, TODOS os agentes do escopo o recebem, mas apenas o de MAIOR SCORE
// baixa primeiro:
//
//   1. O agent verifica o estado real (não instalado / update pendente, salvo force=true).
//   2. Espera um atraso proporcional à sua posição no score local:
//      quanto melhor a máquina (CPU/RAM livres), MENOR o atraso.
//   3. Antes de baixar, checa se o artifact já apareceu na rede P2P
//      (o agente com melhor score já terminou). Se sim, baixa da LAN.
//   4. Se ninguém publicou ainda, baixa (winget download ou API custom) e
//      publica no cache P2P — virando seed sem instalar.
//
// Resultado: download coordenado em partes (o melhor faz primeiro, os outros
// propagam), sem tempestade de downloads simultâneos da internet/API.

const (
	// p2pPreloadMaxStagger é o teto de atraso do stagger por score.
	p2pPreloadMaxStagger = 90 * time.Second

	// p2pPreloadNetworkCheckInterval intervalo entre checagens do índice P2P
	// durante o stagger (o artifact pode chegar via peer a qualquer momento).
	p2pPreloadNetworkCheckInterval = 5 * time.Second
)

// p2pPreloadPackage é um item do payload do comando p2ppreload.
type p2pPreloadPackage struct {
	PackageID                string `json:"packageId"`
	ActionType               string `json:"actionType,omitempty"`
	InstallationType         string `json:"installationType,omitempty"`
	Version                  string `json:"version,omitempty"`
	FileURL                  string `json:"fileUrl,omitempty"`
	FileName                 string `json:"fileName,omitempty"`
	FileChecksum             string `json:"fileChecksum,omitempty"`
	FileSizeBytes            int64  `json:"fileSizeBytes,omitempty"`
	Force                    bool   `json:"force,omitempty"`
	Pin                      bool   `json:"pin,omitempty"`
	RespectMaintenanceWindow bool   `json:"respectMaintenanceWindow,omitempty"`
}

type p2pPreloadPayload struct {
	Action   string              `json:"action"`
	Packages []p2pPreloadPackage `json:"packages"`
}

func preloadFlightKey(pkg p2pPreloadPackage) string {
	key := normalizePackageLookupKey(pkg.PackageID)
	if key == "" {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(pkg.InstallationType), "custom") {
		return "custom:" + key
	}
	return "winget:" + key
}

func preloadArtifactID(pkg p2pPreloadPackage) string {
	if strings.EqualFold(strings.TrimSpace(pkg.InstallationType), "custom") {
		return customArtifactID(pkg.PackageID, pkg.Version)
	}
	key := normalizePackageLookupKey(pkg.PackageID)
	if key == "" {
		return ""
	}
	return "winget:" + key
}

func cancelPreloads(packages []p2pPreloadPackage) int {
	cancelled := 0
	if len(packages) == 0 {
		preloadInFlight.Range(func(k, v any) bool {
			if cancel, ok := v.(context.CancelFunc); ok && cancel != nil {
				cancel()
				cancelled++
			}
			preloadInFlight.Delete(k)
			return true
		})
		return cancelled
	}

	for _, pkg := range packages {
		pkgID := strings.TrimSpace(pkg.PackageID)
		if pkgID == "" {
			continue
		}
		candidates := []string{preloadFlightKey(pkg)}
		// Se installationType não veio no cancel, tenta ambos os prefixos.
		if strings.TrimSpace(pkg.InstallationType) == "" {
			key := normalizePackageLookupKey(pkgID)
			candidates = []string{"winget:" + key, "custom:" + key}
		}
		for _, flightKey := range candidates {
			if flightKey == "" {
				continue
			}
			if v, ok := preloadInFlight.LoadAndDelete(flightKey); ok {
				if cancel, ok := v.(context.CancelFunc); ok && cancel != nil {
					cancel()
					cancelled++
				}
			}
		}
	}
	return cancelled
}

// decodeP2pPreloadPayload decodifica o payload vindo do servidor.
// O roteador de comandos pode entregar string JSON, []byte, json.RawMessage ou
// map[string]any; chamar json.Marshal sobre uma string JSON escapava as aspas
// e quebrava o json.Unmarshal ("cannot unmarshal string into Go value").
func decodeP2pPreloadPayload(payload any) (p2pPreloadPayload, error) {
	var raw []byte
	switch v := payload.(type) {
	case string:
		raw = []byte(strings.TrimSpace(v))
	case []byte:
		raw = bytes.TrimSpace(v)
	case json.RawMessage:
		raw = bytes.TrimSpace(v)
	default:
		b, err := json.Marshal(payload)
		if err != nil {
			return p2pPreloadPayload{}, err
		}
		raw = b
	}

	var req p2pPreloadPayload
	if err := json.Unmarshal(raw, &req); err != nil {
		// Defesa extra: string JSON duplamente encodada ("\"{\\\"action\\\":...}\"").
		var nested string
		if strErr := json.Unmarshal(raw, &nested); strErr == nil {
			nested = strings.TrimSpace(nested)
			if nested != "" {
				if err2 := json.Unmarshal([]byte(nested), &req); err2 == nil {
					return req, nil
				}
			}
		}
		return p2pPreloadPayload{}, err
	}
	return req, nil
}

// handleP2pPreloadCommand processa o comando de pré-carga.
// Retorna (handled=true, exitCode, output, errText).
func (a *App) handleP2pPreloadCommand(parent context.Context, payload any) (bool, int, string, string) {
	req, err := decodeP2pPreloadPayload(payload)
	if err != nil {
		return true, 2, "", fmt.Sprintf("p2ppreload: payload invalido: %v", err)
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "cancel" {
		cancelled := cancelPreloads(req.Packages)
		return true, 0, fmt.Sprintf("p2ppreload: cancelamento aplicado (%d em andamento cancelado(s))", cancelled), ""
	}
	if action == "pin" || action == "unpin" {
		if len(req.Packages) == 0 {
			return true, 2, "", fmt.Sprintf("p2ppreload: payload sem packages para %s", action)
		}
		updated := a.applyPreloadPinAction(action == "pin", req.Packages)
		return true, 0, fmt.Sprintf("p2ppreload: %s aplicado em %d artifact(s) local(is)", action, updated), ""
	}
	if len(req.Packages) == 0 {
		return true, 2, "", "p2ppreload: payload sem packages"
	}
	if a.packageManagerRouter == nil || a.P2PCoord == nil {
		return true, 2, "", "p2ppreload: P2P indisponivel neste agent"
	}

	// Executa em background — o comando retorna imediatamente (o download
	// pode demorar minutos; o outbox de resultados registra o ack/resultado
	// deste retorno, o progresso vai por log/telemetria).
	if metered, reason := a.meteredNetworkCheckFn(); metered {
		a.Logs.Append(fmt.Sprintf("[p2p][preload] aviso: executando p2ppreload manual em rede limitada (%s)", reason))
	}
	go a.runP2pPreload(parent, req.Packages)

	return true, 0, "p2ppreload: agendado (execucao em background com stagger por score)", ""
}

// runP2pPreload executa a pré-carga com stagger por score.
func (a *App) runP2pPreload(parent context.Context, packages []p2pPreloadPackage) {
	timeout := 30 * time.Minute
	for _, pkg := range packages {
		if pkg.RespectMaintenanceWindow {
			timeout = 24 * time.Hour
			break
		}
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	for _, pkg := range packages {
		if ctx.Err() != nil {
			return
		}
		if strings.TrimSpace(pkg.PackageID) == "" {
			continue
		}
		a.preloadPackage(ctx, pkg)
	}
}

// preloadPackage executa a pré-carga de um pacote (Winget ou Custom) com dedup
// de concorrência e cancelamento individual.
func (a *App) preloadPackage(ctx context.Context, pkg p2pPreloadPackage) {
	packageID := strings.TrimSpace(pkg.PackageID)
	flightKey := preloadFlightKey(pkg)
	if flightKey == "" {
		return
	}

	pkgCtx, cancel := context.WithCancel(ctx)
	if _, loaded := preloadInFlight.LoadOrStore(flightKey, cancel); loaded {
		cancel()
		a.Logs.Append(fmt.Sprintf("[p2p][preload] ja em andamento, ignorando duplicata packageId=%s", packageID))
		return
	}
	defer func() {
		cancel()
		preloadInFlight.Delete(flightKey)
	}()

	isCustom := strings.EqualFold(strings.TrimSpace(pkg.InstallationType), "custom")
	artifactID := preloadArtifactID(pkg)
	if artifactID == "" {
		return
	}

	if isCustom {
		// Se já está no cache local na versão esperada, não precisa baixar.
		if a.localP2PArtifactPathByID(artifactID, pkg.Version) != "" {
			a.Logs.Append(fmt.Sprintf("[p2p][preload][custom] artifact já presente localmente packageId=%s", packageID))
			if pkg.Pin {
				a.pinArtifactByID(artifactID, pkg.Version)
			}
			return
		}

		if pkg.RespectMaintenanceWindow && !a.waitMaintenanceWindowForPreload(pkgCtx, packageID) {
			return
		}

		if !a.waitPreloadTurnForArtifact(pkgCtx, artifactID, packageID) {
			return
		}

		a.preloadCustomPackageForP2P(pkgCtx, pkg)
		if pkg.Pin {
			a.pinArtifactByID(artifactID, pkg.Version)
		}
		return
	}

	// Winget: estado real da máquina (salvo quando force=true para formar seed).
	if !pkg.Force && !automation.ShouldPreloadPackage(pkgCtx, a.packageManagerRouter, automation.AutomationTaskActionType(strings.TrimSpace(pkg.ActionType)), packageID) {
		if a.P2PCoord != nil {
			a.P2PCoord.RecordPreloadSkippedFinalState()
		}
		a.Logs.Append(fmt.Sprintf("[p2p][preload] pacote em estado final, ignorando packageId=%s action=%s", packageID, pkg.ActionType))
		return
	}

	if pkg.RespectMaintenanceWindow && !a.waitMaintenanceWindowForPreload(pkgCtx, packageID) {
		return
	}

	if !a.waitPreloadTurnForArtifact(pkgCtx, artifactID, packageID) {
		return
	}

	a.packageManagerRouter.PreloadPackageForP2P(pkgCtx, packageID)
	if pkg.Pin {
		a.pinArtifactByID(artifactID, pkg.Version)
	}
}

func (a *App) applyPreloadPinAction(pin bool, packages []p2pPreloadPackage) int {
	count := 0
	for _, pkg := range packages {
		pkgID := strings.TrimSpace(pkg.PackageID)
		if pkgID == "" {
			continue
		}
		candidates := []string{preloadArtifactID(pkg)}
		if strings.TrimSpace(pkg.InstallationType) == "" {
			key := normalizePackageLookupKey(pkgID)
			candidates = []string{"winget:" + key, customArtifactID(pkgID, pkg.Version)}
		}
		for _, artifactID := range candidates {
			path := a.localP2PArtifactPathByID(artifactID, pkg.Version)
			if path == "" {
				continue
			}
			var err error
			if pin {
				err = pinArtifactFile(path)
			} else {
				err = unpinArtifactFile(path)
			}
			if err == nil {
				count++
				a.Logs.Append(fmt.Sprintf("[p2p][preload] pin=%v aplicado packageId=%s artifactID=%s", pin, pkgID, artifactID))
			}
		}
	}
	return count
}

func (a *App) pinArtifactByID(artifactID, version string) {
	if path := a.localP2PArtifactPathByID(artifactID, version); path != "" {
		if err := pinArtifactFile(path); err != nil {
			a.Logs.Append(fmt.Sprintf("[p2p][preload] aviso: falha ao fixar artifactID=%s: %v", artifactID, err))
		} else {
			a.Logs.Append(fmt.Sprintf("[p2p][preload] artifact fixado sem TTL artifactID=%s", artifactID))
		}
	}
}

func (a *App) waitMaintenanceWindowForPreload(ctx context.Context, packageID string) bool {
	win, _ := a.GetAgentConfiguration().MaintenanceWindow.Effective()
	if !win.Enabled || win.Contains(time.Now()) {
		return true
	}
	next := win.NextStart(time.Now())
	if next.IsZero() {
		return true
	}
	wait := time.Until(next)
	if wait <= 0 {
		return true
	}
	a.Logs.Append(fmt.Sprintf("[p2p][preload] aguardando janela de manutencao (%s) packageId=%s", wait.Round(time.Second), packageID))
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (a *App) preloadCustomPackageForP2P(ctx context.Context, pkg p2pPreloadPackage) {
	packageID := strings.TrimSpace(pkg.PackageID)
	if _, ok := a.fetchCustomInstallerFromP2P(ctx, packageID, pkg.Version); ok {
		return
	}

	if a.InventorySvc == nil {
		a.Logs.Append(fmt.Sprintf("[p2p][preload][custom] InventorySvc indisponivel packageId=%s", packageID))
		return
	}

	fileURL := strings.TrimSpace(pkg.FileURL)
	if fileURL == "" {
		fileURL = "/api/v1/agent-auth/me/app-store/custom/" + url.PathEscape(packageID) + "/file"
	}

	item := appstore.Item{
		InstallationType: "Custom",
		PackageID:        packageID,
		Version:          strings.TrimSpace(pkg.Version),
		FileURL:          fileURL,
		FileName:         strings.TrimSpace(pkg.FileName),
		FileChecksum:     strings.TrimSpace(pkg.FileChecksum),
		FileSizeBytes:    pkg.FileSizeBytes,
	}

	if err := a.InventorySvc.PreloadCustomInstallerForP2P(ctx, item, packageID); err != nil {
		a.Logs.Append(fmt.Sprintf("[p2p][preload][custom] falha na pre-carga packageId=%s: %v", packageID, err))
	}
}

// waitPreloadTurnForArtifact espera a vez deste agent no stagger. Retorna false
// se o ctx foi cancelado. Durante a espera, monitora o índice P2P: se o
// artifact já foi publicado por outro agent (de melhor score), encerra a
// espera antes — este agent vai baixar da LAN em vez da internet/API.
func (a *App) waitPreloadTurnForArtifact(ctx context.Context, artifactID, packageID string) bool {
	score, hasScore := a.localPreloadScore()
	if !hasScore {
		return true
	}

	delay := preloadStaggerDelay(score)
	a.Logs.Append(fmt.Sprintf("[p2p][preload] aguardando vez (score=%.2f delay=%s) packageId=%s artifactID=%s", score, delay.Round(time.Second), packageID, artifactID))

	timer := time.NewTimer(delay)
	defer timer.Stop()
	tick := time.NewTicker(p2pPreloadNetworkCheckInterval)
	defer tick.Stop()

	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		case <-tick.C:
			if a.artifactAvailableOnNetworkByID(artifactID) {
				a.Logs.Append(fmt.Sprintf("[p2p][preload] artifact disponível na rede, antecipando download packageId=%s artifactID=%s", packageID, artifactID))
				return true
			}
		}
	}
}

// localPreloadScore calcula o score de capacidade local (mesma fórmula da
// eleição de fetcher: CPU/RAM livres normalizados). Retorna (score, ok).
func (a *App) localPreloadScore() (float64, bool) {
	if a.P2PCoord == nil {
		return 0, false
	}
	load := a.P2PCoord.CollectHostLoad()
	if load.CPUCores <= 0 {
		load.CPUCores = 1
	}
	if load.RamGB <= 0 {
		load.RamGB = 1
	}
	coresFree := float64(load.CPUCores) * (100 - load.CPUPercent) / 100
	ramFree := load.RamGB * (100 - load.MemoryPercent) / 100
	return coresFree/2 + ramFree/8, true
}

// preloadStaggerDelay converte o score em atraso: score alto (máquina potente/
// livre) → delay pequeno (baixa primeiro); score baixo → delay grande.
// score típico: 0 (saturado) a ~10 (máquina grande ociosa).
func preloadStaggerDelay(score float64) time.Duration {
	if score < 0 {
		score = 0
	}
	if score > 10 {
		score = 10
	}
	// delay = maxStagger * (1 - score/10): score 10 → 0s; score 0 → 90s.
	return time.Duration(float64(p2pPreloadMaxStagger) * (1 - score/10))
}

// artifactAvailableOnNetwork verifica se algum peer já anunciou o artifact winget.
func (a *App) artifactAvailableOnNetwork(packageID string) bool {
	return a.artifactAvailableOnNetworkByID("winget:" + normalizePackageLookupKey(packageID))
}

// artifactAvailableOnNetworkByID verifica se algum peer já anunciou o artifactID.
func (a *App) artifactAvailableOnNetworkByID(artifactID string) bool {
	artifactID = strings.TrimSpace(artifactID)
	if a.P2PCoord == nil || artifactID == "" || artifactID == "winget:" {
		return false
	}
	peers := a.P2PCoord.PeersWithArtifactScored(artifactID)
	return len(peers) > 0
}
