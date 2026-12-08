package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"discovery/app/agentconfig"
	"discovery/app/core/tlsutil"
)

const (
	brandingCacheDirName     = "branding-cache"
	brandingManifestFileName = "manifest.json"
	maxBrandingAssetBytes    = 1 << 20 // 1 MiB
	brandingDownloadTimeout  = 15 * time.Second
	brandingMaxRedirects     = 5
	brandingSlotLogoLight    = "logo-light"
	brandingSlotLogoDark     = "logo-dark"
	brandingSlotLogo         = "logo"
	brandingSlotFavicon      = "favicon"
	maxBrandingFaviconBytes  = 256 << 10 // 256 KiB
	defaultBrandAppName      = "Discovery"
	defaultBrandDisplayName  = "Discovery Agent"
	defaultBrandPrimaryColor = "#6366f1"
	defaultBrandSecondaryClr = "#ec4899"
)

var (
	validBrandingSlotFileRe     = regexp.MustCompile(`^(?:(?:logo-light|logo-dark|logo)\.(?:png|jpg|webp)|favicon\.(?:png|jpg|webp|ico))$`)
	validInternalBrandingPathRe = regexp.MustCompile(`^/api/v1/public/branding/assets/(logo-light|logo-dark|favicon)(\?v=[a-zA-Z0-9_-]{1,64})?$`)
)

// AgentBrandingPayload é o contrato exposto ao WebView (via Wails GetAgentBranding
// e evento "branding:updated") e trafegado via IPC entre serviço e companion UI.
// Todas as imagens são entregues como data-URIs para cumprir a política B13
// (zero requisições externas na renderização do WebView).
type AgentBrandingPayload struct {
	ApplicationName  string `json:"applicationName"`
	PrimaryColor     string `json:"primaryColor"`
	SecondaryColor   string `json:"secondaryColor"`
	SidebarColor     string `json:"sidebarColor"`
	HeaderColor      string `json:"headerColor"`
	CompanyName      string `json:"companyName"`
	CompanyWebsite   string `json:"companyWebsite"`
	SupportEmail     string `json:"supportEmail"`
	LogoLightDataURL string `json:"logoLightDataUrl"`
	LogoDarkDataURL  string `json:"logoDarkDataUrl"`
	LogoDataURL      string `json:"logoDataUrl"`
	FaviconDataURL   string `json:"faviconDataUrl,omitempty"`
}

type brandingManifestSlot struct {
	URL      string `json:"url"`
	File     string `json:"file"`
	MimeType string `json:"mimeType"`
	SHA256   string `json:"sha256"`
}

type brandingManifest struct {
	ApplicationName string                          `json:"applicationName"`
	PrimaryColor    string                          `json:"primaryColor"`
	SecondaryColor  string                          `json:"secondaryColor"`
	SidebarColor    string                          `json:"sidebarColor,omitempty"`
	HeaderColor     string                          `json:"headerColor,omitempty"`
	CompanyName     string                          `json:"companyName,omitempty"`
	CompanyWebsite  string                          `json:"companyWebsite,omitempty"`
	SupportEmail    string                          `json:"supportEmail,omitempty"`
	Slots           map[string]brandingManifestSlot `json:"slots"`
}

func defaultAgentBrandingPayload() AgentBrandingPayload {
	return AgentBrandingPayload{
		ApplicationName: defaultBrandAppName,
		PrimaryColor:    defaultBrandPrimaryColor,
		SecondaryColor:  defaultBrandSecondaryClr,
	}
}

