package app

import (
	"testing"

	"discovery/app/supportcall"
)

func TestSupportCallBridgeStateIsEmptyBeforeAnyCall(t *testing.T) {
	a := &App{}
	st := a.SupportCallState()
	if st.HasCall || st.Joined || st.SignalConnected {
		t.Fatalf("ponte sem chamada deveria estar vazia: %+v", st)
	}
}

func TestSupportCallConnectionChanged(t *testing.T) {
	base := DebugConfig{AgentID: "agent-a", AuthToken: "mdz_a", ApiServer: "api.example", NatsServer: "nats://a:4222"}
	if supportCallConnectionChanged(base, base) {
		t.Fatal("configuração igual não pode invalidar a chamada")
	}
	for name, changed := range map[string]DebugConfig{
		"token":   {AgentID: "agent-a", AuthToken: "mdz_b", ApiServer: "api.example", NatsServer: "nats://a:4222"},
		"agent":   {AgentID: "agent-b", AuthToken: "mdz_a", ApiServer: "api.example", NatsServer: "nats://a:4222"},
		"api":     {AgentID: "agent-a", AuthToken: "mdz_a", ApiServer: "api2.example", NatsServer: "nats://a:4222"},
		"nats":    {AgentID: "agent-a", AuthToken: "mdz_a", ApiServer: "api.example", NatsServer: "nats://b:4222"},
		"nats-ws": {AgentID: "agent-a", AuthToken: "mdz_a", ApiServer: "api.example", NatsServer: "nats://a:4222", NatsWsServer: "wss://b/nats/"},
	} {
		if !supportCallConnectionChanged(base, changed) {
			t.Fatalf("mudança de %s deveria invalidar a conexão", name)
		}
	}
}

func TestSupportCallBridgeCurrentWithoutConfig(t *testing.T) {
	_, err := (&App{}).SupportCallCurrent()
	if supportcall.ErrorCode(err) != "config_unavailable" {
		t.Fatalf("sem config o erro deveria ser config_unavailable; veio %v", err)
	}
}
