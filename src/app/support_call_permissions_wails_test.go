//go:build wailsui

package app

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestWailsPermissionsFromUIMapsCameraAndMicrophone(t *testing.T) {
	got := SupportCallMediaHostPermissions()
	if got[application.PermissionCamera] != application.PermissionDefault {
		t.Fatalf("câmera: quer PermissionDefault, obteve %v", got[application.PermissionCamera])
	}
	if got[application.PermissionMicrophone] != application.PermissionDefault {
		t.Fatalf("microfone: quer PermissionDefault, obteve %v", got[application.PermissionMicrophone])
	}
	if _, ok := got[application.PermissionGeolocation]; ok {
		t.Fatal("política de chat não deve declarar outras capacidades")
	}
}

func TestWebviewWindowOptionsWithoutPolicyDenyMedia(t *testing.T) {
	o := webviewWindowOptionsFromUI(uiWebviewWindowOptions{})
	if o.Permissions[application.PermissionCamera] != application.PermissionDeny {
		t.Fatalf("câmera: quer Deny sem política explícita, obteve %v", o.Permissions[application.PermissionCamera])
	}
	if o.Permissions[application.PermissionMicrophone] != application.PermissionDeny {
		t.Fatalf("microfone: quer Deny sem política explícita, obteve %v", o.Permissions[application.PermissionMicrophone])
	}
}

func TestSupportChatWindowAdapterCarriesPromptPolicy(t *testing.T) {
	o := webviewWindowOptionsFromUI(supportChatWindowOptions(600, 820))
	if o.Permissions[application.PermissionCamera] != application.PermissionDefault {
		t.Fatalf("câmera: quer Default no adapter, obteve %v", o.Permissions[application.PermissionCamera])
	}
	if o.Permissions[application.PermissionMicrophone] != application.PermissionDefault {
		t.Fatalf("microfone: quer Default no adapter, obteve %v", o.Permissions[application.PermissionMicrophone])
	}
}

func TestOverlayAdapterDoesNotInheritChatPermission(t *testing.T) {
	o := webviewWindowOptionsFromUI(uiWebviewWindowOptions{Name: "overlay"})
	if o.Permissions[application.PermissionCamera] != application.PermissionDeny {
		t.Fatalf("overlay: câmera deveria ser negada, obteve %v", o.Permissions[application.PermissionCamera])
	}
	if o.Permissions[application.PermissionMicrophone] != application.PermissionDeny {
		t.Fatalf("overlay: microfone deveria ser negado, obteve %v", o.Permissions[application.PermissionMicrophone])
	}
}
