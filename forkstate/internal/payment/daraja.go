package payment

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type DarajaEnvironment string

const (
	DarajaSandbox    DarajaEnvironment = "sandbox"
	DarajaProduction DarajaEnvironment = "production"
)

type DarajaConfig struct {
	Environment       DarajaEnvironment
	ConsumerKey       string
	ConsumerSecret    string
	Passkey           string
	BusinessShortCode string
	TransactionType   string
	AccountReference  string
	TransactionDesc   string
	BaseURL           string
	HTTPTimeout       time.Duration
}

type DarajaHTTPClient struct {
	config DarajaConfig
	http   *http.Client
	cache  *darajaTokenCache
}

type darajaTokenCache struct {
	mu       sync.Mutex
	token    string
	expires  time.Time
	cachedAt time.Time
}

var sharedDarajaCaches sync.Map

func NewDarajaClient(config DarajaConfig) (*DarajaHTTPClient, error) {
	if config.ConsumerKey == "" || config.ConsumerSecret == "" {
		return nil, fmt.Errorf("Daraja consumer key and secret are required")
	}
	if config.Passkey == "" {
		return nil, fmt.Errorf("Daraja passkey is required")
	}
	if config.BusinessShortCode == "" {
		return nil, fmt.Errorf("Daraja business shortcode is required")
	}
	if !isNumericShortcode(config.BusinessShortCode) {
		return nil, fmt.Errorf("Daraja business shortcode must contain 5 or 6 digits")
	}
	if config.TransactionType != "CustomerPayBillOnline" && config.TransactionType != "CustomerBuyGoodsOnline" {
		return nil, fmt.Errorf("Daraja transaction type must be CustomerPayBillOnline or CustomerBuyGoodsOnline")
	}
	if config.AccountReference == "" || len([]byte(config.AccountReference)) > 12 {
		return nil, fmt.Errorf("Daraja AccountReference is required and limited to 12 characters")
	}
	for _, char := range config.AccountReference {
		if !isASCIIAlphaNumeric(char) {
			return nil, fmt.Errorf("Daraja AccountReference must be alphanumeric")
		}
	}
	if len([]byte(config.TransactionDesc)) > 13 {
		return nil, fmt.Errorf("Daraja TransactionDesc is limited to 13 characters")
	}

	baseURL := config.BaseURL
	if baseURL == "" {
		switch config.Environment {
		case DarajaSandbox:
			baseURL = "https://sandbox.safaricom.co.ke"
		case DarajaProduction:
			baseURL = "https://api.safaricom.co.ke"
		default:
			return nil, fmt.Errorf("Daraja environment must be sandbox or production")
		}
	}
	timeout := config.HTTPTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	config.BaseURL = strings.TrimRight(baseURL, "/")
	cacheKey := config.BaseURL + "\x00" + config.ConsumerKey + "\x00" + config.ConsumerSecret
	cacheValue, _ := sharedDarajaCaches.LoadOrStore(cacheKey, &darajaTokenCache{})
	cache := cacheValue.(*darajaTokenCache)
	return &DarajaHTTPClient{
		config: config,
		http:   &http.Client{Timeout: timeout},
		cache:  cache,
	}, nil
}

