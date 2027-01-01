package main

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Movineo/forkstate/internal/payment"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		printUsage(stdout)
		return nil
	}
	switch args[0] {
	case "demo":
		if len(args) != 1 {
			return fmt.Errorf("demo accepts no arguments")
		}
		return payment.RunFailureModeDemo(stdout)
	case "serve":
		return runServe(args[1:], stdout, stderr)
	case "payment":
		if len(args) != 3 || args[1] != "timeline" {
			return fmt.Errorf("usage: payguard payment timeline <id>")
		}
		return withRepository(func(repository *payment.Repository) error {
			return printTimeline(stdout, repository, args[2])
		})
	case "replay":
		return runReplay(args[1:], stdout, stderr)
	case "reconcile":
		return runReconcile(args[1:], stdout, stderr)
	case "doctor":
		return runDoctor(args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runReplay(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("replay", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dayText := flags.String("day", "", "UTC event date to replay (YYYY-MM-DD)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *dayText == "" {
		return fmt.Errorf("usage: payguard replay --day YYYY-MM-DD")
	}
	day, err := time.Parse("2006-01-02", *dayText)
	if err != nil {
		return fmt.Errorf("invalid replay day %q: use YYYY-MM-DD", *dayText)
	}
	day = day.UTC()
	return withRepository(func(repository *payment.Repository) error {
		count := 0
		for _, paymentID := range repository.PaymentIDs() {
			events, err := repository.Events(paymentID)
			if err != nil {
				return err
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
			if err := repository.VerifyHistory(paymentID); err != nil {
				return fmt.Errorf("verify payment %s history: %w", paymentID, err)
			}
			state, err := repository.State(paymentID)
			if err != nil {
				return err
			}
			replayed, err := repository.Replay(paymentID)
			if err != nil {
				return err
			}
			stateHash, err := payment.StateHash(state)
			if err != nil {
				return err
			}
			replayHash, err := payment.StateHash(replayed)
			if err != nil {
				return err
			}
			historyHash, err := payment.HistoryHash(events)
			if err != nil {
				return err
			}
			if stateHash != replayHash {
				return fmt.Errorf("payment %s replay state hash mismatch", paymentID)
			}
			if _, err := fmt.Fprintf(stdout, "%s state_hash=%s history_hash=%s replay_matches=true\n", paymentID, stateHash, historyHash); err != nil {
				return err
			}
			count++
		}
		if count == 0 {
			_, err := fmt.Fprintf(stdout, "no payments had events on %s\n", *dayText)
			return err
		}
		return nil
	})
}

func runReconcile(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("reconcile", flag.ContinueOnError)
	flags.SetOutput(stderr)
	statementPath := flags.String("statement", "", "statement CSV path")
	format := flags.String("format", "json", "report format: json or csv")
	tolerance := flags.Duration("tolerance", 5*time.Minute, "amount/reference timestamp tolerance")
	lineID := flags.String("line-id-column", "", "statement line ID header")
	receipt := flags.String("receipt-column", "", "receipt number header")
	amount := flags.String("amount-column", "", "whole-KSh amount header")
	timestamp := flags.String("timestamp-column", "", "transaction timestamp header")
	reference := flags.String("reference-column", "", "order/account reference header")
	settlement := flags.String("settlement-column", "", "settlement date header")
	timezone := flags.String("timezone", "UTC", "IANA timezone for timestamps without offsets")
	layouts := stringList{}
	flags.Var(&layouts, "time-layout", "Go time layout (repeat for alternatives)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *statementPath == "" ||
		*amount == "" || *timestamp == "" || len(layouts) == 0 {
		return fmt.Errorf("usage: payguard reconcile --statement file.csv --amount-column Amount --timestamp-column Date --time-layout '2006-01-02 15:04:05'")
	}
	if *format != "json" && *format != "csv" {
		return fmt.Errorf("report format must be json or csv")
	}
	location, err := time.LoadLocation(*timezone)
	if err != nil {
		return fmt.Errorf("load statement timezone: %w", err)
	}
	statement, err := os.Open(*statementPath)
	if err != nil {
		return fmt.Errorf("open statement CSV: %w", err)
	}
	lines, err := payment.ReadStatementCSV(statement, payment.StatementMapping{
		LineIDColumn:     *lineID,
		ReceiptColumn:    *receipt,
		AmountColumn:     *amount,
		TimestampColumn:  *timestamp,
		ReferenceColumn:  *reference,
		SettlementColumn: *settlement,
		TimestampLayouts: layouts,
		Location:         location,
	})
	closeErr := statement.Close()
	if err := errors.Join(err, closeErr); err != nil {
		return err
	}
	return withRepository(func(repository *payment.Repository) error {
		report, err := payment.Reconcile(repository, lines, *tolerance, time.Now().UTC())
		if err != nil {
			return err
		}
		if *format == "csv" {
			return report.WriteCSV(stdout)
		}
		return report.WriteJSON(stdout)
	})
}

func runDoctor(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	flags.SetOutput(stderr)
	threshold := flags.Duration("pending-for", 15*time.Minute, "flag active payments older than this duration")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *threshold <= 0 {
		return fmt.Errorf("usage: payguard doctor --pending-for 15m")
	}
	now := time.Now().UTC()
	return withRepository(func(repository *payment.Repository) error {
		flagged := 0
		for _, paymentID := range repository.PaymentIDs() {
			state, err := repository.State(paymentID)
			if err != nil {
				return err
			}
			if state.Status == payment.StatusConfirmed || state.Status == payment.StatusFailed ||
				state.Status == payment.StatusNeedsReview || state.Status == payment.StatusIntentCreated {
				continue
			}
			events, err := repository.Events(paymentID)
			if err != nil {
				return err
			}
			startedAt := time.Time{}
			for _, event := range events {
				if event.Type == payment.EventStkPushRequested {
					startedAt = event.RecordedAt
					break
				}
			}
			if startedAt.IsZero() || now.Sub(startedAt) < *threshold {
				continue
			}
			if _, err := fmt.Fprintf(stdout, "pending_too_long payment_id=%s status=%s since=%s\n",
				paymentID, state.Status, startedAt.UTC().Format(time.RFC3339)); err != nil {
				return err
			}
			flagged++
		}
		if flagged == 0 {
			_, err := fmt.Fprintln(stdout, "no payments pending beyond the configured threshold")
			return err
		}
		return nil
	})
}

func printTimeline(writer io.Writer, repository *payment.Repository, paymentID string) error {
	state, err := repository.State(paymentID)
	if err != nil {
		return err
	}
	events, err := repository.Events(paymentID)
	if err != nil {
		return err
	}
	if err := repository.VerifyHistory(paymentID); err != nil {
		return err
	}
	stateHash, err := payment.StateHash(state)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(writer, "payment_id=%s status=%s amount_kes=%d order_reference=%s receipt=%s state_hash=%s\n",
		state.PaymentID, state.Status, state.AmountKES, state.OrderReference, state.ReceiptNumber, stateHash); err != nil {
		return err
	}
	for _, event := range events {
		var payload map[string]any
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return err
		}
		delete(payload, "msisdn_hash")
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(writer, "%02d %s %s %s\n",
			event.Sequence, event.RecordedAt.UTC().Format(time.RFC3339Nano), event.Type, encoded); err != nil {
			return err
		}
	}
	return nil
}

func withRepository(run func(*payment.Repository) error) error {
	dataDirectory := strings.TrimSpace(os.Getenv("PAYGUARD_DATA_DIR"))
	rulesPath := strings.TrimSpace(os.Getenv("PAYGUARD_RESULT_CODES"))
	if dataDirectory == "" || rulesPath == "" {
		return fmt.Errorf("set PAYGUARD_DATA_DIR and PAYGUARD_RESULT_CODES")
	}
	rulesFile, err := os.Open(rulesPath)
	if err != nil {
		return fmt.Errorf("open result-code configuration: %w", err)
	}
	table, loadErr := payment.LoadResultCodeTable(rulesFile)
	closeErr := rulesFile.Close()
	if err := errors.Join(loadErr, closeErr); err != nil {
		return err
	}
	repository, err := payment.OpenRepository(dataDirectory, table)
	if err != nil {
		return err
	}
	runErr := run(repository)
	closeErr = repository.Close()
	return errors.Join(runErr, closeErr)
}

type stringList []string

func (values *stringList) String() string {
	return strings.Join(*values, ",")
}

func (values *stringList) Set(value string) error {
	*values = append(*values, value)
	return nil
}

func printUsage(writer io.Writer) {
	fmt.Fprintln(writer, "payguard commands:")
	fmt.Fprintln(writer, "  payment timeline <id>")
	fmt.Fprintln(writer, "  replay --day YYYY-MM-DD")
	fmt.Fprintln(writer, "  reconcile --statement file.csv [mapping flags]")
	fmt.Fprintln(writer, "  doctor [--pending-for 15m]")
	fmt.Fprintln(writer, "  demo")
	fmt.Fprintln(writer, "  serve")
	fmt.Fprintln(writer, "Persistent commands read PAYGUARD_DATA_DIR and PAYGUARD_RESULT_CODES.")
}

func runServe(args []string, stdout, stderr io.Writer) (returnErr error) {
	if len(args) != 0 {
		return fmt.Errorf("serve accepts no arguments")
	}
	secretsDirectory := strings.TrimSpace(os.Getenv("PAYGUARD_SECRETS_DIR"))
	if secretsDirectory == "" {
		secretsDirectory = "/run/secrets"
	}
	readSecret := func(name string) (string, error) {
		data, err := os.ReadFile(filepath.Join(secretsDirectory, name))
		if err != nil {
			return "", fmt.Errorf("read secret %s: %w", name, err)
		}
		value := strings.TrimSpace(string(data))
		if value == "" {
			return "", fmt.Errorf("secret %s is empty", name)
		}
		return value, nil
	}
	key, err := readSecret("daraja-consumer-key")
	if err != nil {
		return err
	}
	secret, err := readSecret("daraja-consumer-secret")
	if err != nil {
		return err
	}
	passkey, err := readSecret("daraja-passkey")
	if err != nil {
		return err
	}

	dataDirectory := strings.TrimSpace(os.Getenv("PAYGUARD_DATA_DIR"))
	rulesPath := strings.TrimSpace(os.Getenv("PAYGUARD_RESULT_CODES"))
	if dataDirectory == "" || rulesPath == "" {
		return fmt.Errorf("set PAYGUARD_DATA_DIR and PAYGUARD_RESULT_CODES")
	}
	rulesFile, err := os.Open(rulesPath)
	if err != nil {
		return fmt.Errorf("open result-code configuration: %w", err)
	}
	table, err := payment.LoadResultCodeTable(rulesFile)
	closeErr := rulesFile.Close()
	if err := errors.Join(err, closeErr); err != nil {
		return err
	}
	repository, err := payment.OpenRepository(dataDirectory, table)
	if err != nil {
		return err
	}
	defer func() {
		if err := repository.Close(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close payment repository: %w", err))
		}
	}()

	var environment payment.DarajaEnvironment
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DARAJA_ENVIRONMENT"))) {
	case "sandbox":
		environment = payment.DarajaSandbox
	case "production":
		environment = payment.DarajaProduction
	default:
		return fmt.Errorf("DARAJA_ENVIRONMENT must be explicitly set to sandbox or production")
	}
	baseURL := strings.TrimSpace(os.Getenv("DARAJA_BASE_URL"))
	if baseURL != "" {
		parsedBaseURL, err := url.ParseRequestURI(baseURL)
		if err != nil || parsedBaseURL.Scheme != "https" ||
			parsedBaseURL.Hostname() == "" || parsedBaseURL.User != nil ||
			parsedBaseURL.Path != "" && parsedBaseURL.Path != "/" ||
			parsedBaseURL.RawQuery != "" || parsedBaseURL.Fragment != "" {
			return fmt.Errorf("DARAJA_BASE_URL must be an HTTPS URL without user information")
		}
	}
	provider, err := payment.NewDarajaClient(payment.DarajaConfig{
		Environment:       environment,
		ConsumerKey:       key,
		ConsumerSecret:    secret,
		Passkey:           passkey,
		BusinessShortCode: strings.TrimSpace(os.Getenv("DARAJA_BUSINESS_SHORTCODE")),
		TransactionType:   strings.TrimSpace(os.Getenv("DARAJA_TRANSACTION_TYPE")),
		AccountReference:  strings.TrimSpace(os.Getenv("DARAJA_ACCOUNT_REFERENCE")),
		TransactionDesc:   strings.TrimSpace(os.Getenv("DARAJA_TRANSACTION_DESC")),
		BaseURL:           baseURL,
	})
	if err != nil {
		return err
	}
	callbackToken, err := readSecret("payguard-callback-token")
	if err != nil {
		return err
	}
	if !isHexToken(callbackToken) {
		return fmt.Errorf("payguard callback token must be 64 hexadecimal characters")
	}
	callbackURL := strings.TrimSpace(os.Getenv("PAYGUARD_CALLBACK_URL"))
	parsedCallbackURL, err := url.ParseRequestURI(callbackURL)
	if err != nil || parsedCallbackURL.Scheme != "https" ||
		parsedCallbackURL.Hostname() == "" || parsedCallbackURL.User != nil ||
		parsedCallbackURL.RawQuery != "" || parsedCallbackURL.Fragment != "" ||
		parsedCallbackURL.Path != "/webhooks/stk/"+callbackToken {
		return fmt.Errorf("PAYGUARD_CALLBACK_URL must be HTTPS and end with the configured callback token path")
	}
	msisdnHMACKey, err := readSecret("payguard-msisdn-hmac-key")
	if err != nil {
		return err
	}
	hmacKey := []byte(msisdnHMACKey)
	if len(hmacKey) < 32 {
		return fmt.Errorf("payguard MSISDN HMAC key must contain at least 32 bytes")
	}
	callbackInboxKeyText, err := readSecret("payguard-encryption-key")
	if err != nil {
		return err
	}
	callbackInboxKey, err := base64.StdEncoding.DecodeString(callbackInboxKeyText)
	if err != nil || len(callbackInboxKey) != 32 {
		return fmt.Errorf("payguard callback encryption key must be base64 encoding exactly 32 bytes")
	}
	inbox, err := payment.OpenCallbackInbox(filepath.Join(dataDirectory, "callback-inbox"), callbackInboxKey)
	if err != nil {
		return err
	}
	service := &payment.PaymentService{
		Repository:    repository,
		Provider:      provider,
		MSISDNHMACKey: hmacKey,
		CallbackURL:   callbackURL,
	}
	health := &payment.RuntimeHealth{}
	bearerToken, err := readSecret("payguard-api-bearer-token")
	if err != nil {
		return err
	}
	if len(bearerToken) < 32 {
		return fmt.Errorf("Payguard API bearer token must contain at least 32 bytes")
	}
	operatorPrincipal := strings.TrimSpace(os.Getenv("PAYGUARD_OPERATOR_PRINCIPAL"))
	if operatorPrincipal == "" {
		return fmt.Errorf("PAYGUARD_OPERATOR_PRINCIPAL must identify the configured API operator")
	}
	apiHandler, err := payment.NewAPIHandler(service, payment.APIHandlerConfig{
		Inbox:  inbox,
		Health: health,
		Authenticate: func(request *http.Request) (string, error) {
			authorization := strings.TrimSpace(request.Header.Get("Authorization"))
			const prefix = "Bearer "
			if !strings.HasPrefix(authorization, prefix) ||
				subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(authorization, prefix)), []byte(bearerToken)) != 1 {
				return "", fmt.Errorf("bearer authentication failed")
			}
			return operatorPrincipal, nil
		},
	})
	if err != nil {
		return err
	}
	callbackConfig := payment.CallbackHTTPConfig{
		SecretToken: callbackToken,
		OnAccepted:  health.RecordCallback,
	}
	if raw := strings.TrimSpace(os.Getenv("PAYGUARD_CALLBACK_DISABLE_IP_FILTER")); raw != "" {
		disableIPFilter, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("PAYGUARD_CALLBACK_DISABLE_IP_FILTER must be true or false")
		}
		if disableIPFilter {
			callbackConfig.AllowedIPs = []net.IP{}
			slog.Warn("callback source IP filtering disabled; callback data still requires independent verification")
		}
	}

	callbackHandler, err := payment.NewCallbackHTTPHandler(inbox, callbackConfig)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/", apiHandler)
	mux.Handle("/webhooks/", callbackHandler)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		processor := &payment.CallbackProcessor{Repository: repository, Inbox: inbox, MSISDNHMACKey: hmacKey}
		if err := processor.Run(ctx, 5*time.Second, func(err error) { slog.Error("process callbacks", "error", err) }); err != nil {
			slog.Error("callback processor stopped", "error", err)
		}
	}()
	go func() {
		defer workers.Done()
		poller := &payment.Poller{
			Service:      service,
			Health:       health,
			InitialDelay: 10 * time.Second,
			BaseBackoff:  15 * time.Second,
			MaxBackoff:   2 * time.Minute,
			FinalWindow:  15 * time.Minute,
		}
		if err := poller.Run(ctx, 5*time.Second, func(err error) {
			slog.Error("poll payments", "error", err)
		}); err != nil {
			slog.Error("payment poller stopped", "error", err)
		}
	}()

	address := strings.TrimSpace(os.Getenv("PAYGUARD_LISTEN_ADDR"))
	if address == "" {
		address = ":8080"
	}
	slog.Info("starting payguard service", "address", address)
	server := &http.Server{
		Addr:              address,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	serveError := make(chan error, 1)
	go func() {
		serveError <- server.ListenAndServe()
	}()
	select {
	case err := <-serveError:
		cancel()
		workers.Wait()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve Payguard HTTP: %w", err)
	case <-ctx.Done():
		shutdownContext, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer shutdownCancel()
		shutdownErr := server.Shutdown(shutdownContext)
		cancel()
		workers.Wait()
		if shutdownErr != nil {
			_ = server.Close()
			return fmt.Errorf("shut down Payguard HTTP: %w", shutdownErr)
		}
		if err := <-serveError; !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve Payguard HTTP during shutdown: %w", err)
		}
		return nil
	}
}

func isHexToken(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, char := range value {
		if !(char >= '0' && char <= '9') &&
			!(char >= 'a' && char <= 'f') &&
			!(char >= 'A' && char <= 'F') {
			return false
		}
	}
	return true
}
