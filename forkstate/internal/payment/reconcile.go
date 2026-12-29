package payment

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

type StatementMapping struct {
	LineIDColumn     string
	ReceiptColumn    string
	AmountColumn     string
	TimestampColumn  string
	ReferenceColumn  string
	SettlementColumn string
	TimestampLayouts []string
	Location         *time.Location
}

type StatementLine struct {
	ID             string    `json:"id"`
	ReceiptNumber  string    `json:"receipt_number,omitempty"`
	AmountKES      int64     `json:"amount_kes"`
	Timestamp      time.Time `json:"timestamp"`
	Reference      string    `json:"reference,omitempty"`
	SettlementDate time.Time `json:"settlement_date,omitempty"`
}

type ReconciliationMatch struct {
	PaymentID     string        `json:"payment_id"`
	StatementLine StatementLine `json:"statement_line"`
	Strategy      MatchStrategy `json:"strategy"`
}

type ReconciliationMismatch struct {
	PaymentID     string        `json:"payment_id,omitempty"`
	StatementLine StatementLine `json:"statement_line"`
	Reason        string        `json:"reason"`
}

type ReconciliationDuplicate struct {
	StatementLine StatementLine `json:"statement_line"`
	Reason        string        `json:"reason"`
}

type ReconciliationReport struct {
	Matched              []ReconciliationMatch     `json:"matched"`
	StatementNotInLedger []StatementLine           `json:"in_statement_not_in_ledger"`
	LedgerNotInStatement []string                  `json:"in_ledger_not_in_statement"`
	AmountMismatches     []ReconciliationMismatch  `json:"amount_mismatches"`
	Mismatches           []ReconciliationMismatch  `json:"mismatches"`
	AmbiguousMatches     []ReconciliationMismatch  `json:"ambiguous_matches"`
	Duplicates           []ReconciliationDuplicate `json:"duplicates"`
	SettlementNotes      []string                  `json:"settlement_notes"`
}

func ReadStatementCSV(reader io.Reader, mapping StatementMapping) ([]StatementLine, error) {
	if mapping.AmountColumn == "" || mapping.TimestampColumn == "" ||
		len(mapping.TimestampLayouts) == 0 {
		return nil, fmt.Errorf("statement mapping requires amount, timestamp, and timestamp layouts")
	}
	if mapping.Location == nil {
		mapping.Location = time.UTC
	}
	csvReader := csv.NewReader(reader)
	csvReader.FieldsPerRecord = -1
	headers, err := csvReader.Read()
	if err != nil {
		return nil, fmt.Errorf("read statement CSV header: %w", err)
	}
	columns, err := resolveColumns(headers, mapping)
	if err != nil {
		return nil, err
	}
	lines := make([]StatementLine, 0)
	for rowNumber := 2; ; rowNumber++ {
		record, err := csvReader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read statement CSV row %d: %w", rowNumber, err)
		}
		if len(record) != len(headers) {
			return nil, fmt.Errorf("statement CSV row %d has %d columns, want %d", rowNumber, len(record), len(headers))
		}
		amount, err := parseStatementAmount(record[columns.amount])
		if err != nil || amount <= 0 {
			return nil, fmt.Errorf("statement CSV row %d has an invalid whole-KSh amount", rowNumber)
		}
		timestamp, err := parseStatementTime(record[columns.timestamp], mapping.TimestampLayouts, mapping.Location)
		if err != nil {
			return nil, fmt.Errorf("statement CSV row %d timestamp: %w", rowNumber, err)
		}
		line := StatementLine{AmountKES: amount, Timestamp: timestamp}
		if columns.lineID >= 0 {
			line.ID = strings.TrimSpace(record[columns.lineID])
		}
		if columns.receipt >= 0 {
			line.ReceiptNumber = strings.TrimSpace(record[columns.receipt])
		}
		if columns.reference >= 0 {
			line.Reference = strings.TrimSpace(record[columns.reference])
		}
		if columns.settlement >= 0 && strings.TrimSpace(record[columns.settlement]) != "" {
			line.SettlementDate, err = parseStatementTime(record[columns.settlement], mapping.TimestampLayouts, mapping.Location)
			if err != nil {
				return nil, fmt.Errorf("statement CSV row %d settlement date: %w", rowNumber, err)
			}
		}
		if line.ID == "" {
			material := strings.Join([]string{
				line.ReceiptNumber,
				strconv.FormatInt(line.AmountKES, 10),
				line.Timestamp.UTC().Format(time.RFC3339Nano),
				line.Reference,
				line.SettlementDate.UTC().Format(time.RFC3339Nano),
			}, "\x00")
			digest := sha256.Sum256([]byte(material))
			line.ID = "line-" + hex.EncodeToString(digest[:16])
		}
		lines = append(lines, line)
	}
	return lines, nil
}

