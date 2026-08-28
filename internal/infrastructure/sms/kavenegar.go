package sms

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	domainsms "github.com/majid/omid-booking/internal/domain/sms"
)

// KavenegarConfig carries the credentials of a Kavenegar account. Kavenegar is
// a domestic Iranian gateway, so it reaches MCI, Irancell, and Rightel numbers
// without an international route.
type KavenegarConfig struct {
	APIKey string
	// Sender is the originating line. An empty value lets Kavenegar pick the
	// account's default line, which is what most accounts want.
	Sender string
	// BaseURL is overridable so tests and on-premise gateways can point
	// somewhere else. It defaults to the public API.
	BaseURL string
	Timeout time.Duration
}

// KavenegarProvider delivers through Kavenegar's REST API.
type KavenegarProvider struct {
	config KavenegarConfig
	client *http.Client
}

// NewKavenegarProvider fails fast on a missing key rather than queueing
// messages that could never be delivered.
func NewKavenegarProvider(config KavenegarConfig) (*KavenegarProvider, error) {
	if strings.TrimSpace(config.APIKey) == "" {
		return nil, fmt.Errorf("kavenegar: SMS_KAVENEGAR_API_KEY is required")
	}
	if strings.TrimSpace(config.BaseURL) == "" {
		config.BaseURL = "https://api.kavenegar.com"
	}
	if config.Timeout <= 0 {
		config.Timeout = 15 * time.Second
	}
	config.BaseURL = strings.TrimRight(config.BaseURL, "/")
	return &KavenegarProvider{config: config, client: &http.Client{Timeout: config.Timeout}}, nil
}

func (p *KavenegarProvider) Name() string { return "kavenegar" }

// kavenegarResponse is the envelope every Kavenegar endpoint returns.
type kavenegarResponse struct {
	Return struct {
		Status  int    `json:"status"`
		Message string `json:"message"`
	} `json:"return"`
	Entries []struct {
		MessageID int64  `json:"messageid"`
		Status    int    `json:"status"`
		StatusMsg string `json:"statustext"`
	} `json:"entries"`
}

// Send posts one message. The body is sent as form data rather than in the
// query string so a verification code never lands in an access log.
func (p *KavenegarProvider) Send(ctx context.Context, phone, body string) (domainsms.Result, error) {
	form := url.Values{}
	form.Set("receptor", localIranianNumber(phone))
	form.Set("message", body)
	if sender := strings.TrimSpace(p.config.Sender); sender != "" {
		form.Set("sender", sender)
	}

	endpoint := fmt.Sprintf("%s/v1/%s/sms/send.json", p.config.BaseURL, url.PathEscape(p.config.APIKey))
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return domainsms.Result{}, fmt.Errorf("kavenegar: build request: %w", err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	response, err := p.client.Do(request)
	if err != nil {
		return domainsms.Result{}, fmt.Errorf("kavenegar: send: %w", err)
	}
	defer response.Body.Close()

	// The payload is small; the cap only guards against a misbehaving endpoint.
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return domainsms.Result{}, fmt.Errorf("kavenegar: read response: %w", err)
	}

	var parsed kavenegarResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return domainsms.Result{}, fmt.Errorf("kavenegar: unexpected response (HTTP %d)", response.StatusCode)
	}
	// Kavenegar reports its own status inside a 200 as well, so the envelope
	// decides rather than the HTTP code.
	if parsed.Return.Status != 200 {
		return domainsms.Result{}, fmt.Errorf("kavenegar: rejected with status %d: %s",
			parsed.Return.Status, parsed.Return.Message)
	}
	if len(parsed.Entries) == 0 {
		return domainsms.Result{}, fmt.Errorf("kavenegar: accepted the request but returned no message id")
	}
	return domainsms.Result{
		Provider:          p.Name(),
		ProviderMessageID: strconv.FormatInt(parsed.Entries[0].MessageID, 10),
	}, nil
}

// localIranianNumber converts the stored +98 form into the 09xxxxxxxxx form
// Iranian gateways expect. Anything else is passed through untouched.
func localIranianNumber(phone string) string {
	value := strings.TrimSpace(phone)
	if strings.HasPrefix(value, "+98") {
		return "0" + value[3:]
	}
	if strings.HasPrefix(value, "0098") {
		return "0" + value[4:]
	}
	return value
}

// DecodeReceipts reads a Kavenegar delivery callback.
//
// Kavenegar posts the report as a form field named "data" whose value is a JSON
// array. Some accounts are configured to post that array as the request body
// instead, so both shapes are accepted and a single object is treated as an
// array of one.
func (p *KavenegarProvider) DecodeReceipts(body []byte, form url.Values) ([]domainsms.StatusReport, error) {
	payload := strings.TrimSpace(form.Get("data"))
	if payload == "" {
		payload = strings.TrimSpace(string(body))
	}
	if payload == "" {
		return nil, fmt.Errorf("kavenegar: the callback carried no delivery data")
	}

	type entry struct {
		MessageID json.Number `json:"messageid"`
		Status    int         `json:"status"`
	}
	entries := []entry{}
	if strings.HasPrefix(payload, "{") {
		var single entry
		if err := json.Unmarshal([]byte(payload), &single); err != nil {
			return nil, fmt.Errorf("kavenegar: could not read the callback payload")
		}
		entries = append(entries, single)
	} else if err := json.Unmarshal([]byte(payload), &entries); err != nil {
		return nil, fmt.Errorf("kavenegar: could not read the callback payload")
	}

	reports := make([]domainsms.StatusReport, 0, len(entries))
	for _, item := range entries {
		id := strings.TrimSpace(item.MessageID.String())
		if id == "" {
			continue
		}
		reports = append(reports, domainsms.StatusReport{
			ProviderMessageID: id,
			Outcome:           kavenegarOutcome(item.Status),
			ProviderStatus:    kavenegarStatusText(item.Status),
		})
	}
	return reports, nil
}

// kavenegarOutcome maps the vendor's numeric status onto the three outcomes the
// outbox cares about.
//
// Kavenegar's scale: 1 and 2 are in transit, 4 and 5 are handed to the
// operator, 10 is delivered to the handset, 11 is undelivered, 6, 13 and 14 are
// failures, and 100 means the id is unknown.
func kavenegarOutcome(status int) domainsms.Outcome {
	switch status {
	case 10:
		return domainsms.OutcomeDelivered
	case 6, 11, 13, 14, 100:
		return domainsms.OutcomeFailed
	default:
		return domainsms.OutcomeInFlight
	}
}

// kavenegarStatusText names the status so an operator does not have to keep the
// vendor's table to hand.
func kavenegarStatusText(status int) string {
	switch status {
	case 1:
		return "QUEUED"
	case 2:
		return "SCHEDULED"
	case 4, 5:
		return "SENT_TO_OPERATOR"
	case 6:
		return "FAILED"
	case 10:
		return "DELIVERED"
	case 11:
		return "UNDELIVERED"
	case 13:
		return "CANCELLED_BY_USER"
	case 14:
		return "BLOCKED"
	case 100:
		return "INVALID_MESSAGE_ID"
	default:
		return "STATUS_" + strconv.Itoa(status)
	}
}
