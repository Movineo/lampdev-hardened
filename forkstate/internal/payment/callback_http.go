package payment

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
)

type CallbackHTTPConfig struct {
	SecretToken string
	AllowedIPs  []net.IP
	MaxBodySize int64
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
