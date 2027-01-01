package payment

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const paymentListPageSize = 20
const stuckThreshold = 10 * time.Minute

type paymentListResponse struct {
	Items      []paymentView `json:"items"`
	NextCursor *string       `json:"next_cursor"`
	Total      int           `json:"total"`
}

type sessionResponse struct {
	Principal string `json:"principal"`
}

type reviewQueueItem struct {
	PaymentID string    `json:"payment_id"`
	Status    Status    `json:"status"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

type replayVerificationResponse struct {
	Day                 string   `json:"day"`
	Identical           bool     `json:"identical"`
	CurrentHash         string   `json:"current_hash"`
	ReplayedHash        string   `json:"replayed_hash"`
	DivergentPaymentIDs []string `json:"divergent_payment_ids"`
}

type healthResponse struct {
	PollerStatus         string     `json:"poller_status"`
	LastCallbackReceived *time.Time `json:"last_callback_received,omitempty"`
	TokenCacheAgeSeconds *int64     `json:"token_cache_age_seconds,omitempty"`
	QueueDepth           int        `json:"queue_depth"`
	UnknownCount         int        `json:"unknown_count"`
	StuckCount           int        `json:"stuck_count"`
	ReviewQueueDepth     int        `json:"review_queue_depth"`
}

type resultCodeConfigResponse struct {
	Version string             `json:"version"`
	Codes   []resultCodePublic `json:"codes"`
}

type resultCodePublic struct {
	Code           string `json:"code"`
	Classification string `json:"classification"`
	Source         string `json:"source"`
	Verified       bool   `json:"verified"`
}

type tokenAgeProvider interface {
	TokenCacheAge() (time.Duration, bool)
}

func (handler *apiHandler) getSession(writer http.ResponseWriter, request *http.Request) {
	principal, ok := handler.authenticateRequest(writer, request)
	if !ok {
		return
	}
	writeJSON(writer, sessionResponse{Principal: principal})
}

func (handler *apiHandler) listPayments(writer http.ResponseWriter, request *http.Request) {
	if _, ok := handler.authenticateRequest(writer, request); !ok {
		return
	}
	query := request.URL.Query()
	fromTime, err := parseFilterTime(query.Get("from"), false)
	if err != nil {
		writeAPIError(writer, request, http.StatusBadRequest, "from and to must be ISO dates or timestamps")
		return
	}
	toTime, err := parseFilterTime(query.Get("to"), true)
	if err != nil {
		writeAPIError(writer, request, http.StatusBadRequest, "from and to must be ISO dates or timestamps")
		return
	}
	offset := 0
	if cursor := strings.TrimSpace(query.Get("cursor")); cursor != "" {
		parsed, err := strconv.Atoi(cursor)
		if err != nil || parsed < 0 {
			writeAPIError(writer, request, http.StatusBadRequest, "cursor must be a non-negative page offset")
			return
		}
		offset = parsed
	}
	statusFilters := splitCSV(query.Get("status"))
	search := strings.ToLower(strings.TrimSpace(query.Get("q")))

	views, err := handler.collectPaymentViews()
	if err != nil {
		writeAPIError(writer, request, http.StatusInternalServerError, "payment list could not be read")
		return
	}
	filtered := make([]paymentView, 0, len(views))
	for _, view := range views {
		if !statusMatches(view, statusFilters) {
			continue
		}
		if search != "" {
			haystack := strings.ToLower(strings.Join([]string{
				view.OrderReference,
				view.CheckoutRequestID,
				view.ReceiptNumber,
				view.ID,
			}, " "))
			if !strings.Contains(haystack, search) {
				continue
			}
		}
		if fromTime != nil && view.CreatedAt.Before(*fromTime) {
			continue
		}
		if toTime != nil && view.CreatedAt.After(*toTime) {
			continue
		}
		filtered = append(filtered, view)
	}
	sort.Slice(filtered, func(i, j int) bool {
		return filtered[i].CreatedAt.After(filtered[j].CreatedAt)
	})
	if offset > len(filtered) {
		offset = len(filtered)
	}
	end := offset + paymentListPageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	page := filtered[offset:end]
	var nextCursor *string
	if end < len(filtered) {
		value := strconv.Itoa(end)
		nextCursor = &value
	}
	writeJSON(writer, paymentListResponse{
		Items:      page,
		NextCursor: nextCursor,
		Total:      len(filtered),
	})
}

func (handler *apiHandler) getReviewQueue(writer http.ResponseWriter, request *http.Request) {
	if _, ok := handler.authenticateRequest(writer, request); !ok {
		return
	}
	views, err := handler.collectPaymentViews()
	if err != nil {
		writeAPIError(writer, request, http.StatusInternalServerError, "review queue could not be read")
		return
	}
	items := make([]reviewQueueItem, 0)
	for _, view := range views {
		if view.Status != StatusNeedsReview {
			continue
		}
		reason := view.ResultDescription
		if reason == "" {
			reason = "Payment requires operator review"
		}
		items = append(items, reviewQueueItem{
			PaymentID: view.ID,
			Status:    view.Status,
			Reason:    reason,
			CreatedAt: view.CreatedAt,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].CreatedAt.Before(items[j].CreatedAt)
	})
	writeJSON(writer, items)
}

func (handler *apiHandler) createReconciliation(writer http.ResponseWriter, request *http.Request) {
	if _, ok := handler.authenticateRequest(writer, request); !ok {
		return
	}
	if err := request.ParseMultipartForm(8 << 20); err != nil {
		writeAPIError(writer, request, http.StatusBadRequest, "reconciliation requires a CSV statement upload")
		return
	}
	file, _, err := request.FormFile("statement")
	if err != nil {
		writeAPIError(writer, request, http.StatusBadRequest, "statement CSV file is required")
		return
	}
	defer file.Close()
	layout := firstNonEmpty(request.FormValue("time_layout"), request.FormValue("time-layout"))
	if layout == "" {
		writeAPIError(writer, request, http.StatusBadRequest, "time_layout is required")
		return
	}
	timezone := firstNonEmpty(request.FormValue("timezone"), "Africa/Nairobi")
	location, err := time.LoadLocation(timezone)
	if err != nil {
		writeAPIError(writer, request, http.StatusBadRequest, "timezone must be a valid IANA name")
		return
	}
	tolerance := 5 * time.Minute
	if raw := strings.TrimSpace(request.FormValue("tolerance")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed < 0 {
			writeAPIError(writer, request, http.StatusBadRequest, "tolerance must be a duration such as 5m")
			return
		}
		tolerance = parsed
	}
	lines, err := ReadStatementCSV(file, StatementMapping{
		LineIDColumn:     request.FormValue("line_id_column"),
		ReceiptColumn:    request.FormValue("receipt_column"),
		AmountColumn:     firstNonEmpty(request.FormValue("amount_column"), "Amount"),
		TimestampColumn:  firstNonEmpty(request.FormValue("timestamp_column"), "Date"),
		ReferenceColumn:  request.FormValue("reference_column"),
		SettlementColumn: request.FormValue("settlement_column"),
		TimestampLayouts: []string{layout},
		Location:         location,
	})
	if err != nil {
		writeAPIError(writer, request, http.StatusBadRequest, err.Error())
		return
	}
	report, err := Reconcile(handler.service.Repository, lines, tolerance, handler.service.now())
	if err != nil {
		writeAPIError(writer, request, http.StatusInternalServerError, "statement could not be reconciled")
		return
	}
	id, err := GeneratePaymentID()
	if err != nil {
		writeAPIError(writer, request, http.StatusInternalServerError, "reconciliation ID could not be generated")
		return
	}
	stored := storedReconciliation{
		ID:        "rec_" + id,
		Status:    "completed",
		CreatedAt: handler.service.now(),
		Report:    report,
	}
	handler.reportMu.Lock()
	handler.reports[stored.ID] = stored
	handler.reportMu.Unlock()
	writeJSON(writer, stored)
}

func (handler *apiHandler) getReconciliation(writer http.ResponseWriter, request *http.Request) {
	if _, ok := handler.authenticateRequest(writer, request); !ok {
		return
	}
	id := request.PathValue("id")
	handler.reportMu.Lock()
	stored, ok := handler.reports[id]
	handler.reportMu.Unlock()
	if !ok {
		writeAPIError(writer, request, http.StatusNotFound, "reconciliation not found")
		return
	}
	writeJSON(writer, stored)
}

func (handler *apiHandler) verifyReplay(writer http.ResponseWriter, request *http.Request) {
	if _, ok := handler.authenticateRequest(writer, request); !ok {
		return
	}
	dayText := strings.TrimSpace(request.URL.Query().Get("day"))
	day, err := time.Parse("2006-01-02", dayText)
	if err != nil {
		writeAPIError(writer, request, http.StatusBadRequest, "day must use YYYY-MM-DD")
		return
	}
	day = day.UTC()
	var currentParts []string
	var replayParts []string
	divergent := make([]string, 0)
	for _, paymentID := range handler.service.Repository.PaymentIDs() {
		events, err := handler.service.Repository.Events(paymentID)
		if err != nil {
			writeAPIError(writer, request, http.StatusInternalServerError, "replay verification failed")
			return
		}
		inDay := false
		for _, event := range events {
			at := event.RecordedAt.UTC()
			if at.Year() == day.Year() && at.YearDay() == day.YearDay() {
				inDay = true
				break
			}
		}
		if !inDay {
			continue
		}
		state, err := handler.service.Repository.State(paymentID)
		if err != nil {
			writeAPIError(writer, request, http.StatusInternalServerError, "replay verification failed")
			return
		}
		replayed, err := handler.service.Repository.Replay(paymentID)
		if err != nil {
			writeAPIError(writer, request, http.StatusInternalServerError, "replay verification failed")
			return
		}
		stateHash, err := StateHash(state)
		if err != nil {
			writeAPIError(writer, request, http.StatusInternalServerError, "replay verification failed")
			return
		}
		replayHash, err := StateHash(replayed)
		if err != nil {
			writeAPIError(writer, request, http.StatusInternalServerError, "replay verification failed")
			return
		}
		currentParts = append(currentParts, paymentID+":"+stateHash)
		replayParts = append(replayParts, paymentID+":"+replayHash)
		if stateHash != replayHash {
			divergent = append(divergent, paymentID)
		}
	}
	currentHash := digestStrings(currentParts)
	replayedHash := digestStrings(replayParts)
	writeJSON(writer, replayVerificationResponse{
		Day:                 dayText,
		Identical:           len(divergent) == 0,
		CurrentHash:         currentHash,
		ReplayedHash:        replayedHash,
		DivergentPaymentIDs: divergent,
	})
}

func (handler *apiHandler) getHealth(writer http.ResponseWriter, request *http.Request) {
	if _, ok := handler.authenticateRequest(writer, request); !ok {
		return
	}
	now := handler.service.now()
	views, err := handler.collectPaymentViews()
	if err != nil {
		writeAPIError(writer, request, http.StatusInternalServerError, "health could not be calculated")
		return
	}
	unknown := 0
	stuck := 0
	review := 0
	for _, view := range views {
		switch view.Status {
		case StatusUnknown, StatusVerifying:
			unknown++
		case StatusNeedsReview:
			review++
		}
		if isStuck(view, now) {
			stuck++
		}
	}
	queueDepth := 0
	if handler.inbox != nil {
		pending, err := handler.inbox.Pending()
		if err != nil {
			writeAPIError(writer, request, http.StatusInternalServerError, "callback inbox could not be inspected")
			return
		}
		queueDepth = len(pending)
	}
	pollerStatus := "unknown"
	var lastCallback *time.Time
	if handler.health != nil {
		lastPollAt, lastPollErr, callbackAt := handler.health.Snapshot()
		if !lastPollAt.IsZero() {
			if lastPollErr != nil || now.Sub(lastPollAt) > 2*time.Minute {
				pollerStatus = "stalled"
			} else {
				pollerStatus = "running"
			}
		}
		if !callbackAt.IsZero() {
			value := callbackAt
			lastCallback = &value
		}
	}
	var tokenAge *int64
	if provider, ok := handler.service.Provider.(tokenAgeProvider); ok {
		if age, present := provider.TokenCacheAge(); present {
			seconds := int64(age / time.Second)
			tokenAge = &seconds
		}
	}
	writeJSON(writer, healthResponse{
		PollerStatus:         pollerStatus,
		LastCallbackReceived: lastCallback,
		TokenCacheAgeSeconds: tokenAge,
		QueueDepth:           queueDepth,
		UnknownCount:         unknown,
		StuckCount:           stuck,
		ReviewQueueDepth:     review,
	})
}

func (handler *apiHandler) getResultCodes(writer http.ResponseWriter, request *http.Request) {
	if _, ok := handler.authenticateRequest(writer, request); !ok {
		return
	}
	table := handler.service.Repository.ResultCodeTable()
	codes := make([]resultCodePublic, 0, len(table.Codes))
	for code, rule := range table.Codes {
		codes = append(codes, resultCodePublic{
			Code:           code,
			Classification: string(rule.Classification),
			Source:         rule.Source,
			Verified:       rule.Verified,
		})
	}
	sort.Slice(codes, func(i, j int) bool { return codes[i].Code < codes[j].Code })
	writeJSON(writer, resultCodeConfigResponse{Version: table.Version, Codes: codes})
}

func (handler *apiHandler) collectPaymentViews() ([]paymentView, error) {
	ids := handler.service.Repository.PaymentIDs()
	views := make([]paymentView, 0, len(ids))
	for _, paymentID := range ids {
		state, err := handler.service.Repository.State(paymentID)
		if err != nil {
			return nil, err
		}
		view, err := handler.paymentView(state)
		if err != nil {
			return nil, err
		}
		views = append(views, view)
	}
	return views, nil
}

func statusMatches(view paymentView, filters []string) bool {
	if len(filters) == 0 {
		return true
	}
	derived := string(view.Status)
	if view.Status == StatusFailed && view.ResultCode == "1032" {
		derived = "cancelled_by_user"
	}
	for _, filter := range filters {
		if filter == derived || filter == string(view.Status) {
			return true
		}
	}
	return false
}

func isStuck(view paymentView, now time.Time) bool {
	switch view.Status {
	case StatusPending, StatusPushRequested, StatusUnknown, StatusVerifying:
	default:
		return false
	}
	if view.CreatedAt.IsZero() {
		return false
	}
	return now.Sub(view.CreatedAt) >= stuckThreshold
}

func parseFilterTime(value string, endOfDay bool) (*time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if len(value) == 10 {
		layout := "2006-01-02"
		location, err := time.LoadLocation("Africa/Nairobi")
		if err != nil {
			return nil, err
		}
		parsed, err := time.ParseInLocation(layout, value, location)
		if err != nil {
			return nil, err
		}
		if endOfDay {
			parsed = parsed.Add(24*time.Hour - time.Nanosecond)
		}
		utc := parsed.UTC()
		return &utc, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, value)
	}
	if err != nil {
		return nil, err
	}
	utc := parsed.UTC()
	return &utc, nil
}

func splitCSV(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	filters := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			filters = append(filters, trimmed)
		}
	}
	return filters
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func digestStrings(parts []string) string {
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}
