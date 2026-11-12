package typedef

import "stuntgres/internal/sqlstate"

func ConversionProbeResult(name string, consumed int) error {
	if consumed != 0 {
		return sqlstate.New("42P17", "encoding conversion function "+name+" returned incorrect result for empty input")
	}
	return nil
}
