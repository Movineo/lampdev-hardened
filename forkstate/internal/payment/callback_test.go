package payment

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCallbackInboxEncryptsPayloadAndAuthenticatesTampering(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	inbox, err := OpenCallbackInbox(filepath.Join(t.TempDir(), "inbox"), key)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"phone":"254712345678","result":"private"}`)
	id, err := inbox.Persist(raw)
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := os.ReadFile(inbox.path(id))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encrypted), "254712345678") {
		t.Fatal("callback inbox stored the payload in plaintext")
	}
	decoded, err := inbox.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	if string(decoded) != string(raw) {
		t.Fatalf("decrypted callback = %q, want %q", decoded, raw)
	}
	if _, err := OpenCallbackInbox(inbox.directory, []byte(strings.Repeat("x", 32))); err == nil {
		t.Fatal("opening pending inbox with the wrong key must fail")
	}
	encrypted[len(encrypted)-1] ^= 0xff
	if err := os.WriteFile(inbox.path(id), encrypted, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := inbox.Read(id); err == nil {
		t.Fatal("tampered callback ciphertext must fail authentication")
	}
}

func TestCallbackIsDurablySanitizedBeforeInboxDeletion(t *testing.T) {
	root := t.TempDir()
	repository, err := OpenRepository(filepath.Join(root, "data"), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	key := []byte(strings.Repeat("h", 32))
	msisdn := "254712345678"
	msisdnHash, err := HashMSISDN(msisdn, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := repository.CreateIntent("pay-1", testTime, PaymentIntentCreatedData{
		IdempotencyKey: "key-1",
		OrderReference: "order-1",
		AmountKES:      1250,
		MSISDNMasked:   MaskMSISDN(msisdn),
		MSISDNHash:     msisdnHash,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.AppendEvent("pay-1", testTime, EventStkPushRequested, StkPushRequestedData{
		AttemptID: "attempt-1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.AppendEvent("pay-1", testTime, EventStkPushAccepted, StkPushAcceptedData{
		AttemptID:         "attempt-1",
		MerchantRequestID: "merchant-1",
		CheckoutRequestID: "checkout-1",
	}); err != nil {
		t.Fatal(err)
	}

	inbox, err := OpenCallbackInbox(filepath.Join(root, "inbox"), []byte(strings.Repeat("i", 32)))
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"Body":{"stkCallback":{"MerchantRequestID":"merchant-1","CheckoutRequestID":"checkout-1","ResultCode":0,"ResultDesc":"success","CallbackMetadata":{"Item":[{"Name":"PhoneNumber","Value":254712345678},{"Name":"MpesaReceiptNumber","Value":"RCP-1"},{"Name":"Amount","Value":1250}]}}},"future_field":true}`)
	if _, err := inbox.Persist(raw); err != nil {
		t.Fatal(err)
	}
	processor := CallbackProcessor{
		Repository:    repository,
		Inbox:         inbox,
		MSISDNHMACKey: key,
		Now:           func() time.Time { return testTime.Add(time.Minute) },
	}
	processed, err := processor.ProcessPending()
	if err != nil {
		t.Fatal(err)
	}
	if processed != 1 {
		t.Fatalf("processed callback count = %d, want 1", processed)
	}
	pending, err := inbox.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending inbox entries after durable event = %v", pending)
	}

	events, err := repository.Events("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	callbackEvent := events[len(events)-1]
	callback, err := payloadAs[CallbackReceivedData](callbackEvent)
	if err != nil {
		t.Fatal(err)
	}
	if callback.ResultCode != "0" || callback.ReceiptNumber != "RCP-1" ||
		callback.AmountKES != 1250 || callback.MSISDNHash != msisdnHash {
		t.Fatalf("sanitized callback = %#v", callback)
	}
	persisted, err := os.ReadFile(filepath.Join(root, "data", "payments", "pay-1", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(persisted), msisdn) {
		t.Fatal("raw callback MSISDN was persisted in the payment stream")
	}
	state, err := repository.State("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusPending || state.ReceiptNumber != "" {
		t.Fatalf("callback alone changed payment outcome: %#v", state)
	}
}

func TestUnmatchedCallbackRemainsEncryptedForRetry(t *testing.T) {
	inbox, err := OpenCallbackInbox(filepath.Join(t.TempDir(), "inbox"), []byte(strings.Repeat("u", 32)))
	if err != nil {
		t.Fatal(err)
	}
	_, err = inbox.Persist([]byte(`{"Body":{"stkCallback":{"CheckoutRequestID":"not-mapped","ResultCode":"1037"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	processor := CallbackProcessor{Repository: repository, Inbox: inbox}
	processed, err := processor.ProcessPending()
	if err != nil {
		t.Fatal(err)
	}
	pending, err := inbox.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if processed != 0 || len(pending) != 1 {
		t.Fatalf("unmatched callback processed=%d pending=%v", processed, pending)
	}
}

func TestParseCallbackAcceptsOfficialV2TrailingCommaSamples(t *testing.T) {
	raw := []byte(`{"Body":{"stkCallback":{"MerchantRequestID":"m","CheckoutRequestID":"c","ResultCode":"0","CallbackMetadata":{"Item":[{"Name":"Amount","Value":"1250.0",},{"Name":"MpesaReceiptNumber","Value":"RCP-1",},],},},},}`)
	parsed, err := parseCallback(raw)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.CheckoutRequestID != "c" || parsed.ResultCode != "0" ||
		parsed.AmountKES != 1250 || parsed.ReceiptNumber != "RCP-1" {
		t.Fatalf("lenient official callback = %#v", parsed)
	}
}

func TestParseCallbackRejectsInvalidAndTrailingJSON(t *testing.T) {
	for _, raw := range []string{
		`{"Body":{"stkCallback":{"ResultCode":0}}}`,
		`{"Body":{"stkCallback":{"CheckoutRequestID":"x","ResultCode":0}}} {}`,
		`{"Body":{"stkCallback":{"CheckoutRequestID":"x","ResultCode":true}}}`,
	} {
		if _, err := parseCallback([]byte(raw)); err == nil {
			t.Errorf("parseCallback(%s) unexpectedly succeeded", raw)
		}
	}
}
