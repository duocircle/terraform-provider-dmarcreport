package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeAPI is an in-memory DMARC Report API v2 with the same answers as the real
// one (status codes and messages), so tests run without a DMARC Report account.
type fakeAPI struct {
	mu            sync.Mutex
	nextID        int64
	domains       map[int64]*fakeDomain
	accounts      []map[string]any // what GET /v2/accounts returns (owned)
	accountsCalls int              // how many times GET /v2/accounts was called

	// Knobs for failure paths.
	failHostedOn     bool // turning hosted DMARC on answers 403
	inProgress       int  // the next N hosted-DMARC turn-offs answer 422 "in progress"
	failHostedOff    bool // turning hosted DMARC off answers 503 after saving the other changes
	failGetsAfterPut bool // after a successful PUT, GET of a domain answers 503
	failGets         bool
	noHostedPlan     bool // hosted_services answers 403, as after a downgrade
	failPublish      bool // generate_dmarc_record answers 503
	srv              *httptest.Server
}

type fakeDomain struct {
	ID          int64  `json:"id"`
	Address     string `json:"address"`
	Slug        string `json:"slug"`
	Rua         bool   `json:"rua_report"`
	Ruf         bool   `json:"ruf_report"`
	MtaSts      bool   `json:"mta_sts_report"`
	Parked      bool   `json:"parked_domain"`
	HostedDmarc bool   `json:"hosted_dmarc"`
	DmarcStatus string `json:"dmarc_status"`
	// What DMARC Report last saw in DNS (show and index); null until a test sets it.
	DNSRecord *string  `json:"dmarc_record"`
	DNSErrors []string `json:"dmarc_record_errors"`
	record    string
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{nextID: 100, domains: map[int64]*fakeDomain{},
		accounts: []map[string]any{{"id": 1, "slug": "default-abc", "title": "Default"}}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeAPI) find(key string) *fakeDomain {
	for _, d := range f.domains {
		if strconv.FormatInt(d.ID, 10) == key || d.Slug == key {
			return d
		}
	}
	return nil
}

func (f *fakeAPI) byAddress(addr string) *fakeDomain {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, d := range f.domains {
		if d.Address == addr {
			return d
		}
	}
	return nil
}

func (d *fakeDomain) show() map[string]any {
	b, _ := json.Marshal(d)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if d.HostedDmarc {
		m["hosted_services"] = map[string]any{"dmarc": map[string]any{
			"enabled": true, "cname_status": "not_found",
			"cname_record": map[string]any{"host": "_dmarc." + d.Address, "value": d.Slug + ".dmarc.hosted.test", "type": "CNAME"},
		}}
	}
	return m
}

func (d *fakeDomain) defaultRecord() string {
	p := "none"
	if d.Parked {
		p = "reject"
	}
	if d.Ruf {
		return fmt.Sprintf("v=DMARC1; p=%s; rua=mailto:%s.a@dmarcinput.com; ruf=mailto:%s.f@dmarcinput.com; sp=%s; fo=1", p, d.Slug, d.Slug, p)
	}
	return fmt.Sprintf("v=DMARC1; p=%s; rua=mailto:%s.a@dmarcinput.com; sp=%s", p, d.Slug, p)
}

// syncOwnRUF mirrors the API's RUF sync: when ruf_report
// changes, the hosted record gains or loses our RUF address (and gets fo=1 if it has no fo).
func (d *fakeDomain) syncOwnRUF(record string) string {
	ours := "mailto:" + d.Slug + ".f@dmarcinput.com"
	var parts, ruf []string
	hasFO := false
	for _, p := range strings.Split(record, ";") {
		p = strings.TrimSpace(p)
		switch k, v, _ := strings.Cut(p, "="); k {
		case "ruf":
			for _, a := range strings.Split(v, ",") {
				if a != ours {
					ruf = append(ruf, a)
				}
			}
			continue
		case "fo":
			hasFO = true
		}
		if p != "" {
			parts = append(parts, p)
		}
	}
	if d.Ruf {
		ruf = append([]string{ours}, ruf...)
		if !hasFO {
			parts = append(parts, "fo=1")
		}
	}
	if len(ruf) > 0 {
		parts = append(parts, "ruf="+strings.Join(ruf, ","))
	} else {
		// Like the API: with no RUF address left, fo goes too.
		kept := parts[:0]
		for _, p := range parts {
			if !strings.HasPrefix(p, "fo=") {
				kept = append(kept, p)
			}
		}
		parts = kept
	}
	return strings.Join(parts, "; ")
}

// knownAccount accepts account 1, and any account in f.accounts, by numeric ID or slug, like the API.
func (f *fakeAPI) knownAccount(key string) bool {
	if key == "1" {
		return true
	}
	for _, a := range f.accounts {
		if fmt.Sprint(a["id"]) == key || a["slug"] == key {
			return true
		}
	}
	return false
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if r.Header.Get("Authorization") != "Bearer fake-token" {
		reply(w, 401, map[string]any{"status": 401, "message": "Not authorized"})
		return
	}
	if bad := rejectsJSONFalse(r); bad != "" {
		reply(w, 422, map[string]any{"error": "Invalid parameter '" + bad + "' value nil: Must be one of: true, false, true, false."})
		return
	}
	if r.URL.Path == "/v2/accounts" {
		f.accountsCalls++
		if len(f.accounts) == 0 {
			reply(w, 404, map[string]any{"status": 404, "message": "Teams not found for given account."})
			return
		}
		reply(w, 200, map[string]any{"owned_accounts": f.accounts, "accounts": []any{}})
		return
	}
	// /v2/accounts/{account}/domains[/{id}[/{action}]]
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 4 || parts[0] != "v2" || parts[1] != "accounts" || parts[3] != "domains" {
		reply(w, 404, map[string]any{"message": "no route"})
		return
	}
	if !f.knownAccount(parts[2]) {
		reply(w, 404, map[string]any{"status": 404, "message": "Account with ID " + parts[2] + " not found."})
		return
	}

	if len(parts) == 4 {
		switch r.Method {
		case http.MethodGet:
			if len(f.domains) == 0 {
				reply(w, 404, map[string]any{"status": 404, "message": "Domains not found for given account."})
				return
			}
			// index.json.jbuilder: no hosted_dmarc, no hosted_services.
			list := []map[string]any{}
			for _, d := range f.domains {
				list = append(list, map[string]any{"id": d.ID, "address": d.Address, "slug": d.Slug, "rua_report": d.Rua,
					"ruf_report": d.Ruf, "mta_sts_report": d.MtaSts, "parked_domain": d.Parked, "dmarc_status": d.DmarcStatus,
					"dmarc_record": d.DNSRecord, "dmarc_record_errors": d.DNSErrors})
			}
			reply(w, 200, map[string]any{"domains": list})
		case http.MethodPost:
			var body struct {
				Domain struct {
					Address string `json:"address"`
					Rua     bool   `json:"rua_report,string"`
					Ruf     bool   `json:"ruf_report,string"`
					Parked  bool   `json:"parked_domain,string"`
				} `json:"domain"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				reply(w, 400, map[string]any{"error": "bad json: " + err.Error()})
				return
			}
			f.nextID++
			d := &fakeDomain{ID: f.nextID, Address: body.Domain.Address, Slug: strings.ReplaceAll(body.Domain.Address, ".", "-"),
				Rua: body.Domain.Rua, Ruf: body.Domain.Ruf, Parked: body.Domain.Parked, DmarcStatus: "dmarc_inactive"}
			f.domains[d.ID] = d
			reply(w, 201, d.show())
		}
		return
	}

	d := f.find(parts[4])
	if d == nil {
		reply(w, 404, map[string]any{"status": 404, "message": "Domain with ID " + parts[4] + " not found in account Test."})
		return
	}
	action := ""
	if len(parts) > 5 {
		action = parts[5]
	}

	switch {
	case action == "" && r.Method == http.MethodGet && f.failGets:
		reply(w, 503, map[string]any{"status": 503, "message": "Service unavailable"})
	case action == "" && r.Method == http.MethodGet:
		reply(w, 200, d.show())
	case action == "" && r.Method == http.MethodPut:
		var body struct {
			Domain struct {
				Rua         *bool `json:"rua_report,string"`
				Ruf         *bool `json:"ruf_report,string"`
				HostedDmarc *bool `json:"hosted_dmarc,string"`
			} `json:"domain"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if h := body.Domain.HostedDmarc; h != nil && !*h && d.HostedDmarc && f.inProgress > 0 {
			f.inProgress--
			reply(w, 422, map[string]any{"error": "A hosted service operation is currently in progress. Please wait."})
			return
		}
		if body.Domain.Rua != nil {
			d.Rua = *body.Domain.Rua
		}
		if body.Domain.Ruf != nil && *body.Domain.Ruf != d.Ruf {
			d.Ruf = *body.Domain.Ruf
			if d.HostedDmarc && d.record != "" {
				d.record = d.syncOwnRUF(d.record)
			}
		}
		if h := body.Domain.HostedDmarc; h != nil && !*h && d.HostedDmarc && f.failHostedOff {
			// The API's only partial save: other changes are kept, turning hosted DMARC off fails.
			reply(w, 503, map[string]any{"status": 503,
				"message": "Your other changes were saved, but hosted_dmarc could not be turned off right now. Please try again."})
			return
		}
		if body.Domain.Rua != nil || body.Domain.Ruf != nil || body.Domain.HostedDmarc != nil {
			f.failGets = f.failGetsAfterPut
		}
		if h := body.Domain.HostedDmarc; h != nil && *h && f.failHostedOn {
			reply(w, 403, map[string]any{"status": 403, "message": "Your plan doesn't include hosted services."})
			return
		}
		if h := body.Domain.HostedDmarc; h != nil && *h != d.HostedDmarc {
			d.HostedDmarc = *h
			d.record = ""
			if *h {
				d.record = d.defaultRecord()
			}
		}
		reply(w, 200, d.show())
	case action == "" && r.Method == http.MethodDelete:
		if d.HostedDmarc {
			reply(w, 422, map[string]any{"status": 422, "message": "Cannot delete domain with active Hosted DMARC. Please disable Hosted DMARC first."})
			return
		}
		delete(f.domains, d.ID)
		reply(w, 200, map[string]any{"status": 200, "message": "Domain deleted successfully."})
	case action == "hosted_services":
		if f.noHostedPlan {
			reply(w, 403, map[string]any{"status": 403, "message": "Your plan doesn't include hosted services."})
			return
		}
		out := map[string]any{"hosted_dmarc": d.HostedDmarc}
		if d.HostedDmarc {
			out["current_dmarc_config"] = d.record
			out["default_dmarc_record"] = d.defaultRecord()
		}
		reply(w, 200, out)
	case action == "generate_dmarc_record" && f.failPublish:
		reply(w, 503, map[string]any{"status": 503, "message": "Service unavailable"})
	case action == "generate_dmarc_record":
		var b struct {
			P, SP, ADKIM, ASPF, FO, NP, T, PSD string
			Pct                                *int64
			AdditionalRUA                      []string `json:"additional_rua_emails"`
			AdditionalRUF                      []string `json:"additional_ruf_emails"`
			Publish                            bool     `json:"publish,string"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if d.Parked && b.P != "reject" {
			reply(w, 422, map[string]any{"error": "Parked domains require a reject policy (p=reject)"})
			return
		}
		if d.Parked && b.SP != "" && b.SP != "reject" {
			reply(w, 422, map[string]any{"error": "Parked domains require a reject subdomain policy (sp=reject)"})
			return
		}
		// Like the API: tag order, mailto: added, invalid values dropped.
		mailto := func(ours string, extra []string) []string {
			out := []string{}
			if ours != "" {
				out = append(out, "mailto:"+ours)
			}
			for _, e := range extra {
				if e = strings.TrimSpace(e); e != "" {
					if !strings.HasPrefix(e, "mailto:") {
						e = "mailto:" + e
					}
					out = append(out, e)
				}
			}
			return out
		}
		oneOf := func(v string, ok ...string) bool { return v != "" && slices.Contains(ok, v) }
		rec := "v=DMARC1; p=" + b.P
		rec += "; rua=" + strings.Join(mailto(d.Slug+".a@dmarcinput.com", b.AdditionalRUA), ",")
		ownRUF := ""
		if d.Ruf {
			ownRUF = d.Slug + ".f@dmarcinput.com"
		}
		if ruf := mailto(ownRUF, b.AdditionalRUF); len(ruf) > 0 {
			rec += "; ruf=" + strings.Join(ruf, ",")
		}
		if b.Pct != nil {
			rec += fmt.Sprintf("; pct=%d", *b.Pct)
		}
		for _, tag := range []struct {
			k, v string
			ok   []string
		}{
			{"t", b.T, []string{"y", "n"}}, {"sp", b.SP, policies}, {"np", b.NP, policies},
			{"adkim", b.ADKIM, []string{"r", "s"}}, {"aspf", b.ASPF, []string{"r", "s"}},
		} {
			if oneOf(tag.v, tag.ok...) {
				rec += "; " + tag.k + "=" + tag.v
			}
		}
		if b.FO != "" && !slices.ContainsFunc(strings.Split(b.FO, ":"), func(v string) bool { return !oneOf(strings.TrimSpace(v), "0", "1", "d", "s") }) {
			rec += "; fo=" + b.FO
		}
		if oneOf(b.PSD, "y", "n", "u") {
			rec += "; psd=" + b.PSD
		}
		out := map[string]any{"dmarc_record": rec}
		if b.Publish && len(rec) > 255 {
			out["published"] = false
			out["publish_error"] = "Cannot publish: record exceeds 255 character limit for Route53 TXT records"
		} else if b.Publish && d.HostedDmarc {
			d.record = rec
			out["published"] = true
		} else if b.Publish {
			out["published"] = false
			out["publish_error"] = "Cannot publish: hosted_dmarc is not enabled for this domain."
		}
		reply(w, 200, out)
	default:
		reply(w, 404, map[string]any{"message": "no route"})
	}
}

// rejectsJSONFalse mirrors the API's parameter validation: a boolean param declared as
// [true, false, 'true', 'false'] rejects a JSON false as blank. It returns the first such param.
func rejectsJSONFalse(r *http.Request) string {
	if r.Body == nil || (r.Method != http.MethodPost && r.Method != http.MethodPut) {
		return ""
	}
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	for _, m := range []any{body, body["domain"]} {
		obj, _ := m.(map[string]any)
		for k, v := range obj {
			if v == false {
				return k
			}
		}
	}
	return ""
}

// The fake must reject a JSON false like the real API does, or a client regression goes unnoticed.
func TestFakeRejectsJSONFalse(t *testing.T) {
	f := newFakeAPI(t)
	for body, want := range map[string]int{
		`{"domain":{"address":"a.example.com","rua_report":"true","ruf_report":false}}`:   422,
		`{"domain":{"address":"a.example.com","rua_report":"true","ruf_report":"false"}}`: 201,
	} {
		req, _ := http.NewRequest(http.MethodPost, f.srv.URL+"/v2/accounts/1/domains", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer fake-token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s: status %d, want %d", body, resp.StatusCode, want)
		}
	}
}
