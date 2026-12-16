package app

import (
	"context"
	"errors"

	"discovery/app/core/models"
)

func (a *App) GetCatalog() (models.Catalog, error) {
	// Companion mode (D3): resolve o catálogo NO serviço — ele tem a config de
	// conexão correta (a cópia da UI pode estar stale) e o cache persistido da
	// app-store (SQLite 7 dias); a UI não tem DB local. Com a API fora do ar a
	// loja continua carregando pelo cache do serviço. Em falha de IPC (ex.:
	// serviço ausente) cai no caminho local (standalone).
	if catalog, ok := a.getStoreCatalogCompanion(false); ok {
		return catalog, nil
	}
	if err := a.requireInventorySvc(); err != nil {
		return models.Catalog{}, err
	}
	return a.InventorySvc.GetCatalog()
}

// RefreshCatalog força a loja a buscar o catálogo atualizado no servidor.
// É o que o botão "atualizar" da loja chama: sem ele, o catálogo vinha apenas
// do cache de política (memória/SQLite) e um pacote custom recém-cadastrado
// podia demorar até o próximo sync de background para aparecer.
func (a *App) invalidatePackageActionsCache() {
	if a != nil && a.UpdatesSvc != nil {
		a.UpdatesSvc.InvalidatePackageActionsCache()
	}
}

func (a *App) RefreshCatalog() (models.Catalog, error) {
	a.invalidatePackageActionsCache()
	if catalog, ok := a.refreshStoreCatalogCompanion(); ok {
		return catalog, nil
	}
	if err := a.requireInventorySvc(); err != nil {
		return models.Catalog{}, err
	}
	return a.InventorySvc.RefreshCatalog()
}

// errPackageActionNeedsService é o erro devolvido quando a UI companion NÃO é
// administradora e o serviço não pode executar a ação da loja. Preferimos um
// erro claro a cair no instalador local: sem admin ele abre o prompt UAC de
// credenciais — exatamente o sintoma que esta mudança elimina.
var errPackageActionNeedsService = errors.New("o serviço DiscoveryAgent não está disponível para executar a instalação; aguarde o serviço iniciar e tente novamente (executar pela interface exigiria credenciais de administrador)")

// packageActionLocalAllowed decide se a UI pode executar a ação da loja no
// próprio processo. Sem cliente IPC (standalone/testes) mantém o caminho
// local; com serviço, só um processo ELEVADO pode instalar localmente — a UI
// comum (Medium IL) nunca mais dispara UAC/UAC-credenciais por clique da loja.
func (a *App) packageActionLocalAllowed() bool {
	if a == nil || a.ipcClient == nil {
		return true
	}
	return isProcessElevated()
}

// Install/Uninstall/Upgrade/UpgradeAll são as ações da loja.
//
// COMPANION: a operação é PEDIDA ao serviço (SYSTEM) via IPC admin, porque a UI
// roda na sessão do usuário (Medium IL, sem admin) e instaladores machine-scope
// exigem elevação — executados na UI, caem no prompt UAC de credenciais. O
// serviço já executa instalações (automação/updates) e aplica o policy da loja.
// O caminho local sobrevive apenas como retrocompatibilidade para processo
// elevado (UI antiga standalone/serviço antigo) — nunca para usuário comum.
func (a *App) Install(id string) (string, error) {
	defer a.invalidatePackageActionsCache()
	if out, handled, err := a.packageActionViaService("store:install", id); handled {
		return out, err
	}
	if !a.packageActionLocalAllowed() {
		return "", errPackageActionNeedsService
	}
	if err := a.requireInventorySvc(); err != nil {
		return "", err
	}
	return a.InventorySvc.Install(id)
}

func (a *App) Uninstall(id string) (string, error) {
	defer a.invalidatePackageActionsCache()
	if out, handled, err := a.packageActionViaService("store:uninstall", id); handled {
		return out, err
	}
	if !a.packageActionLocalAllowed() {
		return "", errPackageActionNeedsService
	}
	if err := a.requireInventorySvc(); err != nil {
		return "", err
	}
	return a.InventorySvc.Uninstall(id)
}

