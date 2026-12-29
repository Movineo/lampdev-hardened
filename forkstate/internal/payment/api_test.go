package payment

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPaymentAPIRequiresAuthenticationAndIdempotencyKey(t *testing.T) {
	handler, _, _ := newTestAPI(t)
	request := httptest.NewRequest(http.MethodPost, "/v1/payments", strings.NewReader(`{"order_reference":"order","amount_kes":100,"msisdn":"254712345678"}`))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", response.Code)
	}

	request = authenticatedRequest(http.MethodPost, "/v1/payments", `{"order_reference":"order","amount_kes":100,"msisdn":"254712345678"}`)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("missing idempotency key status = %d, want 400", response.Code)
	}
}

func TestPaymentAPICreateTimelineAndManualResolve(t *testing.T) {
	handler, _, repository := newTestAPI(t)
	request := authenticatedRequest(http.MethodPost, "/v1/payments", `{"order_reference":"api-order","amount_kes":1250,"msisdn":"254712345678"}`)
	request.Header.Set("Idempotency-Key", "api-key-1")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("create payment status = %d body=%s", response.Code, response.Body.String())
	}
	var created paymentResponse
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Payment.ID == "" || created.Payment.Status != StatusPending {
		t.Fatalf("created API payment = %#v", created)
	}

	state, err := repository.State(created.Payment.ID)
	if err != nil {
		t.Fatal(err)
	}
	requestRepositoryVerification(t, repository, state, "api-verification")
	verification, err := repository.AppendVerificationResult(state.PaymentID, testTime, VerificationResultData{
		VerificationID:    "api-verification",
		CheckoutRequestID: state.CheckoutRequestID,
		ResultCode:        "PASS",
		ReceiptNumber:     "API-RECEIPT",
		AmountKES:         1250,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := payloadAs[VerificationResultData](verification)
	if err != nil {
		t.Fatal(err)
	}
	if result.Classification != ClassificationSuccess {
		t.Fatalf("configured success classification = %q", result.Classification)
	}

	resolvePath := "/v1/payments/" + state.PaymentID + "/resolve"
	request = authenticatedRequest(http.MethodPost, resolvePath, `{"decision":"confirm","reason":"matched merchant statement","evidence_ref":"api-verification"}`)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("manual resolve status = %d body=%s", response.Code, response.Body.String())
	}
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusConfirmed || state.ReceiptNumber != "API-RECEIPT" ||
		state.ManualDecision != ResolutionConfirm {
		t.Fatalf("resolved payment state = %#v", state)
	}

	request = authenticatedRequest(http.MethodGet, "/v1/payments/"+state.PaymentID+"/timeline", "")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("timeline status = %d body=%s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "msisdn_hash") ||
		strings.Contains(response.Body.String(), "254712345678") {
		t.Fatal("payment timeline exposed private MSISDN data")
	}
	request = authenticatedRequest(http.MethodGet, "/v1/payments/"+state.PaymentID, "")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("get payment status = %d body=%s", response.Code, response.Body.String())
	}

}

func newTestAPI(t *testing.T) (http.Handler, *PaymentService, *Repository) {
	t.Helper()
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := repository.Close(); err != nil {
			t.Errorf("close repository: %v", err)
		}
	})
	service := &PaymentService{
		Repository:    repository,
		Provider:      NewSimulator(),
		MSISDNHMACKey: []byte(strings.Repeat("a", 32)),
		Now:           func() time.Time { return testTime },
	}
	handler, err := NewAPIHandler(service, APIHandlerConfig{
		Authenticate: func(request *http.Request) (string, error) {
			if request.Header.Get("Authorization") != "Bearer test-secret" {
				return "", errors.New("unauthorized")
			}
			return "test-operator", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, service, repository
}

func authenticatedRequest(method, path, body string) *http.Request {
	request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	request.Header.Set("Authorization", "Bearer test-secret")
	return request
}

func requestRepositoryVerification(t *testing.T, repository *Repository, state State, verificationID string) {
	t.Helper()
	if _, err := repository.AppendEvent(state.PaymentID, testTime, EventVerificationRequested, VerificationRequestedData{
		VerificationID:    verificationID,
		CheckoutRequestID: state.CheckoutRequestID,
	}); err != nil {
		t.Fatal(err)
	}
}
