package phone

import "testing"

func TestNormalizeIran(t *testing.T) {
	tests := map[string]string{
		"09121234567":      "+989121234567",
		"+98 912 123 4567": "+989121234567",
		"۰۰۹۸۹۱۲۱۲۳۴۵۶۷":   "+989121234567",
		"٠٩١٢١٢٣٤٥٦٧":      "+989121234567",
	}
	for input, expected := range tests {
		actual, err := NormalizeIran(input)
		if err != nil {
			t.Fatalf("normalize %q: %v", input, err)
		}
		if actual != expected {
			t.Fatalf("normalize %q: got %q, want %q", input, actual, expected)
		}
	}
	if _, err := NormalizeIran("02112345678"); err == nil {
		t.Fatal("expected landline to be rejected")
	}
}
