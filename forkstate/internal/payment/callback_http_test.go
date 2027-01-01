package payment

import (
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCallbackHTTPHandlerPersistsWithoutRedirectingOrProcessingInline(t *testing.T) {
	inbox, err := OpenCallbackInbox(filepath.Join(t.TempDir(), "inbox"), []byte(strings.Repeat("c", 32)))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewCallbackHTTPHandler(inbox, CallbackHTTPConfig{
		SecretToken: "deployment-secret",
		AllowedIPs:  []net.IP{net.ParseIP("192.0.2.10")},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"Body":{"stkCallback":{"CheckoutRequestID":"checkout-1","ResultCode":0}}}`
	request := httptest.NewRequest(http.MethodPost, "/webhooks/stk/deployment-secret", strings.NewReader(raw))
	request.RemoteAddr = "192.0.2.10:43210"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("callback response status = %d, want 200", response.Code)
	}
	if response.Header().Get("Location") != "" {
		t.Fatal("callback handler must not redirect")
	}
	pending, err := inbox.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("durably accepted inbox records = %d, want 1", len(pending))
	}

	wrongToken := httptest.NewRequest(http.MethodPost, "/webhooks/stk/wrong", strings.NewReader(raw))
	wrongToken.RemoteAddr = "192.0.2.10:43210"
	wrongTokenResponse := httptest.NewRecorder()
	handler.ServeHTTP(wrongTokenResponse, wrongToken)
	if wrongTokenResponse.Code != http.StatusNotFound {
		t.Fatalf("wrong callback token status = %d, want 404", wrongTokenResponse.Code)
	}
	disallowedIP := httptest.NewRequest(http.MethodPost, "/webhooks/stk/deployment-secret", strings.NewReader(raw))
	disallowedIP.RemoteAddr = "198.51.100.8:43210"
	disallowedResponse := httptest.NewRecorder()
	handler.ServeHTTP(disallowedResponse, disallowedIP)
	if disallowedResponse.Code != http.StatusForbidden {
		t.Fatalf("disallowed callback IP status = %d, want 403", disallowedResponse.Code)
	}
	pending, err = inbox.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("rejected callback created an inbox record: %v", pending)
	}
}

func TestCallbackHTTPHandlerRejectsOversizedBody(t *testing.T) {
	inbox, err := OpenCallbackInbox(filepath.Join(t.TempDir(), "inbox"), []byte(strings.Repeat("d", 32)))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewCallbackHTTPHandler(inbox, CallbackHTTPConfig{
		SecretToken: "token",
		MaxBodySize: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/webhooks/stk/token", strings.NewReader("12345"))
	request.RemoteAddr = "196.201.214.200:43210"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized callback status = %d, want 413", response.Code)
	}
	pending, err := inbox.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("oversized callback was persisted: %v", pending)
	}
}

func TestCallbackHTTPHandlerReportsDurablyAcceptedCallback(t *testing.T) {
	inbox, err := OpenCallbackInbox(filepath.Join(t.TempDir(), "inbox"), []byte(strings.Repeat("h", 32)))
	if err != nil {
		t.Fatal(err)
	}
	var acceptedAt time.Time
	handler, err := NewCallbackHTTPHandler(inbox, CallbackHTTPConfig{
		SecretToken: "callback-token",
		AllowedIPs:  []net.IP{net.ParseIP("127.0.0.1")},
		OnAccepted: func(at time.Time) {
			acceptedAt = at
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/webhooks/stk/callback-token", strings.NewReader(`{"ok":true}`))
	request.RemoteAddr = "127.0.0.1:12345"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("callback status = %d, want 200", response.Code)
	}
	if acceptedAt.IsZero() || time.Since(acceptedAt) > time.Minute {
		t.Fatalf("accepted callback timestamp = %v", acceptedAt)
	}
}
