package app

// ipc_rpc_support.go — handlers RPC do serviço para Suporte e Base de
// Conhecimento (PLANO_SEPARACAO_SERVICO_UI.md, decisão D3: DB único, dono =
// serviço).
//
// Contexto: a UI companion NÃO abre o SQLite do serviço. Sem estes RPCs, os
// caches offline de chamados (tickets:backup:*) e da base de conhecimento
// (knowledge:backup:*) ficavam inalcançáveis na tela — a UI só tinha o caminho
// de rede e falhava quando o servidor estava fora do ar, mesmo com o snapshot
// local válido gravado pelo serviço. Os handlers aqui expõem o SupportSvc do
// serviço (que tem DB, identidade durável e snapshots) à UI companion.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	appsupport "discovery/app/support"
)

// ipcRPCError padroniza a resposta de erro do RPC.
func ipcRPCError(err error) map[string]any {
	if err == nil {
		return map[string]any{"ok": false, "error": "erro desconhecido"}
	}
	return map[string]any{"ok": false, "error": err.Error()}
}

// ipcRPCResult serializa um resultado de domínio como json.RawMessage dentro
// do envelope {"ok","data":{"result"}}. O cliente reidrata o tipo concreto —
// o dispatcher não precisa conhecer cada DTO.
func ipcRPCResult(v any) map[string]any {
	raw, err := json.Marshal(v)
	if err != nil {
		return ipcRPCError(err)
	}
	return map[string]any{"ok": true, "data": map[string]any{"result": json.RawMessage(raw)}}
}

func ipcRPCString(payload map[string]any, key string) string {
	s, _ := payload[key].(string)
	return strings.TrimSpace(s)
}

func ipcRPCInt(payload map[string]any, key string) int {
	switch n := payload[key].(type) {
	case float64:
		return int(n)
	case float32:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	}
	return 0
}

// ipcRPCDecodeInput reidrata um objeto/valor JSON do payload no tipo do domínio.
func ipcRPCDecodeInput(payload map[string]any, key string, out any) error {
	raw, err := json.Marshal(payload[key])
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// ipcRPCSupportCall centraliza o guard do serviço + marshal do resultado.
func (a *App) ipcRPCSupportCall(fn func() (any, error)) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	out, err := fn()
	if err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(out)
}

// ── Identidade / chamados ──────────────────────────────────────────────────

func (a *App) ipcRPCSupportAgentInfo() map[string]any {
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetAgentInfo() })
}

func (a *App) ipcRPCSupportAgentInfoJSON() map[string]any {
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetAgentInfoJSON() })
}

func ipcRPCSupportAuth(payload map[string]any) appsupport.CallAuth {
	if payload == nil {
		return appsupport.CallAuth{}
	}
	return appsupport.CallAuth{
		ClientUserAccessToken: ipcRPCString(payload, "clientUserAccessToken"),
		ClientUserID:          ipcRPCString(payload, "clientUserId"),
	}
}

func (a *App) ipcRPCSupportTicketList() map[string]any {
	return a.ipcRPCSupportTicketListWithPayload(nil)
}

func (a *App) ipcRPCSupportTicketListWithPayload(payload map[string]any) map[string]any {
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetSupportTicketListWithAuth(auth) })
}

func (a *App) ipcRPCSupportTicket(payload map[string]any) map[string]any {
	ticketID := ipcRPCString(payload, "ticketId")
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetSupportTicketDetailsWithAuth(ticketID, auth) })
}

func (a *App) ipcRPCSupportTicketFields(payload map[string]any) map[string]any {
	ticketID := ipcRPCString(payload, "ticketId")
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetTicketFieldsWithAuth(ticketID, auth) })
}

func (a *App) ipcRPCSupportTicketAnswers(payload map[string]any) map[string]any {
	ticketID := ipcRPCString(payload, "ticketId")
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetTicketAnswersWithAuth(ticketID, auth) })
}

func (a *App) ipcRPCSupportComments(payload map[string]any) map[string]any {
	ticketID := ipcRPCString(payload, "ticketId")
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetTicketCommentsWithAuth(ticketID, auth) })
}

func (a *App) ipcRPCSupportOptions() map[string]any {
	return a.ipcRPCSupportOptionsWithPayload(nil)
}

func (a *App) ipcRPCSupportOptionsWithPayload(payload map[string]any) map[string]any {
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetTicketOptionsWithAuth(auth) })
}

func (a *App) ipcRPCSupportDepartmentFields(payload map[string]any) map[string]any {
	departmentID := ipcRPCString(payload, "departmentId")
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetTicketDepartmentFieldsWithAuth(departmentID, auth) })
}