func Reconcile(repository *Repository, lines []StatementLine, timestampTolerance time.Duration, now time.Time) (ReconciliationReport, error) {
	if repository == nil {
		return ReconciliationReport{}, fmt.Errorf("reconciliation requires a payment repository")
	}
	if timestampTolerance < 0 {
		return ReconciliationReport{}, fmt.Errorf("timestamp tolerance cannot be negative")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	report := ReconciliationReport{
		Matched:              make([]ReconciliationMatch, 0),
		StatementNotInLedger: make([]StatementLine, 0),
		LedgerNotInStatement: make([]string, 0),
		AmountMismatches:     make([]ReconciliationMismatch, 0),
		Mismatches:           make([]ReconciliationMismatch, 0),
		AmbiguousMatches:     make([]ReconciliationMismatch, 0),
		Duplicates:           make([]ReconciliationDuplicate, 0),
		SettlementNotes:      make([]string, 0),
	}
	paymentIDs := repository.PaymentIDs()
	states := make(map[string]State, len(paymentIDs))
	createdAt := make(map[string]time.Time, len(paymentIDs))
	for _, paymentID := range paymentIDs {
		state, err := repository.State(paymentID)
		if err != nil {
			return ReconciliationReport{}, err
		}
		events, err := repository.Events(paymentID)
		if err != nil {
			return ReconciliationReport{}, err
		}
		states[paymentID] = state
		createdAt[paymentID] = events[0].RecordedAt
	}
	usedPayments := make(map[string]bool)
	seenLines := make(map[string]bool)
	seenReceipts := make(map[string]bool)
	for _, line := range lines {
		if line.ID == "" || line.AmountKES <= 0 || line.Timestamp.IsZero() {
			return ReconciliationReport{}, fmt.Errorf("statement line has a missing ID, timestamp, or positive amount")
		}
		if seenLines[line.ID] || line.ReceiptNumber != "" && seenReceipts[line.ReceiptNumber] {
			report.Duplicates = append(report.Duplicates, ReconciliationDuplicate{
				StatementLine: line,
				Reason:        "duplicate statement line ID or receipt number",
			})
			continue
		}
		seenLines[line.ID] = true
		if line.ReceiptNumber != "" {
			seenReceipts[line.ReceiptNumber] = true
		}

		paymentID, matchedByReceipt := repository.FindByReceiptNumber(line.ReceiptNumber)
		strategy := MatchByReceipt
		if !matchedByReceipt {
			var candidateCount int
			paymentID, candidateCount = findStatementCandidate(states, createdAt, usedPayments, line, timestampTolerance)
			matchedByReceipt = candidateCount == 1
			strategy = MatchByAmountTimeReference
			if candidateCount > 1 {
				report.AmbiguousMatches = append(report.AmbiguousMatches, ReconciliationMismatch{
					StatementLine: line,
					Reason:        "multiple payments match amount, timestamp tolerance, and reference",
				})
				continue
			}
		}
		if !matchedByReceipt {
			report.StatementNotInLedger = append(report.StatementNotInLedger, line)
			continue
		}
		state := states[paymentID]
		if usedPayments[paymentID] {
			report.Duplicates = append(report.Duplicates, ReconciliationDuplicate{
				StatementLine: line,
				Reason:        "payment already matched to another statement line",
			})
			continue
		}
		if state.AmountKES != line.AmountKES {
			report.AmountMismatches = append(report.AmountMismatches, ReconciliationMismatch{
				PaymentID:     paymentID,
				StatementLine: line,
				Reason:        "statement amount differs from payment intent",
			})
			_, err := repository.AppendEvent(paymentID, now, EventReconciliationMismatch, ReconciliationMismatchData{
				StatementLineID: line.ID,
				Reason:          "statement amount differs from payment intent",
				ReceiptNumber:   line.ReceiptNumber,
				AmountKES:       line.AmountKES,
				TransactionAt:   line.Timestamp,
				SettlementDate:  line.SettlementDate,
			})
			if err != nil {
				return report, fmt.Errorf("record amount mismatch for payment %s: %w", paymentID, err)
			}
			usedPayments[paymentID] = true
			continue
		}
		existingReceipt := state.ReceiptNumber
		if existingReceipt == "" {
			existingReceipt = evidenceReceipt(state.Evidence)
		}
		if line.ReceiptNumber != "" && existingReceipt != "" && existingReceipt != line.ReceiptNumber {
			reason := "statement receipt conflicts with existing payment evidence"
			report.Mismatches = append(report.Mismatches, ReconciliationMismatch{
				PaymentID:     paymentID,
				StatementLine: line,
				Reason:        reason,
			})
			if _, err := repository.AppendEvent(paymentID, now, EventReconciliationMismatch, ReconciliationMismatchData{
				StatementLineID: line.ID,
				Reason:          reason,
				ReceiptNumber:   line.ReceiptNumber,
				AmountKES:       line.AmountKES,
				TransactionAt:   line.Timestamp,
				SettlementDate:  line.SettlementDate,
			}); err != nil {
				return report, fmt.Errorf("record receipt conflict for payment %s: %w", paymentID, err)
			}
			usedPayments[paymentID] = true
			continue
		}
		effectiveReceipt := line.ReceiptNumber
		if effectiveReceipt == "" {
			effectiveReceipt = existingReceipt
		}
		if state.Status == StatusFailed {
			report.Mismatches = append(report.Mismatches, ReconciliationMismatch{
				PaymentID:     paymentID,
				StatementLine: line,
				Reason:        "statement evidence conflicts with a final failed payment",
			})
			if _, err := repository.AppendEvent(paymentID, now, EventReconciliationMismatch, ReconciliationMismatchData{
				StatementLineID: line.ID,
				Reason:          "statement evidence conflicts with a final failed payment",
				ReceiptNumber:   line.ReceiptNumber,
				AmountKES:       line.AmountKES,
				TransactionAt:   line.Timestamp,
				SettlementDate:  line.SettlementDate,
			}); err != nil {
				return report, fmt.Errorf("record statement conflict for failed payment %s: %w", paymentID, err)
			}
			usedPayments[paymentID] = true
			continue
		}
		if _, err := repository.AppendEvent(paymentID, now, EventReconciliationMatched, ReconciliationMatchedData{
			StatementLineID: line.ID,
			ReceiptNumber:   effectiveReceipt,
			AmountKES:       line.AmountKES,
			Strategy:        strategy,
			TransactionAt:   line.Timestamp,
			SettlementDate:  line.SettlementDate,
		}); err != nil {
			return report, fmt.Errorf("record reconciliation match for payment %s: %w", paymentID, err)
		}
		if !isFinal(state.Status) {
			if _, err := repository.AppendEvent(paymentID, now, EventPaymentConfirmed, PaymentConfirmedData{
				ReceiptNumber: effectiveReceipt,
				EvidenceRef:   line.ID,
			}); err != nil {
				return report, fmt.Errorf("confirm payment %s from statement: %w", paymentID, err)
			}
		}
		usedPayments[paymentID] = true
		report.Matched = append(report.Matched, ReconciliationMatch{
			PaymentID:     paymentID,
			StatementLine: line,
			Strategy:      strategy,
		})
		if !line.SettlementDate.IsZero() && dateAfter(line.SettlementDate, line.Timestamp) {
			days := calendarDaysBetween(line.Timestamp, line.SettlementDate)
			note := fmt.Sprintf("payment %s settled T+%d", paymentID, days)
			report.SettlementNotes = append(report.SettlementNotes, note)
		}
	}
	for _, paymentID := range paymentIDs {
		if !usedPayments[paymentID] {
			report.LedgerNotInStatement = append(report.LedgerNotInStatement, paymentID)
		}
	}
	return report, nil
}

func (report ReconciliationReport) WriteJSON(writer io.Writer) error {
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		return fmt.Errorf("write reconciliation JSON report: %w", err)
	}
	return nil
}