func brandingPayloadFromConfig(cfg agentconfig.AgentBrandingConfig, prev AgentBrandingPayload) AgentBrandingPayload {
	norm := agentconfig.NormalizeAgentBrandingConfig(cfg)
	out := defaultAgentBrandingPayload()
	out.ApplicationName = norm.ApplicationName
	out.PrimaryColor = norm.PrimaryColor
	out.SecondaryColor = norm.SecondaryColor
	out.SidebarColor = norm.SidebarColor
	out.HeaderColor = norm.HeaderColor
	out.CompanyName = norm.CompanyName
	out.CompanyWebsite = norm.CompanyWebsite
	out.SupportEmail = norm.SupportEmail
	if norm.LogoLightURL != "" {
		out.LogoLightDataURL = prev.LogoLightDataURL
	}
	if norm.LogoDarkURL != "" {
		out.LogoDarkDataURL = prev.LogoDarkDataURL
	}
	if norm.LogoURL != "" {
		out.LogoDataURL = prev.LogoDataURL
	}
	if norm.FaviconURL != "" {
		out.FaviconDataURL = prev.FaviconDataURL
	}
	return out
}

func normalizeAgentBrandingPayload(in AgentBrandingPayload) AgentBrandingPayload {
	out := defaultAgentBrandingPayload()
	if s := strings.TrimSpace(in.ApplicationName); s != "" {
		out.ApplicationName = s
	}
	if isValidBrandingHex(in.PrimaryColor) {
		out.PrimaryColor = strings.ToLower(strings.TrimSpace(in.PrimaryColor))
	}
	if isValidBrandingHex(in.SecondaryColor) {
		out.SecondaryColor = strings.ToLower(strings.TrimSpace(in.SecondaryColor))
	}
	if isValidBrandingHex(in.SidebarColor) {
		out.SidebarColor = strings.ToLower(strings.TrimSpace(in.SidebarColor))
	}
	if isValidBrandingHex(in.HeaderColor) {
		out.HeaderColor = strings.ToLower(strings.TrimSpace(in.HeaderColor))
	}
	out.CompanyName = strings.TrimSpace(in.CompanyName)
	out.CompanyWebsite = strings.TrimSpace(in.CompanyWebsite)
	out.SupportEmail = strings.TrimSpace(in.SupportEmail)
	if isSafeBrandingDataURI(in.LogoLightDataURL) {
		out.LogoLightDataURL = in.LogoLightDataURL
	}
	if isSafeBrandingDataURI(in.LogoDarkDataURL) {
		out.LogoDarkDataURL = in.LogoDarkDataURL
	}
	if isSafeBrandingDataURI(in.LogoDataURL) {
		out.LogoDataURL = in.LogoDataURL
	}
	if _, ok := decodeBrandingTrayIconDataURI(in.FaviconDataURL); ok {
		out.FaviconDataURL = strings.TrimSpace(in.FaviconDataURL)
	}
	return out
}

