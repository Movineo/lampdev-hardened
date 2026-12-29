package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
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
	fmt.Fprintln(writer, "Persistent commands read PAYGUARD_DATA_DIR and PAYGUARD_RESULT_CODES.")
}
