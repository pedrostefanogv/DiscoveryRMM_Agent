package app

import (
	"fmt"
	"strings"

	"discovery/app/agentconfig"
	"discovery/app/services/notifications"
)

const (
	ticketNotificationID       = "discovery.support.ticket"
	ticketNotificationIDPrefix = "discovery.support.ticket."
)

// NotificationDispatchRequest é o payload de uma notificação.
type NotificationDispatchRequest = notifications.DispatchRequest

// NotificationDispatchResponse é a resposta de uma notificação.
type NotificationDispatchResponse = notifications.DispatchResponse

// mapNotificationPolicies converte as políticas de notificação do app para o service.
func mapNotificationPolicies(policies []agentconfig.AgentNotificationPolicy) []notifications.AgentNotificationPolicy {
	result := make([]notifications.AgentNotificationPolicy, 0, len(policies))
	for _, p := range policies {
		actions := make([]notifications.AgentNotificationAction, 0, len(p.Actions))
		for _, a := range p.Actions {
			actions = append(actions, notifications.AgentNotificationAction{
				ID:         a.ID,
				Label:      a.Label,
				ActionType: a.ActionType,
			})
		}
		result = append(result, notifications.AgentNotificationPolicy{
			EventType:      p.EventType,
			Mode:           p.Mode,
			Severity:       p.Severity,
			TimeoutSeconds: p.TimeoutSeconds,
			Actions:        actions,
			StyleOverride: notifications.AgentNotificationStyleOverride{
				Layout:     p.StyleOverride.Layout,
				Background: p.StyleOverride.Background,
				Text:       p.StyleOverride.Text,
			},
		})
	}
	return result
}

// DispatchNotification processa e despacha uma notificação.
func (a *App) DispatchNotification(req NotificationDispatchRequest) NotificationDispatchResponse {
	if a == nil || a.NotificationSvc == nil {
		return NotificationDispatchResponse{Accepted: false, Message: "serviço de notificações indisponível"}
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.EventType)), "ticket.") {
		ticketID := extractTicketIDFromMetadata(req.Metadata)
		a.EmitEvent("support:ticket_updated", map[string]any{
			"eventType": req.EventType,
			"title":     req.Title,
			"message":   req.Message,
			"ticketId":  ticketID,
		})
		if a.sendTicketNativeToast(req.Title, req.Message, ticketID) {
			return NotificationDispatchResponse{
				Accepted:       true,
				NotificationID: req.NotificationID,
				AgentAction:    "toast",
				Result:         "delivered",
			}
		}
	}
	return a.NotificationSvc.Dispatch(req)
}

func (a *App) sendTicketNativeToast(rawTitle, rawMessage, ticketID string) bool {
	if a == nil || a.nativeNotifications == nil || !a.nativeNotificationsStarted.Load() {
		return false
	}
	toastID := ticketNotificationID
	if ticketID != "" {
		toastID = ticketNotificationIDPrefix + ticketID
	}
	title := strings.TrimSpace(rawTitle)
	if title == "" {
		title = "Atualização no chamado"
	}
	body := strings.TrimSpace(rawMessage)
	opts := uiNotificationOptions{
		ID:    toastID,
		Title: title,
		Body:  body,
		Data: map[string]any{
			"kind":     "support.ticket",
			"ticketId": ticketID,
		},
	}
	if iconURL := a.ensureNotificationIcon(); iconURL != "" {
		opts.Attachments = []uiNotificationAttachment{
			{Path: iconURL, Type: "appLogoOverride"},
		}
	}
	a.safeGo(func() {
		_ = a.nativeNotifications.SendNotification(opts)
	})
	return true
}

func extractTicketIDFromMetadata(metadata map[string]any) string {
	for _, key := range []string{"ticketId", "ticket_id", "TicketId"} {
		if val, ok := metadata[key]; ok && val != nil {
			if s := strings.TrimSpace(fmt.Sprint(val)); s != "" && s != "<nil>" {
				return s
			}
		}
	}
	if payload, ok := metadata["payload"].(map[string]any); ok && payload != nil {
		for _, key := range []string{"ticketId", "ticket_id", "TicketId"} {
			if val, ok := payload[key]; ok && val != nil {
				if s := strings.TrimSpace(fmt.Sprint(val)); s != "" && s != "<nil>" {
					return s
				}
			}
		}
	}
	return ""
}

// RespondToNotification processa a resposta do usuário a uma notificação.
func (a *App) RespondToNotification(notificationID, result string) bool {
	if a == nil || a.NotificationSvc == nil {
		return false
	}
	return a.NotificationSvc.Respond(notificationID, result)
}
