package app

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"

	"discovery/app/agentcommands"
	"discovery/app/core/winget"
)

// IsSoftwareUpdateCommandType verifica se o cmdType é de atualização de
// software instalado (comando remoto do detalhe do agente no dashboard).
func IsSoftwareUpdateCommandType(cmdType string) bool {
	switch strings.ToLower(strings.TrimSpace(cmdType)) {
	case "softwareupdate", "software_update", "software-update":
		return true
	default:
		return false
	}
}

type softwareUpdatePayload struct {
	PackageID            string   `json:"packageId"`
	InstallationType     string   `json:"installationType"`
	Source               string   `json:"source"`
	PrivateSource        string   `json:"privateSource"`
	AllowedSources       []string `json:"allowedSources"`
	InstalledScope       string   `json:"installedScope"`
	InstallPath          string   `json:"installPath"`
	EnforceMachineScope  bool     `json:"enforceMachineScope"`
	AutoPatch            bool     `json:"autoPatch"`
	AllowCloseRunningApp bool     `json:"allowCloseRunningApp"`
	ProcessNames         []string `json:"processNames"`
	ExtraArgs            []string `json:"extraArgs"`
	VersionFrom          string   `json:"versionFrom"`
	VersionTo            string   `json:"versionTo"`
}

func (p softwareUpdatePayload) effectiveSource() string {
	src := strings.TrimSpace(p.Source)
	if src != "" {
		return src
	}
	inst := strings.ToLower(strings.TrimSpace(p.InstallationType))
	if inst == "winget" || inst == "msstore" {
		return inst
	}
	return ""
}

func (p softwareUpdatePayload) isWinget() bool {
	inst := strings.ToLower(strings.TrimSpace(p.InstallationType))
	src := strings.ToLower(strings.TrimSpace(p.Source))
	return inst == "" || inst == "winget" || inst == "msstore" || src == "winget" || src == "msstore"
}

func (p softwareUpdatePayload) effectiveScope() string {
	if s := winget.NormalizeScope(p.InstalledScope); s != "" {
		return s
	}
	if winget.IsUserScopedPath(p.InstallPath) {
		return "user"
	}
	return ""
}

// evaluateSoftwareUpdateHardening applies production winget hardening gates
// before executing an upgrade. Extracted as a pure function for unit testing.
func evaluateSoftwareUpdateHardening(p softwareUpdatePayload, listProcs func() ([]string, error)) (*winget.UpgradeResult, string, error) {
	if err := winget.RejectUnsafeArgs(p.ExtraArgs); err != nil {
		res := &winget.UpgradeResult{
			PackageID:    p.PackageID,
			VersionFrom:  p.VersionFrom,
			VersionTo:    p.VersionTo,
			Source:       p.effectiveSource(),
			Scope:        p.effectiveScope(),
			ExitCode:     2,
			Status:       winget.StatusSecurityBlocked,
			FailureClass: winget.StatusSecurityBlocked,
			Error:        err.Error(),
		}
		return res, "", err
	}

	if !p.isWinget() {
		return nil, strings.TrimSpace(p.InstallationType), nil
	}

	validatedSource, err := winget.ValidateAllowedSource(p.effectiveSource(), p.AllowedSources, p.PrivateSource)
	if err != nil {
		res := &winget.UpgradeResult{
			PackageID:    p.PackageID,
			VersionFrom:  p.VersionFrom,
			VersionTo:    p.VersionTo,
			Source:       p.effectiveSource(),
			Scope:        p.effectiveScope(),
			ExitCode:     2,
			Status:       winget.StatusSecurityBlocked,
			FailureClass: winget.StatusSecurityBlocked,
			Error:        err.Error(),
		}
		return res, "", err
	}

	enforceMachine := p.EnforceMachineScope || p.AutoPatch
	scope := p.effectiveScope()
	if enforceMachine && scope == "user" {
		res := &winget.UpgradeResult{
			PackageID:    p.PackageID,
			VersionFrom:  p.VersionFrom,
			VersionTo:    p.VersionTo,
			Source:       validatedSource,
			Scope:        "user",
			ExitCode:     0,
			Status:       winget.StatusUserScopeSkipped,
			FailureClass: winget.StatusUserScopeSkipped,
		}
		return res, validatedSource, nil
	}

	if !p.AllowCloseRunningApp {
		running, procErr := winget.CheckRunningApps(p.PackageID, p.ProcessNames, listProcs)
		if procErr == nil && len(running) > 0 {
			res := &winget.UpgradeResult{
				PackageID:    p.PackageID,
				VersionFrom:  p.VersionFrom,
				VersionTo:    p.VersionTo,
				Source:       validatedSource,
				Scope:        scope,
				ExitCode:     0,
				Status:       winget.StatusDeferredAppInUse,
				FailureClass: winget.StatusDeferredAppInUse,
				RunningApps:  running,
			}
			return res, validatedSource, nil
		}
	}

	return nil, validatedSource, nil
}

