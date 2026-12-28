//go:build linux

package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const maxLinuxBinarySize = 512 * 1024 * 1024 // 512 MiB

type linuxArtifactFormat int

const (
	linuxArtifactUnknown linuxArtifactFormat = iota
	linuxArtifactELF
	linuxArtifactTarGz
	linuxArtifactDeb
	linuxArtifactRPM
)

var (
	elfMagic  = []byte{0x7f, 'E', 'L', 'F'}
	gzipMagic = []byte{0x1f, 0x8b}
	debMagic  = []byte("!<arch>\n")
	rpmMagic  = []byte{0xed, 0xab, 0xee, 0xdb}
)

// launchInstaller executa atualização no Linux suportando binário ELF direto,
// arquivo .tar.gz (extraindo discovery-agent/discovery-service), pacote .deb
// (apt-get) e pacote .rpm (dnf/rpm):
// 1) verifica assinatura Ed25519 (fail-closed quando política/chave/.sig estiver ativa)
// 2) despacha por formato (ELF / tar.gz / deb / rpm)
// 3) para ELF/tar.gz: valida executável (--version), faz backup (.bak) e rename atômico
// 4) restaura contexto SELinux (restorecon -F) se disponível
// 5) reinicia discovery-agent via systemctl --no-block
func (u *Updater) launchInstaller(candidatePath string) error {
	if err := verifyArtifactSignature(candidatePath, candidatePath+".sig", u.policy().RequireSignatureValidation); err != nil {
		return fmt.Errorf("verificacao de assinatura Ed25519 falhou: %w", err)
	}

	targetPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	if resolved, rErr := filepath.EvalSymlinks(targetPath); rErr == nil {
		targetPath = resolved
	}

	format, err := detectLinuxArtifactFormat(candidatePath)
	if err != nil {
		return fmt.Errorf("detectar formato do artefato: %w", err)
	}

	switch format {
	case linuxArtifactDeb:
		if err := installDebPackage(candidatePath); err != nil {
			return err
		}
		// O postinstall.sh do pacote .deb já reinicia discovery-agent;
		// evitar restart duplicado via systemctl.
		restoreSELinuxContext(targetPath)
		return nil

	case linuxArtifactRPM:
		if err := installRPMPackage(candidatePath); err != nil {
			return err
		}
		// O postinstall.sh do pacote .rpm já reinicia discovery-agent;
		// evitar restart duplicado via systemctl.
		restoreSELinuxContext(targetPath)
		return nil

	case linuxArtifactTarGz:
		extractedPath, err := extractTarGzBinary(candidatePath, filepath.Dir(targetPath))
		if err != nil {
			return fmt.Errorf("extrair tar.gz: %w", err)
		}
		defer os.Remove(extractedPath)
		return replaceBinaryAtomic(extractedPath, targetPath)

	case linuxArtifactELF:
		return replaceBinaryAtomic(candidatePath, targetPath)

	default:
		return fmt.Errorf("formato de artefato Linux nao suportado: %s", candidatePath)
	}
}

func detectLinuxArtifactFormat(path string) (linuxArtifactFormat, error) {
	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".deb"):
		return linuxArtifactDeb, nil
	case strings.HasSuffix(lower, ".rpm"):
		return linuxArtifactRPM, nil
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return linuxArtifactTarGz, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return linuxArtifactUnknown, err
	}
	defer f.Close()

	var header [8]byte
	n, err := io.ReadFull(f, header[:])
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return linuxArtifactUnknown, err
	}
	magic := header[:n]

	switch {
	case len(magic) >= len(debMagic) && bytes.HasPrefix(magic, debMagic):
		return linuxArtifactDeb, nil
	case len(magic) >= len(rpmMagic) && bytes.HasPrefix(magic, rpmMagic):
		return linuxArtifactRPM, nil
	case len(magic) >= len(gzipMagic) && bytes.HasPrefix(magic, gzipMagic):
		return linuxArtifactTarGz, nil
	case len(magic) >= len(elfMagic) && bytes.HasPrefix(magic, elfMagic):
		return linuxArtifactELF, nil
	default:
		return linuxArtifactUnknown, nil
	}
}

