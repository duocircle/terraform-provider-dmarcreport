package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testToken = "secret-token-value"

func testClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := New(srv.URL, testToken, "test")
	c.interval, c.retryBase = 0, time.Millisecond
	return c
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func TestRequestHeaders(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("User-Agent"); got != "terraform-provider-dmarcreport/test" {
			t.Errorf("User-Agent = %q", got)
		}
		if r.URL.Path != "/v2/accounts/184/domains/example-com" {
			t.Errorf("path = %q", r.URL.Path)
		}
		writeJSON(w, 200, map[string]any{"id": 7, "address": "example.com", "slug": "example-com"})
	})
	d, err := c.GetDomain(context.Background(), "184", "example-com")
	if err != nil || d.ID != 7 || d.Slug != "example-com" {
		t.Fatalf("GetDomain = %+v, %v", d, err)
	}
}

func TestCreateSendsBooleansAsStrings(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		// The API's validation rejects a JSON false; it accepts "false".
		want := `{"domain":{"address":"example.com","rua_report":"true","ruf_report":"false","parked_domain":"false"}}`
		if string(b) != want {
			t.Errorf("body = %s", b)
		}
		writeJSON(w, 201, map[string]any{"id": 1, "slug": "example-com"})
	})
	if _, err := c.CreateDomain(context.Background(), "1", CreateDomainInput{Address: "example.com", RuaReport: true}); err != nil {
		t.Fatal(err)
	}
}

func TestListEmptyAccountIs404(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 404, map[string]any{"status": 404, "message": "Domains not found for given account."})
	})
	d, err := c.ListDomains(context.Background(), "1")
	if err != nil || d == nil || len(d) != 0 {
		t.Fatalf("ListDomains = %v, %v; want empty list", d, err)
	}
}

func TestListMissingAccountIsError(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 404, map[string]any{"status": 404, "message": "Account with ID 9 not found."})
	})
	if _, err := c.ListDomains(context.Background(), "9"); err == nil {
		t.Fatal("want error for a missing account")
	}
}

func TestNotFoundKinds(t *testing.T) {
	domain := &APIError{StatusCode: 404, Message: "Domain with ID 5 not found in account X."}
	account := &APIError{StatusCode: 404, Message: "Account with ID 9 not found."}
	if !IsDomainNotFound(domain) || IsDomainNotFound(account) {
		t.Fatal("IsDomainNotFound must match only a missing domain")
	}
}

func TestDeleteMissingDomainIsSuccess(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 404, map[string]any{"status": 404, "message": "Domain with ID 5 not found in account X."})
	})
	if err := c.DeleteDomain(context.Background(), "1", "5"); err != nil {
		t.Fatal(err)
	}
}

func TestRetry429ThenSuccess(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			writeJSON(w, 429, map[string]any{"message": "Too many requests"})
			return
		}
		writeJSON(w, 201, map[string]any{"id": 1})
	})
	// POST is retried on 429: the request never reached the app.
	if _, err := c.CreateDomain(context.Background(), "1", CreateDomainInput{Address: "a.com"}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}

func TestNo5xxRetryOnPost(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, 502, map[string]any{"message": "bad gateway"})
	})
	if _, err := c.CreateDomain(context.Background(), "1", CreateDomainInput{Address: "a.com"}); err == nil {
		t.Fatal("want error")
	}
	if calls.Load() != 1 {
		t.Fatalf("POST was retried on 5xx: calls = %d", calls.Load())
	}
}

func TestRetry5xxOnGetGivesUp(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, 503, map[string]any{"status": 503, "message": "Your other changes were saved"})
	})
	_, err := c.GetDomain(context.Background(), "1", "2")
	if err == nil || calls.Load() != maxAttempts {
		t.Fatalf("err = %v, calls = %d", err, calls.Load())
	}
}

func TestInProgress(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 422, map[string]any{"error": "A hosted service operation is currently in progress. Please wait."})
	})
	f := false
	err := c.UpdateDomain(context.Background(), "1", "2", UpdateDomainInput{HostedDmarc: &f})
	if !IsInProgress(err) {
		t.Fatalf("IsInProgress(%v) = false", err)
	}
}

