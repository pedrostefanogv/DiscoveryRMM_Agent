// Package enrollment implementa o contrato de convite (enrollmentCode), o
// lock persistente de vínculo e o controlador que coordena um novo registro.
//
// O código de convite é sempre <token>@<origem> (split no PRIMEIRO "@"). As
// quatro superfícies de entrada aceitas — /ENROLL=<code>, arquivo .dagent,
// URI discovery-agent://enroll?v=1&code=... — passam por este parser único.
package enrollment

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

const (
	// InviteFileExt é a extensão do arquivo de convite.
	InviteFileExt = ".dagent"
	// InviteFileName é o nome de arquivo sugerido para o convite.
	InviteFileName = "discovery-agent.dagent"
	// DeepLinkScheme e DeepLinkHost formam a URI do convite.
	DeepLinkScheme  = "discovery-agent"
	DeepLinkHost    = "enroll"
	DeepLinkVersion = "1"
	// MaxInviteFileSize limita o tamanho do arquivo .dagent (texto puro).
	MaxInviteFileSize = 64 << 10
)

// ErrEmptyInvite indica entrada vazia.
var ErrEmptyInvite = errors.New("convite vazio")

// Invite é o convite normalizado (token de deploy + origem do servidor).
type Invite struct {
	Token     string
	ServerURL string // origem normalizada: scheme://host[:porta]
	Scheme    string // http ou https
	Host      string // host[:porta] (sem scheme/caminho)
}

// Code devolve o enrollmentCode canônico. HTTPS é o transporte padrão e seu
// esquema é omitido (<token>@host[:porta]); HTTP continua explícito para não
// trocar silenciosamente o transporte de instalações em rede local.
func (i Invite) Code() string {
	if strings.EqualFold(i.Scheme, "https") && strings.TrimSpace(i.Host) != "" {
		return i.Token + "@" + i.Host
	}
	return i.Token + "@" + i.ServerURL
}

// DeepLink devolve a URI canônica discovery-agent://enroll?v=1&code=<code>.
func (i Invite) DeepLink() string {
	return DeepLinkScheme + "://" + DeepLinkHost + "?v=" + DeepLinkVersion + "&code=" + url.QueryEscape(i.Code())
}

// Validate confere os campos do convite normalizado.
func (i Invite) Validate() error {
	if strings.TrimSpace(i.Token) == "" {
		return errors.New("convite sem token")
	}
	if strings.TrimSpace(i.ServerURL) == "" {
		return errors.New("convite sem URL do servidor")
	}
	_, _, _, err := parseServerURL(i.ServerURL)
	return err
}

// ParseInvite aceita qualquer uma das superfícies do contrato: enrollmentCode
// puro, URI discovery-agent://, /ENROLL=<code>, --enroll=<code>,
// --enroll-file=<path> ou --enroll-uri=<uri>.
func ParseInvite(raw string) (Invite, error) {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if s == "" {
		return Invite{}, ErrEmptyInvite
	}
	low := strings.ToLower(s)
	switch {
	case strings.HasPrefix(low, DeepLinkScheme+"://"):
		return ParseInviteURI(s)
	case strings.HasPrefix(low, "/enroll="):
		return ParseInviteCode(s[len("/enroll="):])
	case strings.HasPrefix(low, "--enroll="):
		return ParseInviteCode(s[len("--enroll="):])
	case strings.HasPrefix(low, "-enroll="):
		return ParseInviteCode(s[len("-enroll="):])
	case strings.HasPrefix(low, "--enroll-file="):
		return ParseInviteFile(strings.Trim(strings.TrimSpace(s[len("--enroll-file="):]), "\""))
	case strings.HasPrefix(low, "/enroll-file="):
		return ParseInviteFile(strings.Trim(strings.TrimSpace(s[len("/enroll-file="):]), "\""))
	case strings.HasPrefix(low, "--enroll-uri="):
		return ParseInviteURI(strings.Trim(strings.TrimSpace(s[len("--enroll-uri="):]), "\""))
	case strings.HasPrefix(low, "/enroll-uri="):
		return ParseInviteURI(strings.Trim(strings.TrimSpace(s[len("/enroll-uri="):]), "\""))
	}
	return ParseInviteCode(s)
}

