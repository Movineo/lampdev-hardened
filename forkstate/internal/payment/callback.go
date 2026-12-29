package payment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

type CallbackProcessor struct {
	Repository    *Repository
	Inbox         *CallbackInbox
	MSISDNHMACKey []byte
	Now           func() time.Time

	mu sync.Mutex
}

// ProcessPending appends sanitized callback facts before deleting their
// encrypted inbox records. Unknown CheckoutRequestIDs remain queued for retry.
func (processor *CallbackProcessor) ProcessPending() (int, error) {
	if processor.Repository == nil || processor.Inbox == nil {
		return 0, fmt.Errorf("callback processor requires a repository and inbox")
	}
	processor.mu.Lock()
	defer processor.mu.Unlock()

	ids, err := processor.Inbox.Pending()
	if err != nil {
		return 0, err
	}
	processed := 0
	var processingErrors error
	for _, id := range ids {
		raw, err := processor.Inbox.Read(id)
		if err != nil {
			processingErrors = errors.Join(processingErrors, fmt.Errorf("read callback %s: %w", id, err))
			continue
		}
		parsed, err := parseCallback(raw)
		if err != nil {
			processingErrors = errors.Join(processingErrors, fmt.Errorf("parse callback %s: %w", id, err))
			continue
		}
		paymentID, found := processor.Repository.FindByCheckoutRequestID(parsed.CheckoutRequestID)
		if !found {
			continue
		}
		hash := sha256.Sum256(raw)
		eventData := CallbackReceivedData{
			RawPayloadHash:    hex.EncodeToString(hash[:]),
			MerchantRequestID: parsed.MerchantRequestID,
			CheckoutRequestID: parsed.CheckoutRequestID,
			ResultCode:        parsed.ResultCode,
			ReceiptNumber:     parsed.ReceiptNumber,
			AmountKES:         parsed.AmountKES,
		}
		if parsed.MSISDN != "" && len(processor.MSISDNHMACKey) > 0 {
			eventData.MSISDNHash, err = HashMSISDN(parsed.MSISDN, processor.MSISDNHMACKey)
			if err != nil {
				processingErrors = errors.Join(processingErrors, fmt.Errorf("hash callback MSISDN %s: %w", id, err))
				continue
			}
		}
		recordedAt := time.Now().UTC()
		if processor.Now != nil {
			recordedAt = processor.Now().UTC()
		}
		if _, err := processor.Repository.AppendCallback(paymentID, recordedAt, eventData); err != nil {
			processingErrors = errors.Join(processingErrors, fmt.Errorf("append callback %s: %w", id, err))
			continue
		}
		if err := processor.Inbox.Delete(id); err != nil {
			processingErrors = errors.Join(processingErrors, fmt.Errorf("delete processed callback %s: %w", id, err))
			continue
		}
		processed++
	}
	return processed, processingErrors
}

