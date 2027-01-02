package winget

import (
	"fmt"
	"slices"
	"strings"
)

// Structured status values returned by hardened winget operations.
const (
	StatusSucceeded        = "succeeded"
	StatusNoOp             = "noop"
	StatusUserScopeSkipped = "user_scope_skipped"
	StatusDeferredAppInUse = "deferred_app_in_use"
	StatusSecurityBlocked  = "security_blocked"
	StatusFailed           = "failed"
)

// DefaultAllowedSources are the only package sources allowed unless an MSP
// explicitly configures a private source.
var DefaultAllowedSources = []string{"winget", "msstore"}

// DefaultAppProcessNames maps common desktop Winget package IDs (lowercase) to
// executable names checked before auto-upgrading so user work is not killed.
var DefaultAppProcessNames = map[string][]string{
	"google.chrome":              {"chrome.exe"},
	"google.chrome.beta":         {"chrome.exe"},
	"google.chrome.dev":          {"chrome.exe"},
	"google.chrome.canary":       {"chrome.exe"},
	"google.chrome.exe":          {"chrome.exe"},
	"microsoft.edge":             {"msedge.exe"},
	"microsoft.edge.beta":        {"msedge.exe"},
	"microsoft.edge.dev":         {"msedge.exe"},
	"adobe.acrobat.reader.64-bit": {"acrobat.exe", "acrord32.exe"},
	"adobe.acrobat.reader.32-bit": {"acrord32.exe", "acrobat.exe"},
	"adobe.acrobat.pro":          {"acrobat.exe"},
	"adobe.creativecloud":        {"creative cloud.exe"},
	"zoom.zoom":                  {"zoom.exe"},
	"zoom.zoom.exe":              {"zoom.exe"},
	"microsoft.teams":            {"ms-teams.exe", "teams.exe"},
	"microsoft.teams.classic":    {"teams.exe"},
	"microsoft.teams.free":       {"ms-teams.exe", "teams.exe"},
}

// UpgradePolicy configures production hardening rules for winget upgrades.
type UpgradePolicy struct {
	Source               string
	AllowedSources       []string
	PrivateSource        string
	EnforceMachineScope  bool
	InstalledScope       string
	AllowCloseRunningApp bool
	ProcessNames         []string
	ExtraArgs            []string
	VersionFrom          string
	VersionTo            string
}

// UpgradeResult carries structured metadata for patch ring evaluation and audits.
type UpgradeResult struct {
	PackageID    string   `json:"packageId"`
	VersionFrom  string   `json:"versionFrom,omitempty"`
	VersionTo    string   `json:"versionTo,omitempty"`
	Source       string   `json:"source,omitempty"`
	Scope        string   `json:"scope,omitempty"`
	ExitCode     int      `json:"exitCode"`
	Status       string   `json:"status"`
	FailureClass string   `json:"failureClass,omitempty"`
	RunningApps  []string `json:"runningApps,omitempty"`
	Output       string   `json:"output,omitempty"`
	Error        string   `json:"error,omitempty"`
}

// RejectUnsafeArgs ensures dangerous flags like --ignore-security-hash are
// never accepted or executed by the winget client.
func RejectUnsafeArgs(args []string) error {
	for _, arg := range args {
		lower := strings.ToLower(strings.TrimSpace(arg))
		if lower == "" {
			continue
		}
		// Match standalone flag, --flag=value, or embedded in --custom/--override strings.
		if strings.Contains(lower, "--ignore-security-hash") {
			return fmt.Errorf("flag de seguranca proibida: --ignore-security-hash nao e permitida")
		}
	}
	return nil
}

// ValidateAllowedSource validates source against DefaultAllowedSources (or the
// explicitly provided allowedSources) plus an optional configured privateSource.
// An empty source defaults to "winget".
func ValidateAllowedSource(source string, allowedSources []string, privateSource string) (string, error) {
	req := strings.TrimSpace(source)
	if req == "" {
		return "winget", nil
	}
	reqLower := strings.ToLower(req)

	base := allowedSources
	if len(base) == 0 {
		base = DefaultAllowedSources
	}
	for _, a := range base {
		candidate := strings.TrimSpace(a)
		if candidate != "" && strings.EqualFold(candidate, reqLower) {
			return candidate, nil
		}
	}
	if priv := strings.TrimSpace(privateSource); priv != "" && strings.EqualFold(priv, reqLower) {
		return priv, nil
	}
	return "", fmt.Errorf("fonte winget nao permitida: %q (permitidas: %s)", req, strings.Join(effectiveAllowedSources(base, privateSource), ", "))
}