func isValidBrandingHex(raw string) bool {
	s := strings.TrimSpace(raw)
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func isSafeBrandingDataURI(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	return strings.HasPrefix(s, "data:image/png;base64,") ||
		strings.HasPrefix(s, "data:image/jpeg;base64,") ||
		strings.HasPrefix(s, "data:image/webp;base64,")
}

func decodeBrandingTrayIconDataURI(raw string) ([]byte, bool) {
	s := strings.TrimSpace(raw)
	var b64 string
	switch {
	case strings.HasPrefix(s, "data:image/png;base64,"):
		b64 = strings.TrimPrefix(s, "data:image/png;base64,")
	case strings.HasPrefix(s, "data:image/x-icon;base64,"):
		b64 = strings.TrimPrefix(s, "data:image/x-icon;base64,")
	default:
		return nil, false
	}
	if b64 == "" || base64.StdEncoding.DecodedLen(len(b64)) > maxBrandingFaviconBytes+4 {
		return nil, false
	}
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(decoded) == 0 || len(decoded) > maxBrandingFaviconBytes {
		return nil, false
	}
	if !isTrayCompatibleIconMagic(decoded) {
		return nil, false
	}
	return decoded, true
}

func brandingCacheDir() string {
	return filepath.Join(GetDataDir(), brandingCacheDirName)
}

// GetAgentBranding devolve o payload atual de branding com logos embutidos como
// data-URI. Em ServiceMode carrega o manifest persistido em disco na primeira
// leitura; em modo companion lê apenas o estado hidratado em memória via IPC.
func (a *App) GetAgentBranding() AgentBrandingPayload {
	if a == nil {
		return defaultAgentBrandingPayload()
	}

	if a.RuntimeFlags.ServiceMode {
		a.brandingMu.RLock()
		loaded := a.brandingDiskLoaded
		a.brandingMu.RUnlock()
		if !loaded {
			a.loadBrandingCacheFromDisk()
		}
	}

	a.brandingMu.RLock()
	ready := a.brandingReady
	payload := a.brandingPayload
	a.brandingMu.RUnlock()

	if ready {
		return normalizeAgentBrandingPayload(payload)
	}

	cfg := a.GetAgentConfiguration()
	return brandingPayloadFromConfig(cfg.BrandingSettings, AgentBrandingPayload{})
}

// effectiveBrandName devolve o nome curto da marca (ApplicationName) com
// fallback "Discovery", usado em tooltips do Tray e títulos da UI.
func (a *App) effectiveBrandName() string {
	if a == nil {
		return defaultBrandAppName
	}
	cfg := a.GetAgentConfiguration()
	if name := strings.TrimSpace(cfg.BrandingSettings.ApplicationName); name != "" {
		return name
	}
	a.brandingMu.RLock()
	appName := strings.TrimSpace(a.brandingPayload.ApplicationName)
	a.brandingMu.RUnlock()
	if appName != "" {
		return appName
	}
	return defaultBrandAppName
}

// effectiveBrandDisplayName devolve o nome de exibição completo da marca para
// prompts nativos Win32 (CompanyName → ApplicationName → "Discovery Agent").
func (a *App) effectiveBrandDisplayName() string {
	if a == nil {
		return defaultBrandDisplayName
	}
	cfg := a.GetAgentConfiguration()
	a.brandingMu.RLock()
	bp := a.brandingPayload
	a.brandingMu.RUnlock()
	return firstNonEmptyBranding(
		cfg.BrandingSettings.CompanyName,
		bp.CompanyName,
		cfg.BrandingSettings.ApplicationName,
		bp.ApplicationName,
		cfg.NotificationBranding.CompanyName,
		defaultBrandDisplayName,
	)
}

// cachedTrayIconBytes devolve os bytes do favicon em cache compatíveis com o
// SystemTray do Windows (PNG ou ICO), ou nil quando ausente/inválido.
func (a *App) cachedTrayIconBytes() []byte {
	if a == nil {
		return nil
	}
	a.brandingMu.RLock()
	defer a.brandingMu.RUnlock()
	if len(a.trayIconBytes) == 0 {
		return nil
	}
	out := make([]byte, len(a.trayIconBytes))
	copy(out, a.trayIconBytes)
	return out
}

func firstNonEmptyBranding(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// applyBrandingFromAgentConfig atualiza imediatamente o estado de branding em
// memória a partir da configuração e, exclusivamente em ServiceMode, dispara a
// sincronização offline dos ativos visuais em background.
func (a *App) applyBrandingFromAgentConfig(cfg agentconfig.AgentBrandingConfig) {
	if a == nil {
		return
	}
	if a.RuntimeFlags.ServiceMode {
		a.brandingMu.RLock()
		loaded := a.brandingDiskLoaded
		a.brandingMu.RUnlock()
		if !loaded {
			a.loadBrandingCacheFromDisk()
		}
	}
	norm := agentconfig.NormalizeAgentBrandingConfig(cfg)

	a.brandingMu.Lock()
	next := brandingPayloadFromConfig(norm, a.brandingPayload)
	changed := !a.brandingReady || a.brandingPayload != next
	a.brandingPayload = next
	a.brandingReady = true
	a.brandingMu.Unlock()

	a.updateTrayTooltip()
	if changed {
		a.EmitEvent("branding:updated", next)
	}

	if !a.RuntimeFlags.ServiceMode {
		return
	}

	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go a.syncBrandingAssets(ctx, norm)
}

// applyCompanionBrandingPayload adota um AgentBrandingPayload recebido do
// serviço via IPC (modo companion), mantendo zero acesso a disco/HTTP.
func (a *App) applyCompanionBrandingPayload(rawPayload AgentBrandingPayload) {
	if a == nil {
		return
	}
	payload := normalizeAgentBrandingPayload(rawPayload)
	var nextTrayIcon []byte
	if decoded, ok := decodeBrandingTrayIconDataURI(payload.FaviconDataURL); ok {
		nextTrayIcon = decoded
	}

	a.brandingMu.Lock()
	trayChanged := !bytes.Equal(a.trayIconBytes, nextTrayIcon)
	a.brandingPayload = payload
	a.trayIconBytes = nextTrayIcon
	a.brandingReady = true
	a.brandingMu.Unlock()

	if trayChanged {
		a.trayIconState.Store(trayIconStateUnknown)
		a.syncTrayVisualState()
	}

	a.AgentConfigMu.Lock()
	a.AgentConfig.BrandingSettings.ApplicationName = payload.ApplicationName
	a.AgentConfig.BrandingSettings.PrimaryColor = payload.PrimaryColor
	a.AgentConfig.BrandingSettings.SecondaryColor = payload.SecondaryColor
	a.AgentConfig.BrandingSettings.SidebarColor = payload.SidebarColor
	a.AgentConfig.BrandingSettings.HeaderColor = payload.HeaderColor
	a.AgentConfig.BrandingSettings.CompanyName = payload.CompanyName
	a.AgentConfig.BrandingSettings.CompanyWebsite = payload.CompanyWebsite
	a.AgentConfig.BrandingSettings.SupportEmail = payload.SupportEmail
	a.AgentConfigMu.Unlock()

	configureRemoteConsentBrand(a.effectiveBrandDisplayName())
	configureRemoteConsentBrandColor(payload.PrimaryColor)
}

// loadBrandingCacheFromDisk lê manifest.json e os logos locais em
// branding-cache. Deve ser chamado apenas em ServiceMode.
func (a *App) loadBrandingCacheFromDisk() {
	if a == nil || !a.RuntimeFlags.ServiceMode {
		return
	}
	a.brandingSyncMu.Lock()
	dir := brandingCacheDir()
	manifest, ok := readBrandingManifest(dir)
	var loadedPayload AgentBrandingPayload
	var loadedTrayIcon []byte
	if ok {
		loadedPayload = AgentBrandingPayload{
			ApplicationName: manifest.ApplicationName,
			PrimaryColor:    manifest.PrimaryColor,
			SecondaryColor:  manifest.SecondaryColor,
			SidebarColor:    manifest.SidebarColor,
			HeaderColor:     manifest.HeaderColor,
			CompanyName:     manifest.CompanyName,
			CompanyWebsite:  manifest.CompanyWebsite,
			SupportEmail:    manifest.SupportEmail,
		}
		if slot, exists := manifest.Slots[brandingSlotLogoLight]; exists {
			loadedPayload.LogoLightDataURL = loadCachedBrandingSlotDataURI(dir, slot)
		}
		if slot, exists := manifest.Slots[brandingSlotLogoDark]; exists {
			loadedPayload.LogoDarkDataURL = loadCachedBrandingSlotDataURI(dir, slot)
		}
		if slot, exists := manifest.Slots[brandingSlotLogo]; exists {
			loadedPayload.LogoDataURL = loadCachedBrandingSlotDataURI(dir, slot)
		}
		if slot, exists := manifest.Slots[brandingSlotFavicon]; exists {
			if rawFav, favMime, okFav := loadCachedBrandingSlotBytes(dir, slot, maxBrandingFaviconBytes, true); okFav && isTrayCompatibleIconMagic(rawFav) {
				loadedTrayIcon = rawFav
				loadedPayload.FaviconDataURL = encodeBrandingDataURI(favMime, rawFav)
			}
		}
		loadedPayload = normalizeAgentBrandingPayload(loadedPayload)
	}
	a.brandingSyncMu.Unlock()

	a.brandingMu.Lock()
	a.brandingDiskLoaded = true
	if len(loadedTrayIcon) > 0 {
		a.trayIconBytes = loadedTrayIcon
	}
	if ok && !a.brandingReady {
		a.brandingPayload = loadedPayload
		a.brandingReady = true
	} else if ok {
		// Preserva o estado em memória se applyBrandingFromAgentConfig já rodou,
		// preenchendo apenas slots vazios já persistidos em disco.
		if a.brandingPayload.LogoLightDataURL == "" {
			a.brandingPayload.LogoLightDataURL = loadedPayload.LogoLightDataURL
		}
		if a.brandingPayload.LogoDarkDataURL == "" {
			a.brandingPayload.LogoDarkDataURL = loadedPayload.LogoDarkDataURL
		}
		if a.brandingPayload.LogoDataURL == "" {
			a.brandingPayload.LogoDataURL = loadedPayload.LogoDataURL
		}
	}
	a.brandingMu.Unlock()
}

func readBrandingManifest(dir string) (brandingManifest, bool) {
	manifestPath := filepath.Join(dir, brandingManifestFileName)
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return brandingManifest{}, false
	}
	var m brandingManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return brandingManifest{}, false
	}
	if m.Slots == nil {
		m.Slots = make(map[string]brandingManifestSlot)
	}
	return m, true
}

