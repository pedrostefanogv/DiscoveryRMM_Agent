//go:build !windows

package automation

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLinuxSensorScriptBatchRejected(t *testing.T) {
	_, _, _, cleanup, err := sensorScriptCommandWithCleanup(ScriptBatch, "echo hi", nil)
	if cleanup != nil {
		cleanup()
	}
	if err == nil {
		t.Fatal("esperava erro explicito para ScriptBatch no Linux")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "batch") {
		t.Fatalf("erro = %q, esperava mencionar batch", err.Error())
	}
}

func TestLinuxSensorScriptShellTempFileAndCRLFNormalization(t *testing.T) {
	content := "#!/bin/sh\r\necho \"arg1=$1\"\r\necho \"MDZ_METRIC: count=42\"\r\n"
	executable, args, resolved, cleanup, err := sensorScriptCommandWithCleanup(ScriptShell, content, []string{"hello world"})
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if !resolved {
		t.Fatal("resolved = false, want true")
	}
	if executable == "" {
		t.Fatal("executavel vazio")
	}
	if len(args) != 2 || args[1] != "hello world" {
		t.Fatalf("args = %v, esperava [tmpPath, 'hello world']", args)
	}
	tmpPath := args[0]
	data, readErr := os.ReadFile(tmpPath)
	if readErr != nil {
		t.Fatalf("falha ao ler script temporario: %v", readErr)
	}
	if strings.Contains(string(data), "\r") {
		t.Fatalf("script temporario contem CRLF: %q", string(data))
	}
	info, statErr := os.Stat(tmpPath)
	if statErr != nil {
		t.Fatalf("falha ao stat script temporario: %v", statErr)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("perm = %o, want 700", info.Mode().Perm())
	}
	if cleanup == nil {
		t.Fatal("cleanup nil")
	}
	cleanup()
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("script temporario nao foi removido pelo cleanup: err=%v", err)
	}
}

func TestLinuxSensorScriptRunEndToEnd(t *testing.T) {
	content := "#!/bin/sh\r\necho 'MDZ_STATUS: WARNING'\r\necho 'MDZ_MESSAGE: fila alta'\r\necho 'MDZ_METRIC: queue=9'\r\necho \"arg=$1\"\r\nexit 20\r\n"
	cfg := &SensorConfig{
		Policy: SensorPolicy{
			SensorID:    "33333333-3333-3333-3333-333333333333",
			Name:        "fila-linux",
			SensorType:  SensorTypeScript,
			OptionsJSON: `{"arguments":["ok"]}`,
			Script:      &SensorScriptRef{ScriptType: ScriptShell, Content: content},
		},
		Timeout:          30 * time.Second,
		Interval:         time.Minute,
		Options:          parseSensorOptions(`{"arguments":["ok"]}`),
		DeclaredChannels: map[string]bool{"queue": true},
	}
	collection := runSensorScript(context.Background(), cfg)
	if collection.Err != "" {
		t.Fatalf("erro inesperado: %s", collection.Err)
	}
	if collection.Measure.ExitCode == nil || *collection.Measure.ExitCode != 20 {
		t.Fatalf("exitCode = %v, want 20", collection.Measure.ExitCode)
	}
	if collection.DeclaredStatus != "WARNING" {
		t.Fatalf("declaredStatus = %q, want WARNING", collection.DeclaredStatus)
	}
	if collection.DeclaredMessage != "fila alta" {
		t.Fatalf("declaredMessage = %q, want 'fila alta'", collection.DeclaredMessage)
	}
	if got := collection.Channels["queue"]; got != 9 {
		t.Fatalf("queue = %v, want 9", got)
	}
	if collection.Measure.Stdout == nil || !strings.Contains(*collection.Measure.Stdout, "arg=ok") {
		t.Fatalf("stdout = %v, esperava arg=ok", collection.Measure.Stdout)
	}
}

func TestLinuxSensorScriptBOMAndEnvShShebang(t *testing.T) {
	content := "\xef\xbb\xbf#!/usr/bin/env sh\r\necho ok\r\n"
	shell := resolveSensorShell(content)
	if shell != "/bin/sh" {
		t.Fatalf("resolveSensorShell = %q, want /bin/sh", shell)
	}
	executable, args, _, cleanup, err := sensorScriptCommandWithCleanup(ScriptShell, content, nil)
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	defer cleanup()
	if executable != "/bin/sh" {
		t.Fatalf("executable = %q, want /bin/sh", executable)
	}
	data, readErr := os.ReadFile(args[0])
	if readErr != nil {
		t.Fatalf("read temp: %v", readErr)
	}
	if strings.HasPrefix(string(data), "\xef\xbb\xbf") {
		t.Fatalf("script temporario manteve BOM UTF-8")
	}
	if strings.Contains(string(data), "\r") {
		t.Fatalf("script temporario manteve CRLF")
	}
}

func TestLinuxSensorScriptPythonNormalizesCRLF(t *testing.T) {
	_, args, _, cleanup, err := sensorScriptCommandWithCleanup(ScriptPython, "\xef\xbb\xbfprint('a')\r\nprint('b')\r\n", nil)
	if cleanup != nil {
		cleanup()
	}
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	found := false
	for _, a := range args {
		if strings.Contains(a, "print('a')") {
			found = true
			if strings.Contains(a, "\r") || strings.HasPrefix(a, "\xef\xbb\xbf") {
				t.Fatalf("codigo python nao normalizado: %q", a)
			}
		}
	}
	if !found {
		t.Fatalf("codigo python nao encontrado em args=%v", args)
	}
}