func extractTarGzBinary(archivePath, destDir string) (string, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("abrir gzip: %w", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("ler tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		cleanName := filepath.Clean(hdr.Name)
		if strings.HasPrefix(cleanName, "..") || filepath.IsAbs(cleanName) {
			return "", fmt.Errorf("entrada tar insegura: %s", hdr.Name)
		}
		base := filepath.Base(cleanName)
		if base != "discovery-agent" && base != "discovery-service" {
			continue
		}

		tmpFile, err := os.CreateTemp(destDir, ".discovery-agent-extract-*")
		if err != nil {
			return "", fmt.Errorf("criar arquivo temporario de extracao: %w", err)
		}
		tmpPath := tmpFile.Name()

		written, err := io.Copy(tmpFile, io.LimitReader(tr, maxLinuxBinarySize+1))
		if err != nil {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
			return "", fmt.Errorf("copiar binario do tar.gz: %w", err)
		}
		if written > maxLinuxBinarySize {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
			return "", fmt.Errorf("binario no tar.gz excede limite de %d bytes", maxLinuxBinarySize)
		}
		if err := tmpFile.Sync(); err != nil {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
			return "", err
		}
		if err := tmpFile.Close(); err != nil {
			_ = os.Remove(tmpPath)
			return "", err
		}
		if err := os.Chmod(tmpPath, 0o755); err != nil {
			_ = os.Remove(tmpPath)
			return "", err
		}
		return tmpPath, nil
	}

	return "", fmt.Errorf("binario discovery-agent/discovery-service nao encontrado em %s", archivePath)
}

func ensurePackageExt(absPath, wantExt string) (pkgPath string, cleanup func(), err error) {
	if strings.HasSuffix(strings.ToLower(absPath), wantExt) {
		return absPath, func() {}, nil
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(absPath), "selfupdate-pkg-*"+wantExt)
	if err != nil {
		return "", nil, err
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	if err := copyFileAtomic(absPath, tmpPath, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return "", nil, err
	}
	return tmpPath, func() { _ = os.Remove(tmpPath) }, nil
}

func installDebPackage(pkgPath string) error {
	absPath, err := filepath.Abs(pkgPath)
	if err != nil {
		return fmt.Errorf("resolver caminho .deb: %w", err)
	}
	installPath, cleanup, err := ensurePackageExt(absPath, ".deb")
	if err != nil {
		return fmt.Errorf("preparar pacote .deb: %w", err)
	}
	defer cleanup()

	aptGet, err := exec.LookPath("apt-get")
	if err != nil {
		return fmt.Errorf("apt-get nao encontrado para instalar pacote .deb: %w", err)
	}
	cmd := exec.Command(aptGet, "install", "-y", installPath)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("apt-get install -y falhou: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func installRPMPackage(pkgPath string) error {
	absPath, err := filepath.Abs(pkgPath)
	if err != nil {
		return fmt.Errorf("resolver caminho .rpm: %w", err)
	}
	installPath, cleanup, err := ensurePackageExt(absPath, ".rpm")
	if err != nil {
		return fmt.Errorf("preparar pacote .rpm: %w", err)
	}
	defer cleanup()

	if dnf, err := exec.LookPath("dnf"); err == nil {
		if out, err := exec.Command(dnf, "install", "-y", installPath).CombinedOutput(); err != nil {
			return fmt.Errorf("dnf install -y falhou: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if rpm, err := exec.LookPath("rpm"); err == nil {
		if out, err := exec.Command(rpm, "-Uvh", "--replacepkgs", installPath).CombinedOutput(); err != nil {
			return fmt.Errorf("rpm -Uvh falhou: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	return fmt.Errorf("nem dnf nem rpm encontrados para instalar pacote .rpm")
}

func replaceBinaryAtomic(candidatePath, targetPath string) error {
	dir := filepath.Dir(targetPath)
	stagedPath := filepath.Join(dir, ".discovery-agent.new")
	backupPath := targetPath + ".bak"

	// Faz stage no mesmo diretório do binário alvo (ex.: /usr/bin/.discovery-agent.new)
	// ANTES de executar --version para evitar EACCES em montagens /var com noexec.
	if err := copyFileAtomic(candidatePath, stagedPath, 0o755); err != nil {
		return fmt.Errorf("stage binary: %w", err)
	}

	// Sanity check ELF / arch no arquivo já em stage (filesystem executável) antes de trocar o binário
	checkCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(checkCtx, stagedPath, "--version").CombinedOutput(); err != nil {
		_ = os.Remove(stagedPath)
		return fmt.Errorf("sanity check --version falhou: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	if err := copyFileAtomic(targetPath, backupPath, 0o755); err != nil {
		_ = os.Remove(stagedPath)
		return fmt.Errorf("backup binary: %w", err)
	}

	if err := os.Rename(stagedPath, targetPath); err != nil {
		_ = os.Remove(stagedPath)
		return fmt.Errorf("atomic rename: %w", err)
	}

	postInstallLinux(targetPath)
	return nil
}

func restoreSELinuxContext(targetPath string) {
	// Preserva/restaura contexto SELinux em RHEL/Rocky/Alma (enforcing)
	if restorecon, err := exec.LookPath("restorecon"); err == nil {
		_ = exec.Command(restorecon, "-F", targetPath).Run()
	}
}

func postInstallLinux(targetPath string) {
	restoreSELinuxContext(targetPath)

	// Dispara restart assíncrono via systemd
	if systemctl, err := exec.LookPath("systemctl"); err == nil {
		_ = exec.Command(systemctl, "restart", "--no-block", "discovery-agent").Start()
	}
}

func copyFileAtomic(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Chmod(mode); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}
