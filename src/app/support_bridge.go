package app

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"discovery/app/core/mcp"
	"discovery/app/core/models"
	appsupport "discovery/app/support"
)

// Os métodos abaixo são os bindings Wails consumidos pelo frontend. Em modo
// companion a UI não tem DB (decisão D3): o helper supportReadOrLocal /
// supportWriteOrLocal roteia o RPC ao serviço (dono do SQLite e dos snapshots
// offline) e só executa o caminho local no modo serviço/standalone. Ver
// support_companion.go e ipc_rpc_support.go.

func (a *App) GetAgentInfo() (AgentInfo, error) {
	if err := a.requireSupportSvc(); err != nil {
		return AgentInfo{}, err
	}
	return supportReadOrLocal(a, "support:agent_info", nil, func() (AgentInfo, error) {
		return a.SupportSvc.GetAgentInfo()
	})
}

func (a *App) GetSupportTickets() ([]APITicket, error) {
	if err := a.requireSupportSvc(); err != nil {
		return []APITicket{}, err
	}
	list, err := supportReadOrLocal(a, "support:tickets", nil, func() (appsupport.SupportTicketList, error) {
		return a.SupportSvc.GetSupportTicketListWithAuth(a.supportCallAuth())
	})
	if err != nil {
		return []APITicket{}, err
	}
	return list.Tickets, nil
}

// GetSupportTicketsWithStatus expõe a listagem + o flag de cache offline
// (stale) para a aba Suporte avisar que os dados podem estar desatualizados.
func (a *App) GetSupportTicketsWithStatus() (appsupport.SupportTicketList, error) {
	if err := a.requireSupportSvc(); err != nil {
		return appsupport.SupportTicketList{}, err
	}
	return supportReadOrLocal(a, "support:tickets", nil, func() (appsupport.SupportTicketList, error) {
		return a.SupportSvc.GetSupportTicketListWithAuth(a.supportCallAuth())
	})
}

func (a *App) GetTicketOptions() (TicketOptions, error) {
	if err := a.requireSupportSvc(); err != nil {
		return TicketOptions{}, err
	}
	return supportReadOrLocal(a, "support:options", nil, func() (TicketOptions, error) {
		return a.SupportSvc.GetTicketOptionsWithAuth(a.supportCallAuth())
	})
}

// GetTicketTemplates expõe os modelos de abertura de chamado para o formulário
// da aba Suporte. Lista tipada (o MCP usa ListAgentTicketTemplates em JSON) para
// o binding JS receber questions/fields estruturados.
func (a *App) GetTicketTemplates() ([]TicketTemplateOption, error) {
	if err := a.requireSupportSvc(); err != nil {
		return []TicketTemplateOption{}, err
	}
	raw, err := supportReadOrLocal(a, "support:templates", nil, func() (json.RawMessage, error) {
		return a.SupportSvc.ListAgentTicketTemplates()
	})
	if err != nil {
		return []TicketTemplateOption{}, err
	}
	var templates []TicketTemplateOption
	if err := json.Unmarshal(raw, &templates); err != nil {
		return []TicketTemplateOption{}, err
	}
	if templates == nil {
		templates = []TicketTemplateOption{}
	}
	return templates, nil
}

// GetTicketDepartmentFields expõe os campos personalizados públicos de um
// departamento para o formulário de abertura do suporte. Esses campos valem
// para todo chamado do departamento, com ou sem template.
func (a *App) GetTicketDepartmentFields(departmentID string) ([]TicketDepartmentField, error) {
	if err := a.requireSupportSvc(); err != nil {
		return []TicketDepartmentField{}, err
	}
	return supportReadOrLocal(a, "support:department_fields", map[string]any{"departmentId": departmentID}, func() ([]TicketDepartmentField, error) {
		return a.SupportSvc.GetTicketDepartmentFieldsWithAuth(departmentID, a.supportCallAuth())
	})
}