func (a *App) Upgrade(id string) (string, error) {
	defer a.invalidatePackageActionsCache()
	if out, handled, err := a.packageActionViaService("store:upgrade", id); handled {
		return out, err
	}
	if !a.packageActionLocalAllowed() {
		return "", errPackageActionNeedsService
	}
	if err := a.requireInventorySvc(); err != nil {
		return "", err
	}
	return a.InventorySvc.Upgrade(id)
}

func (a *App) UpgradeAll() (string, error) {
	defer a.invalidatePackageActionsCache()
	if out, handled, err := a.packageActionViaService("store:upgrade_all", ""); handled {
		return out, err
	}
	if !a.packageActionLocalAllowed() {
		return "", errPackageActionNeedsService
	}
	if err := a.requireInventorySvc(); err != nil {
		return "", err
	}
	return a.InventorySvc.UpgradeAll()
}

func (a *App) ListInstalled() (string, error) {
	if err := a.requireInventorySvc(); err != nil {
		return "", err
	}
	return a.InventorySvc.ListInstalled()
}

func (a *App) GetInventory() (models.InventoryReport, error) {
	if err := a.requireInventorySvc(); err != nil {
		return models.InventoryReport{}, err
	}
	return a.InventorySvc.GetInventory()
}

func (a *App) RefreshInventory() (models.InventoryReport, error) {
	if err := a.requireInventorySvc(); err != nil {
		return models.InventoryReport{}, err
	}
	return a.InventorySvc.RefreshInventory()
}

func (a *App) RefreshNetworkConnections() (models.NetworkConnectionsReport, error) {
	if err := a.requireInventorySvc(); err != nil {
		return models.NetworkConnectionsReport{}, err
	}
	return a.InventorySvc.RefreshNetworkConnections()
}

func (a *App) SyncNetworkConnections() error {
	if err := a.requireInventorySvc(); err != nil {
		return err
	}
	return a.InventorySvc.SyncNetworkConnections(context.Background())
}

// SyncStartupAndScheduledTasks re-coleta e envia itens de inicialização e
// tarefas agendadas para a API (sync parcial, usado pós-ação de comando).
func (a *App) SyncStartupAndScheduledTasks() error {
	if err := a.requireInventorySvc(); err != nil {
		return err
	}
	return a.InventorySvc.SyncStartupAndScheduledTasks(context.Background())
}

func (a *App) RefreshSoftware() ([]models.SoftwareItem, error) {
	if err := a.requireInventorySvc(); err != nil {
		return []models.SoftwareItem{}, err
	}
	return a.InventorySvc.RefreshSoftware()
}

func (a *App) RefreshStartupItems() ([]models.StartupItem, error) {
	if err := a.requireInventorySvc(); err != nil {
		return []models.StartupItem{}, err
	}
	return a.InventorySvc.RefreshStartupItems()
}

func (a *App) RefreshListeningPorts() ([]models.ListeningPortInfo, error) {
	if err := a.requireInventorySvc(); err != nil {
		return []models.ListeningPortInfo{}, err
	}
	return a.InventorySvc.RefreshListeningPorts()
}

func (a *App) GetOsqueryStatus() (models.OsqueryStatus, error) {
	if err := a.requireInventorySvc(); err != nil {
		return models.OsqueryStatus{}, err
	}
	return a.InventorySvc.GetOsqueryStatus()
}

func (a *App) InstallOsquery() (string, error) {
	if err := a.requireInventorySvc(); err != nil {
		return "", err
	}
	return a.InventorySvc.InstallOsquery()
}

func (a *App) collectInventoryWithHeartbeat(ctx context.Context) (models.InventoryReport, error) {
	if err := a.requireInventorySvc(); err != nil {
		return models.InventoryReport{}, err
	}
	_ = ctx
	return a.InventorySvc.GetInventory()
}

func (a *App) pulseInventoryHeartbeat() {
}
