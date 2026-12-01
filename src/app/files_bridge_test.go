package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	debugsvc "discovery/app/debug"
)

func TestStreamDownloadAndVerify_Sha256MatchAndMismatch(t *testing.T) {
	payload := []byte("discovery-agent-file-payload-123456")
	sum := sha256.Sum256(payload)
	validSha := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	a := &App{}
	dir := t.TempDir()

	// 1. SHA-256 válido
	okTarget := filepath.Join(dir, "ok.bin")
	res, err := a.streamDownloadAndVerify(context.Background(), "f1", srv.URL, okTarget, "ok.bin", int64(len(payload)), validSha)
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}
	if !res.Verified || res.SizeBytes != int64(len(payload)) {
		t.Fatalf("unexpected result: %+v", res)
	}
	if _, err := os.Stat(okTarget); err != nil {
		t.Fatalf("expected file at %s: %v", okTarget, err)
	}

	// 2. SHA-256 inválido -> erro e arquivo temporário removido
	badTarget := filepath.Join(dir, "bad.bin")
	_, err = a.streamDownloadAndVerify(context.Background(), "f2", srv.URL, badTarget, "bad.bin", int64(len(payload)), "0000000000000000000000000000000000000000000000000000000000000000")
	if err == nil {
		t.Fatal("expected sha256 mismatch error")
	}
	if _, statErr := os.Stat(badTarget); !os.IsNotExist(statErr) {
		t.Fatalf("expected corrupted file not to exist at %s", badTarget)
	}
	if matches, globErr := filepath.Glob(filepath.Join(dir, "*.part")); globErr != nil || len(matches) != 0 {
		t.Fatalf("expected temp .part files to be cleaned up, found=%v err=%v", matches, globErr)
	}
}

func TestAgentFileItem_JsonRoundTrip(t *testing.T) {
	item := AgentFileItem{
		ID:        "11111111-1111-1111-1111-111111111111",
		Name:      "Driver Pack",
		FileName:  "drivers.zip",
		SizeBytes: 2048,
		Scope:     1,
	}
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}
	var decoded AgentFileItem
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if decoded.Name != item.Name || decoded.Scope != 1 {
		t.Fatalf("unexpected decoded: %+v", decoded)
	}
}

// A API serializa FileScope como string (JsonStringEnumConverter global em
// Program.cs). Um decode direto em int abortava a listagem inteira da aba
// Arquivos; este teste fixa o payload REAL do servidor.
func TestAgentFileItem_DecodesApiStringScopeAndFolderPath(t *testing.T) {
	raw := []byte(`[
		{"id":"g1","name":"Global Tool","fileName":"tool.exe","contentType":"application/octet-stream","sizeBytes":10,"scope":"Global","folderPath":"/Utilitarios"},
		{"id":"c1","name":"Client Tool","fileName":"c.exe","contentType":"application/octet-stream","sizeBytes":20,"scope":"Client","folderPath":"/"},
		{"id":"s1","name":"Site Tool","fileName":"s.exe","contentType":"application/octet-stream","sizeBytes":30,"scope":"Site"}
	]`)

	var items []AgentFileItem
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatalf("unmarshal com scope string: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("esperava 3 itens, veio %d", len(items))
	}
	want := []int{0, 1, 2}
	for i, w := range want {
		if items[i].Scope != w {
			t.Fatalf("item %d: scope = %d, esperado %d", i, items[i].Scope, w)
		}
	}
	if items[0].FolderPath != "/Utilitarios" {
		t.Fatalf("folderPath perdido: %q", items[0].FolderPath)
	}

	// O frontend compara String(f.scope) com "0"/"1"/"2": o reemitir precisa
	// continuar numérico mesmo tendo aceitado string na entrada.
	encoded, err := json.Marshal(items[2])
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(encoded), `"scope":2`) {
		t.Fatalf("scope reemitido nao numerico: %s", encoded)
	}

	// Escopo desconhecido (enum novo na API) não pode derrubar a listagem inteira:
	// o item é mantido com 0 (Global), como o frontend já faz no rótulo.
	var unknown []AgentFileItem
	if err := json.Unmarshal([]byte(`[{"id":"u1","scope":"Department"},{"id":"u2","scope":"Site"}]`), &unknown); err != nil {
		t.Fatalf("escopo desconhecido nao pode falhar o decode: %v", err)
	}
	if len(unknown) != 2 || unknown[0].Scope != 0 || unknown[1].Scope != 2 {
		t.Fatalf("escopo desconhecido tratado errado: %+v", unknown)
	}

	// Compatibilidade: payload numérico (portal/versões antigas) segue valendo.
	var numeric []AgentFileItem
	if err := json.Unmarshal([]byte(`[{"id":"n1","scope":1}]`), &numeric); err != nil {
		t.Fatalf("unmarshal com scope numerico: %v", err)
	}
	if numeric[0].Scope != 1 {
		t.Fatalf("scope numerico = %d, esperado 1", numeric[0].Scope)
	}
}

