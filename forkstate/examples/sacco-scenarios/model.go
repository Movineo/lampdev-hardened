package main

import (
	"fmt"
	"math/big"

	"github.com/Movineo/forkstate"
)

const (
	datasetSchemaVersion = 1
	monthCount           = 12
	maxDatasetEvents     = 100000
	maxDatasetMembers    = 10000
	maxEventAmountCents  = int64(1_000_000_000_000)
	maxAnnualRateBPS     = int64(10000)
)

type Rules struct {
	SchemaVersion            int     `json:"schema_version"`
	AnnualLoanRatesBPS       []int64 `json:"annual_loan_rates_bps"`
	AnnualOperatingCostCents int64   `json:"annual_operating_cost_cents"`
	ReserveAllocationBPS     int64   `json:"reserve_allocation_bps"`
	DividendRateCeilingBPS   int64   `json:"dividend_rate_ceiling_bps"`
}

func (rules Rules) Validate() error {
	if rules.SchemaVersion != 1 {
		return fmt.Errorf("unsupported rules schema version %d", rules.SchemaVersion)
	}
	if len(rules.AnnualLoanRatesBPS) == 0 {
		return fmt.Errorf("at least one annual loan rate is required")
	}
	seenRates := make(map[int64]struct{}, len(rules.AnnualLoanRatesBPS))
	for _, rate := range rules.AnnualLoanRatesBPS {
		if rate < 0 || rate > maxAnnualRateBPS {
			return fmt.Errorf("annual loan rate %d bps is outside 0..%d", rate, maxAnnualRateBPS)
		}
		if _, ok := seenRates[rate]; ok {
			return fmt.Errorf("duplicate annual loan rate %d bps", rate)
		}
		seenRates[rate] = struct{}{}
	}
	if rules.AnnualOperatingCostCents < 0 || rules.AnnualOperatingCostCents > maxEventAmountCents {
		return fmt.Errorf("annual operating costs are outside the supported range")
	}
	if rules.ReserveAllocationBPS < 0 || rules.ReserveAllocationBPS > 10000 {
		return fmt.Errorf("reserve allocation must be between 0 and 10000 bps")
	}
	if rules.DividendRateCeilingBPS < 0 || rules.DividendRateCeilingBPS > 10000 {
		return fmt.Errorf("dividend rate ceiling must be between 0 and 10000 bps")
	}
	return nil
}

type Dataset struct {
	SchemaVersion int             `json:"schema_version"`
	Seed          int64           `json:"seed"`
	Synthetic     bool            `json:"synthetic"`
	MemberIDs     []string        `json:"member_ids"`
	Months        int             `json:"months"`
	Events        []ScenarioEvent `json:"events"`
}

type ScenarioEvent struct {
	Sequence    uint64 `json:"sequence"`
	Month       int    `json:"month"`
	Type        string `json:"type"`
	MemberID    string `json:"member_id,omitempty"`
	LoanID      string `json:"loan_id,omitempty"`
	AmountCents int64  `json:"amount_cents,omitempty"`
}

type Loan struct {
	MemberID         string
	OutstandingCents int64
}

type ScenarioState struct {
	CurrentMonth              int
	MonthClosed               bool
	ContributionsByMember     map[string]int64
	Loans                     map[string]Loan
	ContributionBaseCents     int64
	TotalLoansDisbursedCents  int64
	PrincipalRepaidCents      int64
	OutstandingPrincipalCents int64
	InterestIncomeCents       int64
}

type ScenarioMachine struct {
	AnnualLoanRateBPS int64
	MemberIDs         map[string]struct{}
}

func (machine ScenarioMachine) InitialState() ScenarioState {
	members := make(map[string]struct{}, len(machine.MemberIDs))
	for memberID := range machine.MemberIDs {
		members[memberID] = struct{}{}
	}
	return ScenarioState{
		ContributionsByMember: make(map[string]int64, len(members)),
		Loans:                 make(map[string]Loan),
	}
}

