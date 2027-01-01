package payment

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// DarajaClient isolates provider I/O from the event reducer. Implementations
// must not interpret callback data as proof of payment.
type DarajaClient interface {
	RequestSTK(context.Context, STKPushRequest) (STKPushResponse, error)
	QuerySTK(context.Context, string) (STKQueryResponse, error)
}

type STKPushRequest struct {
	PaymentID         string
	IdempotencyKey    string
	AmountKES         int64
	MSISDN            string
	CallbackURL       string
	BusinessShortCode string
	Passkey           string
	TransactionType   string
	AccountReference  string
	TransactionDesc   string
}

type STKPushResponse struct {
	MerchantRequestID string
	CheckoutRequestID string
}

type STKQueryResponse struct {
	ResultCode        string
	ResultDescription string
	ResponseCode      string
	ReceiptNumber     string
	AmountKES         int64
}

type CreatePaymentRequest struct {
	IdempotencyKey string
	OrderReference string
	AmountKES      int64
	MSISDN         string
}

type PaymentService struct {
	Repository    *Repository
	Provider      DarajaClient
	MSISDNHMACKey []byte
	CallbackURL   string
	Now           func() time.Time
	MinPromptGap  time.Duration

	promptMu   sync.Mutex
	lastPrompt map[string]time.Time
}

func (service *PaymentService) CreatePayment(
	ctx context.Context,
	request CreatePaymentRequest,
) (State, error) {
	if service.Repository == nil || service.Provider == nil {
		return State{}, fmt.Errorf("payment service requires a repository and provider")
	}
	if strings.TrimSpace(request.IdempotencyKey) == "" {
		return State{}, fmt.Errorf("idempotency key cannot be empty")
	}
	msisdn, err := normalizeKenyanMSISDN(request.MSISDN)
	if err != nil {
		return State{}, err
	}
	msisdnHash, err := HashMSISDN(msisdn, service.MSISDNHMACKey)
	if err != nil {
		return State{}, err
	}
	paymentID, err := GeneratePaymentID()
	if err != nil {
		return State{}, err
	}
	now := service.now()
	state, created, err := service.Repository.CreateIntent(paymentID, now, PaymentIntentCreatedData{
		IdempotencyKey: request.IdempotencyKey,
		OrderReference: request.OrderReference,
		AmountKES:      request.AmountKES,
		MSISDNMasked:   MaskMSISDN(msisdn),
		MSISDNHash:     msisdnHash,
	})
	if err != nil {
		return State{}, err
	}
	if !created && state.Status != StatusIntentCreated {
		return state, nil
	}
	return service.requestPush(ctx, state, request, msisdn)
}

func (service *PaymentService) requestPush(
	ctx context.Context,
	state State,
	request CreatePaymentRequest,
	msisdn string,
) (State, error) {
	if state.Status != StatusIntentCreated {
		return state, nil
	}
	gap := service.MinPromptGap
	if gap <= 0 {
		gap = time.Minute
	}
	service.promptMu.Lock()
	if service.lastPrompt == nil {
		service.lastPrompt = make(map[string]time.Time)
	}
	last := service.lastPrompt[msisdn]
	now := service.now()
	if !last.IsZero() && now.Sub(last) < gap {
		service.promptMu.Unlock()
		return service.markUnknown(state.PaymentID, "subscriber prompt rate limit: wait at least 60 seconds", false, nil)
	}
	service.lastPrompt[msisdn] = now
	service.promptMu.Unlock()
	attemptID, err := GeneratePaymentID()
	if err != nil {
		return State{}, err
	}
	if _, err := service.Repository.AppendEvent(state.PaymentID, service.now(), EventStkPushRequested, StkPushRequestedData{
		AttemptID: attemptID,
	}); err != nil {
		return State{}, err
	}
	response, err := service.Provider.RequestSTK(ctx, STKPushRequest{
		PaymentID:      state.PaymentID,
		IdempotencyKey: request.IdempotencyKey,
		AmountKES:      request.AmountKES,
		MSISDN:         msisdn,
		CallbackURL:    service.CallbackURL,
	})
	if err != nil {
		return service.markUnknown(state.PaymentID, "STK request outcome is ambiguous", false, err)
	}
	if strings.TrimSpace(response.MerchantRequestID) == "" ||
		strings.TrimSpace(response.CheckoutRequestID) == "" {
		return service.markUnknown(state.PaymentID, "STK response omitted provider request identifiers", true, nil)
	}
	if _, err := service.Repository.AppendEvent(state.PaymentID, service.now(), EventStkPushAccepted, StkPushAcceptedData{
		AttemptID:         attemptID,
		MerchantRequestID: response.MerchantRequestID,
		CheckoutRequestID: response.CheckoutRequestID,
	}); err != nil {
		return State{}, err
	}
	return service.Repository.State(state.PaymentID)
}

