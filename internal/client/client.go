// Package client is a minimal client for the DMARC Report API v2 domain endpoints.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultBaseURL is the production API.
const DefaultBaseURL = "https://api.dmarcreport.com"

// The API allows 20 requests per 20 s per token; stay under it (18).
const minInterval = 20 * time.Second / 18

const maxAttempts = 4

// Client talks to the DMARC Report API. It is safe for concurrent use.
type Client struct {
	baseURL   string
	token     string
	userAgent string
	http      *http.Client

	mu   sync.Mutex
	next time.Time // earliest time the next request may start

	interval  time.Duration // minimum gap between requests
	retryBase time.Duration
}

// New returns a client. token is sent as a Bearer token and never logged.
func New(baseURL, token, version string) *Client {
	return &Client{
		baseURL:   strings.TrimRight(baseURL, "/"),
		token:     token,
		userAgent: "terraform-provider-dmarcreport/" + version,
		http:      &http.Client{Timeout: 60 * time.Second},
		interval:  minInterval,
		retryBase: time.Second,
	}
}

// APIError is a non-2xx answer from the API. It never contains the token.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	if e.StatusCode == http.StatusUnauthorized {
		return "the API rejected the token (401): check DMARCREPORT_API_KEY or the provider token, and that it has API access"
	}
	if e.StatusCode == http.StatusForbidden {
		return fmt.Sprintf("forbidden (403): %s", e.Message)
	}
	return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Message)
}

// IsDomainNotFound reports a 404 for a missing domain. A missing account is a
// different 404 and stays an error.
// shortcut: matches the API's message text; switch to an error code if the API adds one.
func IsDomainNotFound(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.StatusCode == http.StatusNotFound && strings.HasPrefix(e.Message, "Domain with ID")
}

// IsInProgress reports the 422 the API returns while a hosted-service change is still processing.
func IsInProgress(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.StatusCode == http.StatusUnprocessableEntity && strings.Contains(e.Message, "in progress")
}

// Domain is the subset of the API's domain object the provider uses.
type Domain struct {
	ID           int64  `json:"id"`
	Address      string `json:"address"`
	Slug         string `json:"slug"`
	RuaReport    bool   `json:"rua_report"`
	RufReport    bool   `json:"ruf_report"`
	MtaStsReport bool   `json:"mta_sts_report"`
	ParkedDomain bool   `json:"parked_domain"`
	HostedDmarc  bool   `json:"hosted_dmarc"`
	DmarcStatus  string `json:"dmarc_status"`
	// The DMARC record DMARC Report last saw in DNS and the problems it found; null when none.
	DmarcRecord       *string         `json:"dmarc_record"`
	DmarcRecordErrors []string        `json:"dmarc_record_errors"`
	HostedServices    *HostedServices `json:"hosted_services,omitempty"`
}

// HostedServices holds the CNAME the customer must publish for hosted DMARC.
type HostedServices struct {
	Dmarc *HostedDmarc `json:"dmarc,omitempty"`
}

// HostedDmarc is the hosted DMARC part of a domain.
type HostedDmarc struct {
	CnameStatus string `json:"cname_status"`
	CnameRecord struct {
		Host  string `json:"host"`
		Value string `json:"value"`
	} `json:"cname_record"`
}

// Booleans go as the strings "true"/"false" (`,string`): the API's parameter validation
// rejects a JSON false as blank (422 "value nil"), and accepts the strings.
// Never send mta_sts_report "false" on create: that action reads any present value as true.

// CreateDomainInput is the body of a domain create. The API ignores hosted flags on create.
type CreateDomainInput struct {
	Address      string `json:"address"`
	RuaReport    bool   `json:"rua_report,string"`
	RufReport    bool   `json:"ruf_report,string"`
	ParkedDomain bool   `json:"parked_domain,string"`
}