func loadCachedBrandingSlotBytes(dir string, slot brandingManifestSlot, maxBytes int64, allowICO bool) ([]byte, string, bool) {
	file := strings.TrimSpace(slot.File)
	if !validBrandingSlotFileRe.MatchString(file) {
		return nil, "", false
	}
	f, err := os.Open(filepath.Join(dir, file))
	if err != nil {
		return nil, "", false
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(data) == 0 || int64(len(data)) > maxBytes {
		return nil, "", false
	}
	mimeType, _, ok := detectBrandingAssetMagic(data, allowICO)
	if !ok {
		return nil, "", false
	}
	return data, mimeType, true
}

func loadCachedBrandingSlotDataURI(dir string, slot brandingManifestSlot) string {
	data, mimeType, ok := loadCachedBrandingSlotBytes(dir, slot, maxBrandingAssetBytes, false)
	if !ok {
		return ""
	}
	return encodeBrandingDataURI(mimeType, data)
}

// syncBrandingAssets baixa e persiste atomicamente os logos configurados em
// branding-cache (somente ServiceMode) e emite "branding:updated".
func (a *App) syncBrandingAssets(ctx context.Context, rawCfg agentconfig.AgentBrandingConfig) {
	if a == nil || !a.RuntimeFlags.ServiceMode {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	seq := atomic.AddUint64(&a.brandingSyncSeq, 1)
	cfg := agentconfig.NormalizeAgentBrandingConfig(rawCfg)
	dbg := a.getDebugConfigInternal()
	apiBase := resolveBrandingAPIBase(dbg.APIScheme(), dbg.ApiServer)

	a.brandingSyncMu.Lock()
	if atomic.LoadUint64(&a.brandingSyncSeq) != seq {
		a.brandingSyncMu.Unlock()
		return
	}

	cacheDir := brandingCacheDir()
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		a.brandingSyncMu.Unlock()
		a.Logs.Append("[branding] falha ao criar diretorio de cache: " + err.Error())
		return
	}

	existing, _ := readBrandingManifest(cacheDir)
	if existing.Slots == nil {
		existing.Slots = make(map[string]brandingManifestSlot)
	}

	nextManifest := brandingManifest{
		ApplicationName: cfg.ApplicationName,
		PrimaryColor:    cfg.PrimaryColor,
		SecondaryColor:  cfg.SecondaryColor,
		SidebarColor:    cfg.SidebarColor,
		HeaderColor:     cfg.HeaderColor,
		CompanyName:     cfg.CompanyName,
		CompanyWebsite:  cfg.CompanyWebsite,
		SupportEmail:    cfg.SupportEmail,
		Slots:           make(map[string]brandingManifestSlot, 3),
	}

	slotURLs := map[string]string{
		brandingSlotLogoLight: cfg.LogoLightURL,
		brandingSlotLogoDark:  cfg.LogoDarkURL,
		brandingSlotLogo:      cfg.LogoURL,
		brandingSlotFavicon:   cfg.FaviconURL,
	}
	slotDataURIs := make(map[string]string, 3)
	var nextTrayIconBytes []byte

	for _, slotName := range []string{brandingSlotLogoLight, brandingSlotLogoDark, brandingSlotLogo, brandingSlotFavicon} {
		isFavicon := slotName == brandingSlotFavicon
		maxBytes := int64(maxBrandingAssetBytes)
		if isFavicon {
			maxBytes = maxBrandingFaviconBytes
		}
		if atomic.LoadUint64(&a.brandingSyncSeq) != seq {
			a.brandingSyncMu.Unlock()
			return
		}
		rawURL := strings.TrimSpace(slotURLs[slotName])
		if rawURL == "" {
			cleanupStaleBrandingSlotFiles(cacheDir, slotName, "")
			continue
		}

		resolvedURL, err := resolveBrandingAssetURL(apiBase, rawURL)
		if err != nil {
			a.Logs.Append(fmt.Sprintf("[branding] URL invalida para %s (%q): %v", slotName, rawURL, err))
			cleanupStaleBrandingSlotFiles(cacheDir, slotName, "")
			continue
		}

		if prevSlot, ok := existing.Slots[slotName]; ok && prevSlot.URL == resolvedURL {
			if cachedBytes, mimeType, okCache := loadCachedBrandingSlotBytes(cacheDir, prevSlot, maxBytes, isFavicon); okCache {
				nextManifest.Slots[slotName] = prevSlot
				if isFavicon {
					if isTrayCompatibleIconMagic(cachedBytes) {
						nextTrayIconBytes = cachedBytes
						slotDataURIs[slotName] = encodeBrandingDataURI(mimeType, cachedBytes)
					}
				} else {
					slotDataURIs[slotName] = encodeBrandingDataURI(mimeType, cachedBytes)
				}
				continue
			}
		}

		imgBytes, mimeType, ext, err := downloadBrandingAssetWithLimit(ctx, resolvedURL, maxBytes, isFavicon)
		if atomic.LoadUint64(&a.brandingSyncSeq) != seq {
			a.brandingSyncMu.Unlock()
			return
		}
		if err != nil {
			a.Logs.Append(fmt.Sprintf("[branding] falha ao baixar %s: %v", slotName, err))
			if prevSlot, ok := existing.Slots[slotName]; ok {
				if cachedBytes, prevMime, okCache := loadCachedBrandingSlotBytes(cacheDir, prevSlot, maxBytes, isFavicon); okCache {
					nextManifest.Slots[slotName] = prevSlot
					if isFavicon {
						if isTrayCompatibleIconMagic(cachedBytes) {
							nextTrayIconBytes = cachedBytes
							slotDataURIs[slotName] = encodeBrandingDataURI(prevMime, cachedBytes)
						}
					} else {
						slotDataURIs[slotName] = encodeBrandingDataURI(prevMime, cachedBytes)
					}
				}
			}
			continue
		}

		fileName := slotName + ext
		cleanupStaleBrandingSlotFiles(cacheDir, slotName, fileName)
		destPath := filepath.Join(cacheDir, fileName)
		if err := writeFileAtomic(destPath, imgBytes, 0o644); err != nil {
			a.Logs.Append(fmt.Sprintf("[branding] falha ao salvar %s: %v", slotName, err))
			continue
		}

		sum := sha256.Sum256(imgBytes)
		nextManifest.Slots[slotName] = brandingManifestSlot{
			URL:      resolvedURL,
			File:     fileName,
			MimeType: mimeType,
			SHA256:   hex.EncodeToString(sum[:]),
		}
		if isFavicon {
			if isTrayCompatibleIconMagic(imgBytes) {
				nextTrayIconBytes = imgBytes
				slotDataURIs[slotName] = encodeBrandingDataURI(mimeType, imgBytes)
			}
		} else {
			slotDataURIs[slotName] = encodeBrandingDataURI(mimeType, imgBytes)
		}
	}

	if atomic.LoadUint64(&a.brandingSyncSeq) != seq {
		a.brandingSyncMu.Unlock()
		return
	}

	manifestBytes, err := json.MarshalIndent(nextManifest, "", "  ")
	if err == nil {
		if werr := writeFileAtomic(filepath.Join(cacheDir, brandingManifestFileName), manifestBytes, 0o644); werr != nil {
			a.Logs.Append("[branding] falha ao persistir manifest.json: " + werr.Error())
		}
	}
	a.brandingSyncMu.Unlock()

	payload := normalizeAgentBrandingPayload(AgentBrandingPayload{
		ApplicationName:  nextManifest.ApplicationName,
		PrimaryColor:     nextManifest.PrimaryColor,
		SecondaryColor:   nextManifest.SecondaryColor,
		SidebarColor:     nextManifest.SidebarColor,
		HeaderColor:      nextManifest.HeaderColor,
		CompanyName:      nextManifest.CompanyName,
		CompanyWebsite:   nextManifest.CompanyWebsite,
		SupportEmail:     nextManifest.SupportEmail,
		LogoLightDataURL: slotDataURIs[brandingSlotLogoLight],
		LogoDarkDataURL:  slotDataURIs[brandingSlotLogoDark],
		LogoDataURL:      slotDataURIs[brandingSlotLogo],
		FaviconDataURL:   slotDataURIs[brandingSlotFavicon],
	})

	a.brandingMu.Lock()
	if atomic.LoadUint64(&a.brandingSyncSeq) != seq {
		a.brandingMu.Unlock()
		return
	}
	changed := !a.brandingReady || a.brandingPayload != payload
	trayChanged := !bytes.Equal(a.trayIconBytes, nextTrayIconBytes)
	a.brandingPayload = payload
	a.trayIconBytes = nextTrayIconBytes
	a.brandingReady = true
	a.brandingDiskLoaded = true
	a.brandingMu.Unlock()

	a.updateTrayTooltip()
	if trayChanged {
		a.trayIconState.Store(trayIconStateUnknown)
		a.syncTrayVisualState()
	}
	if changed {
		a.EmitEvent("branding:updated", payload)
	}
}

func resolveBrandingAPIBase(apiScheme, apiServer string) string {
	server := strings.TrimSpace(apiServer)
	if server == "" {
		return ""
	}
	if strings.Contains(server, "://") {
		return strings.TrimRight(server, "/")
	}
	scheme := strings.ToLower(strings.TrimSpace(apiScheme))
	if scheme != "http" && scheme != "https" {
		scheme = "https"
	}
	return scheme + "://" + strings.TrimRight(server, "/")
}

func resolveBrandingAssetURL(apiBase, rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errors.New("url vazia")
	}
	if strings.Contains(trimmed, "\\") || strings.Contains(trimmed, "..") || strings.HasPrefix(trimmed, "//") {
		return "", errors.New("caminho invalido")
	}
	if strings.HasPrefix(trimmed, "/") {
		if !validInternalBrandingPathRe.MatchString(trimmed) {
			return "", errors.New("caminho interno de branding invalido")
		}
		if strings.TrimSpace(apiBase) == "" {
			return "", errors.New("apiServer nao configurado para resolver asset relativo")
		}
		trimmed = strings.TrimRight(apiBase, "/") + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("scheme nao permitido: %q", parsed.Scheme)
	}
	if strings.TrimSpace(parsed.Host) == "" {
		return "", errors.New("host ausente")
	}
	return parsed.String(), nil
}

