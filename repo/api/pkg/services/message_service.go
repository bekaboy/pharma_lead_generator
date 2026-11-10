package services

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/davecgh/go-spew/spew"
	"github.com/nyaruka/phonenumbers"
	"golang.org/x/sync/errgroup"

	"github.com/NdoleStudio/httpsms/pkg/events"
	"github.com/NdoleStudio/httpsms/pkg/repositories"
	cloudevents "github.com/cloudevents/sdk-go/v2"
	"github.com/google/uuid"
	"github.com/palantir/stacktrace"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
)

// ErrSenderNotRegistered means the "from" number has no phone row under this
// account, so no handset would ever collect the message. Sending would report
// success while nothing left the device, which is the failure this guard
// exists to prevent.
var ErrSenderNotRegistered = errors.New("sender number is not registered on this account")

// ServiceAttachment represents attachment data passed to the service layer
type ServiceAttachment struct {
	Name        string
	ContentType string
	Content     string // base64-encoded
}

// MessageService is handles message requests
type MessageService struct {
	service
	logger               telemetry.Logger
	tracer               telemetry.Tracer
	eventDispatcher      *EventDispatcher
	phoneService         *PhoneService
	repository           repositories.MessageRepository
	attachmentRepository repositories.AttachmentRepository
	bulkCSVRepository    repositories.BulkCSVRepository
	notificationService  *PhoneNotificationService
	apiBaseURL           string
}

// NewMessageService creates a new MessageService
func NewMessageService(
	logger telemetry.Logger,
	tracer telemetry.Tracer,
	repository repositories.MessageRepository,
	eventDispatcher *EventDispatcher,
	phoneService *PhoneService,
	attachmentRepository repositories.AttachmentRepository,
	bulkCSVRepository repositories.BulkCSVRepository,
	notificationService *PhoneNotificationService,
	apiBaseURL string,
) (s *MessageService) {
	return &MessageService{
		logger:               logger.WithService(fmt.Sprintf("%T", s)),
		tracer:               tracer,
		repository:           repository,
		phoneService:         phoneService,
		eventDispatcher:      eventDispatcher,
		attachmentRepository: attachmentRepository,
		bulkCSVRepository:    bulkCSVRepository,
		notificationService:  notificationService,
		apiBaseURL:           apiBaseURL,
	}
}

// MessageGetOutstandingParams parameters for sending a new message
type MessageGetOutstandingParams struct {
	Source       string
	UserID       entities.UserID
	PhoneNumbers []string
	Timestamp    time.Time
	MessageID    uuid.UUID
}

