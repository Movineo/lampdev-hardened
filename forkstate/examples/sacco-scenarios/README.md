# SACCO loan-rate scenario demo

This is a deliberately narrow, synthetic-data prototype for comparing how
three annual loan-rate assumptions affect modeled interest income, illustrative
surplus, and an affordability-based dividend-rate ceiling.

It uses the same ordered event history for each rate. FORKSTATE replays the
contributions, loan disbursements, principal repayments, and monthly
interest-accrual events under a different `ScenarioMachine` rule. The current
generic replay API is in-memory; this example does not claim the custom events
are stored in durable FORKSTATE branches.

## Run the synthetic analysis

From the repository root:

```bash
mkdir -p /tmp/sacco-demo
go run ./examples/sacco-scenarios \
  -generate \
  -seed 20261207 \
  -data /tmp/sacco-demo/synthetic-data.json \
  -rules examples/sacco-scenarios/rules.json \
  -report /tmp/sacco-demo/rate-comparison.html
```

Open `/tmp/sacco-demo/rate-comparison.html` in a browser or print it to PDF.
The generated dataset can be reused without `-generate`; edit a copy of the
rules JSON to explore different assumptions.

The generator creates 200 deterministic member IDs, 12 monthly contribution
events per member, 120 synthetic loan disbursements, scheduled principal-only
repayments, and one month-end accrual event per month. The random seed is part
of the dataset so the example is repeatable.

## Event and rules model

Events are ordered records with a sequence, month, event type, member ID,
optional loan ID, and integer amount in cents:

- `contribution` increases the modeled member contribution base.
- `loan_disbursement` creates outstanding principal.
- `loan_repayment` reduces principal; it does not include interest payments.
- `interest_accrual` applies the configured annual nominal loan rate divided
  by 12 to each loan's month-end outstanding principal, after that month's
  repayments. Interest is rounded to the nearest cent per loan per month.

Every scenario applies its rate uniformly to the synthetic loans and keeps
loan volumes, disbursement dates, and principal repayment schedules constant.
The model does not estimate borrower response, loan demand, or how rates might
affect delinquency.

Dataset files must set `synthetic` to `true`; this demo intentionally rejects
datasets not marked synthetic and is not an ingestion tool for SACCO exports.

`rules.json` contains scenario rates as basis points (1200 = 12%), a fixed
annual operating-cost assumption, a reserve-allocation percentage, and a
maximum dividend-rate ceiling. The ceiling and reserve percentage are
fictional demo inputs, **not SASRA rules or legal interpretations**.

In this prototype, illustrative surplus is accrued interest income minus
the configured operating costs. Distributable surplus is the positive surplus
after the configured reserve allocation. The affordable dividend rate is
rounded down to basis points from distributable surplus divided by the modeled
year-end contribution base; the displayed maximum is the lower of that rate
and the configured demo ceiling.

## Important limitations

This output is not accounting advice, a forecast, a regulatory-compliance
assessment, or a recommendation about loan rates or dividends. It omits
interest cash collection, delinquency/default, provisions and impairment,
fees, taxes, liquidity, operating-income sources other than modeled loan
interest, capital adequacy, statutory reserves, eligibility rules, and the
SACCO's actual dividend policy. The generated inputs are synthetic and are
not representative of any institution.

Before any real run, a SACCO finance professional must agree the accounting
treatment and assumptions. Use only data the institution is authorized to
share, minimize identifiers, and confirm its privacy and security requirements.
