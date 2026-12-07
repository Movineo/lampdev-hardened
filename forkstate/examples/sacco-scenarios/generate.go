package main

import (
	"fmt"
	"math/rand"
)

const syntheticMemberCount = 200

type scheduledRepayment struct {
	Month    int
	MemberID string
	LoanID   string
	Amount   int64
}

func generateSyntheticDataset(seed int64) Dataset {
	random := rand.New(rand.NewSource(seed))
	members := make([]string, syntheticMemberCount)
	for index := range members {
		members[index] = fmt.Sprintf("M%03d", index+1)
	}

	dataset := Dataset{
		SchemaVersion: datasetSchemaVersion,
		Seed:          seed,
		Synthetic:     true,
		MemberIDs:     members,
		Months:        monthCount,
	}
	repaymentsByMonth := make([][]scheduledRepayment, monthCount+1)
	loanNumber := 0

	appendEvent := func(event ScenarioEvent) {
		event.Sequence = uint64(len(dataset.Events) + 1)
		dataset.Events = append(dataset.Events, event)
	}

	for month := 1; month <= monthCount; month++ {
		for memberIndex, memberID := range members {
			amountKSh := int64(500 + random.Intn(2501) + (memberIndex%5)*100)
			appendEvent(ScenarioEvent{
				Month:       month,
				Type:        "contribution",
				MemberID:    memberID,
				AmountCents: amountKSh * 100,
			})
		}

		for index := 0; index < 10; index++ {
			loanNumber++
			memberIndex := ((month-1)*17 + index*13) % len(members)
			memberID := members[memberIndex]
			loanID := fmt.Sprintf("L%03d", loanNumber)
			amountKSh := int64(25000 + random.Intn(100001))
			amountCents := amountKSh * 100
			appendEvent(ScenarioEvent{
				Month:       month,
				Type:        "loan_disbursement",
				MemberID:    memberID,
				LoanID:      loanID,
				AmountCents: amountCents,
			})

			baseInstallment := amountCents / 6
			for installment := 1; installment <= 6; installment++ {
				repaymentMonth := month + installment
				if repaymentMonth > monthCount {
					break
				}
				repaymentAmount := baseInstallment
				if installment == 6 {
					repaymentAmount = amountCents - baseInstallment*5
				}
				repaymentsByMonth[repaymentMonth] = append(
					repaymentsByMonth[repaymentMonth],
					scheduledRepayment{
						Month:    repaymentMonth,
						MemberID: memberID,
						LoanID:   loanID,
						Amount:   repaymentAmount,
					},
				)
			}
		}

		for _, repayment := range repaymentsByMonth[month] {
			appendEvent(ScenarioEvent{
				Month:       month,
				Type:        "loan_repayment",
				MemberID:    repayment.MemberID,
				LoanID:      repayment.LoanID,
				AmountCents: repayment.Amount,
			})
		}
		appendEvent(ScenarioEvent{Month: month, Type: "interest_accrual"})
	}
	return dataset
}
