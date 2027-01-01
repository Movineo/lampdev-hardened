package payment

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

type CallbackHTTPConfig struct {
	SecretToken string
	AllowedIPs  []net.IP
	MaxBodySize int64
	OnAccepted  func(time.Time)
}

func NewCallbackHTTPHandler(inbox *CallbackInbox, config CallbackHTTPConfig) (http.Handler, error) {
	if inbox == nil {
		return nil, fmt.Errorf("callback HTTP handler requires an inbox")
	}
	if strings.TrimSpace(config.SecretToken) == "" {
		return nil, fmt.Errorf("callback secret path token cannot be empty")
	}
	if config.MaxBodySize <= 0 {
		config.MaxBodySize = 1 << 20
	}
	if config.AllowedIPs == nil {
		config.AllowedIPs = SafaricomCallbackIPs()
	}
	for _, ip := range config.AllowedIPs {
		if ip == nil {
			return nil, fmt.Errorf("callback IP allowlist contains an invalid address")
		}
	}
	handler := &callbackHTTPHandler{inbox: inbox, config: config}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhooks/stk/{token}", handler.receive)
	return mux, nil
}

type callbackHTTPHandler struct {
	inbox  *CallbackInbox
	config CallbackHTTPConfig
}

// SafaricomCallbackIPs is the official-first allowlist supplied in the portal
// reference pack. Re-verify against Safaricom before go-live.
func SafaricomCallbackIPs() []net.IP {
	return []net.IP{
		net.ParseIP("196.201.214.200"),
		net.ParseIP("196.201.214.206"),
		net.ParseIP("196.201.213.114"),
		net.ParseIP("196.201.214.207"),
		net.ParseIP("196.201.214.208"),
		net.ParseIP("196.201.213.44"),
		net.ParseIP("196.201.212.127"),
		net.ParseIP("196.201.212.138"),
		net.ParseIP("196.201.212.129"),
		net.ParseIP("196.201.212.136"),
		net.ParseIP("196.201.212.74"),
		net.ParseIP("196.201.212.69"),
	}
}

func (handler *callbackHTTPHandler) receive(writer http.ResponseWriter, request *http.Request) {
	if subtle.ConstantTimeCompare([]byte(request.PathValue("token")), []byte(handler.config.SecretToken)) != 1 {
		http.NotFound(writer, request)
		return
	}
	if !handler.allowedRemoteIP(request.RemoteAddr) {
		http.Error(writer, "callback source is not allowed", http.StatusForbidden)
		return
	}
	request.Body = http.MaxBytesReader(writer, request.Body, handler.config.MaxBodySize)
	raw, err := io.ReadAll(request.Body)
	if err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			http.Error(writer, "callback body is too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(writer, "invalid callback body", http.StatusBadRequest)
		}
		return
	}
	if len(raw) == 0 {
		http.Error(writer, "empty callback body", http.StatusBadRequest)
		return
	}
	if _, err := handler.inbox.Persist(raw); err != nil {
		http.Error(writer, "callback could not be durably accepted", http.StatusServiceUnavailable)
		return
	}
	if handler.config.OnAccepted != nil {
		handler.config.OnAccepted(time.Now().UTC())
	}
	writer.WriteHeader(http.StatusOK)
}

func (handler *callbackHTTPHandler) allowedRemoteIP(remoteAddr string) bool {
	if len(handler.config.AllowedIPs) == 0 {
		return true
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, allowed := range handler.config.AllowedIPs {
		if ip.Equal(allowed) {
			return true
		}
	}
	return false
}
