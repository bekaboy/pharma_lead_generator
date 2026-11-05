package services

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// InboundHTTPServer receives replies from the httpSMS API.
//
// It runs on its own listener rather than inside the Telegram webhook, because
// the two are different transports with different failure modes: a slow or
// failing reply handler must not make the bot appear offline on Telegram.

// InboundServer serves the inbound webhook endpoint.
type InboundServer struct {
	srv      *http.Server
	supabase *SupabaseClient
	// signingKey is the webhook's SigningKey, shared with the API.
	signingKey string
	// notify is called for a reply that matched an intent, so the operator can
	// be told about it in Telegram. Optional.
	notify func(InboundNotification)
}

// InboundNotification is an operator-facing summary of a reply.
type InboundNotification struct {
	WorkspaceID string
	CompanyID   string
	CompanyName string
	Phone       string
	BuyerName   string
	Content     string
	Keyword     Keyword
	OptedOut    bool
}

// InboundHandler is what the server calls for a verified reply.
type InboundHandler func(ctx context.Context, payload *MessagePhoneReceivedPayload) error

// NewInboundServer builds the inbound listener.
//
// notify may be nil. signingKey must be the webhook's SigningKey; an empty key
// makes every request fail verification, which is the safe direction to fail in.
func NewInboundServer(supabase *SupabaseClient, signingKey string, handler InboundHandler, notify func(InboundNotification)) *InboundServer {
	s := &InboundServer{supabase: supabase, signingKey: signingKey, notify: notify}

	mux := http.NewServeMux()
	mux.HandleFunc("/inbound/sms", s.handleSMS)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	s.srv = &http.Server{
		Addr:              InboundListenAddr(),
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		// A header is all a client should need to send for a webhook; the
		// explicit cap stops a slow-loris style connection holding a worker.
		MaxHeaderBytes: 1 << 16,
	}
	return s
}

// Start begins serving. It returns once the listener is up; serving itself
// continues in the background.
func (s *InboundServer) Start() error {
	log.Printf("inbound webhook listening on %s (set INBOUND_LISTEN_ADDR to change)", s.srv.Addr)
	go func() {
		if err := s.srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("inbound webhook server stopped: %v", err)
		}
	}()
	return nil
}

// Shutdown stops the listener, draining in-flight requests.
func (s *InboundServer) Shutdown(ctx context.Context) error {
	return s.srv.Shutdown(ctx)
}

// handleSMS verifies, records and routes an inbound reply.
//
// The order matters: verify first (an unsigned request must not reach the
// database at all), then claim by message id (a redelivery must be a no-op),
// then act.
func (s *InboundServer) handleSMS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	payload, relevant, err := ParseInboundEvent(r, s.signingKey)
	if err != nil {
		// An unsigned or malformed request is refused without detail: the
		// response must not help someone find a valid signature.
		log.Printf("inbound: rejected a request: %v", err)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if !relevant {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	ctx := r.Context()
	if err := s.ProcessInbound(ctx, payload); err != nil {
		log.Printf("inbound: failed to process a reply from %s: %v", payload.Contact, err)
		// 500 makes the API retry, which is right: the reply is already in the
		// API's hands and losing it loses the contact's reply.
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// ProcessInbound records and routes a verified reply.
func (s *InboundServer) ProcessInbound(ctx context.Context, payload *MessagePhoneReceivedPayload) error {
	workspaceID, err := s.workspaceForUser(ctx, payload.UserID)
	if err != nil {
		return err
	}

	company, err := s.companyForContact(ctx, workspaceID, payload)
	if err != nil {
		return err
	}
	if company == nil {
		// A reply from a number that is not one of our contacts. Recorded as
		// nothing rather than an error: it is not ours to act on.
		return nil
	}

	keyword, matched := MatchKeyword(payload.Content)

	buyer, err := s.supabase.FindBuyerByPhone(ctx, company.ID, payload.Contact)
	if err != nil {
		return err
	}

	var buyerID *string
	if buyer != nil {
		buyerID = &buyer.ID
	}

	fresh, err := s.supabase.ClaimInboundMessage(ctx, InboundMessage{
		MessageID: payload.MessageID,
		CompanyID: company.ID,
		BuyerID:   buyerID,
		Contact:   payload.Contact,
		Content:   payload.Content,
		Matched:   keyword.Code,
	})
	if err != nil {
		return err
	}
	if !fresh {
		// Already processed. The API redelivers, and re-running a STOP would
		// notify the operator a second time.
		return nil
	}

	// The reply itself is on the timeline whatever it matched.
	eventType := EventReplyReceived
	if matched {
		eventType = keyword.Action
	}
	if _, err := s.supabase.RecordCustomerEvent(ctx, CustomerEvent{
		CompanyID:         company.ID,
		BuyerID:           buyerID,
		Phone:             payload.Contact,
		EventType:         eventType,
		Body:              payload.Content,
		ProviderMessageID: payload.MessageID,
	}); err != nil {
		return err
	}

	// Consent withdrawal is applied before anything else, and reported even if
	// the notification fails: honouring a STOP is not optional.
	optedOut := false
	if keyword.Code == "stop" {
		if err := s.supabase.SetBuyerOptIn(ctx, company.ID, payload.Contact, false); err != nil {
			if !errors.Is(err, ErrNotFound) {
				return err
			}
		} else {
			optedOut = true
		}
	}

	if s.notify != nil {
		name := ""
		if buyer != nil {
			name = buyer.Name
		}
		s.notify(InboundNotification{
			WorkspaceID: company.WorkspaceID,
			CompanyID:   company.ID,
			CompanyName: company.Name,
			Phone:       payload.Contact,
			BuyerName:   name,
			Content:     payload.Content,
			Keyword:     keyword,
			OptedOut:    optedOut,
		})
	}

	return s.supabase.MarkInboundHandled(ctx, payload.MessageID)
}

// companyForContact resolves which organisation a reply belongs to.
//
// The mapping is through the buyers table, which is the join between a contact
// and the organisation that markets to them. A number can legitimately appear
// under more than one organisation, in which case the most recently imported
// one wins -- that is the one the operator is working with. The workspace
// predicate keeps an identical phone number on the other admin's list out of
// the result entirely.
func (s *InboundServer) companyForContact(ctx context.Context, workspaceID string, payload *MessagePhoneReceivedPayload) (*Company, error) {
	return s.supabase.FindCompanyForContact(ctx, workspaceID, payload.Contact)
}

// workspaceForUser maps the webhook's user_id to a workspace.
//
// A missing or unknown user falls back to the default workspace, which is how
// the pre-workspace account (system-user-id) keeps working during the cutover.
func (s *InboundServer) workspaceForUser(ctx context.Context, userID string) (string, error) {
	if strings.TrimSpace(userID) != "" {
		w, err := s.supabase.GetWorkspaceByHTTPSMSUserID(ctx, userID)
		if err == nil && w != nil {
			return w.ID, nil
		}
		if err != nil && !errors.Is(err, ErrNoWorkspace) {
			return "", err
		}
	}
	return s.supabase.DefaultWorkspaceID(ctx)
}

// InboundListenAddr is the address the inbound webhook binds to.
//
// It defaults to loopback only: the endpoint is reachable through the tunnel,
// and exposing it on 0.0.0.0 would put a consent-changing endpoint directly on
// the network. A deployment that terminates TLS locally can override it.
func InboundListenAddr() string {
	if addr := strings.TrimSpace(os.Getenv("INBOUND_LISTEN_ADDR")); addr != "" {
		return addr
	}
	return "127.0.0.1:8081"
}
