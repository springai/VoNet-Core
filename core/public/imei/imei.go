package imei

import (
	"embed"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

//go:embed imei.csv
var source embed.FS

var (
	valuesOnce sync.Once
	values     []string
	valuesErr  error
)

// Values returns the validated IMEI catalog embedded in the binary.
func Values() ([]string, error) {
	valuesOnce.Do(func() {
		values, valuesErr = load()
	})
	if valuesErr != nil {
		return nil, valuesErr
	}
	return append([]string(nil), values...), nil
}

// MustValues is used by static default configuration and tests.
func MustValues() []string {
	result, err := Values()
	if err != nil {
		panic("imei: invalid embedded catalog: " + err.Error())
	}
	return result
}

func load() ([]string, error) {
	file, err := source.Open("imei.csv")
	if err != nil {
		return nil, fmt.Errorf("open embedded IMEI catalog: %w", err)
	}
	defer file.Close()

	reader := csv.NewReader(file)
	reader.FieldsPerRecord = 1
	header, err := reader.Read()
	if errors.Is(err, io.EOF) {
		return nil, errors.New("embedded IMEI catalog is empty")
	}
	if err != nil {
		return nil, fmt.Errorf("read embedded IMEI header: %w", err)
	}
	if len(header) != 1 || strings.TrimSpace(header[0]) != "IMEI" {
		return nil, errors.New("embedded IMEI catalog header must be IMEI")
	}

	seen := make(map[string]struct{})
	result := make([]string, 0, 128)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read embedded IMEI catalog: %w", err)
		}
		value := strings.TrimSpace(record[0])
		if err := validate(value); err != nil {
			return nil, fmt.Errorf("embedded IMEI %q: %w", value, err)
		}
		if _, duplicate := seen[value]; duplicate {
			return nil, fmt.Errorf("embedded IMEI %q is duplicated", value)
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	if len(result) == 0 {
		return nil, errors.New("embedded IMEI catalog has no values")
	}
	return result, nil
}

func validate(value string) error {
	if len(value) != 15 {
		return errors.New("IMEI must contain exactly 15 digits")
	}
	sum := 0
	for index := len(value) - 1; index >= 0; index-- {
		digit := int(value[index] - '0')
		if value[index] < '0' || value[index] > '9' {
			return errors.New("IMEI must contain exactly 15 digits")
		}
		if (len(value)-index)%2 == 0 {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}
		sum += digit
	}
	if sum%10 != 0 {
		return errors.New("IMEI check digit is invalid")
	}
	return nil
}