func (report ReconciliationReport) WriteCSV(writer io.Writer) error {
	csvWriter := csv.NewWriter(writer)
	if err := csvWriter.Write([]string{"category", "payment_id", "statement_line_id", "receipt_number", "amount_kes", "details"}); err != nil {
		return fmt.Errorf("write reconciliation CSV header: %w", err)
	}
	writeRow := func(values ...string) error { return csvWriter.Write(values) }
	for _, match := range report.Matched {
		if err := writeRow("matched", match.PaymentID, match.StatementLine.ID, match.StatementLine.ReceiptNumber, strconv.FormatInt(match.StatementLine.AmountKES, 10), string(match.Strategy)); err != nil {
			return err
		}
	}
	for _, line := range report.StatementNotInLedger {
		if err := writeRow("in_statement_not_in_ledger", "", line.ID, line.ReceiptNumber, strconv.FormatInt(line.AmountKES, 10), line.Reference); err != nil {
			return err
		}
	}
	for _, paymentID := range report.LedgerNotInStatement {
		if err := writeRow("in_ledger_not_in_statement", paymentID, "", "", "", ""); err != nil {
			return err
		}
	}
	for _, mismatch := range report.AmountMismatches {
		if err := writeRow("amount_mismatch", mismatch.PaymentID, mismatch.StatementLine.ID, mismatch.StatementLine.ReceiptNumber, strconv.FormatInt(mismatch.StatementLine.AmountKES, 10), mismatch.Reason); err != nil {
			return err
		}
	}
	for _, mismatch := range report.Mismatches {
		if err := writeRow("mismatch", mismatch.PaymentID, mismatch.StatementLine.ID, mismatch.StatementLine.ReceiptNumber, strconv.FormatInt(mismatch.StatementLine.AmountKES, 10), mismatch.Reason); err != nil {
			return err
		}
	}
	for _, ambiguous := range report.AmbiguousMatches {
		if err := writeRow("ambiguous_match", "", ambiguous.StatementLine.ID, ambiguous.StatementLine.ReceiptNumber, strconv.FormatInt(ambiguous.StatementLine.AmountKES, 10), ambiguous.Reason); err != nil {
			return err
		}
	}
	for _, duplicate := range report.Duplicates {
		if err := writeRow("duplicate", "", duplicate.StatementLine.ID, duplicate.StatementLine.ReceiptNumber, strconv.FormatInt(duplicate.StatementLine.AmountKES, 10), duplicate.Reason); err != nil {
			return err
		}
	}
	for _, note := range report.SettlementNotes {
		if err := writeRow("settlement_note", "", "", "", "", note); err != nil {
			return err
		}
	}
	csvWriter.Flush()
	if err := csvWriter.Error(); err != nil {
		return fmt.Errorf("flush reconciliation CSV report: %w", err)
	}
	return nil
}

