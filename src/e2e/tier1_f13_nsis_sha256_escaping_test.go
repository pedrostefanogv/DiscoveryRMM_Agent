package e2e_test

import (
	"path/filepath"
	"strings"
	"testing"
)

// expandNsisSingleQuotedExecArg expande o literal entre aspas simples do NSIS
// que comeca logo apos "nsExec::ExecToLog /OEM '" na linha informada. Retorna a
// string expandida e true somente quando o literal fecha exatamente no fim da
// linha (o resto so pode ser espaco).
//
// Implementa apenas os escapes do NSIS usados nesses comandos: $$ -> $,
// $\' -> ', $\" -> ", $\n/$\r/$\t e barra invertida literal. Referencias a
// variaveis do NSIS ($R8, $PayloadSha256) ficam no texto como estao.
//
// Regressao 23/12/2026: um $\'\' sem escape encerrava o literal NSIS no meio
// do comando PowerShell, que chegava truncado ao -Command e falhava com
// "The string is missing the terminator" (na pratica, mensagem de hash mismatch).
func expandNsisSingleQuotedExecArg(t *testing.T, line string) (string, bool) {
	t.Helper()
	const marker = "/OEM '"
	start := strings.Index(line, marker)
	if start < 0 {
		t.Fatalf("linha nsExec sem prefixo %q: %s", marker, line)
	}
	i := start + len(marker)
	var out strings.Builder
	terminated := false
	for ; i < len(line); i++ {
		c := line[i]
		if c == '\'' {
			terminated = true
			break
		}
		if c == '$' && i+1 < len(line) && line[i+1] == '$' {
			out.WriteByte('$')
			i++
			continue
		}
		if c == '$' && i+1 < len(line) && line[i+1] == '\\' {
			if i+2 >= len(line) {
				t.Fatalf("escape NSIS truncado no fim da linha: %s", line)
			}
			switch line[i+2] {
			case '\'':
				out.WriteByte('\'')
			case '"':
				out.WriteByte('"')
			case 'n':
				out.WriteByte('\n')
			case 'r':
				out.WriteByte('\r')
			case 't':
				out.WriteByte('\t')
			default:
				t.Fatalf("escape NSIS inesperado $\\%c: %s", line[i+2], line)
			}
			i += 2
			continue
		}
		out.WriteByte(c)
	}
	if !terminated {
		return out.String(), false
	}
	if strings.TrimSpace(line[i+1:]) != "" {
		return out.String(), false
	}
	return out.String(), true
}

// TestF13_T1_NSISBootstrapSHA256ValidationEscaping cobre o bug em que o
// bootstrap online falhava ao validar o SHA-256 do stage2: o escaping de aspas
// simples do NSIS quebrava o comando PowerShell inline antes de ele rodar.
func TestF13_T1_NSISBootstrapSHA256ValidationEscaping(t *testing.T) {
	nsi := readSrcFile(t, filepath.Join("build", "windows", "installer", "project.nsi"))

	var dynamicLine, staticLine string
	for _, line := range strings.Split(nsi, "\n") {
		if !strings.Contains(line, "nsExec::ExecToLog") ||
			!strings.Contains(line, "Get-FileHash") ||
			!strings.Contains(line, "SHA256") {
			continue
		}
		if strings.Contains(line, "$raw") {
			dynamicLine = line
		} else {
			staticLine = line
		}
	}
	if dynamicLine == "" {
		t.Fatalf("comando de validacao dinamica (sha256 baixado) nao encontrado no project.nsi")
	}
	if staticLine == "" {
		t.Fatalf("comando de validacao estatica (PayloadSha256 embutido) nao encontrado no project.nsi")
	}

	expanded := make(map[string]string)
	for name, line := range map[string]string{"dinamico": dynamicLine, "estatico": staticLine} {
		script, ok := expandNsisSingleQuotedExecArg(t, line)
		if !ok {
			t.Fatalf("%s: escaping NSIS quebrado — a string entre aspas simples encerra antes do fim da linha e trunca o -Command do PowerShell:\n%s", name, line)
		}
		if strings.Count(script, "'")%2 != 0 {
			t.Fatalf("%s: comando PowerShell expandido tem numero impar de aspas simples:\n%s", name, script)
		}
		if !strings.Contains(script, "-notmatch '^[0-9a-fA-F]{64}$'") {
			t.Fatalf("%s: regex de formato do hash nao chega intacta ao PowerShell (esperado -notmatch '^[0-9a-fA-F]{64}$'):\n%s", name, script)
		}
		expanded[name] = script
	}

	if !strings.Contains(expanded["dinamico"], "$raw = ('' + (Get-Content -LiteralPath '") {
		t.Fatalf("dinamico: a concatenacao com string vazia '' foi corrompida pelo escaping NSIS (o hash vira \\<hash> e nunca casa a regex):\n%s", expanded["dinamico"])
	}
	if !strings.Contains(expanded["estatico"], "$e = '$PayloadSha256'.Trim();") {
		t.Fatalf("estatico: hash embutido nao chega entre aspas simples ao PowerShell:\n%s", expanded["estatico"])
	}
}