func (a *App) ipcRPCSupportDepartmentFormSchema(payload map[string]any) map[string]any {
	departmentID := ipcRPCString(payload, "departmentId")
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetTicketDepartmentFormSchemaWithAuth(departmentID, auth) })
}

func (a *App) ipcRPCSupportWorkflowStates() map[string]any {
	return a.ipcRPCSupportWorkflowStatesWithPayload(nil)
}

func (a *App) ipcRPCSupportWorkflowStatesWithPayload(payload map[string]any) map[string]any {
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetTicketWorkflowStatesWithAuth(auth) })
}

func (a *App) ipcRPCSupportTemplates() map[string]any {
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.ListAgentTicketTemplates() })
}

func (a *App) ipcRPCSupportAgentTickets() map[string]any {
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.ListAgentTickets() })
}

func (a *App) ipcRPCSupportAgentTicket(payload map[string]any) map[string]any {
	ticketID := ipcRPCString(payload, "ticketId")
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetAgentTicketDetails(ticketID) })
}

// ── Mutações ───────────────────────────────────────────────────────────────

func (a *App) ipcRPCSupportCreate(payload map[string]any) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	var input appsupport.CreateTicketInput
	if err := ipcRPCDecodeInput(payload, "input", &input); err != nil {
		return ipcRPCError(err)
	}
	ticket, err := a.SupportSvc.CreateSupportTicketWithAuth(input, ipcRPCSupportAuth(payload))
	if err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(ticket)
}

func (a *App) ipcRPCSupportAddComment(payload map[string]any) map[string]any {
	ticketID := ipcRPCString(payload, "ticketId")
	content, _ := payload["content"].(string)
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) {
		return a.SupportSvc.AddTicketCommentWithOptionsAuth(ticketID, content, auth)
	})
}

func (a *App) ipcRPCSupportAddCommentLegacy(payload map[string]any) map[string]any {
	ticketID := ipcRPCString(payload, "ticketId")
	content, _ := payload["content"].(string)
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) {
		_, err := a.SupportSvc.AddTicketCommentWithOptionsAuth(ticketID, content, auth)
		return struct{}{}, err
	})
}

// ── Anexos de chamado (RPC do servico) ────────────────────────────────────

func readRecordingAttachmentFromPayload(payload map[string]any) ([]byte, error) {
	if filePath := ipcRPCString(payload, "filePath"); filePath != "" {
		base := filepath.Base(filePath)
		if !strings.HasPrefix(base, "discovery-rec-") || (!strings.HasSuffix(base, ".mp4") && !strings.HasSuffix(base, ".gif")) {
			return nil, fmt.Errorf("caminho de gravacao invalido")
		}
		info, err := os.Stat(filePath)
		if err != nil {
			return nil, fmt.Errorf("ler arquivo de gravacao: %w", err)
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 105*1024*1024 {
			return nil, fmt.Errorf("arquivo de gravacao fora dos limites (%d bytes)", info.Size())
		}
		return os.ReadFile(filePath)
	}
	return base64.StdEncoding.DecodeString(ipcRPCString(payload, "dataBase64"))
}

func (a *App) ipcRPCSupportTicketAttachmentUpload(payload map[string]any) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	ticketID := ipcRPCString(payload, "ticketId")
	fileName := ipcRPCString(payload, "fileName")
	contentType := ipcRPCString(payload, "contentType")
	data, err := readRecordingAttachmentFromPayload(payload)
	if err != nil {
		return ipcRPCError(fmt.Errorf("anexo inválido: %w", err))
	}
	attachmentID, err := a.SupportSvc.UploadTicketAttachmentWithAuth(ticketID, fileName, contentType, data, ipcRPCSupportAuth(payload))
	if err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(map[string]any{"attachmentId": attachmentID})
}

func (a *App) ipcRPCSupportTicketAttachmentDownload(payload map[string]any) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	data, contentType, err := a.SupportSvc.DownloadTicketAttachmentWithAuth(
		ipcRPCString(payload, "ticketId"), ipcRPCString(payload, "attachmentId"), ipcRPCSupportAuth(payload))
	if err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(map[string]any{
		"contentType": contentType,
		"base64":      base64.StdEncoding.EncodeToString(data),
	})
}

func (a *App) ipcRPCSupportTicketAttachmentSettings(payload map[string]any) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	settings, err := a.SupportSvc.GetTicketAttachmentSettingsWithAuth(ipcRPCSupportAuth(payload))
	if err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(settings)
}

