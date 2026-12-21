package supportcall

import (
	"context"
	"net/http"
	"testing"
)

func TestCurrentPropagatesCapabilitiesWithoutCall(t *testing.T) {
	want := Capabilities{
		WebRtcEnabled: true, CallsEnabled: true, EmergencyDisabled: false, CallAvailable: true,
		CallUnavailableReason: "available", WebRtcSource: "Global", CallsSource: "Site",
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != apiPrefix+"/current" {
			http.NotFound(w, r)
			return
		}
		jsonResponse(w, http.StatusOK, apiCurrent{HasCall: false, Call: nil, Capabilities: &want})
	})
	env := newTestEnv(t, h, -1, nil)
	state, err := env.svc.Current(context.Background())
	if err != nil {
		t.Fatalf("Current: %v", err)
	}
	if state.HasCall || state.Call != nil {
		t.Fatalf("não deveria haver chamada: %+v", state)
	}
	if state.Capabilities == nil || *state.Capabilities != want {
		t.Fatalf("capabilities sem chamada não foram propagadas: %+v", state.Capabilities)
	}
	// O snapshot retornado é isolado: mutar o estado do chamador não altera o service.
	state.Capabilities.CallAvailable = false
	if fresh := env.svc.State(); fresh.Capabilities == nil || !fresh.Capabilities.CallAvailable {
		t.Fatalf("capacidades do State deveriam ser clonadas: %+v", fresh.Capabilities)
	}
	// O evento supportcall:state também leva capabilities (a UI se atualiza por ele).
	ev := env.waitEvent(func(ev testEvent) bool { return ev.Name == EventState && len(ev.Data) == 1 })
	if got, ok := ev.Data[0].(State); !ok || got.Capabilities == nil || got.Capabilities.CallUnavailableReason != "available" {
		t.Fatalf("evento sem capabilities: %#v", ev.Data)
	}
}

func TestStartPostsToStartAndStoresReturnedActiveCall(t *testing.T) {
	type seenRequest struct{ method, path, auth, agent string }
	seen := make(chan seenRequest, 1)
	started := callFixture("Active")
	started.Participants = []Participant{
		{ID: testOtherPID, Role: "Host", Status: "Invited"},
		{ID: testSelfPID, Role: "EndUser", Status: "Active"},
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- seenRequest{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), agent: r.Header.Get("X-Agent-ID")}
		if r.Method != http.MethodPost || r.URL.Path != apiPrefix+"/start" {
			http.NotFound(w, r)
			return
		}
		jsonResponse(w, http.StatusOK, started)
	})
	env := newTestEnv(t, h, -1, nil)
	call, err := env.svc.Start(context.Background())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if call.ID != testCallID || call.Status != "Active" {
		t.Fatalf("chamada devolvida inesperada: %+v", call)
	}
	if len(call.Participants) != 2 || call.Participants[0].Role != "Host" || call.Participants[0].Status != "Invited" || call.Participants[1].Role != "EndUser" || call.Participants[1].Status != "Active" {
		t.Fatalf("contrato Agent-inicia inesperado: %+v", call.Participants)
	}
	got := <-seen
	if got.method != http.MethodPost || got.path != apiPrefix+"/start" {
		t.Fatalf("POST /start errado: %+v", got)
	}
	if got.auth != "Bearer "+testToken || got.agent != testAgentID {
		t.Fatalf("auth do Start errada: %+v", got)
	}
	st := env.svc.State()
	if !st.HasCall || st.Call == nil || st.Call.ID != testCallID || st.Call.Status != "Active" {
		t.Fatalf("Service não guardou a chamada iniciada: %+v", st)
	}
	env.waitEvent(func(ev testEvent) bool {
		if ev.Name != EventState || len(ev.Data) != 1 {
			return false
		}
		snap, ok := ev.Data[0].(State)
		return ok && snap.HasCall && snap.Call != nil && snap.Call.ID == testCallID
	})
}

func TestStartPreservesBackendErrorCodeAndLeavesStateWithoutCall(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, http.StatusConflict, map[string]any{"code": "no_active_owner", "error": "A conversa não tem um responsável ativo para receber a chamada."})
	})
	env := newTestEnv(t, h, -1, nil)
	_, err := env.svc.Start(context.Background())
	if ErrorCode(err) != "no_active_owner" {
		t.Fatalf("código = %q err=%v", ErrorCode(err), err)
	}
	if st := env.svc.State(); st.HasCall || st.Call != nil {
		t.Fatalf("Start com erro não deveria criar chamada local: %+v", st)
	}
}