type statementColumns struct {
	lineID, receipt, amount, timestamp, reference, settlement int
}

func resolveColumns(headers []string, mapping StatementMapping) (statementColumns, error) {
	indices := make(map[string]int, len(headers))
	for index, header := range headers {
		name := strings.TrimSpace(header)
		if name == "" {
			return statementColumns{}, fmt.Errorf("statement CSV contains an empty header")
		}
		if _, exists := indices[name]; exists {
			return statementColumns{}, fmt.Errorf("statement CSV contains duplicate header %q", name)
		}
		indices[name] = index
	}
	find := func(name string, required bool) (int, error) {
		if name == "" {
			if required {
				return -1, fmt.Errorf("statement column mapping is required")
			}
			return -1, nil
		}
		index, exists := indices[name]
		if !exists {
			return -1, fmt.Errorf("statement CSV is missing configured column %q", name)
		}
		return index, nil
	}
	var columns statementColumns
	var err error
	if columns.lineID, err = find(mapping.LineIDColumn, false); err != nil {
		return columns, err
	}
	if columns.receipt, err = find(mapping.ReceiptColumn, false); err != nil {
		return columns, err
	}
	if columns.amount, err = find(mapping.AmountColumn, true); err != nil {
		return columns, err
	}
	if columns.timestamp, err = find(mapping.TimestampColumn, true); err != nil {
		return columns, err
	}
	if columns.reference, err = find(mapping.ReferenceColumn, false); err != nil {
		return columns, err
	}
	if columns.settlement, err = find(mapping.SettlementColumn, false); err != nil {
		return columns, err
	}
	return columns, nil
}

