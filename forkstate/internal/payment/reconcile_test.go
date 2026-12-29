package payment

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestReconcileMatchesByReceiptAndIsIdempotentAcrossImports(t *testing.T) {
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	state := createReconciliationPayment(t, repository, "pay-receipt", "receipt-order", "receipt-key", "VERIFIED-1")
	line := StatementLine{
		ID:             "statement-line-1",
		ReceiptNumber:  "VERIFIED-1",
		AmountKES:      1250,
		Timestamp:      testTime.Add(10 * time.Minute),
		Reference:      "receipt-order",
		SettlementDate: testTime.Add(24 * time.Hour),
	}
	now := testTime.Add(48 * time.Hour)
	report, err := Reconcile(repository, []StatementLine{line}, 5*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Matched) != 1 || report.Matched[0].Strategy != MatchByReceipt {
		t.Fatalf("receipt-first match report = %#v", report)
	}
	if len(report.SettlementNotes) != 1 || !strings.Contains(report.SettlementNotes[0], "T+1") {
		t.Fatalf("settlement notes = %v", report.SettlementNotes)
	}
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusConfirmed || state.ReceiptNumber != "VERIFIED-1" {
		t.Fatalf("statement did not confirm payment: %#v", state)
	}
	before, err := repository.Events(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(repository, []StatementLine{line}, 5*time.Minute, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	after, err := repository.Events(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("reimport appended duplicate events: before=%d after=%d", len(before), len(after))
	}
}

func TestReconcileFallsBackToAmountTimestampAndReference(t *testing.T) {
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	state := createPendingReconciliationPayment(t, repository, "pay-fallback", "fallback-order", "fallback-key")
	line := StatementLine{
		ID:            "fallback-line",
		ReceiptNumber: "STATEMENT-RECEIPT-2",
		AmountKES:     1250,
		Timestamp:     testTime.Add(4 * time.Minute),
		Reference:     "fallback-order",
	}
	report, err := Reconcile(repository, []StatementLine{line}, 5*time.Minute, testTime.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Matched) != 1 || report.Matched[0].Strategy != MatchByAmountTimeReference {
		t.Fatalf("fallback match report = %#v", report)
	}
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusConfirmed || state.ReceiptNumber != "STATEMENT-RECEIPT-2" {
		t.Fatalf("fallback statement did not confirm payment: %#v", state)
	}
}

func TestReconcileCanConfirmStatementMatchWithoutReceipt(t *testing.T) {
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	state := createPendingReconciliationPayment(t, repository, "pay-no-receipt", "no-receipt-order", "no-receipt-key")
	report, err := Reconcile(repository, []StatementLine{{
		ID:        "statement-without-receipt",
		AmountKES: 1250,
		Timestamp: testTime.Add(2 * time.Minute),
		Reference: "no-receipt-order",
	}}, 5*time.Minute, testTime.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Matched) != 1 || report.Matched[0].Strategy != MatchByAmountTimeReference {
		t.Fatalf("no-receipt fallback report = %#v", report)
	}
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusConfirmed || state.ReceiptNumber != "" {
		t.Fatalf("statement-only confirmation state = %#v", state)
	}
}

func TestReconcileReportsConflictingReceiptInsteadOfMatchingByReference(t *testing.T) {
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	state := createReconciliationPayment(t, repository, "pay-conflict", "conflict-order", "conflict-key", "VERIFIED-OLD")
	line := StatementLine{
		ID:            "conflicting-receipt-line",
		ReceiptNumber: "STATEMENT-NEW",
		AmountKES:     1250,
		Timestamp:     testTime.Add(time.Minute),
		Reference:     "conflict-order",
	}
	report, err := Reconcile(repository, []StatementLine{line}, 5*time.Minute, testTime.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Mismatches) != 1 || len(report.Matched) != 0 {
		t.Fatalf("receipt conflict report = %#v", report)
	}
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusNeedsReview {
		t.Fatalf("receipt conflict status = %q", state.Status)
	}
}

func TestReconcileReportsAmountMismatchDuplicatesAndOrphans(t *testing.T) {
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	state := createReconciliationPayment(t, repository, "pay-mismatch", "mismatch-order", "mismatch-key", "VERIFIED-3")
	if _, _, err := repository.CreateIntent("pay-orphan", testTime, PaymentIntentCreatedData{
		IdempotencyKey: "orphan-key",
		OrderReference: "ledger-only-order",
		AmountKES:      900,
		MSISDNMasked:   "******5678",
		MSISDNHash:     strings.Repeat("c", 64),
	}); err != nil {
		t.Fatal(err)
	}
	lines := []StatementLine{
		{ID: "bad-amount", ReceiptNumber: "VERIFIED-3", AmountKES: 1400, Timestamp: testTime, Reference: "mismatch-order"},
		{ID: "dup-receipt", ReceiptNumber: "VERIFIED-3", AmountKES: 1250, Timestamp: testTime},
		{ID: "orphan-line", ReceiptNumber: "NO-MATCH", AmountKES: 77, Timestamp: testTime},
	}
	report, err := Reconcile(repository, lines, time.Minute, testTime.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.AmountMismatches) != 1 || len(report.Duplicates) != 1 ||
		len(report.StatementNotInLedger) != 1 || len(report.LedgerNotInStatement) != 1 {
		t.Fatalf("reconciliation report categories = %#v", report)
	}
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusNeedsReview {
		t.Fatalf("amount mismatch status = %q, want needs_review", state.Status)
	}
	before, err := repository.Events(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(repository, lines[:1], time.Minute, testTime.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	after, err := repository.Events(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("reimport appended duplicate mismatch event: before=%d after=%d", len(before), len(after))
	}
	var jsonReport bytes.Buffer
	if err := report.WriteJSON(&jsonReport); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(jsonReport.String(), `"amount_mismatches"`) {
		t.Fatalf("JSON report missing mismatch category: %s", jsonReport.String())
	}
	var csvReport bytes.Buffer
	if err := report.WriteCSV(&csvReport); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(csvReport.String(), "in_statement_not_in_ledger") ||
		!strings.Contains(csvReport.String(), "in_ledger_not_in_statement") {
		t.Fatalf("CSV report missing categories: %s", csvReport.String())
	}
}

func TestReadStatementCSVUsesConfiguredColumnsAndTimezone(t *testing.T) {
	location := time.FixedZone("EAT", 3*60*60)
	lines, err := ReadStatementCSV(strings.NewReader(
		"id,receipt,amount,transaction,reference,settled\n"+
			"line-1,RCP-1,\"1,250\",2026-12-29 23:30:00,order-1,2026-12-30 00:30:00\n",
	), StatementMapping{
		LineIDColumn:     "id",
		ReceiptColumn:    "receipt",
		AmountColumn:     "amount",
		TimestampColumn:  "transaction",
		ReferenceColumn:  "reference",
		SettlementColumn: "settled",
		TimestampLayouts: []string{"2006-01-02 15:04:05"},
		Location:         location,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0].AmountKES != 1250 ||
		lines[0].Timestamp.Location() != location || lines[0].SettlementDate.Location() != location {
		t.Fatalf("mapped statement lines = %#v", lines)
	}
	if !dateAfter(lines[0].SettlementDate, lines[0].Timestamp) ||
		calendarDaysBetween(lines[0].Timestamp, lines[0].SettlementDate) != 1 {
		t.Fatalf("local-date T+1 was not retained: %#v", lines[0])
	}
}

func createReconciliationPayment(
	t *testing.T,
	repository *Repository,
	paymentID string,
	orderReference string,
	idempotencyKey string,
	receipt string,
) State {
	t.Helper()
	state := createPendingReconciliationPayment(t, repository, paymentID, orderReference, idempotencyKey)
	if _, err := repository.AppendEvent(paymentID, testTime, EventVerificationRequested, VerificationRequestedData{
		VerificationID:    "verification-" + paymentID,
		CheckoutRequestID: "checkout-" + paymentID,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.AppendVerificationResult(paymentID, testTime, VerificationResultData{
		VerificationID:    "verification-" + paymentID,
		CheckoutRequestID: "checkout-" + paymentID,
		ResultCode:        "PASS",
		ReceiptNumber:     receipt,
		AmountKES:         1250,
	}); err != nil {
		t.Fatal(err)
	}
	return state
}

func createPendingReconciliationPayment(
	t *testing.T,
	repository *Repository,
	paymentID string,
	orderReference string,
	idempotencyKey string,
) State {
	t.Helper()
	state, _, err := repository.CreateIntent(paymentID, testTime, PaymentIntentCreatedData{
		IdempotencyKey: idempotencyKey,
		OrderReference: orderReference,
		AmountKES:      1250,
		MSISDNMasked:   "******1234",
		MSISDNHash:     strings.Repeat("c", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.AppendEvent(paymentID, testTime, EventStkPushRequested, StkPushRequestedData{AttemptID: "attempt-" + paymentID}); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.AppendEvent(paymentID, testTime, EventStkPushAccepted, StkPushAcceptedData{
		AttemptID:         "attempt-" + paymentID,
		MerchantRequestID: "merchant-" + paymentID,
		CheckoutRequestID: "checkout-" + paymentID,
	}); err != nil {
		t.Fatal(err)
	}
	return state
}
