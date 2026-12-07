package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func testRules() Rules {
	return Rules{
		SchemaVersion:            1,
		AnnualLoanRatesBPS:       []int64{1200, 1050, 900},
		AnnualOperatingCostCents: 25_000_000,
		ReserveAllocationBPS:     1000,
		DividendRateCeilingBPS:   1500,
	}
}

func TestSyntheticDatasetIsDeterministicAndValid(t *testing.T) {
	first := generateSyntheticDataset(20261207)
	second := generateSyntheticDataset(20261207)
	if !reflect.DeepEqual(first, second) {
		t.Fatal("same seed produced different synthetic data")
	}
	if len(first.MemberIDs) != syntheticMemberCount {
		t.Fatalf("members = %d, want %d", len(first.MemberIDs), syntheticMemberCount)
	}
	if err := validateDataset(first); err != nil {
		t.Fatalf("generated dataset is invalid: %v", err)
	}
}

func TestRateScenariosReplaySameHistoryAndChangeOutcomes(t *testing.T) {
	dataset := generateSyntheticDataset(20261207)
	rules := testRules()
	if err := rules.Validate(); err != nil {
		t.Fatal(err)
	}

	results := make([]ScenarioResult, len(rules.AnnualLoanRatesBPS))
	for index, rate := range rules.AnnualLoanRatesBPS {
		result, err := evaluateScenario(dataset, rules, rate)
		if err != nil {
			t.Fatal(err)
		}
		results[index] = result
	}

	if !(results[0].InterestIncomeCents > results[1].InterestIncomeCents &&
		results[1].InterestIncomeCents > results[2].InterestIncomeCents) {
		t.Fatalf("interest income did not follow configured rates: %#v", results)
	}
	if !(results[0].SurplusCents > results[1].SurplusCents &&
		results[1].SurplusCents > results[2].SurplusCents) {
		t.Fatalf("surplus did not follow configured rates: %#v", results)
	}
	for _, result := range results[1:] {
		if result.ContributionBaseCents != results[0].ContributionBaseCents ||
			result.TotalLoansDisbursedCents != results[0].TotalLoansDisbursedCents ||
			result.PrincipalRepaidCents != results[0].PrincipalRepaidCents {
			t.Fatal("scenario changed event-history totals rather than only the rate rule")
		}
	}
	if results[0].MaximumDividendRateBPS > rules.DividendRateCeilingBPS {
		t.Fatalf("maximum dividend rate %d exceeded configured demo ceiling", results[0].MaximumDividendRateBPS)
	}

	report, err := renderReport(dataset, rules, results)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"Synthetic 12-month illustration",
		"not accounting advice",
		"KSh ",
		"12.00%",
		"10.50%",
		"9.00%",
		"regulator's limit",
	} {
		if !bytes.Contains(report, []byte(text)) {
			t.Errorf("report does not contain %q", text)
		}
	}
}

func TestApplyDoesNotMutatePriorStateAndRejectsOverRepayment(t *testing.T) {
	machine := ScenarioMachine{
		AnnualLoanRateBPS: 1200,
		MemberIDs:         map[string]struct{}{"M001": {}},
	}
	initial := machine.InitialState()
	disbursed, err := machine.Apply(initial, ScenarioEvent{
		Month: 1, Type: "loan_disbursement", MemberID: "M001", LoanID: "L001", AmountCents: 10000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(initial.Loans) != 0 {
		t.Fatal("applying event mutated prior state")
	}
	_, err = machine.Apply(disbursed, ScenarioEvent{
		Month: 2, Type: "loan_repayment", MemberID: "M001", LoanID: "L001", AmountCents: 10001,
	})
	if err == nil {
		t.Fatal("expected repayment above outstanding principal to fail")
	}
}

func TestDatasetRejectsSequenceAndMissingAccrual(t *testing.T) {
	dataset := generateSyntheticDataset(1)
	dataset.Events[0].Sequence = 0
	if err := validateDataset(dataset); err == nil || !strings.Contains(err.Error(), "sequence") {
		t.Fatalf("expected sequence error, got %v", err)
	}

	dataset = generateSyntheticDataset(1)
	dataset.Events = dataset.Events[:len(dataset.Events)-1]
	if err := validateDataset(dataset); err == nil || !strings.Contains(err.Error(), "interest accrual") {
		t.Fatalf("expected missing monthly accrual error, got %v", err)
	}

	dataset = generateSyntheticDataset(1)
	dataset.Synthetic = false
	if err := validateDataset(dataset); err == nil || !strings.Contains(err.Error(), "synthetic") {
		t.Fatalf("expected non-synthetic dataset error, got %v", err)
	}
}

func TestRulesRejectUnrealisticRatesAndInvalidAllocation(t *testing.T) {
	rules := testRules()
	rules.AnnualLoanRatesBPS[0] = 10001
	if err := rules.Validate(); err == nil {
		t.Fatal("expected annual rate above 100% to fail validation")
	}
	rules = testRules()
	rules.ReserveAllocationBPS = 10001
	if err := rules.Validate(); err == nil {
		t.Fatal("expected reserve allocation above 100% to fail validation")
	}
}

func TestDividendRateUsesSurplusFloorAndDemoCeiling(t *testing.T) {
	dataset := generateSyntheticDataset(20261207)
	rules := testRules()
	rules.DividendRateCeilingBPS = 50
	result, err := evaluateScenario(dataset, rules, 1200)
	if err != nil {
		t.Fatal(err)
	}
	if result.AffordableDividendRateBPS <= rules.DividendRateCeilingBPS {
		t.Fatalf("test input did not exceed the dividend ceiling: %#v", result)
	}
	if result.MaximumDividendRateBPS != rules.DividendRateCeilingBPS {
		t.Fatalf("maximum rate = %d, want demo ceiling %d", result.MaximumDividendRateBPS, rules.DividendRateCeilingBPS)
	}

	rules.AnnualOperatingCostCents = 1_000_000_000
	result, err = evaluateScenario(dataset, rules, 900)
	if err != nil {
		t.Fatal(err)
	}
	if result.SurplusCents >= 0 || result.MaximumDividendRateBPS != 0 {
		t.Fatalf("negative surplus should not produce a dividend rate: %#v", result)
	}
}

func TestValidatePathsRejectsCollisions(t *testing.T) {
	if err := validatePaths("data.json", "rules.json", "data.json"); err == nil {
		t.Fatal("expected identical data and report paths to fail")
	}
}