func TestHandleIPCRequest_FilesListAndDownloadURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mdz_test-token" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agent-auth/me/files":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"id":"file-1","name":"Installer","fileName":"setup.exe","contentType":"application/octet-stream","sizeBytes":1234,"scope":0}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/agent-auth/me/files/file-1/download-url":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"downloadUrl":"https://s3.local/setup.exe","fileName":"setup.exe","sizeBytes":1234,"sha256":"abcd","expiresInSeconds":900}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := &App{}
	a.DebugSvc = debugsvc.NewService(debugsvc.Options{})
	a.DebugSvc.ApplyRuntimeConnectionConfig("", srv.URL, "mdz_test-token", "11111111-1111-1111-1111-111111111111", "", "")

	listResp := a.handleIPCRequest(context.Background(), map[string]any{
		"method": "files:list",
	})
	if ok, _ := listResp["ok"].(bool); !ok {
		t.Fatalf("files:list failed: %+v", listResp)
	}
	rawList, err := decodeIPCSupportResult("files:list", listResp)
	if err != nil {
		t.Fatalf("decode files:list: %v", err)
	}
	var items []AgentFileItem
	if err := json.Unmarshal(rawList, &items); err != nil {
		t.Fatalf("unmarshal files:list: %v", err)
	}
	if len(items) != 1 || items[0].ID != "file-1" {
		t.Fatalf("unexpected items: %+v", items)
	}

	dlResp := a.handleIPCRequest(context.Background(), map[string]any{
		"method": "files:download_url",
		"fileId": "file-1",
	})
	if ok, _ := dlResp["ok"].(bool); !ok {
		t.Fatalf("files:download_url failed: %+v", dlResp)
	}
	rawMeta, err := decodeIPCSupportResult("files:download_url", dlResp)
	if err != nil {
		t.Fatalf("decode files:download_url: %v", err)
	}
	var meta agentPresignedDownloadResp
	if err := json.Unmarshal(rawMeta, &meta); err != nil {
		t.Fatalf("unmarshal files:download_url: %v", err)
	}
	if meta.DownloadUrl != "https://s3.local/setup.exe" || meta.FileName != "setup.exe" {
		t.Fatalf("unexpected meta: %+v", meta)
	}

	badResp := a.handleIPCRequest(context.Background(), map[string]any{
		"method": "files:download_url",
		"fileId": "",
	})
	if ok, _ := badResp["ok"].(bool); ok {
		t.Fatalf("expected files:download_url with empty fileId to fail, got: %+v", badResp)
	}
}

func TestResolveAgentFilesAPIBase(t *testing.T) {
	cases := []struct {
		name string
		cfg  DebugConfig
		want string
	}{
		{
			name: "host sem scheme usa https por padrao",
			cfg:  DebugConfig{ApiServer: "tupa.pstefano.com.br/"},
			want: "https://tupa.pstefano.com.br",
		},
		{
			name: "host sem scheme com ApiInsecure usa http",
			cfg:  DebugConfig{ApiServer: "localhost:5000", ApiInsecure: true},
			want: "http://localhost:5000",
		},
		{
			name: "url ja com scheme eh preservada",
			cfg:  DebugConfig{ApiServer: "http://127.0.0.1:8080/"},
			want: "http://127.0.0.1:8080",
		},
		{
			name: "vazio retorna vazio",
			cfg:  DebugConfig{},
			want: "",
		},
	}
	for _, tc := range cases {
		if got := resolveAgentFilesAPIBase(tc.cfg); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestStreamDownloadAndVerify_NilContext(t *testing.T) {
	payload := []byte("nil-context-ok")
	sum := sha256.Sum256(payload)
	validSha := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	a := &App{}
	target := filepath.Join(t.TempDir(), "nilctx.bin")
	res, err := a.streamDownloadAndVerify(nil, "f-nil", srv.URL, target, "nilctx.bin", int64(len(payload)), validSha)
	if err != nil {
		t.Fatalf("expected success with nil context, got: %v", err)
	}
	if !res.Verified || res.SizeBytes != int64(len(payload)) {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestCancelAgentFileDownload(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("chunk"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()

	a := &App{}
	if a.CancelAgentFileDownload("nao-existe") {
		t.Fatal("expected false for unknown fileID")
	}

	dir := t.TempDir()
	target := filepath.Join(dir, "cancelled.bin")
	dlCtx, cancel := context.WithCancel(context.Background())
	a.registerFileDownloadCancel("f-cancel", cancel)
	defer a.unregisterFileDownloadCancel("f-cancel")

	errCh := make(chan error, 1)
	go func() {
		_, err := a.streamDownloadAndVerify(dlCtx, "f-cancel", srv.URL, target, "cancelled.bin", 1024, "")
		errCh <- err
	}()

	<-started
	if !a.CancelAgentFileDownload("f-cancel") {
		t.Fatal("expected CancelAgentFileDownload to return true")
	}

	err := <-errCh
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "cancelado") {
		t.Fatalf("expected cancellation error, got: %v", err)
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Fatalf("expected cancelled target not to exist at %s", target)
	}
	if matches, globErr := filepath.Glob(filepath.Join(dir, "*.part")); globErr != nil || len(matches) != 0 {
		t.Fatalf("expected temp .part files to be cleaned up, found=%v err=%v", matches, globErr)
	}
}

func TestLastFileDownloadDir(t *testing.T) {
	a := &App{}
	customDir := filepath.Join(t.TempDir(), "sub")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	a.setLastFileDownloadDir(customDir)
	if got := a.getLastFileDownloadDir(); got != customDir {
		t.Fatalf("got %q, want %q", got, customDir)
	}

	// Quando o diretório salvo deixa de existir, faz fallback para existingAttachmentDir()
	if err := os.RemoveAll(customDir); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if got := a.getLastFileDownloadDir(); got == customDir || got == "" {
		t.Fatalf("expected fallback dir when saved dir is gone, got %q", got)
	}
}