func effectiveAllowedSources(base []string, privateSource string) []string {
	out := make([]string, 0, len(base)+1)
	for _, s := range base {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	if priv := strings.TrimSpace(privateSource); priv != "" && !slices.ContainsFunc(out, func(s string) bool {
		return strings.EqualFold(s, priv)
	}) {
		out = append(out, priv)
	}
	return out
}

// NormalizeScope normalizes a scope hint to "machine", "user", or "".
func NormalizeScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "machine", "system", "allusers", "per-machine":
		return "machine"
	case "user", "currentuser", "per-user":
		return "user"
	default:
		return ""
	}
}

// IsUserScopedPath reports whether an install location lives inside a per-user
// profile directory (e.g. %LOCALAPPDATA% / \AppData\Local\).
func IsUserScopedPath(installPath string) bool {
	p := strings.ToLower(strings.TrimSpace(installPath))
	if p == "" {
		return false
	}
	return strings.Contains(p, `\appdata\local\`) ||
		strings.Contains(p, `/appdata/local/`) ||
		strings.Contains(p, `%localappdata%`)
}

// ProcessNamesForPackage returns the deduplicated list of process names
// (lowercase) to check for a packageId, combining defaults and policy overrides.
func ProcessNamesForPackage(packageID string, policyProcesses []string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(policyProcesses)+2)
	add := func(name string) {
		n := strings.ToLower(strings.TrimSpace(name))
		if n == "" {
			return
		}
		if _, ok := seen[n]; ok {
			return
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	for _, p := range policyProcesses {
		add(p)
	}
	if defaults, ok := DefaultAppProcessNames[strings.ToLower(strings.TrimSpace(packageID))]; ok {
		for _, d := range defaults {
			add(d)
		}
	}
	return out
}

// CheckRunningApps returns any process names configured for packageID that are
// currently running. Uses listFn when non-nil (for unit tests); otherwise falls
// back to the OS process enumerator.
func CheckRunningApps(packageID string, policyProcesses []string, listFn func() ([]string, error)) ([]string, error) {
	targets := ProcessNamesForPackage(packageID, policyProcesses)
	if len(targets) == 0 {
		return nil, nil
	}
	if listFn == nil {
		listFn = listRunningProcessNames
	}
	running, err := listFn()
	if err != nil {
		return nil, err
	}
	runningSet := make(map[string]struct{}, len(running))
	for _, proc := range running {
		n := strings.ToLower(strings.TrimSpace(proc))
		if n == "" {
			continue
		}
		runningSet[n] = struct{}{}
		if strings.HasSuffix(n, ".exe") {
			runningSet[strings.TrimSuffix(n, ".exe")] = struct{}{}
		} else {
			runningSet[n+".exe"] = struct{}{}
		}
	}
	var found []string
	for _, target := range targets {
		if _, ok := runningSet[target]; ok {
			found = append(found, target)
		}
	}
	return found, nil
}

// BuildHardenedUpgradeArgs builds validated winget upgrade arguments enforcing
// source allowlist, security flag rejection, and optional machine scope.
func BuildHardenedUpgradeArgs(packageID, silent, silentWithProgress string, policy UpgradePolicy) ([]string, string, error) {
	if err := validateID(packageID); err != nil {
		return nil, "", err
	}
	if err := RejectUnsafeArgs(policy.ExtraArgs); err != nil {
		return nil, "", err
	}
	if err := RejectUnsafeArgs([]string{silent, silentWithProgress}); err != nil {
		return nil, "", err
	}

	source, err := ValidateAllowedSource(policy.Source, policy.AllowedSources, policy.PrivateSource)
	if err != nil {
		return nil, "", err
	}

	sw := strings.TrimSpace(silent)
	if sw == "" {
		sw = strings.TrimSpace(silentWithProgress)
	}

	args := []string{
		"upgrade",
		"--id", strings.TrimSpace(packageID),
		"--silent",
		"--source", source,
	}
	if policy.EnforceMachineScope {
		args = append(args, "--scope", "machine")
	}
	args = append(args,
		"--accept-source-agreements",
		"--accept-package-agreements",
		"--disable-interactivity",
	)
	if sw != "" && !looksLikeExeOnlySwitch(sw) {
		args = append(args, "--custom", sw)
	}
	for _, extra := range policy.ExtraArgs {
		if e := strings.TrimSpace(extra); e != "" {
			args = append(args, e)
		}
	}
	if err := RejectUnsafeArgs(args); err != nil {
		return nil, "", err
	}
	return args, source, nil
}