func TestErrorShapes(t *testing.T) {
	for body, want := range map[string]string{
		`{"status":404,"message":"m"}`: "m",
		`{"errors":["a","b"]}`:         "a; b",
		`{"error":"e"}`:                "e",
		`{"error":{"error":"nested"}}`: `{"error":"nested"}`,
		`not json`:                     "not json",
	} {
		if got := errorMessage([]byte(body)); got != want {
			t.Errorf("errorMessage(%s) = %q, want %q", body, got, want)
		}
	}
}

func TestTokenNeverInErrors(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 401, map[string]any{"status": 401, "message": "Not authorized"})
	})
	_, err := c.GetDomain(context.Background(), "1", "2")
	if err == nil || strings.Contains(err.Error(), testToken) || !strings.Contains(err.Error(), "rejected the token") {
		t.Fatalf("err = %v", err)
	}
}

func TestPublishNotPublishedIsError(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["publish"] != "true" || body["p"] != "reject" {
			t.Errorf("body = %v", body)
		}
		writeJSON(w, 200, map[string]any{"published": false, "publish_error": "hosted_dmarc is not enabled"})
	})
	err := c.PublishDmarcPolicy(context.Background(), "1", "2", DmarcPolicy{P: "reject"})
	if err == nil || !strings.Contains(err.Error(), "hosted_dmarc is not enabled") {
		t.Fatalf("err = %v", err)
	}
}

func TestPublishSendsEveryTag(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		want := `{"p":"reject","sp":"none","pct":50,"adkim":"s","aspf":"r","fo":"1:d","t":"y","np":"reject","psd":"n",` +
			`"additional_rua_emails":["a@example.com"],"additional_ruf_emails":["f@example.com"],"publish":"true"}`
		if string(b) != want {
			t.Errorf("body = %s\nwant   %s", b, want)
		}
		writeJSON(w, 200, map[string]any{"published": true})
	})
	pct := int64(50)
	err := c.PublishDmarcPolicy(context.Background(), "1", "2", DmarcPolicy{P: "reject", SP: "none", Pct: &pct, ADKIM: "s", ASPF: "r",
		FO: "1:d", T: "y", NP: "reject", PSD: "n", AdditionalRUA: []string{"a@example.com"}, AdditionalRUF: []string{"f@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestListAccountsMergesOwnedAndInvited(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/accounts" {
			t.Errorf("path = %q", r.URL.Path)
		}
		writeJSON(w, 200, map[string]any{
			"owned_accounts": []map[string]any{{"id": 1, "slug": "default", "title": "Default"}},
			"accounts":       []map[string]any{{"id": 1, "slug": "default", "title": "Default"}, {"id": 2, "slug": "client-a", "title": "Client A"}},
		})
	})
	got, err := c.ListAccounts(context.Background())
	if err != nil || len(got) != 2 || got[0].ID != 1 || got[1].Slug != "client-a" {
		t.Fatalf("ListAccounts = %+v, %v", got, err)
	}
}

func TestListAccountsNoneIs404(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 404, map[string]any{"status": 404, "message": "Teams not found for given account."})
	})
	got, err := c.ListAccounts(context.Background())
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("ListAccounts = %v, %v; want empty list", got, err)
	}
}

func TestRateLimiterSpacesRequests(t *testing.T) {
	c := New("http://unused", "t", "test")
	c.interval = 20 * time.Millisecond
	start := time.Now()
	for range 3 {
		if err := c.wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if el := time.Since(start); el < 40*time.Millisecond {
		t.Fatalf("3 requests took %v, want >= 40ms", el)
	}
}

func TestGetDomainDecodesDNSRecord(t *testing.T) {
	body := `{"id":2,"address":"example.com","dmarc_record":"v=DMARC1; p=none","dmarc_record_errors":["pct is deprecated"]}`
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	})
	d, err := c.GetDomain(context.Background(), "1", "2")
	if err != nil || d.DmarcRecord == nil || *d.DmarcRecord != "v=DMARC1; p=none" || len(d.DmarcRecordErrors) != 1 {
		t.Fatalf("GetDomain = %+v, %v", d, err)
	}
	body = `{"id":2,"address":"example.com","dmarc_record":null,"dmarc_record_errors":null}`
	if d, err = c.GetDomain(context.Background(), "1", "2"); err != nil || d.DmarcRecord != nil || d.DmarcRecordErrors != nil {
		t.Fatalf("GetDomain = %+v, %v", d, err)
	}
}