// ParseInviteCode interpreta <token>@<serverUrl> efetuando o split no PRIMEIRO
// "@" (o token não pode conter "@"; a URL pode conter "@" em userinfo, que é
// rejeitado por parseServerURL).
func ParseInviteCode(code string) (Invite, error) {
	s := strings.TrimSpace(strings.TrimPrefix(code, "\ufeff"))
	s = strings.TrimSpace(strings.Trim(s, "\""))
	if s == "" {
		return Invite{}, ErrEmptyInvite
	}
	at := strings.Index(s, "@")
	if at <= 0 {
		return Invite{}, errors.New("convite invalido: esperado token@url")
	}
	token := strings.TrimSpace(s[:at])
	rawServer := strings.TrimSpace(s[at+1:])
	if token == "" {
		return Invite{}, errors.New("convite invalido: token vazio")
	}
	if !validToken(token) {
		return Invite{}, errors.New("convite invalido: token contem caracteres nao permitidos")
	}
	origin, scheme, host, err := parseServerURL(rawServer)
	if err != nil {
		return Invite{}, fmt.Errorf("convite invalido: %w", err)
	}
	return Invite{Token: token, ServerURL: origin, Scheme: scheme, Host: host}, nil
}

func validToken(token string) bool {
	for _, r := range token {
		if r <= 0x20 || r == 0x7f || r == '@' {
			return false
		}
	}
	return true
}

// parseServerURL aceita scheme://host[:porta][/caminho] (ou host[:porta],
// quando o scheme é omitido e assume-se https). Caminho/consulta/fragmento são
// validados mas descartados: o agente sempre usa a origem e os endpoints
// canônicos /api/v1/... (mesmo comportamento do instalador NSIS).
func parseServerURL(raw string) (origin, scheme, host string, err error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimSpace(strings.Trim(s, "\""))
	if s == "" {
		return "", "", "", errors.New("URL do servidor vazia")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", "", "", fmt.Errorf("URL do servidor invalida: %w", err)
	}
	scheme = strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", "", "", fmt.Errorf("URL do servidor com scheme invalido: %s", u.Scheme)
	}
	if u.Opaque != "" {
		return "", "", "", errors.New("URL do servidor invalida")
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", "", "", errors.New("URL do servidor sem host")
	}
	if u.User != nil {
		return "", "", "", errors.New("URL do servidor nao pode conter credenciais")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", "", "", errors.New("URL do servidor nao pode conter query/fragmento")
	}
	host = strings.ToLower(u.Host)
	origin = scheme + "://" + host
	return origin, scheme, host, nil
}

// ParseInviteURI interpreta discovery-agent://enroll?v=1&code=<urlencoded code>.
func ParseInviteURI(raw string) (Invite, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Invite{}, ErrEmptyInvite
	}
	u, err := url.Parse(s)
	if err != nil {
		return Invite{}, fmt.Errorf("deep link invalido: %w", err)
	}
	if !strings.EqualFold(u.Scheme, DeepLinkScheme) {
		return Invite{}, fmt.Errorf("deep link com scheme invalido: %s", u.Scheme)
	}
	if !strings.EqualFold(strings.Trim(u.Host, "/"), DeepLinkHost) {
		return Invite{}, fmt.Errorf("deep link com acao invalida: %s", u.Host)
	}
	q := u.Query()
	if v := strings.TrimSpace(q.Get("v")); v != DeepLinkVersion {
		return Invite{}, fmt.Errorf("deep link com versao invalida: %q", v)
	}
	code := q.Get("code")
	if strings.TrimSpace(code) == "" {
		return Invite{}, errors.New("deep link sem parametro code")
	}
	return ParseInviteCode(code)
}

// ParseInviteText interpreta o conteúdo de um arquivo .dagent (texto puro
// UTF-8, uma linha com o enrollmentCode; BOM e quebras de linha são tolerados).
func ParseInviteText(text string) (Invite, error) {
	s := strings.TrimSpace(strings.TrimPrefix(text, "\ufeff"))
	if s == "" {
		return Invite{}, ErrEmptyInvite
	}
	return ParseInvite(s)
}

// ParseInviteFile lê e valida um arquivo .dagent de texto puro UTF-8.
func ParseInviteFile(path string) (Invite, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return Invite{}, errors.New("caminho do arquivo de convite vazio")
	}
	info, err := os.Stat(p)
	if err != nil {
		return Invite{}, fmt.Errorf("arquivo de convite inacessivel: %w", err)
	}
	if info.IsDir() {
		return Invite{}, errors.New("arquivo de convite invalido: caminho e diretorio")
	}
	if info.Size() > MaxInviteFileSize {
		return Invite{}, fmt.Errorf("arquivo de convite grande demais (%d bytes)", info.Size())
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return Invite{}, fmt.Errorf("falha ao ler arquivo de convite: %w", err)
	}
	return ParseInviteText(string(data))
}