func downloadBrandingAsset(ctx context.Context, targetURL string) ([]byte, string, string, error) {
	return downloadBrandingAssetWithLimit(ctx, targetURL, maxBrandingAssetBytes, false)
}

func downloadBrandingAssetWithLimit(ctx context.Context, targetURL string, maxBytes int64, allowICO bool) ([]byte, string, string, error) {
	parsed, err := url.Parse(targetURL)
	if err != nil {
		return nil, "", "", err
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	if scheme != "http" && scheme != "https" {
		return nil, "", "", fmt.Errorf("scheme nao permitido: %q", parsed.Scheme)
	}

	client := tlsutil.NewHTTPClient(brandingDownloadTimeout)
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= brandingMaxRedirects {
			return errors.New("muitos redirecionamentos")
		}
		if req == nil || req.URL == nil {
			return errors.New("url de redirect invalida")
		}
		rScheme := strings.ToLower(strings.TrimSpace(req.URL.Scheme))
		if rScheme != "http" && rScheme != "https" {
			return fmt.Errorf("redirect para scheme nao permitido: %q", req.URL.Scheme)
		}
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", "", err
	}
	if allowICO {
		req.Header.Set("Accept", "image/png,image/x-icon,image/vnd.microsoft.icon,image/jpeg,image/webp")
	} else {
		req.Header.Set("Accept", "image/png,image/jpeg,image/webp")
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", "", err
	}
	if len(data) == 0 {
		return nil, "", "", errors.New("resposta vazia")
	}
	if int64(len(data)) > maxBytes {
		return nil, "", "", fmt.Errorf("asset excede limite de %d bytes", maxBytes)
	}

	mimeType, ext, ok := detectBrandingAssetMagic(data, allowICO)
	if !ok {
		return nil, "", "", errors.New("formato de imagem nao suportado")
	}
	return data, mimeType, ext, nil
}

