package payment

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

type APIAuthenticator func(*http.Request) (principal string, err error)

type APIHandlerConfig struct {
	Authenticate APIAuthenticator
}

func NewAPIHandler(service *PaymentService, config APIHandlerConfig) (http.Handler, error) {
	if service == nil || service.Repository == nil || service.Provider == nil {
		return nil, fmt.Errorf("payment API requires a complete payment service")
	}
	if config.Authenticate == nil {
		return nil, fmt.Errorf("payment API requires an authenticator")
	}
	handler := &apiHandler{service: service, authenticate: config.Authenticate}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/payments", handler.createPayment)
	mux.HandleFunc("GET /v1/payments/{id}", handler.getPayment)
	mux.HandleFunc("GET /v1/payments/{id}/timeline", handler.getTimeline)
	mux.HandleFunc("POST /v1/payments/{id}/resolve", handler.resolvePayment)
	return mux, nil
}

type apiHandler struct {
	service      *PaymentService
	authenticate APIAuthenticator
}

type paymentView struct {
	ID                string `json:"id"`
	OrderReference    string `json:"order_reference"`
	AmountKES         int64  `json:"amount_kes"`
	MSISDNMasked      string `json:"msisdn_masked"`
	Status            Status `json:"status"`
	CheckoutRequestID string `json:"checkout_request_id,omitempty"`
	ReceiptNumber     string `json:"receipt_number,omitempty"`
}

type paymentResponse struct {
	Payment     paymentView `json:"payment"`
	HistoryHash string      `json:"history_hash"`
	Warning     string      `json:"warning,omitempty"`
}

type timelineEvent struct {
	SchemaVersion int             `json:"schema_version"`
	Sequence      uint64          `json:"sequence"`
	RecordedAt    time.Time       `json:"recorded_at"`
	Type          EventType       `json:"type"`
	Payload       json.RawMessage `json:"payload"`
}

type timelineResponse struct {
	PaymentID   string          `json:"payment_id"`
	HistoryHash string          `json:"history_hash"`
	Events      []timelineEvent `json:"events"`
}

type createPaymentBody struct {
	OrderReference string `json:"order_reference"`
	AmountKES      int64  `json:"amount_kes"`
	MSISDN         string `json:"msisdn"`
}

type resolvePaymentBody struct {
	Decision    ResolutionDecision `json:"decision"`
	Reason      string             `json:"reason"`
	EvidenceRef string             `json:"evidence_ref,omitempty"`
}

type apiError struct {
	Error string `json:"error"`
}

func (handler *apiHandler) createPayment(writer http.ResponseWriter, request *http.Request) {
	if _, ok := handler.authenticateRequest(writer, request); !ok {
		return
	}
	idempotencyKey := request.Header.Get("Idempotency-Key")
	if strings.TrimSpace(idempotencyKey) == "" {
		writeAPIError(writer, http.StatusBadRequest, "Idempotency-Key is required")
		return
	}
	var body createPaymentBody
	if err := decodeAPIJSON(writer, request, &body); err != nil {
		writeAPIError(writer, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.OrderReference) == "" || body.AmountKES <= 0 {
		writeAPIError(writer, http.StatusBadRequest, "order_reference, positive amount_kes, and a Kenyan MSISDN are required")
		return
	}
	if _, err := normalizeKenyanMSISDN(body.MSISDN); err != nil {
		writeAPIError(writer, http.StatusBadRequest, "order_reference, positive amount_kes, and a Kenyan MSISDN are required")
		return
	}
	state, err := handler.service.CreatePayment(request.Context(), CreatePaymentRequest{
		IdempotencyKey: idempotencyKey,
		OrderReference: body.OrderReference,
		AmountKES:      body.AmountKES,
		MSISDN:         body.MSISDN,
	})
	if err != nil && state.PaymentID == "" {
		writeAPIError(writer, http.StatusInternalServerError, "payment could not be durably created")
		return
	}
	response, responseErr := handler.paymentResponse(state)
	if responseErr != nil {
		writeAPIError(writer, http.StatusInternalServerError, "payment history verification failed")
		return
	}
	if err != nil {
		response.Warning = "provider outcome is uncertain; retain this payment ID and do not retry with a new idempotency key"
	}
	writer.Header().Set("Idempotency-Key", idempotencyKey)
	if err != nil {
		writer.WriteHeader(http.StatusAccepted)
	} else {
		writer.WriteHeader(http.StatusOK)
	}
	writeJSON(writer, response)
}

func (handler *apiHandler) getPayment(writer http.ResponseWriter, request *http.Request) {
	if _, ok := handler.authenticateRequest(writer, request); !ok {
		return
	}
	state, err := handler.service.Repository.State(request.PathValue("id"))
	if errors.Is(err, ErrPaymentNotFound) {
		writeAPIError(writer, http.StatusNotFound, "payment not found")
		return
	}
	if err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "payment state could not be read")
		return
	}
	response, err := handler.paymentResponse(state)
	if err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "payment history verification failed")
		return
	}
	writeJSON(writer, response)
}

