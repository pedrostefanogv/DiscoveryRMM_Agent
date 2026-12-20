package supportcall

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
)

type supportCallRTFunc func(*http.Request) (*http.Response, error)

func (f supportCallRTFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestHTTPTransportCompanionUsesProxyWithoutDirectHTTP(t *testing.T) {
	var directHits atomic.Int32
	direct := &http.Client{Transport: supportCallRTFunc(func(*http.Request) (*http.Response, error) {
		directHits.Add(1)
		return nil, errors.New("transporte HTTP direto não deveria ser chamado no companion")
	})}
	var gotMethod, gotPath string
	var gotCalls atomic.Int32
	transport := func(_ context.Context, method, path string, body []byte) (int, []byte, error) {
		gotCalls.Add(1)
		gotMethod, gotPath = method, path
		if body != nil {
			t.Fatalf("Current não tem body; veio %q", body)
		}
		return http.StatusOK, []byte(`{"hasCall":true,"call":{"id":"call-1","status":"Ringing"}}`), nil
	}
	// Config REDIGIDA do companion: AuthToken vazio, mas endpoint/agent presentes.
	svc := New(Deps{
		Config: func() Config {
			return Config{AgentID: testAgentID, APIScheme: "https", APIServer: "api.example.invalid", AuthToken: ""}
		},
		HTTPClient: direct, HTTPTransport: transport,
	})
	state, err := svc.Current(context.Background())
	if err != nil {
		t.Fatalf("Current pelo proxy falhou: %v", err)
	}
	if gotCalls.Load() != 1 || gotMethod != http.MethodGet || gotPath != "/current" {
		t.Fatalf("transporte recebeu calls=%d method=%q path=%q", gotCalls.Load(), gotMethod, gotPath)
	}
	if directHits.Load() != 0 {
		t.Fatalf("HTTP direto foi chamado %d vezes no companion", directHits.Load())
	}
	if !state.HasCall || state.Call == nil || state.Call.ID != "call-1" {
		t.Fatalf("estado inesperado: %+v", state)
	}
}

func TestHTTPTransportPassesHeartbeatBody(t *testing.T) {
	var gotMethod, gotPath, gotBody string
	svc := New(Deps{
		Config: func() Config { return Config{} }, // proxy não precisa da config da UI
		HTTPTransport: func(_ context.Context, method, path string, body []byte) (int, []byte, error) {
			gotMethod, gotPath, gotBody = method, path, string(body)
			return http.StatusOK, []byte(`{"callId":"call-1","generation":7}`), nil
		},
	})
	var out map[string]any
	err := svc.doJSON(context.Background(), http.MethodPost, "/"+testCallID+"/heartbeat", map[string]any{"generation": 7}, &out)
	if err != nil {
		t.Fatalf("doJSON heartbeat: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/"+testCallID+"/heartbeat" {
		t.Fatalf("method/path = %q %q", gotMethod, gotPath)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(gotBody), &decoded); err != nil || decoded["generation"] != float64(7) {
		t.Fatalf("body do heartbeat não foi repassado: %q (%v)", gotBody, err)
	}
	if out["generation"] != float64(7) {
		t.Fatalf("resposta não decodificada: %+v", out)
	}
}

func TestHTTPTransportPreservesAPIErrorCode(t *testing.T) {
	svc := New(Deps{
		Config: func() Config { return Config{} },
		HTTPTransport: func(context.Context, string, string, []byte) (int, []byte, error) {
			return http.StatusConflict, []byte(`{"code":"stale_generation","error":"Geração substituída."}`), nil
		},
	})
	_, err := svc.Accept(context.Background(), testCallID)
	if ErrorCode(err) != "stale_generation" {
		t.Fatalf("código = %q, err=%v", ErrorCode(err), err)
	}
	var codedErr *CodedError
	if !errors.As(err, &codedErr) || codedErr.HTTPStatus != http.StatusConflict || codedErr.Message != "Geração substituída." {
		t.Fatalf("erro HTTP não preservado: %+v", codedErr)
	}
}

func TestHTTPTransportPropagatesCodedErrorAndMapsPlainErrorToNetwork(t *testing.T) {
	svc := New(Deps{
		Config: func() Config { return Config{} },
		HTTPTransport: func(context.Context, string, string, []byte) (int, []byte, error) {
			return 0, nil, &CodedError{Code: "config_unavailable", Message: "config do serviço ausente"}
		},
	})
	_, err := svc.Current(context.Background())
	if ErrorCode(err) != "config_unavailable" {
		t.Fatalf("CodedError do proxy deveria preservar código; got %q err=%v", ErrorCode(err), err)
	}
	broken := New(Deps{
		Config: func() Config { return Config{} },
		HTTPTransport: func(context.Context, string, string, []byte) (int, []byte, error) {
			return 0, nil, errors.New("ipc caiu")
		},
	})
	_, err = broken.Current(context.Background())
	if ErrorCode(err) != "network_error" {
		t.Fatalf("erro de transporte comum deveria virar network_error; got %q err=%v", ErrorCode(err), err)
	}
}

func TestStandaloneEmptyConfigRemainsConfigUnavailable(t *testing.T) {
	var hits atomic.Int32
	direct := &http.Client{Transport: supportCallRTFunc(func(*http.Request) (*http.Response, error) {
		hits.Add(1)
		return nil, errors.New("não deveria ter rede")
	})}
	svc := New(Deps{Config: func() Config { return Config{} }, HTTPClient: direct})
	_, err := svc.Current(context.Background())
	if ErrorCode(err) != "config_unavailable" {
		t.Fatalf("config vazia deveria continuar config_unavailable: %q %v", ErrorCode(err), err)
	}
	if hits.Load() != 0 {
		t.Fatalf("não deveria chamar HTTP com config vazia (hits=%d)", hits.Load())
	}
}
