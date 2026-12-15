package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"discovery/app/core/platform"
)

func resolveP2PTempDir(goos string) string {
	if strings.EqualFold(strings.TrimSpace(goos), "windows") {
		return platform.P2PTempDir()
	}
	return filepath.Join(GetDataDir(), "TempP2P")
}

// p2pTempDirEnsureOnce aplica a ACL do staging uma vez por processo (M13:
// icacls.exe era spawnado em TODA chamada de p2pTempDir — inclusive sob
// c.mu.RLock do GetStatus e a cada gossip tick de 45s).
var p2pTempDirEnsureOnce sync.Once

func (a *App) p2pTempDir() string {
	dir := resolveP2PTempDir(runtime.GOOS)
	// Modelo seguro do staging (C7): SYSTEM/Administrators com Full Control
	// (quem escreve/publica é o serviço) e Everyone com Read+Execute —
	// usuários comuns podem ler/lançar instaladores, mas não alterá-los.
	p2pTempDirEnsureOnce.Do(func() {
		_ = platform.EnsureSharedStagingAccess(dir)
	})
	return dir
}

func (a *App) cleanupExpiredP2PTempArtifacts(now time.Time) (int, error) {
	cfg := a.GetP2PConfig()
	ttl := time.Duration(cfg.TempTTLHours) * time.Hour
	dir := a.p2pTempDir()
	removed, err := cleanupExpiredP2PTempDir(dir, ttl, now, func(line string) {
		a.Logs.Append(line)
	})
	if err != nil {
		return removed, err
	}
	if a.P2PCoord != nil {
		a.P2PCoord.SetLastCleanupUTC(now)
	}
	return removed, nil
}

func cleanupExpiredP2PTempDir(dir string, ttl time.Duration, now time.Time, logf func(string)) (int, error) {

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}

	// TTL curto para artefatos temporários de transferência (partial files, parts dirs).
	// Se a transferência falhou ou o RenameAtomic deixou orfão, limpamos em 1 hora.
	orphanTTL := 1 * time.Hour
	if orphanTTL > ttl {
		orphanTTL = ttl
	}

	removed := 0
	emptyDirs := make(map[string]struct{})
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if path == dir {
			return nil
		}

		// Diretórios .parts: limpar se expirados (transferência abortada/crash).
		if d.IsDir() && strings.HasSuffix(d.Name(), ".parts") {
			info, infoErr := d.Info()
			if infoErr != nil || now.Sub(info.ModTime()) < orphanTTL {
				emptyDirs[path] = struct{}{}
				return nil
			}
			if err := os.RemoveAll(path); err == nil {
				removed++
				if logf != nil {
					logf(fmt.Sprintf("[p2p] limpeza: diretorio de chunks orfao removido: %s", d.Name()))
				}
			}
			return nil
		}

		if d.IsDir() {
			emptyDirs[path] = struct{}{}
			return nil
		}

		// Arquivos .partial: limpar agressivamente (são temporários de montagem).
		// Se o RenameAtomic falhou, o .partial ficou orfão. Limpamos com TTL curto.
		if strings.HasSuffix(d.Name(), ".partial") {
			info, infoErr := d.Info()
			if infoErr != nil || now.Sub(info.ModTime()) < orphanTTL {
				return nil
			}
			if err := os.Remove(path); err == nil {
				removed++
				if logf != nil {
					logf(fmt.Sprintf("[p2p] limpeza: partial orfao removido: %s", d.Name()))
				}
			}
			return nil
		}

		// Arquivos .importing: temporários de import (single-pass).
		if strings.HasSuffix(d.Name(), ".importing") {
			info, infoErr := d.Info()
			if infoErr != nil || now.Sub(info.ModTime()) < orphanTTL {
				return nil
			}
			if err := os.Remove(path); err == nil {
				removed++
				if logf != nil {
					logf(fmt.Sprintf("[p2p] limpeza: importing orfao removido: %s", d.Name()))
				}
			}
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return nil
		}
		if isArtifactPinned(path) {
			return nil
		}
		if now.Sub(info.ModTime()) < ttl {
			return nil
		}
		if err := os.Remove(path); err != nil {
			return nil
		}
		removed++
		return nil
	})
	if err != nil {
		return removed, err
	}

	for dirPath := range emptyDirs {
		entries, err := os.ReadDir(dirPath)
		if err != nil {
			continue
		}
		if len(entries) == 0 {
			_ = os.Remove(dirPath)
		}
	}

	if removed > 0 && logf != nil {
		logf(fmt.Sprintf("[p2p] limpeza de temp concluida: %d item(ns) removido(s)", removed))
	}
	return removed, nil
}

func (a *App) clearAllP2PTempArtifacts(now time.Time) (int, error) {
	dir := a.p2pTempDir()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}

	removed := 0
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if err := os.RemoveAll(path); err != nil {
			return removed, err
		}
		removed++
	}

	if a.P2PCoord != nil {
		a.P2PCoord.SetLastCleanupUTC(now)

		a.P2PCoord.ResetSHA256Cache()

		// Remove manifests órfãos após limpeza total.
		a.P2PCoord.CollectOrphanArtifacts()
	}

	if removed > 0 {
		a.Logs.Append(fmt.Sprintf("[p2p] limpeza total de artifacts locais: %d item(ns) removido(s)", removed))
	}

	return removed, nil
}

const artifactPinSuffix = ".pin"

func artifactPinPath(artifactPath string) string {
	return strings.TrimSpace(artifactPath) + artifactPinSuffix
}

// isArtifactPinned verifica se um arquivo no cache P2P (ou seu arquivo base,
// no caso de sidecars .meta/.meta.json/.manifest.json) está fixado para não
// expirar no cleanup por TTL.
func isArtifactPinned(path string) bool {
	if strings.HasSuffix(path, artifactPinSuffix) {
		return true
	}
	if _, err := os.Stat(artifactPinPath(path)); err == nil {
		return true
	}
	for _, suffix := range []string{".meta.json", ".meta", ".manifest.json"} {
		if strings.HasSuffix(path, suffix) {
			base := strings.TrimSuffix(path, suffix)
			if _, err := os.Stat(artifactPinPath(base)); err == nil {
				return true
			}
		}
	}
	return false
}

func pinArtifactFile(artifactPath string) error {
	artifactPath = strings.TrimSpace(artifactPath)
	if artifactPath == "" {
		return fmt.Errorf("caminho do artifact vazio")
	}
	if _, err := os.Stat(artifactPath); err != nil {
		return err
	}
	return os.WriteFile(artifactPinPath(artifactPath), []byte(time.Now().UTC().Format(time.RFC3339)), 0o644)
}

func unpinArtifactFile(artifactPath string) error {
	pinPath := artifactPinPath(artifactPath)
	if err := os.Remove(pinPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
