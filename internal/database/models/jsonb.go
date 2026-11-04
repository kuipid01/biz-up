package models

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

type JSONB json.RawMessage

func (value JSONB) Value() (driver.Value, error) {
	if len(value) == 0 {
		return `{}`, nil
	}
	if !json.Valid(value) {
		return nil, fmt.Errorf("invalid JSONB value")
	}
	return string(value), nil
}

func (value *JSONB) Scan(source any) error {
	if source == nil {
		*value = nil
		return nil
	}
	switch source := source.(type) {
	case []byte:
		if !json.Valid(source) {
			return fmt.Errorf("database returned invalid JSONB value")
		}
		*value = append((*value)[:0], source...)
	case string:
		if !json.Valid([]byte(source)) {
			return fmt.Errorf("database returned invalid JSONB value")
		}
		*value = append((*value)[:0], source...)
	default:
		return fmt.Errorf("cannot scan %T into JSONB", source)
	}
	return nil
}

func (value JSONB) MarshalJSON() ([]byte, error) {
	if len(value) == 0 {
		return []byte("null"), nil
	}
	if !json.Valid(value) {
		return nil, fmt.Errorf("invalid JSONB value")
	}
	return value, nil
}

func (value *JSONB) UnmarshalJSON(data []byte) error {
	if !json.Valid(data) {
		return fmt.Errorf("invalid JSONB value")
	}
	*value = append((*value)[:0], data...)
	return nil
}