// ParsedInvite é o resultado do parser de linha de comando, com a origem.
type ParsedInvite struct {
	Invite
	Source     string // "code", "file" ou "uri"
	SourceFile string // caminho do .dagent quando Source=="file"
}

// ParseCLIArgs procura uma superfície de convite nos argumentos do processo.
// Retorna found=false quando não há convite (ex.: zero-touch/startup normal).
func ParseCLIArgs(args []string) (parsed ParsedInvite, found bool, err error) {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" {
			continue
		}
		low := strings.ToLower(arg)
		switch {
		case strings.HasPrefix(low, "/enroll="), strings.HasPrefix(low, "--enroll="), strings.HasPrefix(low, "-enroll="):
			value := arg[strings.Index(arg, "=")+1:]
			inv, perr := ParseInviteCode(value)
			if perr != nil {
				return ParsedInvite{}, true, perr
			}
			return ParsedInvite{Invite: inv, Source: "code"}, true, nil
		case strings.HasPrefix(low, "/enroll-file="), strings.HasPrefix(low, "--enroll-file="), strings.HasPrefix(low, "-enroll-file="):
			path := strings.Trim(strings.TrimSpace(arg[strings.Index(arg, "=")+1:]), "\"")
			inv, perr := ParseInviteFile(path)
			if perr != nil {
				return ParsedInvite{SourceFile: path}, true, perr
			}
			return ParsedInvite{Invite: inv, Source: "file", SourceFile: path}, true, nil
		case strings.HasPrefix(low, "/enroll-uri="), strings.HasPrefix(low, "--enroll-uri="), strings.HasPrefix(low, "-enroll-uri="):
			uri := strings.Trim(strings.TrimSpace(arg[strings.Index(arg, "=")+1:]), "\"")
			inv, perr := ParseInviteURI(uri)
			if perr != nil {
				return ParsedInvite{}, true, perr
			}
			return ParsedInvite{Invite: inv, Source: "uri"}, true, nil
		case strings.HasPrefix(low, DeepLinkScheme+"://"):
			inv, perr := ParseInviteURI(arg)
			if perr != nil {
				return ParsedInvite{}, true, perr
			}
			return ParsedInvite{Invite: inv, Source: "uri"}, true, nil
		case strings.HasSuffix(low, InviteFileExt):
			inv, perr := ParseInviteFile(arg)
			if perr != nil {
				return ParsedInvite{SourceFile: arg}, true, perr
			}
			return ParsedInvite{Invite: inv, Source: "file", SourceFile: arg}, true, nil
		case low == "/enroll" || low == "--enroll" || low == "-enroll":
			if i+1 >= len(args) {
				return ParsedInvite{}, true, errors.New("flag de enroll sem valor")
			}
			inv, perr := ParseInviteCode(args[i+1])
			if perr != nil {
				return ParsedInvite{}, true, perr
			}
			return ParsedInvite{Invite: inv, Source: "code"}, true, nil
		case low == "/enroll-file" || low == "--enroll-file" || low == "-enroll-file":
			if i+1 >= len(args) {
				return ParsedInvite{}, true, errors.New("flag de enroll-file sem valor")
			}
			path := strings.Trim(strings.TrimSpace(args[i+1]), "\"")
			inv, perr := ParseInviteFile(path)
			if perr != nil {
				return ParsedInvite{SourceFile: path}, true, perr
			}
			return ParsedInvite{Invite: inv, Source: "file", SourceFile: path}, true, nil
		case low == "/enroll-uri" || low == "--enroll-uri" || low == "-enroll-uri":
			if i+1 >= len(args) {
				return ParsedInvite{}, true, errors.New("flag de enroll-uri sem valor")
			}
			uri := strings.Trim(strings.TrimSpace(args[i+1]), "\"")
			inv, perr := ParseInviteURI(uri)
			if perr != nil {
				return ParsedInvite{}, true, perr
			}
			return ParsedInvite{Invite: inv, Source: "uri"}, true, nil
		}
	}
	return ParsedInvite{}, false, nil
}
