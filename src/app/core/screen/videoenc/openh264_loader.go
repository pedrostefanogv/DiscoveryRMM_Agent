//go:build windows

package videoenc

import (
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"discovery/app/core/platform"
)

const (
	openH264DLLName = "openh264-2.4.1-win64.dll"
	openH264URL     = "https://ciscobinary.openh264.org/openh264-2.4.1-win64.dll.bz2"
	// SHA-256 oficial do openh264-2.4.1-win64.dll (Cisco v2.4.1) descomprimido.
	// A verificação SHA-256 é OBRIGATÓRIA; DISCOVERY_OPENH264_SHA256 serve apenas
	// como override explícito e nunca desabilita a checagem.
	openH264DefaultSHA256     = "081b0c081480d177cbfddfbc90b1613640e702f875897b30d8de195cde73dd34"
	openH264ExpectedSHA256Env = "DISCOVERY_OPENH264_SHA256"
)

var (
	openH264PathMu sync.Mutex
	openH264Cached string
)

func openH264CacheDir() (string, error) {
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		return filepath.Join(pd, "DiscoveryRMM", "codecs"), nil
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		return filepath.Join(filepath.Dir(exe), "codecs"), nil
	}
	return "", fmt.Errorf("diretório seguro de codecs indisponível (ProgramData e executável ausentes)")
}

func hardenCodecsDir(dir string) {
	if err := platform.HardenDataDirACL(dir); err != nil {
		log.Printf("videoenc: aviso ao endurecer ACL de %s: %v", dir, err)
	}
}

// EnsureOpenH264DLL garante que o binário oficial da Cisco OpenH264 esteja
// presente no cache local (baixando sob demanda via HTTPS se ausente).
// Em falha de rede/disco, retorna erro para o caller cair para Dirty-Rect WebP/JPEG.
func EnsureOpenH264DLL(ctx context.Context) (string, error) {
	openH264PathMu.Lock()
	defer openH264PathMu.Unlock()

	if openH264Cached != "" {
		if st, err := os.Stat(openH264Cached); err == nil && st.Size() > 100*1024 {
			return openH264Cached, nil
		}
		openH264Cached = ""
	}

	dir, err := openH264CacheDir()
	if err != nil {
		return "", err
	}
	target := filepath.Join(dir, openH264DLLName)
	if st, err := os.Stat(target); err == nil && st.Size() > 100*1024 {
		hardenCodecsDir(dir)
		if err := verifyOpenH264SHA256(target); err == nil {
			openH264Cached = target
			return target, nil
		}
		_ = os.Remove(target)
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("criar dir de codecs: %w", err)
	}
	hardenCodecsDir(dir)

	dlCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, openH264URL, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("baixar Cisco OpenH264: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download Cisco OpenH264 HTTP %d", resp.StatusCode)
	}

	f, err := os.CreateTemp(dir, "openh264-*.tmp")
	if err != nil {
		return "", err
	}
	tmp := f.Name()

	bz := bzip2.NewReader(io.LimitReader(resp.Body, 16*1024*1024))
	written, copyErr := io.Copy(f, io.LimitReader(bz, 32*1024*1024))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || written < 100*1024 {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("descomprimir Cisco OpenH264 falhou (bytes=%d): %v", written, copyErr)
	}

	if err := verifyPEHeader(tmp); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := verifyOpenH264SHA256(tmp); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}

	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}

	openH264Cached = target
	return target, nil
}

func verifyPEHeader(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var mz [2]byte
	if _, err := io.ReadFull(f, mz[:]); err != nil {
		return err
	}
	if mz[0] != 'M' || mz[1] != 'Z' {
		return fmt.Errorf("arquivo OpenH264 inválido (não é PE/DLL)")
	}
	return nil
}

func verifyOpenH264SHA256(path string) error {
	expected := strings.TrimSpace(strings.ToLower(os.Getenv(openH264ExpectedSHA256Env)))
	if expected == "" {
		expected = openH264DefaultSHA256
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != expected {
		return fmt.Errorf("hash SHA-256 OpenH264 divergente: got=%s want=%s", got, expected)
	}
	return nil
}