// ── Anexos: lista consolidada + salvar em disco ──────────────────────────
//
// O download nao devolve base64 pro webview: o servico grava o arquivo em
// disco e devolve o caminho. Vale para o repositorio (arquivos grandes) e para
// a conversa, sem montar data URL no renderer.

func (a *App) ipcRPCSupportTicketAttachmentsAll(payload map[string]any) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	items, err := a.SupportSvc.GetTicketAttachmentsWithAuth(ipcRPCString(payload, "ticketId"), ipcRPCSupportAuth(payload))
	if err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(items)
}

// saveAttachmentFromRPC grava o anexo baixado pelo serviço respeitando o
// destino pedido pela UI:
//
//	destPath (escolhido no "Salvar como") > destDir (pasta padrão resolvida no
//	processo da UI, que roda como o usuário) > pasta padrão do serviço.
//
// Sem destDir, o serviço (SYSTEM) gravaria em ...\systemprofile\Downloads.
func saveAttachmentFromRPC(payload map[string]any, fileName string, data []byte) (string, error) {
	if destPath := ipcRPCString(payload, "destPath"); destPath != "" {
		return saveAttachmentBytesAt(destPath, fileName, data)
	}
	if destDir := ipcRPCString(payload, "destDir"); destDir != "" {
		return saveDownloadedAttachmentToDir(destDir, fileName, data)
	}
	return saveDownloadedAttachment(fileName, data)
}

func resolveAttachmentTargetFromRPC(payload map[string]any, fileName string) (string, error) {
	if destPath := ipcRPCString(payload, "destPath"); destPath != "" {
		return resolveAttachmentExactTarget(destPath, fileName)
	}
	if destDir := ipcRPCString(payload, "destDir"); destDir != "" {
		return resolveAttachmentDirTarget(destDir, fileName)
	}
	return resolveAttachmentDirTarget(resolveAttachmentDownloadDir(), fileName)
}

func (a *App) ipcRPCSupportTicketAttachmentSave(payload map[string]any) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	target, err := resolveAttachmentTargetFromRPC(payload, ipcRPCString(payload, "fileName"))
	if err != nil {
		return ipcRPCError(err)
	}
	if err := a.SupportSvc.DownloadTicketAttachmentToFileWithAuth(
		ipcRPCString(payload, "ticketId"), ipcRPCString(payload, "attachmentId"), target, ipcRPCSupportAuth(payload)); err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(map[string]any{"path": target})
}

func (a *App) ipcRPCSupportCommentAttachmentSave(payload map[string]any) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	target, err := resolveAttachmentTargetFromRPC(payload, ipcRPCString(payload, "fileName"))
	if err != nil {
		return ipcRPCError(err)
	}
	if err := a.SupportSvc.DownloadTicketCommentAttachmentToFileWithAuth(
		ipcRPCString(payload, "ticketId"),
		ipcRPCString(payload, "commentId"),
		ipcRPCString(payload, "attachmentId"),
		target,
		ipcRPCSupportAuth(payload)); err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(map[string]any{"path": target})
}

// ── Anexos de COMENTARIO (conversa) ──────────────────────────────────────

func (a *App) ipcRPCSupportCommentAttachmentUpload(payload map[string]any) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	data, err := readRecordingAttachmentFromPayload(payload)
	if err != nil {
		return ipcRPCError(fmt.Errorf("anexo inválido: %w", err))
	}
	attachmentID, err := a.SupportSvc.UploadTicketCommentAttachmentWithAuth(
		ipcRPCString(payload, "ticketId"),
		ipcRPCString(payload, "commentId"),
		ipcRPCString(payload, "fileName"),
		ipcRPCString(payload, "contentType"),
		data,
		ipcRPCSupportAuth(payload))
	if err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(map[string]any{"attachmentId": attachmentID})
}

func (a *App) ipcRPCSupportCommentAttachmentDownload(payload map[string]any) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	data, contentType, err := a.SupportSvc.DownloadTicketCommentAttachmentWithAuth(
		ipcRPCString(payload, "ticketId"),
		ipcRPCString(payload, "commentId"),
		ipcRPCString(payload, "attachmentId"),
		ipcRPCSupportAuth(payload))
	if err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(map[string]any{
		"contentType": contentType,
		"base64":      base64.StdEncoding.EncodeToString(data),
	})
}

func (a *App) ipcRPCSupportCommentAttachmentSettings(payload map[string]any) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	settings, err := a.SupportSvc.GetTicketCommentAttachmentSettingsWithAuth(ipcRPCSupportAuth(payload))
	if err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(settings)
}

