//go:build !windows && !linux

package platform

// EnsureSharedStagingAccess is a no-op on non-Windows platforms.
func EnsureSharedStagingAccess(path string) error {
	return nil
}

// EnsureWorldReadable is a no-op on non-Windows platforms.
func EnsureWorldReadable(filePath string) error {
	return nil
}

// HardenDataDirACL is a no-op on non-Windows platforms (o modo 0o700 do
// diretório de dados já restringe no POSIX).
func HardenDataDirACL(dir string) error {
	return nil
}

// IsElevated is a no-op on non-Windows platforms (não há modelo UAC fora
// do Windows; considera elevado para não bloquear fluxos).
func IsElevated() bool {
	return true
}

// HardenSecretFileACL is a no-op on non-Windows platforms (o modo 0o600 do
// os.WriteFile já restringe no POSIX).
func HardenSecretFileACL(path string) error {
	return nil
}

// VerifyTrustedSecretFileACL is a no-op on non-Windows platforms.
func VerifyTrustedSecretFileACL(path string) error {
	return nil
}

// VerifyTrustedSecretFileWritableSafety is a no-op on non-Windows platforms.
func VerifyTrustedSecretFileWritableSafety(path string) error {
	return nil
}

// VerifyTrustedExecutableACL is a no-op on non-Windows platforms.
func VerifyTrustedExecutableACL(path string) error {
	return nil
}
