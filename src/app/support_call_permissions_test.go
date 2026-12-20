package app

import "testing"

func TestSupportCallMediaChatPermissionsPromptForMedia(t *testing.T) {
	policy := supportCallMediaChatPermissions()
	if got := policy[uiPermissionMicrophone]; got != uiPermissionDefault {
		t.Fatalf("microfone: quer PermissionDefault (prompt nativo), obteve %v", got)
	}
	if got := policy[uiPermissionCamera]; got != uiPermissionDefault {
		t.Fatalf("câmera: quer PermissionDefault (prompt nativo), obteve %v", got)
	}
	if got := policy[uiPermissionCamera]; got == uiPermissionAllow {
		t.Fatal("câmera não pode ser concedida sem prompt")
	}
}

func TestSupportCallMediaRestrictedPermissionsDenyCapture(t *testing.T) {
	policy := supportCallMediaRestrictedPermissions()
	if got := policy[uiPermissionMicrophone]; got != uiPermissionDeny {
		t.Fatalf("microfone: quer Deny nas demais janelas, obteve %v", got)
	}
	if got := policy[uiPermissionCamera]; got != uiPermissionDeny {
		t.Fatalf("câmera: quer Deny nas demais janelas, obteve %v", got)
	}

	// O mapa precisa existir (não ser vazio): no Wails v3.1, um mapa vazio
	// leva a SetGlobalPermission(Allow), que libera captura em qualquer janela.
	if len(policy) != 2 {
		t.Fatalf("política restritiva deve ter 2 entradas explícitas; tem %d", len(policy))
	}
}

func TestSupportCallMediaPoliciesAreIndependent(t *testing.T) {
	first := supportCallMediaChatPermissions()
	second := supportCallMediaChatPermissions()
	first[uiPermissionCamera] = uiPermissionAllow
	if got := second[uiPermissionCamera]; got != uiPermissionDefault {
		t.Fatalf("mapa de política foi compartilhado/alterado entre chamadas: %v", got)
	}
	if got := supportCallMediaRestrictedPermissions()[uiPermissionCamera]; got != uiPermissionDeny {
		t.Fatalf("mutar a política do chat mudou a restritiva: %v", got)
	}
}

func TestSupportChatWindowCarriesMediaPermissions(t *testing.T) {
	opts := supportChatWindowOptions(600, 820)
	if opts.Permissions == nil {
		t.Fatal("janela do chat sem política explícita cairia no default permissivo do Wails")
	}
	if got := opts.Permissions[uiPermissionCamera]; got != uiPermissionDefault {
		t.Fatalf("câmera da janela do chat: quer Default, obteve %v", got)
	}
	if got := opts.Permissions[uiPermissionMicrophone]; got != uiPermissionDefault {
		t.Fatalf("microfone da janela do chat: quer Default, obteve %v", got)
	}

	// A variante posicionada/flutuante parte das mesmas opções e não pode
	// perder a política no caminho.
	floating := supportChatWindowOptionsOn(600, 820, nil, true)
	if got := floating.Permissions[uiPermissionMicrophone]; got != uiPermissionDefault {
		t.Fatalf("política se perdeu na janela flutuante: %v", got)
	}
}
