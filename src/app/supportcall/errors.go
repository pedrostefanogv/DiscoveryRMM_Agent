package supportcall

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// CodedError carrega o código estável da API (ou da ponte) junto da
// mensagem. O Error() prefixa [code] porque a fronteira Wails devolve apenas
// o texto do erro ao JavaScript.
type CodedError struct {
	Code       string
	Message    string
	HTTPStatus int
}

func (e *CodedError) Error() string {
	if e == nil {
		return ""
	}
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = "Não foi possível concluir a operação."
	}
	if e.Code == "" {
		return msg
	}
	return "[" + e.Code + "] " + msg
}

// ErrorCode devolve o código estável de um erro da ponte, ou "".
func ErrorCode(err error) string {
	var coded *CodedError
	if errors.As(err, &coded) {
		return coded.Code
	}
	return ""
}

func coded(code, message string, status ...int) *CodedError {
	e := &CodedError{Code: code, Message: message}
	if len(status) > 0 {
		e.HTTPStatus = status[0]
	}
	return e
}

func apiError(status int, raw []byte) error {
	var payload struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Error   string `json:"error"`
		Title   string `json:"title"`
	}
	_ = json.Unmarshal(raw, &payload)
	code := strings.TrimSpace(payload.Code)
	msg := strings.TrimSpace(payload.Error)
	if msg == "" {
		msg = strings.TrimSpace(payload.Message)
	}
	if msg == "" {
		msg = strings.TrimSpace(payload.Title)
	}
	if code == "" {
		switch status {
		case http.StatusUnauthorized:
			code = "unauthorized"
		case http.StatusForbidden:
			code = "forbidden"
		default:
			code = fmt.Sprintf("http_%d", status)
		}
	}
	if msg == "" {
		msg = fmt.Sprintf("o servidor recusou a operação (HTTP %d).", status)
	}
	if len(msg) > 300 {
		msg = msg[:300] + "..."
	}
	return &CodedError{Code: code, Message: msg, HTTPStatus: status}
}

func isTerminalLeaseError(err error) bool {
	switch ErrorCode(err) {
	case "stale_generation", "lease_expired", "call_ended", "call_not_found",
		"not_participant", "session_not_active", "call_not_active",
		"unauthorized", "forbidden":
		return true
	}
	var coded *CodedError
	return errors.As(err, &coded) && (coded.HTTPStatus == http.StatusUnauthorized || coded.HTTPStatus == http.StatusForbidden)
}
