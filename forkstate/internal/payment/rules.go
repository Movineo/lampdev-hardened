package payment

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// ResultCodeTable classifies provider result codes. Each code carries its
// provenance; unverified entries always resolve to unknown_verify.
type ResultCodeTable struct {
	SchemaVersion int                       `json:"schema_version"`
	Version       string                    `json:"version"`
	Codes         map[string]ResultCodeRule `json:"codes"`
}

type ResultCodeRule struct {
	Classification Classification `json:"classification"`
	Verified       bool           `json:"verified"`
	Source         string         `json:"source"`
}

// OfficialDarajaResultCodeTable contains only portal-confirmed STK outcomes.
// Other codes remain unknown and must be operator-configured with provenance.
func OfficialDarajaResultCodeTable() ResultCodeTable {
	return ResultCodeTable{
		SchemaVersion: 1,
		Version:       "daraja-portal-v2",
		Codes: map[string]ResultCodeRule{
			"0": {
				Classification: ClassificationSuccess,
				Verified:       true,
				Source:         "official Daraja M-Pesa Express portal pack v2",
			},
			"1032": {
				Classification: ClassificationFinalFailure,
				Verified:       true,
				Source:         "official Daraja M-Pesa Express portal pack v2",
			},
		},
	}
}

func LoadResultCodeTable(reader io.Reader) (ResultCodeTable, error) {
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	var table ResultCodeTable
	if err := decoder.Decode(&table); err != nil {
		return ResultCodeTable{}, fmt.Errorf("decode result-code table: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return ResultCodeTable{}, fmt.Errorf("result-code table contains multiple JSON values")
		}
		return ResultCodeTable{}, fmt.Errorf("decode result-code table trailing data: %w", err)
	}
	if err := table.Validate(); err != nil {
		return ResultCodeTable{}, err
	}
	return table, nil
}

func (table ResultCodeTable) Validate() error {
	if table.SchemaVersion != 1 {
		return fmt.Errorf("unsupported result-code table schema version %d", table.SchemaVersion)
	}
	if strings.TrimSpace(table.Version) == "" {
		return fmt.Errorf("result-code table version cannot be empty")
	}
	if table.Codes == nil {
		return fmt.Errorf("result-code table codes cannot be null")
	}
	for code, rule := range table.Codes {
		if strings.TrimSpace(code) == "" {
			return fmt.Errorf("result-code table contains an empty code")
		}
		if strings.TrimSpace(rule.Source) == "" {
			return fmt.Errorf("result code %q must have source provenance", code)
		}
		switch rule.Classification {
		case ClassificationSuccess, ClassificationFinalFailure, ClassificationUnknownVerify:
		default:
			return fmt.Errorf("result code %q has invalid classification %q", code, rule.Classification)
		}
	}
	return nil
}

// Classify returns the configured outcome, conservatively treating missing
// and unverified codes as unknown. Code meanings are never embedded in code.
func (table ResultCodeTable) Classify(code string) Classification {
	rule, exists := table.Codes[code]
	if !exists || !rule.Verified {
		return ClassificationUnknownVerify
	}
	return rule.Classification
}

func (table ResultCodeTable) clone() ResultCodeTable {
	clone := table
	clone.Codes = make(map[string]ResultCodeRule, len(table.Codes))
	for code, rule := range table.Codes {
		clone.Codes[code] = rule
	}
	return clone
}