// GetTicketDepartmentFormSchema expõe o schema do formulário de abertura do
// departamento escolhido (campos + opções definidos pelo servidor). O frontend
// busca depois da seleção do departamento porque as opções variam por
// departamento (modelos e histórico).
func (a *App) GetTicketDepartmentFormSchema(departmentID string) (TicketFormSchema, error) {
	if err := a.requireSupportSvc(); err != nil {
		return TicketFormSchema{}, err
	}
	return supportReadOrLocal(a, "support:department_form_schema", map[string]any{"departmentId": departmentID}, func() (TicketFormSchema, error) {
		return a.SupportSvc.GetTicketDepartmentFormSchemaWithAuth(departmentID, a.supportCallAuth())
	})
}

// ListDepartmentFieldsJSON expõe os campos personalizados de um departamento
// como JSON para as ferramentas MCP da IA (create_ticket/customFields).
func (a *App) ListDepartmentFieldsJSON(departmentID string) (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	fields, err := supportReadOrLocal(a, "support:department_fields", map[string]any{"departmentId": departmentID}, func() ([]TicketDepartmentField, error) {
		return a.SupportSvc.GetTicketDepartmentFieldsWithAuth(departmentID, a.supportCallAuth())
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

// GetTicketFields expõe os campos personalizados do departamento do chamado
// (com os valores gravados) para o detalhe da aba Suporte.
func (a *App) GetTicketFields(ticketID string) ([]TicketFieldValue, error) {
	if err := a.requireSupportSvc(); err != nil {
		return []TicketFieldValue{}, err
	}
	return supportReadOrLocal(a, "support:ticket_fields", map[string]any{"ticketId": ticketID}, func() ([]TicketFieldValue, error) {
		return a.SupportSvc.GetTicketFieldsWithAuth(ticketID, a.supportCallAuth())
	})
}

// GetTicketAnswers expõe as respostas do mini questionário do template do
// chamado para o detalhe da aba Suporte.
func (a *App) GetTicketAnswers(ticketID string) ([]TicketAnswer, error) {
	if err := a.requireSupportSvc(); err != nil {
		return []TicketAnswer{}, err
	}
	return supportReadOrLocal(a, "support:ticket_answers", map[string]any{"ticketId": ticketID}, func() ([]TicketAnswer, error) {
		return a.SupportSvc.GetTicketAnswersWithAuth(ticketID, a.supportCallAuth())
	})
}

func (a *App) CreateSupportTicket(input CreateTicketInput) (APITicket, error) {
	if err := a.requireSupportSvc(); err != nil {
		return APITicket{}, err
	}
	return supportWriteOrLocal(a, "support:create", map[string]any{"input": input}, func() (APITicket, error) {
		return a.SupportSvc.CreateSupportTicketWithAuth(input, a.supportCallAuth())
	})
}

func (a *App) GetSupportTicketDetails(ticketID string) (APITicket, error) {
	if err := a.requireSupportSvc(); err != nil {
		return APITicket{}, err
	}
	return supportReadOrLocal(a, "support:ticket", map[string]any{"ticketId": ticketID}, func() (APITicket, error) {
		return a.SupportSvc.GetSupportTicketDetailsWithAuth(ticketID, a.supportCallAuth())
	})
}

func (a *App) GetTicketWorkflowStates() ([]APIWorkflowState, error) {
	if err := a.requireSupportSvc(); err != nil {
		return []APIWorkflowState{}, err
	}
	return supportReadOrLocal(a, "support:workflow_states", nil, func() ([]APIWorkflowState, error) {
		return a.SupportSvc.GetTicketWorkflowStatesWithAuth(a.supportCallAuth())
	})
}

func (a *App) GetTicketComments(ticketID string) ([]TicketComment, error) {
	if err := a.requireSupportSvc(); err != nil {
		return []TicketComment{}, err
	}
	return supportReadOrLocal(a, "support:comments", map[string]any{"ticketId": ticketID}, func() ([]TicketComment, error) {
		return a.SupportSvc.GetTicketCommentsWithAuth(ticketID, a.supportCallAuth())
	})
}

// ── Anexos de chamado (bindings do webview) ───────────────────────────────
//
// Permitem anexar arquivos/prints AO COMENTAR um chamado (antes so existia o
// painel de anexos). O webview manda base64 porque nao tem o token do agent.

func (a *App) UploadTicketAttachment(ticketID, fileName, contentType, dataBase64 string) (string, error) {
	if err := a.requireSupportSvc(); err != nil {
		return "", err
	}
	type result struct {
		AttachmentID string `json:"attachmentId"`
	}
	res, err := supportTransferOrLocal(a, "support:ticket_attachment_upload", map[string]any{
		"ticketId":    ticketID,
		"fileName":    fileName,
		"contentType": contentType,
		"dataBase64":  dataBase64,
	}, func() (result, error) {
		data, decodeErr := base64.StdEncoding.DecodeString(dataBase64)
		if decodeErr != nil {
			return result{}, fmt.Errorf("anexo inválido: %w", decodeErr)
		}
		attachmentID, uploadErr := a.SupportSvc.UploadTicketAttachmentWithAuth(ticketID, fileName, contentType, data, a.supportCallAuth())
		if uploadErr != nil {
			return result{}, uploadErr
		}
		return result{AttachmentID: attachmentID}, nil
	})
	if err != nil {
		return "", err
	}
	return res.AttachmentID, nil
}

func (a *App) DownloadTicketAttachment(ticketID, attachmentID string) (map[string]string, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	type payload struct {
		ContentType string `json:"contentType"`
		Base64      string `json:"base64"`
	}
	res, err := supportReadOrLocal(a, "support:ticket_attachment_download", map[string]any{
		"ticketId":     ticketID,
		"attachmentId": attachmentID,
	}, func() (payload, error) {
		data, contentType, downloadErr := a.SupportSvc.DownloadTicketAttachmentWithAuth(ticketID, attachmentID, a.supportCallAuth())
		if downloadErr != nil {
			return payload{}, downloadErr
		}
		return payload{ContentType: contentType, Base64: base64.StdEncoding.EncodeToString(data)}, nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"contentType": res.ContentType, "base64": res.Base64}, nil
}

func (a *App) TicketAttachmentSettings() (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	settings, err := supportReadOrLocal(a, "support:ticket_attachment_settings", nil, func() (appsupport.TicketAttachmentSettings, error) {
		return a.SupportSvc.GetTicketAttachmentSettingsWithAuth(a.supportCallAuth())
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(settings)
}

// ── Anexos de COMENTARIO (bindings do webview) ────────────────────────────
//
// O anexo de conversa e filho do COMENTARIO: o webview cria o comentario e, com
// o id devolvido, envia os arquivos por aqui (base64).

func (a *App) UploadTicketCommentAttachment(ticketID, commentID, fileName, contentType, dataBase64 string) (string, error) {
	if err := a.requireSupportSvc(); err != nil {
		return "", err
	}
	type result struct {
		AttachmentID string `json:"attachmentId"`
	}
	res, err := supportTransferOrLocal(a, "support:comment_attachment_upload", map[string]any{
		"ticketId":    ticketID,
		"commentId":   commentID,
		"fileName":    fileName,
		"contentType": contentType,
		"dataBase64":  dataBase64,
	}, func() (result, error) {
		data, decodeErr := base64.StdEncoding.DecodeString(dataBase64)
		if decodeErr != nil {
			return result{}, fmt.Errorf("anexo inválido: %w", decodeErr)
		}
		attachmentID, uploadErr := a.SupportSvc.UploadTicketCommentAttachmentWithAuth(
			ticketID, commentID, fileName, contentType, data, a.supportCallAuth())
		if uploadErr != nil {
			return result{}, uploadErr
		}
		return result{AttachmentID: attachmentID}, nil
	})
	if err != nil {
		return "", err
	}
	return res.AttachmentID, nil
}

func (a *App) DownloadTicketCommentAttachment(ticketID, commentID, attachmentID string) (map[string]string, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	type payload struct {
		ContentType string `json:"contentType"`
		Base64      string `json:"base64"`
	}
	res, err := supportReadOrLocal(a, "support:comment_attachment_download", map[string]any{
		"ticketId":     ticketID,
		"commentId":    commentID,
		"attachmentId": attachmentID,
	}, func() (payload, error) {
		data, contentType, downloadErr := a.SupportSvc.DownloadTicketCommentAttachmentWithAuth(ticketID, commentID, attachmentID, a.supportCallAuth())
		if downloadErr != nil {
			return payload{}, downloadErr
		}
		return payload{ContentType: contentType, Base64: base64.StdEncoding.EncodeToString(data)}, nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"contentType": res.ContentType, "base64": res.Base64}, nil
}

func (a *App) TicketCommentAttachmentSettings() (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	settings, err := supportReadOrLocal(a, "support:comment_attachment_settings", nil, func() (appsupport.TicketAttachmentSettings, error) {
		return a.SupportSvc.GetTicketCommentAttachmentSettingsWithAuth(a.supportCallAuth())
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(settings)
}

func (a *App) AddTicketCommentWithOptions(ticketID, content string) (TicketComment, error) {
	if err := a.requireSupportSvc(); err != nil {
		return TicketComment{}, err
	}
	return supportWriteOrLocal(a, "support:comment_add", map[string]any{"ticketId": ticketID, "content": content}, func() (TicketComment, error) {
		return a.SupportSvc.AddTicketCommentWithOptionsAuth(ticketID, content, a.supportCallAuth())
	})
}

func (a *App) AddTicketComment(ticketID, author, content string) error {
	if err := a.requireSupportSvc(); err != nil {
		return err
	}
	_, err := supportWriteOrLocal(a, "support:comment_add_legacy", map[string]any{"ticketId": ticketID, "author": author, "content": content}, func() (struct{}, error) {
		_, err := a.SupportSvc.AddTicketCommentWithOptionsAuth(ticketID, content, a.supportCallAuth())
		return struct{}{}, err
	})
	return err
}

// GetKnowledgeBaseArticlesWithStatus expõe os artigos + o flag de cache offline
// (stale) para a UI avisar que os dados podem estar desatualizados.
func (a *App) GetKnowledgeBaseArticlesWithStatus() (appsupport.KnowledgeArticleList, error) {
	if err := a.requireSupportSvc(); err != nil {
		return appsupport.KnowledgeArticleList{}, err
	}
	return supportReadOrLocal(a, "knowledge:list", nil, func() (appsupport.KnowledgeArticleList, error) {
		return a.SupportSvc.GetKnowledgeBaseArticleList()
	})
}

func (a *App) GetKnowledgeBaseArticles() []KnowledgeArticle {
	list, err := a.GetKnowledgeBaseArticlesWithStatus()
	if err != nil || list.Articles == nil {
		return []KnowledgeArticle{}
	}
	return list.Articles
}

// RefreshKnowledgeBase limpa o cache local e recarrega os artigos da API.
func (a *App) RefreshKnowledgeBase() error {
	if err := a.requireSupportSvc(); err != nil {
		return err
	}
	_, err := supportWriteOrLocal(a, "knowledge:refresh", nil, func() (struct{}, error) {
		return struct{}{}, a.SupportSvc.RefreshKnowledgeBase()
	})
	return err
}

func (a *App) CloseSupportTicket(ticketID string, input CloseTicketInput) (APITicket, error) {
	if err := a.requireSupportSvc(); err != nil {
		return APITicket{}, err
	}
	return supportWriteOrLocal(a, "support:close", map[string]any{"ticketId": ticketID, "input": input}, func() (APITicket, error) {
		return a.SupportSvc.CloseSupportTicketWithAuth(ticketID, input, a.supportCallAuth())
	})
}

// ReopenAgentTicket reabre um chamado encerrado via MCP tool e devolve o
// ticket atualizado como JSON. Reabrir descarta a avaliação anterior e volta a
// permitir comentários.
func (a *App) ReopenAgentTicket(ticketID, reason string) (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	ticket, err := supportWriteOrLocal(a, "support:reopen", map[string]any{"ticketId": ticketID, "reason": reason}, func() (APITicket, error) {
		return a.SupportSvc.ReopenSupportTicketWithAuth(ticketID, reason, a.supportCallAuth())
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(ticket)
}

// RateAgentTicket avalia (CSAT 1..5) um chamado encerrado via MCP tool e
// devolve o ticket atualizado como JSON.
func (a *App) RateAgentTicket(ticketID string, rating int, feedback string) (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	ticket, err := supportWriteOrLocal(a, "support:rate", map[string]any{"ticketId": ticketID, "rating": float64(rating), "feedback": feedback}, func() (APITicket, error) {
		return a.SupportSvc.RateSupportTicketWithAuth(ticketID, rating, feedback, a.supportCallAuth())
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(ticket)
}

// ReopenSupportTicket reabre um chamado encerrado do agent (libera novos
// comentários). A avaliação anterior é descartada pelo servidor.
func (a *App) ReopenSupportTicket(ticketID string) (APITicket, error) {
	if err := a.requireSupportSvc(); err != nil {
		return APITicket{}, err
	}
	return supportWriteOrLocal(a, "support:reopen", map[string]any{"ticketId": ticketID}, func() (APITicket, error) {
		return a.SupportSvc.ReopenSupportTicketWithAuth(ticketID, "", a.supportCallAuth())
	})
}

// RateSupportTicket registra a avaliação (CSAT 1..5) e o feedback de um
// chamado encerrado.
func (a *App) RateSupportTicket(ticketID string, rating int, feedback string) (APITicket, error) {
	if err := a.requireSupportSvc(); err != nil {
		return APITicket{}, err
	}
	return supportWriteOrLocal(a, "support:rate", map[string]any{"ticketId": ticketID, "rating": float64(rating), "feedback": feedback}, func() (APITicket, error) {
		return a.SupportSvc.RateSupportTicketWithAuth(ticketID, rating, feedback, a.supportCallAuth())
	})
}

func (a *App) CloseAgentTicket(ticketID string, rating *int, comment, workflowStateID string) (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	payload := map[string]any{"ticketId": ticketID, "comment": comment, "workflowStateId": workflowStateID}
	if rating != nil {
		payload["rating"] = float64(*rating)
	}
	return supportWriteOrLocal(a, "support:agent_ticket_close", payload, func() (json.RawMessage, error) {
		return a.SupportSvc.CloseAgentTicket(ticketID, rating, comment, workflowStateID)
	})
}

func (a *App) GetAgentInfoJSON() (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	return supportReadOrLocal(a, "support:agent_info_json", nil, func() (json.RawMessage, error) {
		return a.SupportSvc.GetAgentInfoJSON()
	})
}

func (a *App) ListAgentTickets() (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	return supportReadOrLocal(a, "support:agent_tickets", nil, func() (json.RawMessage, error) {
		return a.SupportSvc.ListAgentTickets()
	})
}

func (a *App) GetAgentTicketDetails(ticketID string) (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	return supportReadOrLocal(a, "support:agent_ticket", map[string]any{"ticketId": ticketID}, func() (json.RawMessage, error) {
		return a.SupportSvc.GetAgentTicketDetails(ticketID)
	})
}

func (a *App) AddAgentTicketComment(ticketID, content string) (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	return supportWriteOrLocal(a, "support:agent_comment_add", map[string]any{"ticketId": ticketID, "content": content}, func() (json.RawMessage, error) {
		return a.SupportSvc.AddAgentTicketComment(ticketID, content)
	})
}

// GetLastTurnImage devolve a data URL da imagem de índice 1-based enviada pelo
// usuário no último turno do chat. Usado pelas tools MCP de anexo (turn:N).
func (a *App) GetLastTurnImage(index int) (string, error) {
	if index <= 0 {
		return "", fmt.Errorf("indice de imagem invalido: %d (use turn:N com N >= 1)", index)
	}
	if a == nil || a.chatSvc == nil {
		return "", fmt.Errorf("servico de chat indisponivel")
	}
	images := a.chatSvc.LastTurnImages()
	if index > len(images) {
		return "", fmt.Errorf("imagem turn:%d indisponivel: o ultimo turno do chat tem %d imagem(ns)", index, len(images))
	}
	return images[index-1], nil
}

// AttachImagesToTicket sobe imagens ao REPOSITÓRIO do chamado e devolve os
// attachmentIds na mesma ordem das imagens.
func (a *App) AttachImagesToTicket(ticketID string, images []mcp.TicketImageUpload) ([]string, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("nenhuma imagem para anexar")
	}
	ids := make([]string, 0, len(images))
	for i, img := range images {
		data, err := base64.StdEncoding.DecodeString(img.DataBase64)
		if err != nil {
			return ids, fmt.Errorf("imagem %d (%s) invalida: %w", i+1, img.FileName, err)
		}
		id, err := a.SupportSvc.UploadTicketAttachment(ticketID, img.FileName, img.ContentType, data)
		if err != nil {
			return ids, fmt.Errorf("falha ao anexar imagem %d (%s): %w", i+1, img.FileName, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// AttachImagesToComment sobe imagens ao COMENTÁRIO e devolve os attachmentIds
// na mesma ordem das imagens.
func (a *App) AttachImagesToComment(ticketID, commentID string, images []mcp.TicketImageUpload) ([]string, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("nenhuma imagem para anexar")
	}
	ids := make([]string, 0, len(images))
	for i, img := range images {
		data, err := base64.StdEncoding.DecodeString(img.DataBase64)
		if err != nil {
			return ids, fmt.Errorf("imagem %d (%s) invalida: %w", i+1, img.FileName, err)
		}
		id, err := a.SupportSvc.UploadTicketCommentAttachment(ticketID, commentID, img.FileName, img.ContentType, data)
		if err != nil {
			return ids, fmt.Errorf("falha ao anexar imagem %d (%s): %w", i+1, img.FileName, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// ListAgentTicketAttachments devolve os metadados dos anexos do chamado
// (repositório + conversa), SEM os bytes.
func (a *App) ListAgentTicketAttachments(ticketID string) (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	return supportReadOrLocal(a, "support:ticket_attachments_all", map[string]any{"ticketId": ticketID},
		func() (json.RawMessage, error) {
			attachments, err := a.SupportSvc.GetTicketAttachments(ticketID)
			if err != nil {
				return nil, err
			}
			return json.Marshal(map[string]any{
				"ticketId":    ticketID,
				"attachments": attachments,
			})
		})
}

// maxViewAttachmentBytes limita o anexo que a IA pode "ver". O arquivo vira
// image_base64 no resultado da tool e é enviado ao modelo de visão; acima de
// 10 MiB o custo/limite do provedor não compensa e o pedido é recusado.
const maxViewAttachmentBytes = 10 << 20

// DownloadAgentTicketAttachment baixa um anexo de imagem do chamado (repositório)
// ou do comentário (commentID != "") para a IA visualizar. Só devolve png,
// jpeg, webp ou gif — validados por magic bytes — e no máximo 10 MiB.
func (a *App) DownloadAgentTicketAttachment(ticketID, attachmentID, commentID string) (json.RawMessage, error) {
	ticketID = strings.TrimSpace(ticketID)
	attachmentID = strings.TrimSpace(attachmentID)
	commentID = strings.TrimSpace(commentID)
	if ticketID == "" || attachmentID == "" {
		return nil, fmt.Errorf("ticketId e attachmentId sao obrigatorios")
	}
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}

	// O endpoint de download não devolve o nome do arquivo: busca os metadados
	// na lista consolidada (repositório + conversa). Falha aqui não impede o
	// download — o fileName cai para o id do anexo.
	fileName := ""
	if attachments, err := a.GetTicketAttachments(ticketID); err == nil {
		for _, att := range attachments {
			if strings.EqualFold(att.ID, attachmentID) {
				fileName = att.FileName
				break
			}
		}
	}

	var downloaded map[string]string
	var err error
	if commentID == "" {
		downloaded, err = a.DownloadTicketAttachment(ticketID, attachmentID)
	} else {
		downloaded, err = a.DownloadTicketCommentAttachment(ticketID, commentID, attachmentID)
	}
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(downloaded["base64"])
	if err != nil {
		return nil, fmt.Errorf("anexo invalido: %w", err)
	}
	if len(data) > maxViewAttachmentBytes {
		return nil, fmt.Errorf("anexo grande demais para visualizacao: %d bytes (maximo %d bytes = 10 MiB)", len(data), maxViewAttachmentBytes)
	}
	mime := mcp.ImageMagicContentType(data)
	if mime == "" {
		return nil, fmt.Errorf("anexo nao e uma imagem suportada (png, jpeg, webp ou gif); nao e possivel visualizar")
	}
	if fileName == "" {
		fileName = attachmentID
	}
	return json.Marshal(map[string]any{
		"image_base64": downloaded["base64"],
		"mime":         mime,
		"fileName":     fileName,
		"bytes":        len(data),
	})
}

func (a *App) CreateAgentTicket(title, description string, priority int, category, templateID, departmentID, customFieldsJSON, templateAnswersJSON string) (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	payload := map[string]any{
		"title":               title,
		"description":         description,
		"priority":            float64(priority),
		"category":            category,
		"templateId":          templateID,
		"departmentId":        departmentID,
		"customFieldsJson":    customFieldsJSON,
		"templateAnswersJson": templateAnswersJSON,
	}
	return supportWriteOrLocal(a, "support:agent_ticket_create", payload, func() (json.RawMessage, error) {
		return a.SupportSvc.CreateAgentTicket(title, description, priority, category, templateID, departmentID, customFieldsJSON, templateAnswersJSON)
	})
}

// ListTicketDepartmentsJSON expõe os departamentos de abertura de chamado
// (globais + do cliente) para a IA escolher o responsável pelo atendimento.
func (a *App) ListTicketDepartmentsJSON() (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	options, err := supportReadOrLocal(a, "support:options", nil, func() (TicketOptions, error) {
		return a.SupportSvc.GetTicketOptions()
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"departments": options.Departments})
}

func (a *App) ListAgentTicketTemplates() (json.RawMessage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return nil, err
	}
	return supportReadOrLocal(a, "support:templates", nil, func() (json.RawMessage, error) {
		return a.SupportSvc.ListAgentTicketTemplates()
	})
}

func (a *App) GetKnowledgeArticles(category string) ([]KnowledgeArticle, error) {
	if err := a.requireSupportSvc(); err != nil {
		return []KnowledgeArticle{}, err
	}
	return supportReadOrLocal(a, "knowledge:articles", map[string]any{"category": category}, func() ([]KnowledgeArticle, error) {
		return a.SupportSvc.GetKnowledgeArticles(category)
	})
}

func (a *App) GetKnowledgeArticleDetails(articleID string) (KnowledgeArticle, error) {
	if err := a.requireSupportSvc(); err != nil {
		return KnowledgeArticle{}, err
	}
	return supportReadOrLocal(a, "knowledge:article", map[string]any{"articleId": articleID}, func() (KnowledgeArticle, error) {
		return a.SupportSvc.GetKnowledgeArticleDetails(articleID)
	})
}

func (a *App) GetKnowledgeArticlePages(articleID string) ([]KnowledgePage, error) {
	if err := a.requireSupportSvc(); err != nil {
		return []KnowledgePage{}, err
	}
	return supportReadOrLocal(a, "knowledge:pages", map[string]any{"articleId": articleID}, func() ([]KnowledgePage, error) {
		return a.SupportSvc.GetKnowledgeArticlePages(articleID)
	})
}

// GetKnowledgeImageDataUrl devolve a imagem privada de um artigo da Base de
// Conhecimento como data URL (o webview não carrega o token do agente). Em modo
// companion o serviço faz o download e devolve {"dataUrl": ...} por IPC — mesmo
// desenho de DownloadTicketAttachment.
func (a *App) GetKnowledgeImageDataUrl(attachmentID string) (string, error) {
	if err := a.requireSupportSvc(); err != nil {
		return "", err
	}
	type payload struct {
		DataURL string `json:"dataUrl"`
	}
	res, err := supportReadOrLocal(a, "knowledge:image", map[string]any{"attachmentId": attachmentID}, func() (payload, error) {
		dataURL, loadErr := a.SupportSvc.GetKnowledgeImageDataUrl(attachmentID)
		if loadErr != nil {
			return payload{}, loadErr
		}
		return payload{DataURL: dataURL}, nil
	})
	if err != nil {
		return "", err
	}
	return res.DataURL, nil
}

// GetMachineDiagnosticSnapshot gera um resumo Markdown sanitizado do sistema
// operacional, conectividade, hardware, discos e interfaces de rede ativas para
// anexar ao abrir um chamado de suporte.
func (a *App) GetMachineDiagnosticSnapshot() (string, error) {
	if a == nil {
		return "", fmt.Errorf("app indisponível")
	}
	type payload struct {
		Markdown string `json:"markdown"`
	}
	res, err := supportReadOrLocal(a, "support:machine_diagnostic", nil, func() (payload, error) {
		status := a.GetStatusOverview()
		var invPtr *models.InventoryReport
		if inv, ok := a.InvCache.Get(); ok {
			invCopy := inv
			invPtr = &invCopy
		}
		return payload{Markdown: buildMachineDiagnosticMarkdown(status, invPtr)}, nil
	})
	if err != nil {
		return "", err
	}
	return res.Markdown, nil
}

func buildMachineDiagnosticMarkdown(status StatusOverview, inv *models.InventoryReport) string {
	var b strings.Builder
	b.WriteString("### Diagnóstico Automático da Máquina\n")
	if host := strings.TrimSpace(status.Hostname); host != "" {
		fmt.Fprintf(&b, "- **Host:** %s\n", host)
	}
	osParts := make([]string, 0, 3)
	for _, p := range []string{status.OSName, status.OSEdition, status.OSDisplayVersion} {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			osParts = append(osParts, trimmed)
		}
	}
	if len(osParts) == 0 && strings.TrimSpace(status.OSVersion) != "" {
		osParts = append(osParts, strings.TrimSpace(status.OSVersion))
	}
	if len(osParts) > 0 {
		fmt.Fprintf(&b, "- **SO:** %s\n", strings.Join(osParts, " "))
	}
	if ver := strings.TrimSpace(status.AppVersion); ver != "" {
		fmt.Fprintf(&b, "- **Agente:** %s\n", ver)
	}
	connState := "Offline"
	if status.Connected {
		connState = "Online"
	}
	if connType := strings.TrimSpace(status.ConnectionType); connType != "" {
		fmt.Fprintf(&b, "- **Conexão:** %s (%s)\n", connState, connType)
	} else {
		fmt.Fprintf(&b, "- **Conexão:** %s\n", connState)
	}

	if inv == nil {
		return strings.TrimSpace(b.String())
	}

	if cpu := strings.TrimSpace(inv.Hardware.CPU); cpu != "" {
		if inv.Hardware.LogicalCores > 0 {
			fmt.Fprintf(&b, "- **CPU:** %s (%d núcleos lógicos)\n", cpu, inv.Hardware.LogicalCores)
		} else {
			fmt.Fprintf(&b, "- **CPU:** %s\n", cpu)
		}
	}
	if inv.Hardware.MemoryGB > 0 {
		fmt.Fprintf(&b, "- **RAM:** %.1f GB\n", inv.Hardware.MemoryGB)
	}

	disks := inv.Volumes
	if len(disks) == 0 {
		disks = inv.Disks
	}
	if len(disks) > 0 {
		b.WriteString("- **Discos:**\n")
		count := 0
		for _, d := range disks {
			if d.SizeGB <= 0 {
				continue
			}
			name := strings.TrimSpace(d.Device)
			if name == "" {
				name = strings.TrimSpace(d.Label)
			}
			if name == "" {
				name = "Volume"
			}
			if d.FreeKnown {
				fmt.Fprintf(&b, "  - %s: %.1f GB livres de %.1f GB\n", name, d.FreeGB, d.SizeGB)
			} else {
				fmt.Fprintf(&b, "  - %s: %.1f GB totais\n", name, d.SizeGB)
			}
			count++
			if count >= 6 {
				break
			}
		}
	}

	var netLines []string
	for _, n := range inv.Networks {
		if !n.Enabled {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(n.IPv4), "127.") {
			continue
		}
		name := strings.TrimSpace(n.FriendlyName)
		if name == "" {
			name = strings.TrimSpace(n.Interface)
		}
		if name == "" {
			continue
		}
		statusLabel := strings.TrimSpace(n.ConnectionStatus)
		if statusLabel != "" {
			netLines = append(netLines, fmt.Sprintf("%s (%s)", name, statusLabel))
		} else {
			netLines = append(netLines, name)
		}
		if len(netLines) >= 4 {
			break
		}
	}
	if len(netLines) > 0 {
		fmt.Fprintf(&b, "- **Rede:** %s\n", strings.Join(netLines, ", "))
	}

	return strings.TrimSpace(b.String())
}