// UpdateDomainInput sends only the fields that are set.
type UpdateDomainInput struct {
	RuaReport   *bool `json:"rua_report,string,omitempty"`
	RufReport   *bool `json:"ruf_report,string,omitempty"`
	HostedDmarc *bool `json:"hosted_dmarc,string,omitempty"`
}

// DmarcPolicy are the tags published through generate_dmarc_record. Empty means not sent.
type DmarcPolicy struct {
	P     string `json:"p"`
	SP    string `json:"sp,omitempty"`
	Pct   *int64 `json:"pct,omitempty"`
	ADKIM string `json:"adkim,omitempty"`
	ASPF  string `json:"aspf,omitempty"`
	FO    string `json:"fo,omitempty"`
	T     string `json:"t,omitempty"`
	NP    string `json:"np,omitempty"`
	PSD   string `json:"psd,omitempty"`
	// Report addresses besides DMARC Report's own, as plain email addresses (the API adds mailto:).
	AdditionalRUA []string `json:"additional_rua_emails,omitempty"`
	AdditionalRUF []string `json:"additional_ruf_emails,omitempty"`
}

// Account is an account (team) the token can use.
type Account struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Slug  string `json:"slug"`
}

// ListAccounts returns the accounts the token owns or was invited to, without duplicates.
// The API answers 404 when there are none.
func (c *Client) ListAccounts(ctx context.Context) ([]Account, error) {
	var out struct {
		Owned   []Account `json:"owned_accounts"`
		Invited []Account `json:"accounts"`
	}
	err := c.do(ctx, http.MethodGet, "/v2/accounts", nil, &out)
	var e *APIError
	if errors.As(err, &e) && e.StatusCode == http.StatusNotFound && strings.HasPrefix(e.Message, "Teams not found") {
		return []Account{}, nil
	}
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	all := []Account{}
	for _, a := range append(out.Owned, out.Invited...) {
		if !seen[a.ID] {
			seen[a.ID] = true
			all = append(all, a)
		}
	}
	return all, nil
}

func domainPath(accountID, domainID string) string {
	p := "/v2/accounts/" + url.PathEscape(accountID) + "/domains"
	if domainID != "" {
		p += "/" + url.PathEscape(domainID)
	}
	return p
}

// ListDomains returns every domain in the account. The API answers 404 when there are none.
func (c *Client) ListDomains(ctx context.Context, accountID string) ([]Domain, error) {
	var out struct {
		Domains []Domain `json:"domains"`
	}
	err := c.do(ctx, http.MethodGet, domainPath(accountID, ""), nil, &out)
	var e *APIError
	if errors.As(err, &e) && e.StatusCode == http.StatusNotFound && strings.HasPrefix(e.Message, "Domains not found") {
		return []Domain{}, nil
	}
	return out.Domains, err
}