func (handler *apiHandler) getTimeline(writer http.ResponseWriter, request *http.Request) {
	if _, ok := handler.authenticateRequest(writer, request); !ok {
		return
	}
	paymentID := request.PathValue("id")
	events, err := handler.service.Repository.Events(paymentID)
	if errors.Is(err, ErrPaymentNotFound) {
		writeAPIError(writer, http.StatusNotFound, "payment not found")
		return
	}
	if err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "payment timeline could not be read")
		return
	}
	if err := handler.service.Repository.VerifyHistory(paymentID); err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "payment history verification failed")
		return
	}
	hash, err := handler.service.Repository.HistoryHash(paymentID)
	if err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "payment history hash could not be calculated")
		return
	}
	timeline := timelineResponse{
		PaymentID:   paymentID,
		HistoryHash: hash,
		Events:      make([]timelineEvent, 0, len(events)),
	}
	for _, event := range events {
		payload, err := sanitizedPayload(event)
		if err != nil {
			writeAPIError(writer, http.StatusInternalServerError, "payment timeline contains an invalid event")
			return
		}
		timeline.Events = append(timeline.Events, timelineEvent{
			SchemaVersion: event.SchemaVersion,
			Sequence:      event.Sequence,
			RecordedAt:    event.RecordedAt,
			Type:          event.Type,
			Payload:       payload,
		})
	}
	writeJSON(writer, timeline)
}

func (handler *apiHandler) resolvePayment(writer http.ResponseWriter, request *http.Request) {
	principal, ok := handler.authenticateRequest(writer, request)
	if !ok {
		return
	}
	paymentID := request.PathValue("id")
	var body resolvePaymentBody
	if err := decodeAPIJSON(writer, request, &body); err != nil {
		writeAPIError(writer, http.StatusBadRequest, err.Error())
		return
	}
	switch body.Decision {
	case ResolutionConfirm, ResolutionFail, ResolutionNeedsReview:
	default:
		writeAPIError(writer, http.StatusBadRequest, "decision must be confirm, fail, or needs_review")
		return
	}
	state, err := handler.service.Resolve(
		paymentID,
		principal,
		body.Reason,
		body.Decision,
		body.EvidenceRef,
	)
	if err != nil {
		status := http.StatusConflict
		if errors.Is(err, ErrPaymentNotFound) {
			status = http.StatusNotFound
		}
		writeAPIError(writer, status, "manual resolution was rejected")
		return
	}
	response, err := handler.paymentResponse(state)
	if err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "payment history verification failed")
		return
	}
	writeJSON(writer, response)
}

func (handler *apiHandler) authenticateRequest(writer http.ResponseWriter, request *http.Request) (string, bool) {
	principal, err := handler.authenticate(request)
	if err != nil || strings.TrimSpace(principal) == "" {
		writeAPIError(writer, http.StatusUnauthorized, "authentication required")
		return "", false
	}
	return principal, true
}

func (handler *apiHandler) paymentResponse(state State) (paymentResponse, error) {
	if err := handler.service.Repository.VerifyHistory(state.PaymentID); err != nil {
		return paymentResponse{}, err
	}
	hash, err := handler.service.Repository.HistoryHash(state.PaymentID)
	if err != nil {
		return paymentResponse{}, err
	}
	return paymentResponse{
		Payment: paymentView{
			ID:                state.PaymentID,
			OrderReference:    state.OrderReference,
			AmountKES:         state.AmountKES,
			MSISDNMasked:      state.MSISDNMasked,
			Status:            state.Status,
			CheckoutRequestID: state.CheckoutRequestID,
			ReceiptNumber:     state.ReceiptNumber,
		},
		HistoryHash: hash,
	}, nil
}

func sanitizedPayload(event Event) (json.RawMessage, error) {
	var payload map[string]any
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		return nil, err
	}
	delete(payload, "msisdn_hash")
	data, err := json.Marshal(payload)
	return data, err
}

func decodeAPIJSON(writer http.ResponseWriter, request *http.Request, destination any) error {
	request.Body = http.MaxBytesReader(writer, request.Body, 64*1024)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return fmt.Errorf("invalid JSON request body")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("request body must contain exactly one JSON value")
	}
	return nil
}

func writeAPIError(writer http.ResponseWriter, status int, message string) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	writeJSON(writer, apiError{Error: message})
}

func writeJSON(writer http.ResponseWriter, value any) {
	writer.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(writer).Encode(value); err != nil {
		log.Printf("write payment API response: %v", err)
	}
}