func isNumericShortcode(value string) bool {
	if len(value) != 5 && len(value) != 6 {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func isASCIIAlphaNumeric(char rune) bool {
	return char >= 'a' && char <= 'z' ||
		char >= 'A' && char <= 'Z' ||
		char >= '0' && char <= '9'
}

func (client *DarajaHTTPClient) AccessToken(ctx context.Context) (string, error) {
	client.cache.mu.Lock()
	defer client.cache.mu.Unlock()
	if client.cache.token != "" && time.Now().Before(client.cache.expires) {
		return client.cache.token, nil
	}
	token, expiresIn, err := client.mintToken(ctx)
	if err != nil {
		return "", err
	}
	lifetime := time.Duration(expiresIn) * time.Second
	if lifetime <= 0 {
		lifetime = time.Hour
	}
	if lifetime > time.Hour {
		lifetime = time.Hour
	}
	now := time.Now()
	client.cache.token = token
	client.cache.cachedAt = now
	client.cache.expires = now.Add(lifetime - time.Minute)
	return token, nil
}

// TokenCacheAge reports how long the current OAuth token has been cached.
// It never returns the token value.
func (client *DarajaHTTPClient) TokenCacheAge() (time.Duration, bool) {
	client.cache.mu.Lock()
	defer client.cache.mu.Unlock()
	if client.cache.token == "" || client.cache.cachedAt.IsZero() {
		return 0, false
	}
	return time.Since(client.cache.cachedAt), true
}

func (client *DarajaHTTPClient) mintToken(ctx context.Context) (string, int64, error) {
	values := url.Values{"grant_type": {"client_credentials"}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		client.config.BaseURL+"/oauth/v1/generate?"+values.Encode(), nil)
	if err != nil {
		return "", 0, err
	}
	request.SetBasicAuth(client.config.ConsumerKey, client.config.ConsumerSecret)
	response, err := client.http.Do(request)
	if err != nil {
		return "", 0, fmt.Errorf("Daraja OAuth request failed: %w", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 64*1024))
	if err != nil {
		return "", 0, fmt.Errorf("read Daraja OAuth response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", 0, parseDarajaRequestError(response.StatusCode, data)
	}
	var parsed struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   any    `json:"expires_in"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return "", 0, fmt.Errorf("decode Daraja OAuth response: %w", err)
	}
	if parsed.AccessToken == "" {
		return "", 0, fmt.Errorf("Daraja OAuth response omitted access_token")
	}
	expiresIn := int64(3600)
	switch value := parsed.ExpiresIn.(type) {
	case string:
		if parsed, err := strconv.ParseInt(value, 10, 64); err == nil {
			expiresIn = parsed
		}
	case float64:
		expiresIn = int64(value)
	}
	return parsed.AccessToken, expiresIn, nil
}

func (client *DarajaHTTPClient) RequestSTK(ctx context.Context, request STKPushRequest) (STKPushResponse, error) {
	token, err := client.AccessToken(ctx)
	if err != nil {
		return STKPushResponse{}, err
	}
	timestamp := time.Now().UTC().Format("20060102150405")
	shortcode := client.config.BusinessShortCode
	password := base64.StdEncoding.EncodeToString([]byte(shortcode + client.config.Passkey + timestamp))
	partyA := normalizeMSISDN(request.MSISDN)
	body := struct {
		BusinessShortCode string `json:"BusinessShortCode"`
		Password          string `json:"Password"`
		Timestamp         string `json:"Timestamp"`
		TransactionType   string `json:"TransactionType"`
		Amount            int64  `json:"Amount"`
		PartyA            string `json:"PartyA"`
		PartyB            string `json:"PartyB"`
		PhoneNumber       string `json:"PhoneNumber"`
		CallBackURL       string `json:"CallBackURL"`
		AccountReference  string `json:"AccountReference"`
		TransactionDesc   string `json:"TransactionDesc"`
	}{
		BusinessShortCode: shortcode,
		Password:          password,
		Timestamp:         timestamp,
		TransactionType:   client.config.TransactionType,
		Amount:            request.AmountKES,
		PartyA:            partyA,
		PartyB:            shortcode,
		PhoneNumber:       partyA,
		CallBackURL:       request.CallbackURL,
		AccountReference:  client.config.AccountReference,
		TransactionDesc:   client.config.TransactionDesc,
	}
	response, err := client.postJSON(ctx, "/mpesa/stkpush/v1/processrequest", token, body)
	if err != nil {
		if providerErr, ok := err.(*DarajaRequestError); ok && providerErr.Code == "404.001.03" {
			client.invalidateToken()
			token, tokenErr := client.AccessToken(ctx)
			if tokenErr != nil {
				return STKPushResponse{}, tokenErr
			}
			response, err = client.postJSON(ctx, "/mpesa/stkpush/v1/processrequest", token, body)
		}
	}
	if err != nil {
		return STKPushResponse{}, err
	}
	var parsed struct {
		MerchantRequestID string          `json:"MerchantRequestID"`
		CheckoutRequestID string          `json:"CheckoutRequestID"`
		ResponseCode      json.RawMessage `json:"ResponseCode"`
	}
	if err := json.Unmarshal(removeTrailingJSONCommas(response), &parsed); err != nil {
		return STKPushResponse{}, fmt.Errorf("decode Daraja STK Push response: %w", err)
	}
	if strings.TrimSpace(parsed.MerchantRequestID) == "" || strings.TrimSpace(parsed.CheckoutRequestID) == "" {
		return STKPushResponse{}, fmt.Errorf("Daraja STK Push response omitted provider identifiers")
	}
	return STKPushResponse{
		MerchantRequestID: parsed.MerchantRequestID,
		CheckoutRequestID: parsed.CheckoutRequestID,
	}, nil
}

func (client *DarajaHTTPClient) QuerySTK(ctx context.Context, checkoutRequestID string) (STKQueryResponse, error) {
	token, err := client.AccessToken(ctx)
	if err != nil {
		return STKQueryResponse{}, err
	}
	timestamp := time.Now().UTC().Format("20060102150405")
	shortcode := client.config.BusinessShortCode
	password := base64.StdEncoding.EncodeToString([]byte(shortcode + client.config.Passkey + timestamp))
	body := struct {
		BusinessShortCode string `json:"BusinessShortCode"`
		Password          string `json:"Password"`
		Timestamp         string `json:"Timestamp"`
		CheckoutRequestID string `json:"CheckoutRequestID"`
	}{
		BusinessShortCode: shortcode,
		Password:          password,
		Timestamp:         timestamp,
		CheckoutRequestID: checkoutRequestID,
	}
	response, err := client.postJSON(ctx, "/mpesa/stkpushquery/v1/query", token, body)
	if err != nil {
		if providerErr, ok := err.(*DarajaRequestError); ok && providerErr.Code == "404.001.03" {
			client.invalidateToken()
			token, tokenErr := client.AccessToken(ctx)
			if tokenErr != nil {
				return STKQueryResponse{}, tokenErr
			}
			response, err = client.postJSON(ctx, "/mpesa/stkpushquery/v1/query", token, body)
		}
	}
	if err != nil {
		return STKQueryResponse{}, err
	}
	var parsed struct {
		ResultCode          json.RawMessage `json:"ResultCode"`
		ResultDesc          string          `json:"ResultDesc"`
		ResponseCode        json.RawMessage `json:"ResponseCode"`
		ResponseDescription string          `json:"ResponseDescription"`
	}
	if err := json.Unmarshal(removeTrailingJSONCommas(response), &parsed); err != nil {
		return STKQueryResponse{}, fmt.Errorf("decode Daraja STK Query response: %w", err)
	}
	resultCode, err := lenientResultCode(parsed.ResultCode)
	if err != nil {
		return STKQueryResponse{}, err
	}
	responseCode, _ := lenientResultCode(parsed.ResponseCode)
	description := strings.TrimSpace(parsed.ResultDesc)
	if description == "" {
		description = strings.TrimSpace(parsed.ResponseDescription)
	}
	return STKQueryResponse{
		ResultCode:        resultCode,
		ResultDescription: description,
		ResponseCode:      responseCode,
	}, nil
}

func (client *DarajaHTTPClient) postJSON(ctx context.Context, path, token string, body any) ([]byte, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode Daraja request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, client.config.BaseURL+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := client.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("Daraja HTTP request failed: %w", err)
	}
	defer response.Body.Close()
	data, err = io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read Daraja response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, parseDarajaRequestError(response.StatusCode, data)
	}
	return data, nil
}

func (client *DarajaHTTPClient) invalidateToken() {
	client.cache.mu.Lock()
	client.cache.token = ""
	client.cache.expires = time.Time{}
	client.cache.cachedAt = time.Time{}
	client.cache.mu.Unlock()
}

type DarajaRequestError struct {
	HTTPStatus int
	Code       string
	Message    string
	RequestID  string
	Raw        string
}

func (err *DarajaRequestError) Error() string {
	return fmt.Sprintf("Daraja request failed (HTTP %d, code %s): %s", err.HTTPStatus, err.Code, err.Message)
}

func (err *DarajaRequestError) Retryable() bool {
	switch err.Code {
	case "404.001.03", "500.003.02", "500.003.1001":
		return true
	default:
		return false
	}
}

func (err *DarajaRequestError) SubscriberLocked() bool {
	message := strings.ToLower(err.Message)
	return err.Code == "500.001.1001" &&
		(strings.Contains(message, "subscriber") || strings.Contains(message, "lock"))
}

func parseDarajaRequestError(status int, data []byte) error {
	var envelope struct {
		RequestID    string `json:"requestId"`
		ErrorCode    string `json:"errorCode"`
		ErrorMessage string `json:"errorMessage"`
	}
	_ = json.Unmarshal(data, &envelope)
	if envelope.ErrorCode == "" {
		envelope.ErrorCode = fmt.Sprintf("http_%d", status)
	}
	return &DarajaRequestError{
		HTTPStatus: status,
		Code:       envelope.ErrorCode,
		Message:    envelope.ErrorMessage,
		RequestID:  envelope.RequestID,
		Raw:        string(data),
	}
}

func lenientResultCode(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", fmt.Errorf("Daraja query omitted ResultCode")
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return strings.TrimSpace(text), nil
	}
	var number json.Number
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&number); err != nil {
		return "", fmt.Errorf("Daraja ResultCode must be string or number")
	}
	return number.String(), nil
}
