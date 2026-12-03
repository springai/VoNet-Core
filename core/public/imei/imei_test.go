package imei

import "testing"

func TestEmbeddedCatalogIsValidAndUnique(t *testing.T) {
	values, err := Values()
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 100 {
		t.Fatalf("catalog contains %d IMEIs, want 100", len(values))
	}
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if _, duplicate := seen[value]; duplicate {
			t.Fatalf("catalog contains duplicate IMEI %q", value)
		}
		seen[value] = struct{}{}
	}
}
