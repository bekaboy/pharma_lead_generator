package listeners

import (
	"context"
	"fmt"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/events"
	"github.com/NdoleStudio/httpsms/pkg/services"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	cloudevents "github.com/cloudevents/sdk-go/v2"
	"github.com/google/uuid"
	"github.com/palantir/stacktrace"
	"github.com/pusher/pusher-http-go/v5"
)

// BulkCSVRealtimeEvent is the Pusher event emitted when a bulk recipient
// changes state. The dashboard uses it as a hint to refresh the send progress;
// polling remains the fallback when Pusher is not configured.
const BulkCSVRealtimeEvent = "bulk.recipient.updated"

// BulkCSVListener mirrors message lifecycle events onto bulk CSV recipients.
type BulkCSVListener struct {
	logger  telemetry.Logger
	tracer  telemetry.Tracer
	service *services.BulkCSVService
	pusher  *pusher.Client
}

// NewBulkCSVListener creates a new BulkCSVListener.
func NewBulkCSVListener(
	logger telemetry.Logger,
	tracer telemetry.Tracer,
	service *services.BulkCSVService,
	pusherClient *pusher.Client,
) (l *BulkCSVListener, routes map[string]events.EventListener) {
	l = &BulkCSVListener{
		logger:  logger.WithService(fmt.Sprintf("%T", l)),
		tracer:  tracer,
		service: service,
		pusher:  pusherClient,
	}

	return l, map[string]events.EventListener{
		events.EventTypeMessagePhoneSending:   l.onMessageSending,
		events.EventTypeMessagePhoneSent:      l.onMessageSent,
		events.EventTypeMessagePhoneDelivered: l.onMessageDelivered,
		events.EventTypeMessageSendFailed:     l.onMessageFailed,
		events.EventTypeMessageSendExpired:    l.onMessageExpired,
		events.MessageAPIDeleted:              l.onMessageDeleted,
	}
}

func (listener *BulkCSVListener) onMessageSending(ctx context.Context, event cloudevents.Event) error {
	var payload events.MessagePhoneSendingPayload
	if err := event.DataAs(&payload); err != nil {
		return listener.decodeError(event, payload, err)
	}
	if err := listener.service.UpdateRecipientFromMessage(ctx, payload.UserID, payload.ID, entities.BulkCSVRecipientStatusSending, event.Time(), ""); err != nil {
		return err
	}
	listener.triggerRecipientUpdated(payload.UserID, payload.ID, entities.BulkCSVRecipientStatusSending)
	return nil
}

func (listener *BulkCSVListener) onMessageSent(ctx context.Context, event cloudevents.Event) error {
	var payload events.MessagePhoneSentPayload
	if err := event.DataAs(&payload); err != nil {
		return listener.decodeError(event, payload, err)
	}
	timestamp := payload.Timestamp
	if timestamp.IsZero() {
		timestamp = event.Time()
	}
	if err := listener.service.UpdateRecipientFromMessage(ctx, payload.UserID, payload.ID, entities.BulkCSVRecipientStatusSent, timestamp, ""); err != nil {
		return err
	}
	listener.triggerRecipientUpdated(payload.UserID, payload.ID, entities.BulkCSVRecipientStatusSent)
	return nil
}

func (listener *BulkCSVListener) onMessageDelivered(ctx context.Context, event cloudevents.Event) error {
	var payload events.MessagePhoneDeliveredPayload
	if err := event.DataAs(&payload); err != nil {
		return listener.decodeError(event, payload, err)
	}
	timestamp := payload.Timestamp
	if timestamp.IsZero() {
		timestamp = event.Time()
	}
	if err := listener.service.UpdateRecipientFromMessage(ctx, payload.UserID, payload.ID, entities.BulkCSVRecipientStatusDelivered, timestamp, ""); err != nil {
		return err
	}
	listener.triggerRecipientUpdated(payload.UserID, payload.ID, entities.BulkCSVRecipientStatusDelivered)
	return nil
}

func (listener *BulkCSVListener) onMessageFailed(ctx context.Context, event cloudevents.Event) error {
	var payload events.MessageSendFailedPayload
	if err := event.DataAs(&payload); err != nil {
		return listener.decodeError(event, payload, err)
	}
	timestamp := payload.Timestamp
	if timestamp.IsZero() {
		timestamp = event.Time()
	}
	if err := listener.service.UpdateRecipientFromMessage(ctx, payload.UserID, payload.ID, entities.BulkCSVRecipientStatusFailed, timestamp, payload.ErrorMessage); err != nil {
		return err
	}
	listener.triggerRecipientUpdated(payload.UserID, payload.ID, entities.BulkCSVRecipientStatusFailed)
	return nil
}

func (listener *BulkCSVListener) onMessageExpired(ctx context.Context, event cloudevents.Event) error {
	var payload events.MessageSendExpiredPayload
	if err := event.DataAs(&payload); err != nil {
		return listener.decodeError(event, payload, err)
	}
	if !payload.IsFinal {
		return nil
	}
	timestamp := payload.Timestamp
	if timestamp.IsZero() {
		timestamp = event.Time()
	}
	if err := listener.service.UpdateRecipientFromMessage(ctx, payload.UserID, payload.MessageID, entities.BulkCSVRecipientStatusExpired, timestamp, "message expired"); err != nil {
		return err
	}
	listener.triggerRecipientUpdated(payload.UserID, payload.MessageID, entities.BulkCSVRecipientStatusExpired)
	return nil
}

func (listener *BulkCSVListener) onMessageDeleted(ctx context.Context, event cloudevents.Event) error {
	var payload events.MessageAPIDeletedPayload
	if err := event.DataAs(&payload); err != nil {
		return listener.decodeError(event, payload, err)
	}
	if err := listener.service.UpdateRecipientFromMessage(ctx, payload.UserID, payload.MessageID, entities.BulkCSVRecipientStatusCancelled, event.Time(), "message deleted"); err != nil {
		return err
	}
	listener.triggerRecipientUpdated(payload.UserID, payload.MessageID, entities.BulkCSVRecipientStatusCancelled)
	return nil
}

// triggerRecipientUpdated notifies the dashboard that a recipient changed. The
// event is best effort: a missing Pusher configuration or a delivery failure
// must never fail the message listener, because polling still updates the UI.
func (listener *BulkCSVListener) triggerRecipientUpdated(userID entities.UserID, messageID uuid.UUID, status string) {
	if listener.pusher == nil || listener.pusher.Key == "" {
		return
	}

	data := map[string]string{
		"message_id": messageID.String(),
		"status":     status,
	}
	if err := listener.pusher.Trigger(userID.String(), BulkCSVRealtimeEvent, data); err != nil {
		listener.logger.Warn(stacktrace.Propagate(err, "cannot trigger bulk recipient update for user [%s]", userID))
	}
}

func (listener *BulkCSVListener) decodeError(event cloudevents.Event, payload any, err error) error {
	msg := fmt.Sprintf("cannot decode [%s] into [%T] for event [%s]", event.Data(), payload, event.Type())
	return stacktrace.Propagate(err, msg)
}
