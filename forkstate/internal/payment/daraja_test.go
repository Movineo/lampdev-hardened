package payment

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestDarajaHTTPClientOAuthSTKAndQuery(t *testing.T) {
	var mu sync.Mutex
	oauthCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch request.URL.Path {
		case "/oauth/v1/generate":
			oauthCalls++
			username, password, ok := request.BasicAuth()
			if !ok || username != "consumer-key" || password != "consumer-secret" {
				t.Errorf("unexpected OAuth credentials")
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"access_token":"shared-token","expires_in":"3599"}`))
		case "/mpesa/stkpush/v1/processrequest":
			if request.Header.Get("Authorization") != "Bearer shared-token" {
				t.Errorf("missing STK Bearer token")
			}
			var body map[string]any
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["AccountReference"] != "ORDER123" ||
				body["TransactionDesc"] != "Payment" ||
				body["PhoneNumber"] != "254712345678" ||
				body["Amount"] != float64(1250) {
				t.Errorf("unexpected STK body: %#v", body)
			}
			_, _ = writer.Write([]byte(`{"MerchantRequestID":"merchant-1","CheckoutRequestID":"checkout-1","ResponseCode":"0"}`))
		case "/mpesa/stkpushquery/v1/query":
			_, _ = writer.Write([]byte(`{"ResponseCode":"0","ResultCode":"0",}`))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	client, err := NewDarajaClient(DarajaConfig{
		Environment:       DarajaSandbox,
		BaseURL:           server.URL,
		ConsumerKey:       "consumer-key",
		ConsumerSecret:    "consumer-secret",
		Passkey:           "passkey",
		BusinessShortCode: "123456",
		TransactionType:   "CustomerPayBillOnline",
		AccountReference:  "ORDER123",
		TransactionDesc:   "Payment",
	})
	if err != nil {
		t.Fatal(err)
	}
	pushed, err := client.RequestSTK(context.Background(), STKPushRequest{
		AmountKES:   1250,
		MSISDN:      "254712345678",
		CallbackURL: "https://merchant.example/webhooks/stk/token",
	})
	if err != nil {
		t.Fatal(err)
	}
	if pushed.MerchantRequestID != "merchant-1" || pushed.CheckoutRequestID != "checkout-1" {
		t.Fatalf("STK response = %#v", pushed)
	}
	queried, err := client.QuerySTK(context.Background(), "checkout-1")
	if err != nil {
		t.Fatal(err)
	}
	if queried.ResultCode != "0" {
		t.Fatalf("query ResultCode = %q", queried.ResultCode)
	}
	if oauthCalls != 1 {
		t.Fatalf("OAuth calls = %d, want shared cache to mint once", oauthCalls)
	}
}

func TestDarajaRequestErrorClassification(t *testing.T) {
	err := parseDarajaRequestError(http.StatusConflict, []byte(
		`{"requestId":"req-1","errorCode":"500.001.1001","errorMessage":"Subscriber is currently locked"}`,
	))
	providerErr, ok := err.(*DarajaRequestError)
	if !ok {
		t.Fatalf("unexpected error type %T", err)
	}
	if !providerErr.SubscriberLocked() {
		t.Fatal("subscriber lock was not classified by code plus message")
	}
	retryable := parseDarajaRequestError(http.StatusBadGateway, []byte(
		`{"requestId":"req-2","errorCode":"500.003.02","errorMessage":"system busy"}`,
	)).(*DarajaRequestError)
	if !retryable.Retryable() {
		t.Fatal("system busy error was not marked retryable")
	}
}

func TestDarajaConfigValidation(t *testing.T) {
	if _, err := NewDarajaClient(DarajaConfig{
		Environment:       DarajaSandbox,
		ConsumerKey:       "key",
		ConsumerSecret:    "secret",
		Passkey:           "pass",
		BusinessShortCode: "123456",
		TransactionType:   "CustomerBuyGoodsOnline",
		AccountReference:  strings.Repeat("x", 13),
	}); err == nil {
		t.Fatal("AccountReference over 12 characters unexpectedly accepted")
	}
	for _, config := range []DarajaConfig{
		{
			Environment:       DarajaSandbox,
			ConsumerKey:       "key",
			ConsumerSecret:    "secret",
			Passkey:           "pass",
			BusinessShortCode: "12x456",
			TransactionType:   "CustomerBuyGoodsOnline",
			AccountReference:  "ORDER123",
		},
		{
			Environment:       DarajaSandbox,
			ConsumerKey:       "key",
			ConsumerSecret:    "secret",
			Passkey:           "pass",
			BusinessShortCode: "123456",
			TransactionType:   "CustomerBuyGoodsOnline",
			AccountReference:  "ORDER-123",
		},
	} {
		if _, err := NewDarajaClient(config); err == nil {
			t.Fatalf("invalid Daraja config unexpectedly accepted: %#v", config)
		}
	}
}