func (machine ScenarioMachine) Apply(state ScenarioState, event ScenarioEvent) (ScenarioState, error) {
	if event.Month < 1 || event.Month > monthCount {
		return ScenarioState{}, fmt.Errorf("month %d is outside 1..%d", event.Month, monthCount)
	}
	if event.Month < state.CurrentMonth {
		return ScenarioState{}, fmt.Errorf("event month %d precedes current month %d", event.Month, state.CurrentMonth)
	}
	if event.Month == state.CurrentMonth && state.MonthClosed {
		return ScenarioState{}, fmt.Errorf("event follows month %d interest accrual", event.Month)
	}
	if event.Month > state.CurrentMonth {
		state = cloneScenarioState(state)
		state.CurrentMonth = event.Month
		state.MonthClosed = false
	} else {
		state = cloneScenarioState(state)
	}

	switch event.Type {
	case "contribution":
		if err := machine.validateMemberEvent(event); err != nil {
			return ScenarioState{}, err
		}
		if event.LoanID != "" {
			return ScenarioState{}, fmt.Errorf("contribution must not specify a loan ID")
		}
		if err := validatePositiveAmount(event.AmountCents); err != nil {
			return ScenarioState{}, err
		}
		state.ContributionsByMember[event.MemberID] += event.AmountCents
		state.ContributionBaseCents += event.AmountCents

	case "loan_disbursement":
		if err := machine.validateMemberEvent(event); err != nil {
			return ScenarioState{}, err
		}
		if err := validatePositiveAmount(event.AmountCents); err != nil {
			return ScenarioState{}, err
		}
		if event.LoanID == "" {
			return ScenarioState{}, fmt.Errorf("loan disbursement requires a loan ID")
		}
		if _, exists := state.Loans[event.LoanID]; exists {
			return ScenarioState{}, fmt.Errorf("loan %q already exists", event.LoanID)
		}
		state.Loans[event.LoanID] = Loan{
			MemberID:         event.MemberID,
			OutstandingCents: event.AmountCents,
		}
		state.TotalLoansDisbursedCents += event.AmountCents
		state.OutstandingPrincipalCents += event.AmountCents

	case "loan_repayment":
		if err := machine.validateMemberEvent(event); err != nil {
			return ScenarioState{}, err
		}
		if err := validatePositiveAmount(event.AmountCents); err != nil {
			return ScenarioState{}, err
		}
		loan, exists := state.Loans[event.LoanID]
		if !exists {
			return ScenarioState{}, fmt.Errorf("repayment references unknown loan %q", event.LoanID)
		}
		if loan.MemberID != event.MemberID {
			return ScenarioState{}, fmt.Errorf("repayment member does not own loan %q", event.LoanID)
		}
		if event.AmountCents > loan.OutstandingCents {
			return ScenarioState{}, fmt.Errorf("repayment exceeds outstanding principal for loan %q", event.LoanID)
		}
		loan.OutstandingCents -= event.AmountCents
		state.Loans[event.LoanID] = loan
		state.PrincipalRepaidCents += event.AmountCents
		state.OutstandingPrincipalCents -= event.AmountCents

	case "interest_accrual":
		if event.MemberID != "" || event.LoanID != "" || event.AmountCents != 0 {
			return ScenarioState{}, fmt.Errorf("interest accrual must not specify member, loan, or amount")
		}
		if machine.AnnualLoanRateBPS < 0 || machine.AnnualLoanRateBPS > maxAnnualRateBPS {
			return ScenarioState{}, fmt.Errorf("annual loan rate is outside the supported range")
		}
		if state.CurrentMonth == event.Month && state.MonthClosed {
			return ScenarioState{}, fmt.Errorf("month %d already accrued", event.Month)
		}
		for _, loan := range state.Loans {
			interest := mulDivRound(loan.OutstandingCents, machine.AnnualLoanRateBPS, 120000)
			state.InterestIncomeCents += interest
		}
		state.MonthClosed = true

	default:
		return ScenarioState{}, fmt.Errorf("unsupported event type %q", event.Type)
	}
	return state, nil
}

func (machine ScenarioMachine) validateMemberEvent(event ScenarioEvent) error {
	if _, exists := machine.MemberIDs[event.MemberID]; !exists {
		return fmt.Errorf("unknown member %q", event.MemberID)
	}
	return nil
}

func validatePositiveAmount(amount int64) error {
	if amount <= 0 || amount > maxEventAmountCents {
		return fmt.Errorf("amount must be between 1 and %d cents", maxEventAmountCents)
	}
	return nil
}

func cloneScenarioState(state ScenarioState) ScenarioState {
	next := state
	next.ContributionsByMember = make(map[string]int64, len(state.ContributionsByMember))
	for memberID, amount := range state.ContributionsByMember {
		next.ContributionsByMember[memberID] = amount
	}
	next.Loans = make(map[string]Loan, len(state.Loans))
	for loanID, loan := range state.Loans {
		next.Loans[loanID] = loan
	}
	return next
}

func mulDivRound(value, multiplier, divisor int64) int64 {
	product := new(big.Int).Mul(big.NewInt(value), big.NewInt(multiplier))
	halfDivisor := big.NewInt(divisor / 2)
	product.Add(product, halfDivisor)
	product.Quo(product, big.NewInt(divisor))
	return product.Int64()
}

func mulDivFloor(value, multiplier, divisor int64) int64 {
	product := new(big.Int).Mul(big.NewInt(value), big.NewInt(multiplier))
	product.Quo(product, big.NewInt(divisor))
	return product.Int64()
}

