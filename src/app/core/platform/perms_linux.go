//go:build linux

package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// EnsureSharedStagingAccess é no-op em Linux (o daemon opera como root com 0700).
func EnsureSharedStagingAccess(path string) error {
	return nil
}

// EnsureWorldReadable ajusta permissão 0644 para leitura local quando necessário.
func EnsureWorldReadable(filePath string) error {
	return os.Chmod(filePath, 0o644)
}

// HardenDataDirACL garante modo 0700 no diretório de dados/config do daemon Linux.
func HardenDataDirACL(dir string) error {
	if dir == "" {
		return nil
	}
	return os.Chmod(dir, 0o700)
}

// IsElevated retorna true quando executando como root (euid == 0).
func IsElevated() bool {
	return os.Geteuid() == 0
}

// HardenSecretFileACL restringe arquivos de segredo para 0600 root:root (quando root).
func HardenSecretFileACL(path string) error {
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	if os.Geteuid() == 0 {
		_ = os.Chown(path, 0, 0)
	}
	return nil
}

// VerifyTrustedSecretFileACL valida que o arquivo de segredo não é symlink,
// pertence ao dono esperado (root quando o daemon é root) e não expõe bits
// para grupo/outros (mode & 0077 == 0).
func VerifyTrustedSecretFileACL(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("arquivo de segredo não pode ser symlink: %s", path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("arquivo de segredo inválido (não regular): %s", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("permissão insegura em %s: %04o (esperado 0600)", path, info.Mode().Perm())
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 {
		if stat.Uid != 0 {
			return fmt.Errorf("proprietário inválido em %s: uid=%d (esperado 0/root)", path, stat.Uid)
		}
		parent := filepath.Dir(path)
		if pInfo, pErr := os.Lstat(parent); pErr == nil {
			if pInfo.Mode().Perm()&0o022 != 0 {
				return fmt.Errorf("diretório pai gravável por grupo/outros: %s (%04o)", parent, pInfo.Mode().Perm())
			}
		}
	}
	return nil
}

// VerifyTrustedSecretFileWritableSafety valida a segurança do diretório pai antes de escrita.
func VerifyTrustedSecretFileWritableSafety(path string) error {
	parent := filepath.Dir(path)
	pInfo, err := os.Lstat(parent)
	if err != nil {
		return err
	}
	if pInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("diretório de segredos não pode ser symlink: %s", parent)
	}
	if pInfo.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("diretório de segredos gravável por grupo/outros: %s (%04o)", parent, pInfo.Mode().Perm())
	}
	return nil
}

// VerifyTrustedExecutableACL valida que o executável não é gravável por grupo/outros.
func VerifyTrustedExecutableACL(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("executável não pode ser symlink: %s", path)
	}
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("executável gravável por grupo/outros: %s (%04o)", path, info.Mode().Perm())
	}
	return nil
}