func (a *App) ipcRPCSupportClose(payload map[string]any) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	ticketID := ipcRPCString(payload, "ticketId")
	var input appsupport.CloseTicketInput
	if err := ipcRPCDecodeInput(payload, "input", &input); err != nil {
		return ipcRPCError(err)
	}
	ticket, err := a.SupportSvc.CloseSupportTicketWithAuth(ticketID, input, ipcRPCSupportAuth(payload))
	if err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(ticket)
}

func (a *App) ipcRPCSupportReopen(payload map[string]any) map[string]any {
	ticketID := ipcRPCString(payload, "ticketId")
	reason := ipcRPCString(payload, "reason")
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) {
		return a.SupportSvc.ReopenSupportTicketWithAuth(ticketID, reason, auth)
	})
}

func (a *App) ipcRPCSupportRate(payload map[string]any) map[string]any {
	ticketID := ipcRPCString(payload, "ticketId")
	rating := ipcRPCInt(payload, "rating")
	feedback, _ := payload["feedback"].(string)
	auth := ipcRPCSupportAuth(payload)
	return a.ipcRPCSupportCall(func() (any, error) {
		return a.SupportSvc.RateSupportTicketWithAuth(ticketID, rating, feedback, auth)
	})
}

func (a *App) ipcRPCSupportAgentTicketCreate(payload map[string]any) map[string]any {
	title := ipcRPCString(payload, "title")
	description, _ := payload["description"].(string)
	priority := ipcRPCInt(payload, "priority")
	category := ipcRPCString(payload, "category")
	templateID := ipcRPCString(payload, "templateId")
	departmentID := ipcRPCString(payload, "departmentId")
	customFields, _ := payload["customFieldsJson"].(string)
	templateAnswers, _ := payload["templateAnswersJson"].(string)
	return a.ipcRPCSupportCall(func() (any, error) {
		return a.SupportSvc.CreateAgentTicket(title, description, priority, category, templateID, departmentID, customFields, templateAnswers)
	})
}

func (a *App) ipcRPCSupportAgentTicketClose(payload map[string]any) map[string]any {
	ticketID := ipcRPCString(payload, "ticketId")
	comment, _ := payload["comment"].(string)
	workflowStateID := ipcRPCString(payload, "workflowStateId")
	var rating *int
	if _, ok := payload["rating"]; ok && payload["rating"] != nil {
		r := ipcRPCInt(payload, "rating")
		rating = &r
	}
	return a.ipcRPCSupportCall(func() (any, error) {
		return a.SupportSvc.CloseAgentTicket(ticketID, rating, comment, workflowStateID)
	})
}

func (a *App) ipcRPCSupportAgentCommentAdd(payload map[string]any) map[string]any {
	ticketID := ipcRPCString(payload, "ticketId")
	content, _ := payload["content"].(string)
	return a.ipcRPCSupportCall(func() (any, error) {
		return a.SupportSvc.AddAgentTicketComment(ticketID, content)
	})
}

// ── Base de conhecimento ───────────────────────────────────────────────────

func (a *App) ipcRPCKnowledgeList() map[string]any {
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetKnowledgeBaseArticleList() })
}

func (a *App) ipcRPCKnowledgeArticles(payload map[string]any) map[string]any {
	category := ipcRPCString(payload, "category")
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetKnowledgeArticles(category) })
}

func (a *App) ipcRPCKnowledgeArticle(payload map[string]any) map[string]any {
	articleID := ipcRPCString(payload, "articleId")
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetKnowledgeArticleDetails(articleID) })
}

func (a *App) ipcRPCKnowledgePages(payload map[string]any) map[string]any {
	articleID := ipcRPCString(payload, "articleId")
	return a.ipcRPCSupportCall(func() (any, error) { return a.SupportSvc.GetKnowledgeArticlePages(articleID) })
}

func (a *App) ipcRPCKnowledgeImage(payload map[string]any) map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	dataURL, err := a.SupportSvc.GetKnowledgeImageDataUrl(ipcRPCString(payload, "attachmentId"))
	if err != nil {
		return ipcRPCError(err)
	}
	return ipcRPCResult(map[string]any{"dataUrl": dataURL})
}

func (a *App) ipcRPCKnowledgeRefresh() map[string]any {
	if err := a.requireSupportSvc(); err != nil {
		return ipcRPCError(err)
	}
	if err := a.SupportSvc.RefreshKnowledgeBase(); err != nil {
		return ipcRPCError(err)
	}
	return map[string]any{"ok": true, "data": map[string]any{}}
}