type ScenarioResult struct {
	AnnualLoanRateBPS         int64
	InterestIncomeCents       int64
	OperatingCostsCents       int64
	SurplusCents              int64
	ReserveAllocationCents    int64
	DistributableSurplusCents int64
	ContributionBaseCents     int64
	AffordableDividendRateBPS int64
	MaximumDividendRateBPS    int64
	TotalLoansDisbursedCents  int64
	PrincipalRepaidCents      int64
	OutstandingPrincipalCents int64
	EventCount                int
}

func evaluateScenario(dataset Dataset, rules Rules, annualLoanRateBPS int64) (ScenarioResult, error) {
	memberIDs := make(map[string]struct{}, len(dataset.MemberIDs))
	for _, memberID := range dataset.MemberIDs {
		memberIDs[memberID] = struct{}{}
	}
	machine := ScenarioMachine{
		AnnualLoanRateBPS: annualLoanRateBPS,
		MemberIDs:         memberIDs,
	}
	state, err := forkstate.Replay(machine, dataset.Events)
	if err != nil {
		return ScenarioResult{}, fmt.Errorf("replay at %d bps: %w", annualLoanRateBPS, err)
	}
	surplus := state.InterestIncomeCents - rules.AnnualOperatingCostCents
	distributable := int64(0)
	reserve := int64(0)
	affordableRate := int64(0)
	maximumRate := int64(0)
	if surplus > 0 {
		reserve = mulDivRound(surplus, rules.ReserveAllocationBPS, 10000)
		distributable = surplus - reserve
		if state.ContributionBaseCents > 0 {
			affordableRate = mulDivFloor(distributable, 10000, state.ContributionBaseCents)
			maximumRate = affordableRate
			if maximumRate > rules.DividendRateCeilingBPS {
				maximumRate = rules.DividendRateCeilingBPS
			}
		}
	}
	return ScenarioResult{
		AnnualLoanRateBPS:         annualLoanRateBPS,
		InterestIncomeCents:       state.InterestIncomeCents,
		OperatingCostsCents:       rules.AnnualOperatingCostCents,
		SurplusCents:              surplus,
		ReserveAllocationCents:    reserve,
		DistributableSurplusCents: distributable,
		ContributionBaseCents:     state.ContributionBaseCents,
		AffordableDividendRateBPS: affordableRate,
		MaximumDividendRateBPS:    maximumRate,
		TotalLoansDisbursedCents:  state.TotalLoansDisbursedCents,
		PrincipalRepaidCents:      state.PrincipalRepaidCents,
		OutstandingPrincipalCents: state.OutstandingPrincipalCents,
		EventCount:                len(dataset.Events),
	}, nil
}

func validateDataset(dataset Dataset) error {
	if dataset.SchemaVersion != datasetSchemaVersion {
		return fmt.Errorf("unsupported dataset schema version %d", dataset.SchemaVersion)
	}
	if !dataset.Synthetic {
		return fmt.Errorf("only explicitly synthetic demo datasets are supported")
	}
	if dataset.Months != monthCount {
		return fmt.Errorf("dataset must cover exactly %d months", monthCount)
	}
	if len(dataset.MemberIDs) == 0 {
		return fmt.Errorf("dataset has no members")
	}
	if len(dataset.MemberIDs) > maxDatasetMembers {
		return fmt.Errorf("dataset exceeds maximum of %d members", maxDatasetMembers)
	}
	if len(dataset.Events) == 0 || len(dataset.Events) > maxDatasetEvents {
		return fmt.Errorf("dataset event count must be between 1 and %d", maxDatasetEvents)
	}
	seenMembers := make(map[string]struct{}, len(dataset.MemberIDs))
	for _, memberID := range dataset.MemberIDs {
		if memberID == "" {
			return fmt.Errorf("member ID cannot be empty")
		}
		if _, exists := seenMembers[memberID]; exists {
			return fmt.Errorf("duplicate member ID %q", memberID)
		}
		seenMembers[memberID] = struct{}{}
	}

	accrualMonth := 0
	for index, event := range dataset.Events {
		if event.Sequence != uint64(index+1) {
			return fmt.Errorf("event %d has sequence %d", index+1, event.Sequence)
		}
		if event.Month < 1 || event.Month > monthCount {
			return fmt.Errorf("event %d has invalid month %d", index+1, event.Month)
		}
		if event.Type == "interest_accrual" {
			if event.Month != accrualMonth+1 {
				return fmt.Errorf("expected interest accrual for month %d", accrualMonth+1)
			}
			accrualMonth = event.Month
		}
	}
	if accrualMonth != monthCount {
		return fmt.Errorf("dataset has %d monthly interest accrual events, want %d", accrualMonth, monthCount)
	}
	return nil
}