// handleSoftwareUpdateCommand processa o comando remoto de atualização de um
// app instalado. Payload esperado:
//
//	{"packageId":"...","installationType":"winget|chocolatey","source":"...",
//	 "versionFrom":"...","versionTo":"...","autoPatch":true,
//	 "enforceMachineScope":true,"installedScope":"machine|user",
//	 "allowCloseRunningApp":false,"processNames":["..."],"privateSource":"..."}
//
// A aprovação/confirmação é responsabilidade do servidor; aqui aplicamos os
// gates de endurecimento Winget e executamos o fluxo nativo de pacotes via
// InventorySvc.UpgradeFromSource.
func (a *App) handleSoftwareUpdateCommand(_ context.Context, payload any) (bool, int, string, string) {
	if runtime.GOOS != "windows" {
		return true, 126, "", fmt.Sprintf("atualização de software via Loja Windows (Winget/Chocolatey) não é suportada em %s", runtime.GOOS)
	}
	payloadJSON, err := agentcommands.NormalizePayloadJSON(payload)
	if err != nil {
		return true, 2, "", "payload softwareupdate inválido: " + err.Error()
	}

	rawBytes, marshalErr := json.Marshal(payloadJSON)
	if marshalErr != nil {
		return true, 2, "", "payload softwareupdate inválido: " + marshalErr.Error()
	}
	var p softwareUpdatePayload
	if unmarshalErr := json.Unmarshal(rawBytes, &p); unmarshalErr != nil {
		return true, 2, "", "payload softwareupdate inválido: " + unmarshalErr.Error()
	}
	p.PackageID = strings.TrimSpace(p.PackageID)
	if p.PackageID == "" {
		return true, 2, "", "campo 'packageId' é obrigatório"
	}
	p.VersionFrom = strings.TrimSpace(p.VersionFrom)
	p.VersionTo = strings.TrimSpace(p.VersionTo)

	installationType := strings.TrimSpace(p.InstallationType)
	if installationType == "" {
		installationType = strings.TrimSpace(p.Source)
	}

	blockedOrDeferred, validatedSource, secErr := evaluateSoftwareUpdateHardening(p, nil)
	if blockedOrDeferred != nil {
		body, _ := json.Marshal(blockedOrDeferred)
		if secErr != nil {
			if a != nil {
				a.Logs.Append("[agent] softwareupdate bloqueado por política: " + secErr.Error())
			}
			return true, blockedOrDeferred.ExitCode, string(body), secErr.Error()
		}
		if a != nil {
			a.Logs.Append(fmt.Sprintf("[agent] softwareupdate %s: packageId=%s", blockedOrDeferred.Status, p.PackageID))
		}
		return true, 0, string(body), ""
	}

	if a == nil || a.InventorySvc == nil {
		return true, 1, "", "serviço de inventário indisponível"
	}

	a.Logs.Append(fmt.Sprintf("[agent] softwareupdate: type=%s source=%s packageId=%s", installationType, validatedSource, p.PackageID))

	scope := p.effectiveScope()
	if (p.EnforceMachineScope || p.AutoPatch) && scope == "" {
		scope = "machine"
	}

	// On the hardened Winget path (auto-patch or explicit machine scope / source),
	// invoke UpgradeWingetWithPolicy so --scope machine and --source are enforced
	// end-to-end under the F3 package queue lock.
	// Note: open-app check already ran in evaluateSoftwareUpdateHardening above.
	if p.isWinget() && (p.EnforceMachineScope || p.AutoPatch || strings.TrimSpace(p.Source) != "" || strings.TrimSpace(p.PrivateSource) != "") {
		res := a.InventorySvc.UpgradeWingetWithPolicy(p.PackageID, winget.UpgradePolicy{
			Source:               validatedSource,
			AllowedSources:       p.AllowedSources,
			PrivateSource:        p.PrivateSource,
			EnforceMachineScope:  p.EnforceMachineScope || p.AutoPatch,
			InstalledScope:       scope,
			AllowCloseRunningApp: true,
			ProcessNames:         p.ProcessNames,
			ExtraArgs:            p.ExtraArgs,
			VersionFrom:          p.VersionFrom,
			VersionTo:            p.VersionTo,
		})
		if res.Error != "" {
			a.Logs.Append("[agent] softwareupdate falhou: " + res.Error)
		}
		body, _ := json.Marshal(res)
		return true, res.ExitCode, string(body), res.Error
	}

	out, updateErr := a.InventorySvc.UpgradeFromSource(installationType, p.PackageID)
	if updateErr != nil {
		a.Logs.Append("[agent] softwareupdate falhou: " + updateErr.Error())
		result := winget.UpgradeResult{
			PackageID:    p.PackageID,
			VersionFrom:  p.VersionFrom,
			VersionTo:    p.VersionTo,
			Source:       validatedSource,
			Scope:        scope,
			ExitCode:     1,
			Status:       winget.StatusFailed,
			FailureClass: winget.StatusFailed,
			Output:       out,
			Error:        updateErr.Error(),
		}
		body, _ := json.Marshal(result)
		return true, 1, string(body), updateErr.Error()
	}

	result := winget.UpgradeResult{
		PackageID:   p.PackageID,
		VersionFrom: p.VersionFrom,
		VersionTo:   p.VersionTo,
		Source:      validatedSource,
		Scope:       scope,
		ExitCode:    0,
		Status:      winget.StatusSucceeded,
		Output:      out,
	}
	body, _ := json.Marshal(result)
	return true, 0, string(body), ""
}
