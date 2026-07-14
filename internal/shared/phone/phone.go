package phone

import (
	"strings"

	"github.com/majid/omid-booking/internal/shared/apperror"
)

func NormalizeIran(raw string) (string, error) {
	var digits strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
		case r >= '۰' && r <= '۹':
			digits.WriteRune('0' + (r - '۰'))
		case r >= '٠' && r <= '٩':
			digits.WriteRune('0' + (r - '٠'))
		}
	}
	value := digits.String()
	switch {
	case strings.HasPrefix(value, "0098"):
		value = value[4:]
	case strings.HasPrefix(value, "98"):
		value = value[2:]
	case strings.HasPrefix(value, "0"):
		value = value[1:]
	}
	if len(value) != 10 || !strings.HasPrefix(value, "9") {
		return "", apperror.New(apperror.Invalid, "phone must be a valid Iranian mobile number")
	}
	return "+98" + value, nil
}