func parseStatementAmount(value string) (int64, error) {
	value = strings.TrimSpace(value)
	if strings.Contains(value, ",") {
		parts := strings.Split(value, ",")
		if len(parts[0]) < 1 || len(parts[0]) > 3 {
			return 0, fmt.Errorf("invalid grouped amount")
		}
		for _, character := range parts[0] {
			if character < '0' || character > '9' {
				return 0, fmt.Errorf("invalid grouped amount")
			}
		}
		for _, part := range parts[1:] {
			if len(part) != 3 {
				return 0, fmt.Errorf("invalid grouped amount")
			}
			for _, character := range part {
				if character < '0' || character > '9' {
					return 0, fmt.Errorf("invalid grouped amount")
				}
			}
		}
	}
	return strconv.ParseInt(strings.ReplaceAll(value, ",", ""), 10, 64)
}

func parseStatementTime(value string, layouts []string, location *time.Location) (time.Time, error) {
	value = strings.TrimSpace(value)
	for _, layout := range layouts {
		if parsed, err := time.ParseInLocation(layout, value, location); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("timestamp does not match configured layouts")
}

func findStatementCandidate(
	states map[string]State,
	createdAt map[string]time.Time,
	used map[string]bool,
	line StatementLine,
	tolerance time.Duration,
) (string, int) {
	if line.Reference == "" {
		return "", 0
	}
	match := ""
	count := 0
	for paymentID, state := range states {
		if used[paymentID] || state.Status == StatusFailed ||
			state.OrderReference != line.Reference || state.AmountKES != line.AmountKES {
			continue
		}
		if absDuration(line.Timestamp.Sub(createdAt[paymentID])) > tolerance {
			continue
		}
		match = paymentID
		count++
	}
	if count != 1 {
		return "", count
	}
	return match, count
}

func absDuration(value time.Duration) time.Duration {
	if value < 0 {
		return -value
	}
	return value
}

func dateAfter(later, earlier time.Time) bool {
	y1, m1, d1 := earlier.Date()
	y2, m2, d2 := later.Date()
	return time.Date(y2, m2, d2, 0, 0, 0, 0, time.UTC).After(time.Date(y1, m1, d1, 0, 0, 0, 0, time.UTC))
}

func calendarDaysBetween(earlier, later time.Time) int {
	y1, m1, d1 := earlier.Date()
	y2, m2, d2 := later.Date()
	first := time.Date(y1, m1, d1, 0, 0, 0, 0, time.UTC)
	second := time.Date(y2, m2, d2, 0, 0, 0, 0, time.UTC)
	return int(second.Sub(first).Hours() / 24)
}