func (processor *CallbackProcessor) Run(
	ctx context.Context,
	interval time.Duration,
	onError func(error),
) error {
	if interval <= 0 {
		return fmt.Errorf("callback processing interval must be positive")
	}
	if onError == nil {
		return fmt.Errorf("callback processor requires an error handler")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return nil
		}
		if _, err := processor.ProcessPending(); err != nil {
			onError(err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

type parsedCallback struct {
	MerchantRequestID string
	CheckoutRequestID string
	ResultCode        string
	ResultDescription string
	ReceiptNumber     string
	AmountKES         int64
	MSISDN            string
}

// parseCallback handles the callback shape in the user-supplied reference
// pack. That shape remains unverified against official Daraja documentation.
func parseCallback(raw []byte) (parsedCallback, error) {
	raw = removeTrailingJSONCommas(raw)
	var envelope struct {
		Body struct {
			StkCallback struct {
				MerchantRequestID string          `json:"MerchantRequestID"`
				CheckoutRequestID string          `json:"CheckoutRequestID"`
				ResultCode        json.RawMessage `json:"ResultCode"`
				ResultDesc        string          `json:"ResultDesc"`
				Metadata          struct {
					Items []struct {
						Name  string          `json:"Name"`
						Value json.RawMessage `json:"Value"`
					} `json:"Item"`
				} `json:"CallbackMetadata"`
			} `json:"stkCallback"`
		} `json:"Body"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&envelope); err != nil {
		return parsedCallback{}, fmt.Errorf("decode callback JSON: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return parsedCallback{}, fmt.Errorf("callback contains multiple JSON values")
		}
		return parsedCallback{}, fmt.Errorf("decode callback trailing data: %w", err)
	}
	callback := envelope.Body.StkCallback
	if strings.TrimSpace(callback.CheckoutRequestID) == "" {
		return parsedCallback{}, fmt.Errorf("callback is missing CheckoutRequestID")
	}
	if len(callback.CheckoutRequestID) > 256 || len(callback.MerchantRequestID) > 256 ||
		len(callback.ResultDesc) > 1024 {
		return parsedCallback{}, fmt.Errorf("callback contains an oversized identifier or description")
	}
	resultCode, err := callbackCode(callback.ResultCode)
	if err != nil {
		return parsedCallback{}, err
	}
	parsed := parsedCallback{
		MerchantRequestID: callback.MerchantRequestID,
		CheckoutRequestID: callback.CheckoutRequestID,
		ResultCode:        resultCode,
		ResultDescription: callback.ResultDesc,
	}
	for _, item := range callback.Metadata.Items {
		value, err := callbackValue(item.Value)
		if err != nil {
			return parsedCallback{}, fmt.Errorf("decode callback metadata value: %w", err)
		}
		switch item.Name {
		case "MpesaReceiptNumber":
			if len(value) > 64 {
				return parsedCallback{}, fmt.Errorf("callback receipt number is too long")
			}
			parsed.ReceiptNumber = value
		case "Amount":
			if value == "" {
				continue
			}
			amount, parseErr := strconv.ParseFloat(value, 64)
			if parseErr != nil || amount < 0 {
				return parsedCallback{}, fmt.Errorf("callback amount is invalid")
			}
			parsed.AmountKES, err = decimalKESToWhole(amount)
			if err != nil || parsed.AmountKES < 0 {
				return parsedCallback{}, fmt.Errorf("callback amount is invalid")
			}
		case "PhoneNumber":
			if len(value) > 32 {
				return parsedCallback{}, fmt.Errorf("callback phone number is too long")
			}
			parsed.MSISDN = value
		}
	}
	return parsed, nil
}

func callbackCode(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, nil
	}
	var number json.Number
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&number); err != nil {
		return "", fmt.Errorf("callback ResultCode must be a string or number")
	}
	return number.String(), nil
}

func callbackValue(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err == nil {
		return value, nil
	}
	var number json.Number
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&number); err != nil {
		return "", fmt.Errorf("callback metadata value must be a string, number, or null")
	}
	return number.String(), nil
}

func removeTrailingJSONCommas(data []byte) []byte {
	cleaned := make([]byte, 0, len(data))
	inString := false
	escaped := false
	for index := 0; index < len(data); index++ {
		character := data[index]
		if inString {
			cleaned = append(cleaned, character)
			if escaped {
				escaped = false
			} else if character == '\\' {
				escaped = true
			} else if character == '"' {
				inString = false
			}
			continue
		}
		if character == '"' {
			inString = true
			cleaned = append(cleaned, character)
			continue
		}
		if character == ',' {
			next := index + 1
			for next < len(data) && (data[next] == ' ' || data[next] == '\t' || data[next] == '\r' || data[next] == '\n') {
				next++
			}
			if next < len(data) && (data[next] == '}' || data[next] == ']') {
				continue
			}
		}
		cleaned = append(cleaned, character)
	}
	return cleaned
}

func decimalKESToWhole(amount float64) (int64, error) {
	if math.IsNaN(amount) || math.IsInf(amount, 0) || amount > float64(^uint64(0)>>1) {
		return 0, fmt.Errorf("amount is out of range")
	}
	whole := math.Round(amount)
	if math.Abs(amount-whole) > 1e-9 {
		return 0, fmt.Errorf("callback amount must be whole KSh")
	}
	return int64(whole), nil
}