// detectBrandingImageMagic valida exclusivamente por magic bytes (PNG, JPEG, WebP),
// bloqueando SVG, XML, HTML e qualquer conteúdo ativo.
func detectBrandingImageMagic(data []byte) (mimeType string, ext string, ok bool) {
	return detectBrandingAssetMagic(data, false)
}

func detectBrandingAssetMagic(data []byte, allowICO bool) (mimeType string, ext string, ok bool) {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
		return "image/png", ".png", true
	}
	if allowICO && len(data) >= 4 && bytes.Equal(data[:4], []byte{0x00, 0x00, 0x01, 0x00}) {
		return "image/x-icon", ".ico", true
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg", ".jpg", true
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp", ".webp", true
	}
	return "", "", false
}

// isTrayCompatibleIconMagic garante que o favicon em cache é PNG ou ICO antes
// de repassar ao systray nativo do Windows.
func isTrayCompatibleIconMagic(data []byte) bool {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
		return true
	}
	return len(data) >= 4 && bytes.Equal(data[:4], []byte{0x00, 0x00, 0x01, 0x00})
}

func encodeBrandingDataURI(mimeType string, data []byte) string {
	return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
}

func cleanupStaleBrandingSlotFiles(cacheDir, slotName, keepFile string) {
	for _, ext := range []string{".png", ".jpg", ".webp", ".ico"} {
		candidate := slotName + ext
		if candidate == keepFile {
			continue
		}
		_ = os.Remove(filepath.Join(cacheDir, candidate))
	}
}

func writeFileAtomic(destPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(destPath)
	tmpFile, err := os.CreateTemp(dir, ".branding-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
