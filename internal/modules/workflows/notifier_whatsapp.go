package workflows

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
)

// WhatsAppNotifier adapts the existing WhatsApp integration to the engine's
// Notifier interface. It never invents a delivery: a missing connection is a
// real error that surfaces on the node execution.
type WhatsAppNotifier struct {
	Service *whatsapp.Service
}

func (n WhatsAppNotifier) Send(ctx context.Context, businessID uuid.UUID, channel, recipient, text string) (string, error) {
	if channel != "whatsapp" {
		return "", fmt.Errorf("the %s channel is not configured", channel)
	}
	if recipient == "" {
		return "", fmt.Errorf("no recipient is available for this notification")
	}
	connections, err := n.Service.Status(ctx, businessID)
	if err != nil {
		return "", fmt.Errorf("load whatsapp connections: %w", err)
	}
	var connection *models.ChannelConnection
	for i := range connections {
		if connections[i].Status == models.ChannelConnectionStatusConnected {
			connection = &connections[i]
			break
		}
	}
	if connection == nil {
		return "", fmt.Errorf("no connected WhatsApp number; connect one in integrations")
	}
	delivery, err := n.Service.SendMessage(ctx, whatsapp.SendMessageRequest{
		ConnectionID: connection.ID,
		Recipient:    recipient,
		Text:         text,
	})
	if err != nil {
		return "", fmt.Errorf("send whatsapp message: %w", err)
	}
	return delivery.ProviderMessageID, nil
}
