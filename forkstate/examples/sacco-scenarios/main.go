package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run() error {
	flags := flag.NewFlagSet("sacco-scenarios", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	generate := flags.Bool("generate", false, "generate a deterministic synthetic dataset before analysis")
	dataPath := flags.String("data", "sacco-synthetic.json", "dataset JSON path")
	rulesPath := flags.String("rules", "examples/sacco-scenarios/rules.json", "scenario rules JSON path")
	reportPath := flags.String("report", "sacco-scenario-report.html", "HTML report output path")
	seed := flags.Int64("seed", 20261207, "synthetic dataset random seed")
	if err := flags.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %v", flags.Args())
	}
	if err := validatePaths(*dataPath, *rulesPath, *reportPath); err != nil {
		return err
	}

	rules, err := loadJSON[Rules](*rulesPath)
	if err != nil {
		return fmt.Errorf("load rules: %w", err)
	}
	if err := rules.Validate(); err != nil {
		return fmt.Errorf("validate rules: %w", err)
	}

	var dataset Dataset
	if *generate {
		dataset = generateSyntheticDataset(*seed)
		if err := validateDataset(dataset); err != nil {
			return fmt.Errorf("generated dataset is invalid: %w", err)
		}
		if err := writeJSON(*dataPath, dataset); err != nil {
			return fmt.Errorf("write generated dataset: %w", err)
		}
	} else {
		dataset, err = loadJSON[Dataset](*dataPath)
		if err != nil {
			return fmt.Errorf("load dataset: %w", err)
		}
	}
	if err := validateDataset(dataset); err != nil {
		return fmt.Errorf("validate dataset: %w", err)
	}

	results := make([]ScenarioResult, 0, len(rules.AnnualLoanRatesBPS))
	for _, rate := range rules.AnnualLoanRatesBPS {
		result, err := evaluateScenario(dataset, rules, rate)
		if err != nil {
			return fmt.Errorf("evaluate scenario: %w", err)
		}
		results = append(results, result)
	}
	report, err := renderReport(dataset, rules, results)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*reportPath, report, 0644); err != nil {
		return fmt.Errorf("write report: %w", err)
	}

	fmt.Printf("Analysed %d synthetic members and %d events across %d rate scenarios.\n",
		len(dataset.MemberIDs), len(dataset.Events), len(results))
	for _, result := range results {
		fmt.Printf("%s loan rate: interest income %s; surplus %s; maximum demo dividend rate %s\n",
			formatRate(result.AnnualLoanRateBPS),
			formatMoney(result.InterestIncomeCents),
			formatMoney(result.SurplusCents),
			formatRate(result.MaximumDividendRateBPS),
		)
	}
	fmt.Printf("HTML report: %s\n", *reportPath)
	fmt.Println("Synthetic illustration only; assumptions and exclusions are stated in the report.")
	return nil
}

func loadJSON[T any](path string) (T, error) {
	var value T
	file, err := os.Open(path)
	if err != nil {
		return value, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return value, err
	}
	const maxJSONInputBytes = 64 * 1024 * 1024
	if info.Size() > maxJSONInputBytes {
		return value, fmt.Errorf("JSON input exceeds %d bytes", maxJSONInputBytes)
	}

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return value, fmt.Errorf("contains multiple JSON values")
		}
		return value, fmt.Errorf("invalid trailing JSON: %w", err)
	}
	return value, nil
}

func validatePaths(dataPath, rulesPath, reportPath string) error {
	paths := []string{dataPath, rulesPath, reportPath}
	absolute := make([]string, len(paths))
	for index, path := range paths {
		resolved, err := filepath.Abs(path)
		if err != nil {
			return fmt.Errorf("resolve output path: %w", err)
		}
		absolute[index] = filepath.Clean(resolved)
	}
	for first := range absolute {
		for second := first + 1; second < len(absolute); second++ {
			if absolute[first] == absolute[second] {
				return fmt.Errorf("data, rules, and report paths must be different")
			}
			firstInfo, firstErr := os.Stat(absolute[first])
			secondInfo, secondErr := os.Stat(absolute[second])
			if firstErr == nil && secondErr == nil && os.SameFile(firstInfo, secondInfo) {
				return fmt.Errorf("data, rules, and report paths must not reference the same file")
			}
		}
	}
	return nil
}

func writeJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return nil
}