func (service *PaymentService) Verify(ctx context.Context, paymentID string) (State, error) {
	if service.Repository == nil || service.Provider == nil {
		return State{}, fmt.Errorf("payment service requires a repository and provider")
	}
	state, err := service.Repository.State(paymentID)
	if err != nil {
		return State{}, err
	}
	if state.CheckoutRequestID == "" {
		return State{}, fmt.Errorf("payment %q has no CheckoutRequestID to verify", paymentID)
	}
	verificationID, err := GeneratePaymentID()
	if err != nil {
		return State{}, err
	}
	if _, err := service.Repository.AppendEvent(paymentID, service.now(), EventVerificationRequested, VerificationRequestedData{
		VerificationID:    verificationID,
		CheckoutRequestID: state.CheckoutRequestID,
	}); err != nil {
		return State{}, err
	}
	response, err := service.Provider.QuerySTK(ctx, state.CheckoutRequestID)
	if err != nil {
		return service.markUnknown(paymentID, "verification request failed; outcome remains unknown", false, err)
	}
	resultEvent, err := service.Repository.AppendVerificationResult(paymentID, service.now(), VerificationResultData{
		VerificationID:    verificationID,
		CheckoutRequestID: state.CheckoutRequestID,
		ResultCode:        response.ResultCode,
		ResultDescription: response.ResultDescription,
		ResponseCode:      response.ResponseCode,
		ReceiptNumber:     response.ReceiptNumber,
		AmountKES:         response.AmountKES,
	})
	if err != nil {
		return service.markUnknown(paymentID, "verification result requires review", true, err)
	}
	result, err := payloadAs[VerificationResultData](resultEvent)
	if err != nil {
		return State{}, err
	}
	switch result.Classification {
	case ClassificationSuccess:
		if result.ReceiptNumber == "" {
			return service.Repository.State(paymentID)
		}
		if _, err := service.Repository.AppendEvent(paymentID, service.now(), EventPaymentConfirmed, PaymentConfirmedData{
			ReceiptNumber: result.ReceiptNumber,
			EvidenceRef:   verificationID,
		}); err != nil {
			return State{}, err
		}
	case ClassificationFinalFailure:
		if _, err := service.Repository.AppendEvent(paymentID, service.now(), EventPaymentFailed, PaymentFailedData{
			Reason: "final failure classification from configured verification result",
		}); err != nil {
			return State{}, err
		}
	}
	return service.Repository.State(paymentID)
}

func (service *PaymentService) Resolve(
	paymentID string,
	actor string,
	reason string,
	decision ResolutionDecision,
	evidenceRef string,
) (State, error) {
	if service.Repository == nil {
		return State{}, fmt.Errorf("payment service requires a repository")
	}
	if _, err := service.Repository.AppendEvent(paymentID, service.now(), EventManualResolution, ManualResolutionData{
		Actor:       actor,
		Reason:      reason,
		Decision:    decision,
		EvidenceRef: evidenceRef,
	}); err != nil {
		return State{}, err
	}
	switch decision {
	case ResolutionConfirm:
		state, err := service.Repository.State(paymentID)
		if err != nil {
			return State{}, err
		}
		evidence, ok := findEvidence(state.Evidence, evidenceRef)
		if !ok {
			return State{}, fmt.Errorf("manual confirmation evidence is unavailable")
		}
		if _, err := service.Repository.AppendEvent(paymentID, service.now(), EventPaymentConfirmed, PaymentConfirmedData{
			ReceiptNumber: evidence.ReceiptNumber,
			EvidenceRef:   evidenceRef,
		}); err != nil {
			return State{}, err
		}
	case ResolutionFail:
		if _, err := service.Repository.AppendEvent(paymentID, service.now(), EventPaymentFailed, PaymentFailedData{
			Reason: "manual resolution marked payment as failed",
		}); err != nil {
			return State{}, err
		}
	case ResolutionNeedsReview:
	default:
		return State{}, fmt.Errorf("invalid manual resolution decision %q", decision)
	}
	return service.Repository.State(paymentID)
}

func (service *PaymentService) markUnknown(
	paymentID string,
	reason string,
	needsReview bool,
	cause error,
) (State, error) {
	_, appendErr := service.Repository.AppendEvent(paymentID, service.now(), EventPaymentMarkedUnknown, PaymentMarkedUnknownData{
		Reason:      reason,
		NeedsReview: needsReview,
	})
	state, stateErr := service.Repository.State(paymentID)
	err := errors.Join(cause, appendErr, stateErr)
	return state, err
}

func (service *PaymentService) now() time.Time {
	if service.Now != nil {
		return service.Now().UTC()
	}
	return time.Now().UTC()
}