// GetDomain reads one domain by numeric ID or slug.
func (c *Client) GetDomain(ctx context.Context, accountID, domainID string) (*Domain, error) {
	var d Domain
	if err := c.do(ctx, http.MethodGet, domainPath(accountID, domainID), nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// CreateDomain adds a domain to the account.
func (c *Client) CreateDomain(ctx context.Context, accountID string, in CreateDomainInput) (*Domain, error) {
	var d Domain
	if err := c.do(ctx, http.MethodPost, domainPath(accountID, ""), map[string]any{"domain": in}, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// UpdateDomain changes reporting and hosted DMARC flags.
func (c *Client) UpdateDomain(ctx context.Context, accountID, domainID string, in UpdateDomainInput) error {
	return c.do(ctx, http.MethodPut, domainPath(accountID, domainID), map[string]any{"domain": in}, nil)
}

// DeleteDomain soft-deletes a domain. A missing domain is not an error.
func (c *Client) DeleteDomain(ctx context.Context, accountID, domainID string) error {
	err := c.do(ctx, http.MethodDelete, domainPath(accountID, domainID), nil, nil)
	if IsDomainNotFound(err) {
		return nil
	}
	return err
}

// GetHostedDmarcConfig returns the published hosted DMARC record, or "" when hosted DMARC is off.
func (c *Client) GetHostedDmarcConfig(ctx context.Context, accountID, domainID string) (string, error) {
	var out struct {
		CurrentDmarcConfig string `json:"current_dmarc_config"`
	}
	err := c.do(ctx, http.MethodGet, domainPath(accountID, domainID)+"/hosted_services", nil, &out)
	return out.CurrentDmarcConfig, err
}

// IsForbidden reports a 403, e.g. a plan without hosted services.
func IsForbidden(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.StatusCode == http.StatusForbidden
}

// PublishDmarcPolicy builds a record from the tags (the API adds our RUA/RUF) and publishes it.
func (c *Client) PublishDmarcPolicy(ctx context.Context, accountID, domainID string, p DmarcPolicy) error {
	body := struct {
		DmarcPolicy
		Publish bool `json:"publish,string"`
	}{p, true}
	var out struct {
		Published    bool   `json:"published"`
		PublishError string `json:"publish_error"`
		Warning      string `json:"warning"`
	}
	if err := c.do(ctx, http.MethodPost, domainPath(accountID, domainID)+"/generate_dmarc_record", body, &out); err != nil {
		return err
	}
	if !out.Published {
		msg := out.PublishError
		if msg == "" {
			msg = out.Warning
		}
		return fmt.Errorf("DMARC record was not published: %s", msg)
	}
	return nil
}

// wait blocks until the rate limiter lets the next request through.
func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	start := c.next
	if start.Before(now) {
		start = now
	}
	c.next = start.Add(c.interval)
	c.mu.Unlock()

	t := time.NewTimer(time.Until(start))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// retryable: 429 never reached the app; 5xx is retried only for idempotent methods,
// since a retried POST could create a duplicate.
func retryable(method string, status int) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	return status >= 500 && method != http.MethodPost
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}

	var lastErr error
	var after time.Duration // server's Retry-After for the last answer, if any
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, c.backoff(attempt, after)); err != nil {
				return err
			}
		}
		if err := c.wait(ctx); err != nil {
			return err
		}

		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", c.userAgent)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}

		resp, err := c.http.Do(req)
		if err != nil {
			// Network error: only safe to retry when the method is idempotent.
			lastErr, after = fmt.Errorf("%s %s: %w", method, path, err), 0
			if method == http.MethodPost {
				return lastErr
			}
			continue
		}
		data, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out == nil || len(data) == 0 {
				return nil
			}
			return json.Unmarshal(data, out)
		}

		lastErr, after = &APIError{StatusCode: resp.StatusCode, Message: errorMessage(data)}, retryAfter(resp)
		if !retryable(method, resp.StatusCode) {
			return lastErr
		}
	}
	return lastErr
}

func (c *Client) backoff(attempt int, after time.Duration) time.Duration {
	if after > 0 {
		return after
	}
	d := c.retryBase << (attempt - 1)
	return d + time.Duration(rand.Int64N(int64(d)/2+1))
}

func retryAfter(resp *http.Response) time.Duration {
	s, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil || s <= 0 {
		return 0
	}
	return time.Duration(s) * time.Second
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// errorMessage pulls the human message out of the API's error shapes:
// {"message": …}, {"error": …} or {"errors": […]}.
func errorMessage(data []byte) string {
	var e struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
		Errors  []string        `json:"errors"`
	}
	if json.Unmarshal(data, &e) != nil {
		return strings.TrimSpace(string(data))
	}
	switch {
	case e.Message != "":
		return e.Message
	case len(e.Errors) > 0:
		return strings.Join(e.Errors, "; ")
	case len(e.Error) > 0:
		var s string
		if json.Unmarshal(e.Error, &s) == nil {
			return s
		}
		return string(e.Error)
	}
	return strings.TrimSpace(string(data))
}