// GetOutstanding fetches messages that still to be sent to the phone
func (service *MessageService) GetOutstanding(ctx context.Context, params MessageGetOutstandingParams) (*entities.Message, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message, err := service.repository.GetOutstanding(ctx, params.UserID, params.MessageID, params.PhoneNumbers)
	if err != nil {
		msg := fmt.Sprintf("could not fetch outstanding messages with params [%s]", spew.Sdump(params))
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.PropagateWithCode(err, stacktrace.GetCode(err), msg))
	}

	event, err := service.createMessagePhoneSendingEvent(params.Source, events.MessagePhoneSendingPayload{
		ID:        message.ID,
		Owner:     message.Owner,
		Contact:   message.Contact,
		Timestamp: params.Timestamp,
		Encrypted: message.Encrypted,
		UserID:    message.UserID,
		Content:   message.Content,
		SIM:       message.SIM,
	})
	if err != nil {
		msg := fmt.Sprintf("cannot create [%T] for message with ID [%s]", event, message.ID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("created event [%s] with id [%s] for message [%s]", event.Type(), event.ID(), message.ID))

	if err = service.eventDispatcher.Dispatch(ctx, event); err != nil {
		msg := fmt.Sprintf("cannot dispatch event [%s] with id [%s] for message [%s]", event.Type(), event.ID(), message.ID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("dispatched event [%s] with id [%s] for message [%s]", event.Type(), event.ID(), message.ID))
	return message, nil
}

// DeleteAllForUser deletes all entities.Message for an entities.UserID.
func (service *MessageService) DeleteAllForUser(ctx context.Context, userID entities.UserID) error {
	ctx, span, ctxLogger := service.tracer.StartWithLogger(ctx, service.logger)
	defer span.End()

	if err := service.repository.DeleteAllForUser(ctx, userID); err != nil {
		msg := fmt.Sprintf("could not delete [entities.Message] for user with ID [%s]", userID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("deleted all [entities.Message] for user with ID [%s]", userID))
	return nil
}

// GetBulkMessages fetches the last bulk message summaries for a user
func (service *MessageService) GetBulkMessages(ctx context.Context, userID entities.UserID) ([]*entities.BulkMessage, error) {
	ctx, span, ctxLogger := service.tracer.StartWithLogger(ctx, service.logger)
	defer span.End()

	orders, err := service.repository.GetBulkMessages(ctx, userID, 10)
	if err != nil {
		msg := fmt.Sprintf("could not fetch bulk messages for user [%s]", userID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("fetched [%d] bulk messages for user [%s]", len(orders), userID))
	return orders, nil
}

// DeleteMessage deletes a message from the database
func (service *MessageService) DeleteMessage(ctx context.Context, source string, message *entities.Message) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	if err := service.repository.Delete(ctx, message.UserID, message.ID); err != nil {
		msg := fmt.Sprintf("could not delete message with ID [%s] for user wit ID [%s]", message.ID, message.UserID)
		return service.tracer.WrapErrorSpan(span, stacktrace.PropagateWithCode(err, stacktrace.GetCode(err), msg))
	}

	var prevID *uuid.UUID
	var prevStatus *entities.MessageStatus
	var prevContent *string
	previousMessage, err := service.repository.LastMessage(ctx, message.UserID, message.Owner, message.Contact)
	if err == nil {
		prevID = &previousMessage.ID
		prevStatus = &previousMessage.Status
		prevContent = &previousMessage.Content
	}

	event, err := service.createEvent(events.MessageAPIDeleted, source, &events.MessageAPIDeletedPayload{
		MessageID:              message.ID,
		UserID:                 message.UserID,
		Owner:                  message.Owner,
		Encrypted:              message.Encrypted,
		RequestID:              message.RequestID,
		Contact:                message.Contact,
		Timestamp:              time.Now().UTC(),
		Content:                message.Content,
		PreviousMessageID:      prevID,
		PreviousMessageStatus:  prevStatus,
		PreviousMessageContent: prevContent,
		SIM:                    message.SIM,
	})
	if err != nil {
		msg := fmt.Sprintf("cannot create [%T] for message with ID [%s]", event, message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("created event [%s] with id [%s] for message [%s]", event.Type(), event.ID(), message.ID))
	if err = service.eventDispatcher.Dispatch(ctx, event); err != nil {
		msg := fmt.Sprintf("cannot dispatch event [%s] with id [%s] for message [%s]", event.Type(), event.ID(), message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("dispatched event [%s] with id [%s] for message [%s]", event.Type(), event.ID(), message.ID))
	return nil
}

// DeleteByOwnerAndContact deletes all the messages between an owner and a contact
func (service *MessageService) DeleteByOwnerAndContact(ctx context.Context, userID entities.UserID, owner, contact string) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	if err := service.repository.DeleteByOwnerAndContact(ctx, userID, owner, contact); err != nil {
		msg := fmt.Sprintf("could not all delete messages for user with ID [%s] between owner [%s] and contact [%s] ", userID, owner, contact)
		return service.tracer.WrapErrorSpan(span, stacktrace.PropagateWithCode(err, stacktrace.GetCode(err), msg))
	}

	ctxLogger.Info(fmt.Sprintf("deleted all messages for user with ID [%s] between owner [%s] and contact [%s] ", userID, owner, contact))
	return nil
}

// RespondToMissedCall creates an SMS response to a missed phone call on the android phone
func (service *MessageService) RespondToMissedCall(ctx context.Context, source string, payload *events.MessageCallMissedPayload) error {
	ctx, span, ctxLogger := service.tracer.StartWithLogger(ctx, service.logger)
	defer span.End()

	phone, err := service.phoneService.Load(ctx, payload.UserID, payload.Owner)
	if err != nil {
		msg := fmt.Sprintf("cannot find phone with owner [%s] for user with ID [%s] when handling missed phone call message [%s]", payload.Owner, payload.UserID, payload.MessageID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if phone.MissedCallAutoReply == nil || strings.TrimSpace(*phone.MissedCallAutoReply) == "" {
		ctxLogger.Info(fmt.Sprintf("no auto reply set for phone [%s] for message [%s] with user [%s]", payload.Owner, payload.MessageID, payload.UserID))
		return nil
	}

	requestID := fmt.Sprintf("missed-call-%s", payload.MessageID)
	owner, _ := phonenumbers.Parse(payload.Owner, phonenumbers.UNKNOWN_REGION)
	message, err := service.SendMessage(ctx, MessageSendParams{
		Owner:             owner,
		Contact:           payload.Contact,
		Encrypted:         false,
		Content:           *phone.MissedCallAutoReply,
		Source:            source,
		SendAt:            nil,
		RequestID:         &requestID,
		UserID:            payload.UserID,
		RequestReceivedAt: time.Now().UTC(),
	})
	if err != nil {
		msg := fmt.Sprintf("cannot send auto response message for owner [%s] for user with ID [%s] when handling missed phone call message [%s]", payload.Owner, payload.UserID, payload.MessageID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("created response message with ID [%s] for missed call event [%s] for user [%s]", message.ID, payload.MessageID, message.UserID))
	return nil
}

// MessageGetParams parameters for sending a new message
type MessageGetParams struct {
	repositories.IndexParams
	UserID  entities.UserID
	Owner   string
	Contact string
}

// GetMessages fetches sent between 2 phone numbers
func (service *MessageService) GetMessages(ctx context.Context, params MessageGetParams) (*[]entities.Message, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	messages, err := service.repository.Index(ctx, params.UserID, params.Owner, params.Contact, params.IndexParams)
	if err != nil {
		msg := fmt.Sprintf("could not fetch messages with parms [%+#v]", params)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("fetched [%d] messages with prams [%+#v]", len(*messages), params))
	return messages, nil
}

// GetMessage fetches a message by the ID
func (service *MessageService) GetMessage(ctx context.Context, userID entities.UserID, messageID uuid.UUID) (*entities.Message, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	message, err := service.repository.Load(ctx, userID, messageID)
	if err != nil {
		msg := fmt.Sprintf("could not fetch messages with ID [%s]", messageID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.PropagateWithCode(err, stacktrace.GetCode(err), msg))
	}

	return message, nil
}

// MessageStoreEventParams parameters registering a message event
type MessageStoreEventParams struct {
	MessageID    uuid.UUID
	EventName    entities.MessageEventName
	Timestamp    time.Time
	ErrorMessage *string
	Source       string
}

// StoreEvent handles event generated by a mobile phone
func (service *MessageService) StoreEvent(ctx context.Context, message *entities.Message, params MessageStoreEventParams) (*entities.Message, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	var err error

	switch params.EventName {
	case entities.MessageEventNameSent:
		err = service.handleMessageSentEvent(ctx, params, message)
	case entities.MessageEventNameDelivered:
		err = service.handleMessageDeliveredEvent(ctx, params, message)
	case entities.MessageEventNameFailed:
		err = service.handleMessageFailedEvent(ctx, params, message)
	default:
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.NewError(fmt.Sprintf("cannot handle message event [%s]", params.EventName)))
	}

	if err != nil {
		msg := fmt.Sprintf("could not handle phone event [%s] for message with id [%s]", params.EventName, message.ID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return service.repository.Load(ctx, message.UserID, params.MessageID)
}

// MessageReceiveParams parameters registering a message event
type MessageReceiveParams struct {
	Contact     string
	UserID      entities.UserID
	Owner       *phonenumbers.PhoneNumber
	Content     string
	SIM         entities.SIM
	Timestamp   time.Time
	Encrypted   bool
	Source      string
	Attachments []ServiceAttachment
}

// ReceiveMessage handles message received by a mobile phone
func (service *MessageService) ReceiveMessage(ctx context.Context, params *MessageReceiveParams) (*entities.Message, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	messageID := uuid.New()

	ctxLogger.Info(fmt.Sprintf("uploading [%d] attachments for user [%s] message [%s]", len(params.Attachments), params.UserID, messageID))
	attachmentURLs, err := service.uploadAttachments(ctx, params.UserID, messageID, params.Attachments)
	if err != nil {
		msg := fmt.Sprintf("cannot upload attachments for user [%s] message [%s]", params.UserID, messageID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	eventPayload := events.MessagePhoneReceivedPayload{
		MessageID:   messageID,
		UserID:      params.UserID,
		Encrypted:   params.Encrypted,
		Owner:       phonenumbers.Format(params.Owner, phonenumbers.E164),
		Contact:     params.Contact,
		Timestamp:   params.Timestamp,
		Content:     params.Content,
		SIM:         params.SIM,
		Attachments: attachmentURLs,
	}

	ctxLogger.Info(fmt.Sprintf("creating cloud event for received with ID [%s]", eventPayload.MessageID))

	event, err := service.createMessagePhoneReceivedEvent(params.Source, eventPayload)
	if err != nil {
		msg := fmt.Sprintf("cannot create %T from payload with message id [%s]", event, eventPayload.MessageID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("created event [%s] with id [%s] and message id [%s]", event.Type(), event.ID(), eventPayload.MessageID))

	if err = service.eventDispatcher.Dispatch(ctx, event); err != nil {
		msg := fmt.Sprintf("cannot dispatch event type [%s] and id [%s]", event.Type(), event.ID())
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	ctxLogger.Info(fmt.Sprintf("event [%s] dispatched successfully", event.ID()))

	return service.storeReceivedMessage(ctx, eventPayload)
}

func (service *MessageService) handleMessageSentEvent(ctx context.Context, params MessageStoreEventParams, message *entities.Message) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	event, err := service.createMessagePhoneSentEvent(params.Source, events.MessagePhoneSentPayload{
		ID:        message.ID,
		Owner:     message.Owner,
		UserID:    message.UserID,
		RequestID: message.RequestID,
		Timestamp: params.Timestamp,
		Contact:   message.Contact,
		Encrypted: message.Encrypted,
		Content:   message.Content,
		SIM:       message.SIM,
	})
	if err != nil {
		msg := fmt.Sprintf("cannot create event [%s] for message [%s]", events.EventTypeMessagePhoneSent, message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if err = service.eventDispatcher.Dispatch(ctx, event); err != nil {
		msg := fmt.Sprintf("cannot dispatch event type [%s] and id [%s]", event.Type(), event.ID())
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	return nil
}

func (service *MessageService) handleMessageDeliveredEvent(ctx context.Context, params MessageStoreEventParams, message *entities.Message) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	event, err := service.createMessagePhoneDeliveredEvent(params.Source, events.MessagePhoneDeliveredPayload{
		ID:        message.ID,
		Owner:     message.Owner,
		UserID:    message.UserID,
		RequestID: message.RequestID,
		Timestamp: params.Timestamp,
		Encrypted: message.Encrypted,
		Contact:   message.Contact,
		Content:   message.Content,
		SIM:       message.SIM,
	})
	if err != nil {
		msg := fmt.Sprintf("cannot create event [%s] for message [%s]", events.EventTypeMessagePhoneSent, message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if _, err = service.eventDispatcher.DispatchWithTimeout(ctx, event, time.Second); err != nil {
		msg := fmt.Sprintf("cannot dispatch event type [%s] and id [%s] for message [%s]", event.Type(), event.ID(), message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	return nil
}

func (service *MessageService) handleMessageFailedEvent(ctx context.Context, params MessageStoreEventParams, message *entities.Message) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	errorMessage := "UNKNOWN ERROR"
	if params.ErrorMessage != nil {
		errorMessage = service.enrichErrorMessage(*params.ErrorMessage)
	}

	event, err := service.createMessageSendFailedEvent(params.Source, events.MessageSendFailedPayload{
		ID:           message.ID,
		Owner:        message.Owner,
		ErrorMessage: errorMessage,
		Timestamp:    params.Timestamp,
		Encrypted:    message.Encrypted,
		Contact:      message.Contact,
		RequestID:    message.RequestID,
		UserID:       message.UserID,
		Content:      message.Content,
		SIM:          message.SIM,
	})
	if err != nil {
		msg := fmt.Sprintf("cannot create event [%s] for message [%s]", events.EventTypeMessageSendFailed, message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if err = service.eventDispatcher.Dispatch(ctx, event); err != nil {
		msg := fmt.Sprintf("cannot dispatch event type [%s] and id [%s]", event.Type(), event.ID())
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	return nil
}

// MessageSendParams parameters for sending a new message
type MessageSendParams struct {
	Owner             *phonenumbers.PhoneNumber
	Contact           string
	Encrypted         bool
	Content           string
	Attachments       []string
	Source            string
	SendAt            *time.Time
	RequestID         *string
	UserID            entities.UserID
	RequestReceivedAt time.Time
	Index             int
	// MessageID is optional. When set, it makes the send idempotent for callers
	// that can derive a stable ID from their own durable work item.
	MessageID uuid.UUID
}

// SendMessage a new message
func (service *MessageService) SendMessage(ctx context.Context, params MessageSendParams) (*entities.Message, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	// A message whose "from" number is not registered to this account is never
	// picked up by a handset: the API would store it and report success while
	// nothing is sent. Refusing here turns that silent loss into a visible
	// error, which is the only safe behaviour for a sending platform.
	owner := phonenumbers.Format(params.Owner, phonenumbers.E164)
	if _, err := service.phoneService.Load(ctx, params.UserID, owner); err != nil {
		if stacktrace.GetCode(err) == repositories.ErrCodeNotFound {
			ctxLogger.Error(stacktrace.Propagate(err, "sender [%s] is not registered for user [%s]", owner, params.UserID))
			return nil, service.tracer.WrapErrorSpan(span, fmt.Errorf(
				"%w: sender [%s] is not registered on this account; pair the phone in the Android app first",
				ErrSenderNotRegistered, owner))
		}
		ctxLogger.Error(stacktrace.Propagate(err, "cannot check sender [%s] for user [%s]", owner, params.UserID))
		return nil, service.tracer.WrapErrorSpan(span, err)
	}

	sendAttempts, sim, _ := service.phoneSettings(ctx, params.UserID, owner)

	messageID := params.MessageID
	if messageID == uuid.Nil {
		messageID = uuid.New()
	}

	eventPayload := events.MessageAPISentPayload{
		MessageID:         messageID,
		UserID:            params.UserID,
		Encrypted:         params.Encrypted,
		MaxSendAttempts:   sendAttempts,
		RequestID:         params.RequestID,
		Owner:             phonenumbers.Format(params.Owner, phonenumbers.E164),
		Contact:           params.Contact,
		RequestReceivedAt: params.RequestReceivedAt,
		Content:           params.Content,
		Attachments:       params.Attachments,
		ScheduledSendTime: params.SendAt,
		ExactSendTime:     params.SendAt != nil,
		SIM:               sim,
	}

	event, err := service.createMessageAPISentEvent(params.Source, eventPayload)
	if err != nil {
		msg := fmt.Sprintf("cannot create %T from payload with message id [%s]", event, eventPayload.MessageID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	ctxLogger.Info(fmt.Sprintf("created event [%s] with id [%s] and message id [%s] and user [%s]", event.Type(), event.ID(), eventPayload.MessageID, eventPayload.UserID))

	message, err := service.storeSentMessage(ctx, eventPayload)
	if err != nil {
		msg := fmt.Sprintf("cannot store message with id [%s]", eventPayload.MessageID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if err = service.eventDispatcher.DispatchSync(ctx, event); err != nil {
		msg := fmt.Sprintf("cannot dispatch event type [%s] and id [%s]", event.Type(), event.ID())
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("[%s] event with ID [%s] dispatched succesfully for message [%s] with user [%s]", event.Type(), event.ID(), eventPayload.MessageID, eventPayload.UserID))
	return message, err
}

// SendMessageIdempotent sends a message unless the supplied MessageID already exists.
// It is used by durable workers that may retry after a crash between storing the
// message and recording the result of the send.
func (service *MessageService) SendMessageIdempotent(ctx context.Context, params MessageSendParams) (*entities.Message, error) {
	if params.MessageID != uuid.Nil {
		message, err := service.repository.Load(ctx, params.UserID, params.MessageID)
		if err == nil {
			return message, nil
		}
		if stacktrace.GetCode(err) != repositories.ErrCodeNotFound {
			return nil, err
		}
	}

	message, err := service.SendMessage(ctx, params)
	if err == nil {
		return message, nil
	}

	// The message may have been stored before a later step (such as notification
	// scheduling) failed. Treat the stored message as the successful result and
	// let the notification recovery worker repair any missing notification.
	if params.MessageID != uuid.Nil {
		existing, loadErr := service.repository.Load(ctx, params.UserID, params.MessageID)
		if loadErr == nil {
			return existing, nil
		}
	}

	return nil, err
}

// CancelMessage cancels a message that has not been handed to a phone yet.
func (service *MessageService) CancelMessage(ctx context.Context, userID entities.UserID, messageID uuid.UUID, source string) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message, err := service.repository.Load(ctx, userID, messageID)
	if err != nil {
		msg := fmt.Sprintf("cannot find message with id [%s]", messageID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	if message.IsCancelled() {
		return nil
	}
	if !message.IsPending() && !message.IsScheduled() {
		msg := fmt.Sprintf("message [%s] has status [%s] and cannot be cancelled", messageID, message.Status)
		return service.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(repositories.ErrCodeConflict, msg))
	}

	cancelled, err := service.repository.Cancel(ctx, userID, messageID, time.Now().UTC())
	if err != nil {
		msg := fmt.Sprintf("cannot cancel message with id [%s]", messageID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	if !cancelled {
		msg := fmt.Sprintf("message [%s] can no longer be cancelled", messageID)
		return service.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(repositories.ErrCodeConflict, msg))
	}

	if service.notificationService != nil {
		if err = service.notificationService.CancelByMessageID(ctx, userID, messageID, fmt.Sprintf("message cancelled by [%s]", source)); err != nil {
			ctxLogger.Error(err)
		}
	}

	ctxLogger.Info(fmt.Sprintf("message [%s] cancelled by [%s]", messageID, source))
	return nil
}

// RetryMessage resets a failed or expired message and queues it for another
// send attempt. Unlike RequeueMessage (which only repairs a missing
// notification), this refreshes the expiry and attempt counter first, so the
// expiration worker does not immediately cancel the retry.
func (service *MessageService) RetryMessage(ctx context.Context, userID entities.UserID, messageID uuid.UUID, source string) (*entities.Message, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message, err := service.repository.Load(ctx, userID, messageID)
	if err != nil {
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load message [%s]", messageID))
	}
	if message.Status != entities.MessageStatusFailed && message.Status != entities.MessageStatusExpired {
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(
			repositories.ErrCodeConflict,
			"message [%s] has status [%s] and cannot be retried; only failed or expired messages can be retried",
			messageID, message.Status,
		))
	}

	phone, err := service.phoneService.Load(ctx, userID, message.Owner)
	if err != nil {
		if stacktrace.GetCode(err) == repositories.ErrCodeNotFound {
			return nil, service.tracer.WrapErrorSpan(span, fmt.Errorf(
				"%w: sender [%s] is not registered on this account; pair the phone in the Android app first",
				ErrSenderNotRegistered, message.Owner))
		}
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load phone [%s]", message.Owner))
	}

	now := time.Now().UTC()
	retried, err := service.repository.Retry(ctx, userID, messageID, now, now.Add(phone.MessageExpirationDuration()))
	if err != nil {
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot retry message [%s]", messageID))
	}
	if !retried {
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(
			repositories.ErrCodeConflict,
			"message [%s] can no longer be retried", messageID,
		))
	}

	// Any notification left from the failed attempt is stale. Cancel it before
	// scheduling the new one so the phone never sees two sends for one retry.
	if service.notificationService != nil {
		if err := service.notificationService.CancelByMessageID(ctx, userID, messageID, fmt.Sprintf("message retried by [%s]", source)); err != nil {
			ctxLogger.Error(err)
		}
	}

	message, err = service.repository.Load(ctx, userID, messageID)
	if err != nil {
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot reload retried message [%s]", messageID))
	}
	if err := service.RequeueMessage(ctx, message, source); err != nil {
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot requeue retried message [%s]", messageID))
	}

	return service.repository.Load(ctx, userID, messageID)
}

// RequeueMessage dispatches the message.api.sent event for an existing message.
// It is used by the recovery worker when a message has no notification at all.
// HoldBulkExpiry disarms the expiry retry for messages belonging to a paused
// bulk CSV send. They stay in their current state until the send is resumed.
func (service *MessageService) HoldBulkExpiry(ctx context.Context, userID entities.UserID, messageIDs []uuid.UUID) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	if len(messageIDs) == 0 {
		return nil
	}
	if _, err := service.repository.ClearExpiry(ctx, userID, messageIDs); err != nil {
		msg := fmt.Sprintf("cannot hold expiry for [%d] bulk messages of user [%s]", len(messageIDs), userID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	return nil
}

// ReleaseBulkExpiry re-arms the expiry retry for messages belonging to a
// resumed bulk CSV send.
func (service *MessageService) ReleaseBulkExpiry(ctx context.Context, userID entities.UserID, messageIDs []uuid.UUID, expiresAt time.Time) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	if len(messageIDs) == 0 {
		return nil
	}
	if _, err := service.repository.SetExpiry(ctx, userID, messageIDs, expiresAt); err != nil {
		msg := fmt.Sprintf("cannot release expiry for [%d] bulk messages of user [%s]", len(messageIDs), userID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	return nil
}

func (service *MessageService) RequeueMessage(ctx context.Context, message *entities.Message, source string) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	sendAttempts := message.MaxSendAttempts
	if sendAttempts == 0 {
		sendAttempts = 2
	}

	eventPayload := events.MessageAPISentPayload{
		MessageID:         message.ID,
		UserID:            message.UserID,
		Encrypted:         message.Encrypted,
		MaxSendAttempts:   sendAttempts,
		RequestID:         message.RequestID,
		Owner:             message.Owner,
		Contact:           message.Contact,
		RequestReceivedAt: message.RequestReceivedAt,
		Content:           message.Content,
		Attachments:       []string(message.Attachments),
		ScheduledSendTime: message.ScheduledSendTime,
		ExactSendTime:     message.ScheduledSendTime != nil,
		SIM:               message.SIM,
	}

	event, err := service.createMessageAPISentEvent(source, eventPayload)
	if err != nil {
		msg := fmt.Sprintf("cannot create %T from payload with message id [%s]", event, eventPayload.MessageID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if err = service.eventDispatcher.DispatchSync(ctx, event); err != nil {
		msg := fmt.Sprintf("cannot dispatch event type [%s] and id [%s]", event.Type(), event.ID())
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("[%s] event with ID [%s] requeued for message [%s] with user [%s]", event.Type(), event.ID(), eventPayload.MessageID, eventPayload.UserID))
	return nil
}

// MissedCallParams parameters for sending a new message
type MissedCallParams struct {
	Owner     *phonenumbers.PhoneNumber
	Contact   string
	Source    string
	SIM       entities.SIM
	Timestamp time.Time
	UserID    entities.UserID
}

// RegisterMissedCall a new message
func (service *MessageService) RegisterMissedCall(ctx context.Context, params *MissedCallParams) (*entities.Message, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	eventPayload := &events.MessageCallMissedPayload{
		MessageID: uuid.New(),
		UserID:    params.UserID,
		Timestamp: params.Timestamp,
		Owner:     phonenumbers.Format(params.Owner, phonenumbers.E164),
		Contact:   params.Contact,
		SIM:       params.SIM,
	}

	event, err := service.createEvent(events.MessageCallMissed, params.Source, eventPayload)
	if err != nil {
		msg := fmt.Sprintf("cannot create [%T] from payload with message id [%s]", event, eventPayload.MessageID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("created event [%s] with id [%s] and message id [%s] and user [%s]", event.Type(), event.ID(), eventPayload.MessageID, eventPayload.UserID))

	message, err := service.storeMissedCallMessage(ctx, eventPayload)
	if err != nil {
		msg := fmt.Sprintf("cannot store missed call message message with id [%s]", eventPayload.MessageID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if err = service.eventDispatcher.Dispatch(ctx, event); err != nil {
		msg := fmt.Sprintf("cannot dispatch event type [%s] and id [%s]", event.Type(), event.ID())
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("[%s] event with ID [%s] dispatched succesfully for message [%s] with user [%s]", event.Type(), event.ID(), eventPayload.MessageID, eventPayload.UserID))
	return message, err
}

func (service *MessageService) getSendDelay(ctxLogger telemetry.Logger, eventPayload events.MessageAPISentPayload, params MessageSendParams, messagesPerMinute uint) time.Duration {
	if params.SendAt != nil {
		delay := params.SendAt.Sub(time.Now().UTC())
		if delay < 0 {
			ctxLogger.Info(fmt.Sprintf("message [%s] has send time [%s] in the past. sending immediately", eventPayload.MessageID, params.SendAt.String()))
			return time.Duration(0)
		}
		return delay
	}

	if params.Index > 0 && messagesPerMinute > 0 {
		interval := time.Minute / time.Duration(messagesPerMinute)
		if interval < time.Second {
			interval = time.Second
		}
		delay := time.Duration(params.Index) * interval
		ctxLogger.Info(fmt.Sprintf("message [%s] bulk index [%d] rate-based delay [%s]", eventPayload.MessageID, params.Index, delay))
		return delay
	}

	return time.Duration(0)
}

// StoreReceivedMessage a new message
func (service *MessageService) storeReceivedMessage(ctx context.Context, params events.MessagePhoneReceivedPayload) (*entities.Message, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message := &entities.Message{
		ID:                params.MessageID,
		Owner:             params.Owner,
		UserID:            params.UserID,
		Contact:           params.Contact,
		Content:           params.Content,
		Attachments:       params.Attachments,
		SIM:               params.SIM,
		Encrypted:         params.Encrypted,
		Type:              entities.MessageTypeMobileOriginated,
		Status:            entities.MessageStatusReceived,
		RequestReceivedAt: params.Timestamp,
		CreatedAt:         time.Now().UTC(),
		UpdatedAt:         time.Now().UTC(),
		OrderTimestamp:    params.Timestamp,
		ReceivedAt:        &params.Timestamp,
	}

	if err := service.repository.Store(ctx, message); err != nil {
		msg := fmt.Sprintf("cannot save message with id [%s]", params.MessageID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("message saved with id [%s]", message.ID))

	if service.bulkCSVRepository != nil && IsOptOutKeyword(params.Content) && strings.TrimSpace(params.Contact) != "" {
		optOut := &entities.BulkOptOut{
			ID:          uuid.New(),
			UserID:      params.UserID,
			PhoneNumber: params.Contact,
			Reason:      strings.TrimSpace(params.Content),
			Source:      "inbound-sms",
			CreatedAt:   time.Now().UTC(),
		}
		if err := service.bulkCSVRepository.UpsertOptOut(ctx, optOut); err != nil {
			ctxLogger.Error(stacktrace.Propagate(err, fmt.Sprintf("cannot save bulk opt-out for [%s]", params.Contact)))
		}
	}

	return message, nil
}

func (service *MessageService) uploadAttachments(ctx context.Context, userID entities.UserID, messageID uuid.UUID, attachments []ServiceAttachment) ([]string, error) {
	if len(attachments) == 0 {
		return []string{}, nil
	}

	ctx, span, ctxLogger := service.tracer.StartWithLogger(ctx, service.logger)
	defer span.End()

	g, gCtx := errgroup.WithContext(ctx)
	urls := make([]string, len(attachments))
	paths := make([]string, len(attachments))

	for i, attachment := range attachments {
		i, attachment := i, attachment
		g.Go(func() error {
			decoded, err := base64.StdEncoding.DecodeString(attachment.Content)
			if err != nil {
				return stacktrace.Propagate(err, fmt.Sprintf("cannot decode base64 content for attachment [%d]", i))
			}

			sanitizedName := repositories.SanitizeFilename(attachment.Name, i)
			ext := repositories.ExtensionFromContentType(attachment.ContentType)
			filename := sanitizedName + ext

			path := fmt.Sprintf("attachments/%s/%s/%d/%s", userID, messageID, i, filename)
			paths[i] = path

			if err = service.attachmentRepository.Upload(gCtx, path, decoded, attachment.ContentType); err != nil {
				return stacktrace.Propagate(err, fmt.Sprintf("cannot upload attachment [%d] to path [%s]", i, path))
			}

			urls[i] = fmt.Sprintf("%s/v1/attachments/%s/%s/%d/%s", service.apiBaseURL, userID, messageID, i, filename)
			ctxLogger.Info(fmt.Sprintf("uploaded attachment [%d] to [%s]", i, path))
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		for _, path := range paths {
			if path != "" {
				_ = service.attachmentRepository.Delete(ctx, path)
			}
		}
		return nil, stacktrace.Propagate(err, "cannot upload attachments")
	}

	return urls, nil
}

// HandleMessageParams are parameters for handling a message event
type HandleMessageParams struct {
	ID        uuid.UUID
	Source    string
	UserID    entities.UserID
	Timestamp time.Time
	ExpiresAt *time.Time
}

// HandleMessageSending handles when a message is being sent
func (service *MessageService) HandleMessageSending(ctx context.Context, params HandleMessageParams) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message, err := service.repository.Load(ctx, params.UserID, params.ID)
	if err != nil {
		msg := fmt.Sprintf("cannot find message with id [%s]", params.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if !message.IsSending() {
		msg := fmt.Sprintf("message has wrong status [%s]. expected %s", message.Status, entities.MessageStatusSending)
		return service.tracer.WrapErrorSpan(span, stacktrace.NewError(msg))
	}

	if err = service.repository.Update(ctx, message.AddSendAttempt(params.Timestamp)); err != nil {
		msg := fmt.Sprintf("cannot update message with id [%s] after sending", message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("message with id [%s] updated after adding send attempt", message.ID))
	return nil
}

// HandleMessageSent handles when a message has been sent by a mobile phone
func (service *MessageService) HandleMessageSent(ctx context.Context, params HandleMessageParams) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message, err := service.repository.Load(ctx, params.UserID, params.ID)
	if err != nil {
		msg := fmt.Sprintf("cannot find message with id [%s]", params.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if message.IsSent() || message.IsDelivered() {
		ctxLogger.Info(fmt.Sprintf("message [%s] for [%s] has already been processed with status [%s]", message.ID, message.UserID, message.Status))
		return nil
	}
	if message.IsCancelled() {
		ctxLogger.Info(fmt.Sprintf("message [%s] was cancelled before the phone reported it as sent", message.ID))
		return nil
	}

	if !message.IsSending() && !message.IsExpired() && !message.IsScheduled() {
		msg := fmt.Sprintf("message has wrong status [%s]. expected [%s, %s, %s]", message.Status, entities.MessageStatusSending, entities.MessageStatusExpired, entities.MessageStatusScheduled)
		return service.tracer.WrapErrorSpan(span, stacktrace.NewError(msg))
	}

	if err = service.repository.Update(ctx, message.Sent(params.Timestamp)); err != nil {
		msg := fmt.Sprintf("cannot update message with id [%s] as sent", message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("message with id [%s] has been updated to status [%s]", message.ID, message.Status))
	return nil
}

// HandleMessageFailedParams are parameters for handling a failed message event
type HandleMessageFailedParams struct {
	ID           uuid.UUID
	UserID       entities.UserID
	ErrorMessage string
	Timestamp    time.Time
}

// HandleMessageFailed handles when a message could not be sent by a mobile phone
func (service *MessageService) HandleMessageFailed(ctx context.Context, params HandleMessageFailedParams) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message, err := service.repository.Load(ctx, params.UserID, params.ID)
	if err != nil {
		msg := fmt.Sprintf("cannot find message with id [%s]", params.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if message.IsDelivered() {
		msg := fmt.Sprintf("message has already been delivered with status [%s]", message.Status)
		return service.tracer.WrapErrorSpan(span, stacktrace.NewError(msg))
	}
	if message.IsCancelled() {
		ctxLogger.Info(fmt.Sprintf("message [%s] was cancelled before the phone reported a failure", message.ID))
		return nil
	}

	if err = service.repository.Update(ctx, message.Failed(params.Timestamp, params.ErrorMessage)); err != nil {
		msg := fmt.Sprintf("cannot update message with id [%s] as sent", message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("message with id [%s] has been updated to status [%s]", message.ID, message.Status))
	return nil
}

// HandleMessageDelivered handles when a message is has been delivered by a mobile phone
func (service *MessageService) HandleMessageDelivered(ctx context.Context, params HandleMessageParams) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message, err := service.repository.Load(ctx, params.UserID, params.ID)
	if err != nil {
		msg := fmt.Sprintf("cannot find message with id [%s]", params.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if message.IsCancelled() {
		ctxLogger.Info(fmt.Sprintf("message [%s] was cancelled before the phone reported delivery", message.ID))
		return nil
	}

	if !message.IsSent() && !message.IsSending() && !message.IsExpired() && !message.IsScheduled() {
		msg := fmt.Sprintf("message has wrong status [%s]. expected [%s, %s, %s, %s]", message.Status, entities.MessageStatusSent, entities.MessageStatusScheduled, entities.MessageStatusSending, entities.MessageStatusExpired)
		ctxLogger.Warn(stacktrace.NewError(msg))
		return nil
	}

	if err = service.repository.Update(ctx, message.Delivered(params.Timestamp)); err != nil {
		msg := fmt.Sprintf("cannot update message with id [%s] as delivered", message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("message with id [%s] has been updated to status [%s]", message.ID, message.Status))
	return nil
}

// HandleMessageNotificationScheduled handles the event when the notification of a message has been scheduled
func (service *MessageService) HandleMessageNotificationScheduled(ctx context.Context, params HandleMessageParams) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message, err := service.repository.Load(ctx, params.UserID, params.ID)
	if err != nil {
		msg := fmt.Sprintf("cannot find message with id [%s]", params.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if !message.IsPending() && !message.IsExpired() && !message.IsSending() {
		ctxLogger.Warn(stacktrace.NewError(fmt.Sprintf("received scheduled event for message with id [%s] message has status [%s]", message.ID, message.Status)))
	}

	if err = service.repository.Update(ctx, message.NotificationScheduled(params.Timestamp)); err != nil {
		msg := fmt.Sprintf("cannot update message with id [%s] as expired", message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("message with id [%s] has been scheduled to send at [%s]", message.ID, message.NotificationScheduledAt.String()))
	return nil
}

// HandleMessageNotificationSent handles the event when the notification of a message has been sent
func (service *MessageService) HandleMessageNotificationSent(ctx context.Context, params HandleMessageParams) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message, err := service.repository.Load(ctx, params.UserID, params.ID)
	if err != nil {
		msg := fmt.Sprintf("cannot find message with id [%s]", params.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	message.ExpiresAt = params.ExpiresAt
	if err = service.repository.Update(ctx, message.AddSendAttemptCount()); err != nil {
		msg := fmt.Sprintf("cannot update message with id [%s] after notification", message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("notification for message with id [%s] has been sent at [%s]", message.ID, params.Timestamp.String()))
	return nil
}

// HandleMessageExpired handles when a message is has been expired
func (service *MessageService) HandleMessageExpired(ctx context.Context, params HandleMessageParams) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message, err := service.repository.Load(ctx, params.UserID, params.ID)
	if err != nil {
		msg := fmt.Sprintf("cannot find message with id [%s]", params.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if !message.IsSending() && !message.IsScheduled() && !message.IsPending() {
		msg := fmt.Sprintf("message has wrong status [%s]. expected [%s, %s, %s]", message.Status, entities.MessageStatusSending, entities.MessageStatusScheduled, entities.MessageStatusPending)
		return service.tracer.WrapErrorSpan(span, stacktrace.NewError(msg))
	}

	expired, err := service.repository.Expire(ctx, params.UserID, params.ID, params.Timestamp)
	if err != nil {
		msg := fmt.Sprintf("cannot update message with id [%s] as expired", message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	if !expired {
		ctxLogger.Info(fmt.Sprintf("message with id [%s] was already expired by another worker", message.ID))
		return nil
	}
	message.Expired(params.Timestamp)

	ctxLogger.Info(fmt.Sprintf("message with id [%s] has been updated to status [%s]", message.ID, message.Status))

	if !message.CanBeRescheduled() {
		return nil
	}

	if service.notificationService != nil {
		err = service.notificationService.Schedule(ctx, &PhoneNotificationScheduleParams{
			UserID:            message.UserID,
			Owner:             message.Owner,
			Source:            params.Source,
			Encrypted:         message.Encrypted,
			Contact:           message.Contact,
			Content:           message.Content,
			SIM:               message.SIM,
			MessageID:         message.ID,
			ExactSendTime:     false,
			ScheduledSendTime: nil,
		})
		if err != nil {
			msg := fmt.Sprintf("cannot schedule retry notification for message with ID [%s]", message.ID)
			return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
		}

		ctxLogger.Info(fmt.Sprintf("retried sending message with ID [%s]", message.ID))
		return nil
	}

	event, err := service.createMessageSendRetryEvent(params.Source, &events.MessageSendRetryPayload{
		MessageID: message.ID,
		Timestamp: time.Now().UTC(),
		Contact:   message.Contact,
		Owner:     message.Owner,
		Encrypted: message.Encrypted,
		UserID:    message.UserID,
		Content:   message.Content,
		SIM:       message.SIM,
	})
	if err != nil {
		msg := fmt.Sprintf("cannot create [%s] event for expired message with ID [%s]", events.EventTypeMessageSendRetry, message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if err = service.eventDispatcher.DispatchSync(ctx, event); err != nil {
		msg := fmt.Sprintf("cannot dispatch [%s] event for message with ID [%s]", event.Type(), message.ID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("retried sending message with ID [%s]", message.ID))
	return nil
}

// MessageCheckExpired are parameters for checking if a message is expired
type MessageCheckExpired struct {
	MessageID uuid.UUID
	UserID    entities.UserID
	Source    string
}

// CheckExpired checks if a message has expired
func (service *MessageService) CheckExpired(ctx context.Context, params MessageCheckExpired) error {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message, err := service.repository.Load(ctx, params.UserID, params.MessageID)
	if stacktrace.GetCode(err) == repositories.ErrCodeNotFound {
		ctxLogger.Info(fmt.Sprintf("message has been deleted for userID [%s] and messageID [%s]", params.UserID, params.MessageID))
		return nil
	}

	if err != nil {
		msg := fmt.Sprintf("cannot load message with userID [%s] and messageID [%s]", params.UserID, params.MessageID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if !message.IsPending() && !message.IsSending() && !message.IsScheduled() {
		ctxLogger.Info(fmt.Sprintf("message with ID [%s] has status [%s] and is not expired", message.ID, message.Status))
		return nil
	}

	// A message that expires without its phone ever asking for it is not a
	// delivery problem: the handset never collected it. On 2026-11-06 this is
	// exactly what happened to 750 bulk messages -- the API answered every
	// pickup with HTTP 422 ("message_id must contain valid UUID") because the
	// ids were version 5, so nothing was ever sent and nothing looked broken.
	// Logged once, on the final attempt, where no further notification will go
	// out, with the endpoint an operator needs to inspect.
	if message.LastAttemptedAt == nil && message.SendAttemptCount > 0 && message.SendAttemptCount >= message.MaxSendAttempts {
		ctxLogger.Warn(stacktrace.NewError(fmt.Sprintf(
			"message [%s] for user [%s] expired after [%d] notification(s) without ever being fetched by a phone; "+
				"the handset never collected it, so check the API response to GET /v1/messages/outstanding for this id",
			message.ID, message.UserID, message.SendAttemptCount,
		)))
	}

	event, err := service.createMessageSendExpiredEvent(params.Source, events.MessageSendExpiredPayload{
		MessageID:        message.ID,
		Owner:            message.Owner,
		Contact:          message.Contact,
		Encrypted:        message.Encrypted,
		RequestID:        message.RequestID,
		IsFinal:          message.SendAttemptCount == message.MaxSendAttempts,
		SendAttemptCount: message.SendAttemptCount,
		UserID:           message.UserID,
		Timestamp:        time.Now().UTC(),
		Content:          message.Content,
		SIM:              message.SIM,
	})
	if err != nil {
		msg := fmt.Sprintf("cannot create event [%s] for message with id [%s]", events.EventTypeMessageSendExpired, params.MessageID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if err = service.eventDispatcher.DispatchSync(ctx, event); err != nil {
		msg := fmt.Sprintf("cannot dispatch event [%s] for message with ID [%s]", event.Type(), params.MessageID)
		return service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("message [%s] has expired with status [%s]", params.MessageID, message.Status))
	return nil
}

// MessageSearchParams are parameters for searching messages
type MessageSearchParams struct {
	repositories.IndexParams
	UserID   entities.UserID
	Owners   []string
	Types    []entities.MessageType
	Statuses []entities.MessageStatus
}

// SearchMessages fetches all the messages for a user
func (service *MessageService) SearchMessages(ctx context.Context, params *MessageSearchParams) ([]*entities.Message, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	messages, err := service.repository.Search(ctx, params.UserID, params.Owners, params.Types, params.Statuses, params.IndexParams)
	if err != nil {
		msg := fmt.Sprintf("could not search messages with parms [%+#v]", params)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("fetched [%d] messages with prams [%+#v]", len(messages), params))
	return messages, nil
}

func (service *MessageService) phoneSettings(ctx context.Context, userID entities.UserID, owner string) (uint, entities.SIM, uint) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	phone, err := service.phoneService.Load(ctx, userID, owner)
	if err != nil {
		msg := fmt.Sprintf("cannot load phone for userID [%s] and owner [%s]. using default max send attempt of 2", userID, owner)
		ctxLogger.Error(stacktrace.Propagate(err, msg))
		return 2, entities.SIM1, 0
	}

	return phone.MaxSendAttemptsSanitized(), phone.SIM, phone.MessagesPerMinute
}

// storeSentMessage a new message
func (service *MessageService) storeSentMessage(ctx context.Context, payload events.MessageAPISentPayload) (*entities.Message, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	timestamp := payload.RequestReceivedAt
	if payload.ScheduledSendTime != nil {
		timestamp = *payload.ScheduledSendTime
	}

	message := &entities.Message{
		ID:                payload.MessageID,
		Owner:             payload.Owner,
		Contact:           payload.Contact,
		UserID:            payload.UserID,
		Content:           payload.Content,
		Attachments:       payload.Attachments,
		RequestID:         payload.RequestID,
		SIM:               payload.SIM,
		Encrypted:         payload.Encrypted,
		ScheduledSendTime: payload.ScheduledSendTime,
		Type:              entities.MessageTypeMobileTerminated,
		Status:            entities.MessageStatusPending,
		RequestReceivedAt: payload.RequestReceivedAt,
		CreatedAt:         time.Now().UTC(),
		UpdatedAt:         time.Now().UTC(),
		MaxSendAttempts:   payload.MaxSendAttempts,
		OrderTimestamp:    timestamp,
	}

	if err := service.repository.Store(ctx, message); err != nil {
		msg := fmt.Sprintf("cannot save message with id [%s]", payload.MessageID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("message saved with id [%s]", payload.MessageID))
	return message, nil
}

// storeMissedCallMessage a new message
func (service *MessageService) storeMissedCallMessage(ctx context.Context, payload *events.MessageCallMissedPayload) (*entities.Message, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	ctxLogger := service.tracer.CtxLogger(service.logger, span)

	message := &entities.Message{
		ID:                payload.MessageID,
		Owner:             payload.Owner,
		Contact:           payload.Contact,
		UserID:            payload.UserID,
		SIM:               payload.SIM,
		Type:              entities.MessageTypeCallMissed,
		Status:            entities.MessageStatusReceived,
		RequestReceivedAt: payload.Timestamp,
		CreatedAt:         time.Now().UTC(),
		UpdatedAt:         time.Now().UTC(),
		OrderTimestamp:    payload.Timestamp,
	}

	if err := service.repository.Store(ctx, message); err != nil {
		msg := fmt.Sprintf("cannot save missed call message with id [%s]", payload.MessageID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	ctxLogger.Info(fmt.Sprintf("missed call message saved with id [%s]", payload.MessageID))
	return message, nil
}

func (service *MessageService) enrichErrorMessage(message string) string {
	if strings.Contains(message, "android.permission.SEND_SMS") {
		return message + " You need to grant the SMS permission to the httpSMS Android app https://httpsms.com/blog/grant-send-and-read-sms-permissions-on-android"
	}
	return message
}

func (service *MessageService) createMessageSendExpiredEvent(source string, payload events.MessageSendExpiredPayload) (cloudevents.Event, error) {
	return service.createEvent(events.EventTypeMessageSendExpired, source, payload)
}

func (service *MessageService) createMessageSendExpiredCheckEvent(source string, payload *events.MessageSendExpiredCheckPayload) (cloudevents.Event, error) {
	return service.createEvent(events.EventTypeMessageSendExpiredCheck, source, payload)
}

func (service *MessageService) createMessageAPISentEvent(source string, payload events.MessageAPISentPayload) (cloudevents.Event, error) {
	return service.createEvent(events.EventTypeMessageAPISent, source, payload)
}

func (service *MessageService) createMessagePhoneReceivedEvent(source string, payload events.MessagePhoneReceivedPayload) (cloudevents.Event, error) {
	return service.createEvent(events.EventTypeMessagePhoneReceived, source, payload)
}

func (service *MessageService) createMessagePhoneSendingEvent(source string, payload events.MessagePhoneSendingPayload) (cloudevents.Event, error) {
	return service.createEvent(events.EventTypeMessagePhoneSending, source, payload)
}

func (service *MessageService) createMessagePhoneSentEvent(source string, payload events.MessagePhoneSentPayload) (cloudevents.Event, error) {
	return service.createEvent(events.EventTypeMessagePhoneSent, source, payload)
}

func (service *MessageService) createMessageSendFailedEvent(source string, payload events.MessageSendFailedPayload) (cloudevents.Event, error) {
	return service.createEvent(events.EventTypeMessageSendFailed, source, payload)
}

func (service *MessageService) createMessagePhoneDeliveredEvent(source string, payload events.MessagePhoneDeliveredPayload) (cloudevents.Event, error) {
	return service.createEvent(events.EventTypeMessagePhoneDelivered, source, payload)
}

func (service *MessageService) createMessageSendRetryEvent(source string, payload *events.MessageSendRetryPayload) (cloudevents.Event, error) {
	return service.createEvent(events.EventTypeMessageSendRetry, source, payload)
}

// WorkspaceStats holds aggregated statistics for a workspace.
type WorkspaceStats struct {
	OrgsActive       int `json:"orgs_active"`
	OrgsPending      int `json:"orgs_pending"`
	OrgsSuspended    int `json:"orgs_suspended"`
	ProductsTotal    int `json:"products_total"`
	ProductsApproved int `json:"products_approved"`
	ProductsPending  int `json:"products_pending"`
	ProductsRejected int `json:"products_rejected"`
	MessagesSent7d   int `json:"messages_sent_7d"`
	MessagesFailed7d int `json:"messages_failed_7d"`
	MessagesPending  int `json:"messages_pending"`
	OptOuts7d        int `json:"opt_outs_7d"`
	PendingApprovals int `json:"pending_approvals"`
	CsvFiles         int `json:"csv_files"`
	CsvContacts      int `json:"csv_contacts"`
}

// WebhookTestPayload represents one inbound webhook payload for testing.
type WebhookTestPayload struct {
	MessageID   string    `json:"message_id"`
	From        string    `json:"from"`
	To          string    `json:"to"`
	Content     string    `json:"content"`
	WorkspaceID string    `json:"workspace_id"`
	ReceivedAt  time.Time `json:"received_at"`
}

// GetWorkspaceStats returns aggregated statistics for a workspace.
func (service *MessageService) GetWorkspaceStats(ctx context.Context, userID entities.UserID) (*repositories.WorkspaceStats, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	// Get stats from the repository
	stats, err := service.repository.GetWorkspaceStats(ctx, userID)
	if err != nil {
		msg := fmt.Sprintf("cannot get workspace stats for user [%s]", userID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return stats, nil
}

// GetWebhookTest returns recent inbound webhook payloads for testing.
func (service *MessageService) GetWebhookTest(ctx context.Context, userID entities.UserID, limit int) ([]repositories.WebhookTestPayload, error) {
	ctx, span := service.tracer.Start(ctx)
	defer span.End()

	payloads, err := service.repository.GetWebhookTest(ctx, userID, limit)
	if err != nil {
		msg := fmt.Sprintf("cannot get webhook test data for user [%s]", userID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return payloads, nil
}
