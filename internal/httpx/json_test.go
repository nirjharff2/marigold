package httpx_test

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"marigold/internal/httpx"
	"marigold/internal/obs"
)

// payload is the T of the ReadJSON tests.
type payload struct {
	Name string `json:"name"`
	N    int    `json:"n,omitzero"`
}

// named returns a JSON object {"name":"aaa…"} of exactly size bytes.
func named(size int) string {
	const frame = len(`{"name":""}`)
	return `{"name":"` + strings.Repeat("a", size-frame) + `"}`
}

// readJSON calls ReadJSON[payload] on a request with that body.
func readJSON(t *testing.T, body []byte, maxBytes int64) (payload, error, *httptest.ResponseRecorder) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	got, err := httpx.ReadJSON[payload](rec, req, maxBytes)
	return got, err, rec
}

// checkUntouched asserts that nothing was written to rec.
func checkUntouched(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Body.Len() != 0 || len(rec.Header()) != 0 || rec.Code != http.StatusOK {
		t.Errorf("ReadJSON wrote a response on success: status %d, headers %v, body %q", rec.Code, rec.Header(), rec.Body.String())
	}
}

// AC-03-3: ReadJSON returns the value and nil, and writes nothing, for a
// body that is exactly one JSON value decoding into T, surrounded by
// optional white space and at most maxBytes long.
func TestReadJSONAcceptsAWellFormedBody(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		maxBytes int64
		want     payload
	}{
		{"one member", `{"name":"a"}`, 64, payload{Name: "a"}},
		{"white space around", " \t\r\n{\"name\":\"a\"}\n\n ", 64, payload{Name: "a"}},
		{"white space inside", `{ "name" : "a" , "n" : 7 }`, 64, payload{Name: "a", N: 7}},
		{"both members", `{"name":"a","n":7}`, 64, payload{Name: "a", N: 7}},
		{"the members in another order", `{"n":7,"name":"a"}`, 64, payload{Name: "a", N: 7}},
		{"no member", `{}`, 64, payload{}},
		{"a name in Bangla", `{"name":"অতিথি"}`, 64, payload{Name: "অতিথি"}},
		{"an escaped name", `{"name":"A\n"}`, 64, payload{Name: "A\n"}},
		{"exactly maxBytes", named(64), 64, payload{Name: strings.Repeat("a", 53)}},
		{"exactly maxBytes with white space", named(60) + "    ", 64, payload{Name: strings.Repeat("a", 49)}},
		{"100 000 bytes under the default cap", named(100_000), 0, payload{Name: strings.Repeat("a", 100_000-11)}},
		{"100 000 bytes under a negative cap", named(100_000), -1, payload{Name: strings.Repeat("a", 100_000-11)}},
		{"exactly the default cap of 1 MiB", named(1 << 20), 0, payload{Name: strings.Repeat("a", 1<<20-11)}},
	}
	// The contract names the decoder and its option; it must accept every
	// body with the expected value, or the case is an error of the test.
	for _, tc := range tests {
		var probe payload
		if err := json.Unmarshal([]byte(tc.body), &probe, json.RejectUnknownMembers(true)); err != nil || probe != tc.want {
			t.Fatalf("test error: encoding/json/v2 with RejectUnknownMembers decodes the body of the case %q with the error %v and not as the expected value", tc.name, err)
		}
		limit := tc.maxBytes
		if limit <= 0 {
			limit = 1 << 20
		}
		if int64(len(tc.body)) > limit {
			t.Fatalf("test error: the body of the case %q has %d bytes, more than the cap of %d", tc.name, len(tc.body), limit)
		}
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err, rec := readJSON(t, []byte(tc.body), tc.maxBytes)
			if err != nil {
				t.Fatalf("ReadJSON returned the error %v, want nil", err)
			}
			if got != tc.want {
				t.Errorf("ReadJSON returned a value with a name of %d bytes and n = %d, want %d bytes and %d", len(got.Name), got.N, len(tc.want.Name), tc.want.N)
			}
			checkUntouched(t, rec)
		})
	}

	t.Run("the content type of the request is not checked", func(t *testing.T) {
		for _, contentType := range []string{"", "text/plain", "application/x-www-form-urlencoded", "application/json"} {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(`{"name":"a"}`))
			if contentType != "" {
				req.Header.Set("Content-Type", contentType)
			}
			rec := httptest.NewRecorder()
			got, err := httpx.ReadJSON[payload](rec, req, 64)
			if err != nil || got.Name != "a" {
				t.Errorf("ReadJSON with the Content-Type %q returned %+v, %v, want the value and nil", contentType, got, err)
			}
		}
	})

	t.Run("another T", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(` [1, 2, 3] `))
		got, err := httpx.ReadJSON[[]int](httptest.NewRecorder(), req, 64)
		if err != nil || !slices.Equal(got, []int{1, 2, 3}) {
			t.Errorf("ReadJSON[[]int] returned %v, %v, want [1 2 3] and nil", got, err)
		}
	})
}

// AC-03-3: ReadJSON writes the 400 problem invalid_json and returns the zero
// T and an error wrapping ErrInvalidJSON for an unknown member, a member
// name in another case, a duplicate member, trailing data, a wrong type,
// malformed or truncated JSON, invalid UTF-8 and an empty body.
func TestReadJSONRejectsAnInvalidBody(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"an unknown member", `{"name":"a","x":1}`},
		{"only an unknown member", `{"x":1}`},
		{"a member name in another case", `{"Name":"a"}`},
		{"a member name in upper case", `{"NAME":"a"}`},
		{"a duplicate member", `{"name":"a","name":"b"}`},
		{"a duplicate member with equal values", `{"n":1,"n":1}`},
		{"a second value", `{"name":"a"} {}`},
		{"a second value without a space", `{"name":"a"}{"name":"b"}`},
		{"a letter after the value", `{"name":"a"}x`},
		{"a comma after the value", `{"name":"a"},`},
		{"a number where a string is declared", `{"name":1}`},
		{"a string where a number is declared", `{"name":"a","n":"7"}`},
		{"a fraction where an integer is declared", `{"n":1.5}`},
		{"an object where a string is declared", `{"name":{}}`},
		{"truncated after the brace", `{`},
		{"truncated inside a string", `{"name":"a`},
		{"truncated before the closing brace", `{"name":"a"`},
		{"the empty body", ``},
		{"white space only", " \n\t "},
		{"an array", `[]`},
		{"a string", `"a"`},
		{"a number", `7`},
		{"a trailing comma", `{"name":"a",}`},
		{"single quotes", `{'name':'a'}`},
		{"a comment", `{"name":"a"} // note`},
		{"invalid UTF-8 in a value", "{\"name\":\"\xff\"}"},
		{"invalid UTF-8 in a member name", "{\"na\xffme\":\"a\"}"},
		{"a byte order mark", "\xef\xbb\xbf{\"name\":\"a\"}"},
		{"not JSON", `name=a`},
	}
	// The contract names the decoder and its option; it must refuse every
	// body too, or the case is an error of the test.
	for _, tc := range tests {
		var probe payload
		if json.Unmarshal([]byte(tc.body), &probe, json.RejectUnknownMembers(true)) == nil {
			t.Fatalf("test error: encoding/json/v2 with RejectUnknownMembers accepts the body %q of the case %q", tc.body, tc.name)
		}
		if len(tc.body) > 64 {
			t.Fatalf("test error: the body of the case %q has %d bytes, more than the cap of 64", tc.name, len(tc.body))
		}
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err, rec := readJSON(t, []byte(tc.body), 64)
			if !errors.Is(err, httpx.ErrInvalidJSON) {
				t.Errorf("ReadJSON returned the error %v, want one wrapping ErrInvalidJSON", err)
			}
			if errors.Is(err, httpx.ErrBodyTooLarge) {
				t.Errorf("ReadJSON returned %v for a body of %d bytes under a cap of 64, want ErrInvalidJSON only", err, len(tc.body))
			}
			if got != (payload{}) {
				t.Errorf("ReadJSON returned %+v next to its error, want the zero value", got)
			}
			checkProblem(t, "the response of ReadJSON", rec, http.StatusBadRequest, "invalid_json")
			if tc.body != "" && len(tc.body) > 8 && strings.Contains(rec.Body.String(), tc.body) {
				t.Errorf("the problem holds the body of the request: %s", rec.Body.String())
			}
		})
	}
}

// AC-03-3: ReadJSON writes the 413 problem body_too_large and returns the
// zero T and an error wrapping ErrBodyTooLarge for a body longer than the
// cap.
func TestReadJSONRejectsABodyOverTheCap(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		maxBytes int64
	}{
		{"one byte over a cap of 64", named(65), 64},
		{"far over a cap of 64", named(4096), 64},
		{"a value under the cap followed by white space beyond it", `{"name":"a"}` + strings.Repeat(" ", 60), 64},
		{"one byte over a cap of 12", `{"name":"ab"}`, 12},
		{"one byte over the default cap", named(1<<20 + 1), 0},
		{"one byte over the default cap, negative maxBytes", named(1<<20 + 1), -5},
	}
	for _, tc := range tests {
		limit := tc.maxBytes
		if limit <= 0 {
			limit = 1 << 20
		}
		if int64(len(tc.body)) <= limit {
			t.Fatalf("test error: the body of the case %q has %d bytes, within the cap of %d", tc.name, len(tc.body), limit)
		}
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err, rec := readJSON(t, []byte(tc.body), tc.maxBytes)
			if !errors.Is(err, httpx.ErrBodyTooLarge) {
				t.Errorf("ReadJSON returned the error %v for a body of %d bytes, want one wrapping ErrBodyTooLarge", err, len(tc.body))
			}
			if errors.Is(err, httpx.ErrInvalidJSON) {
				t.Errorf("ReadJSON returned %v, want ErrBodyTooLarge only", err)
			}
			if got != (payload{}) {
				t.Errorf("ReadJSON returned a value next to its error, want the zero value")
			}
			checkProblem(t, "the response of ReadJSON", rec, http.StatusRequestEntityTooLarge, "body_too_large")
		})
	}
}

// AC-03-3: ReadJSON never panics. It returns nil and writes nothing, or it
// returns the zero value with one of its two sentinels and has written the
// complete problem of that sentinel. A body within the cap is accepted
// exactly when it is one JSON value that decodes into T with unknown members
// rejected; a body it calls too large is longer than the cap.
func FuzzReadJSON(f *testing.F) {
	for _, seed := range []string{
		`{"name":"a"}`, " {\"name\":\"a\"}\n", `{"name":"a","x":1}`, `{"Name":"a"}`, `{"name":"a","name":"b"}`,
		`{"name":"a"} {}`, `{"name":"a"}x`, `{"name":1}`, `{`, ``, `[]`, `{"name":"a","n":7}`, `{"n":1.5}`,
		"{\"name\":\"\xff\"}", `{"name":"অতিথি"}`, named(64), named(65), named(300), `{}`, " ",
	} {
		f.Add([]byte(seed))
	}
	const maxBytes = 64
	f.Fuzz(func(t *testing.T, body []byte) {
		got, err, rec := readJSON(t, body, maxBytes)

		var want payload
		valid := json.Unmarshal(body, &want, json.RejectUnknownMembers(true)) == nil

		switch {
		case err == nil:
			if len(body) > maxBytes {
				t.Fatalf("ReadJSON accepted a body of %d bytes under a cap of %d", len(body), maxBytes)
			}
			if !valid {
				t.Fatalf("ReadJSON accepted the body %q, which is not one JSON value decoding into T", body)
			}
			if got != want {
				t.Fatalf("ReadJSON(%q) = %+v, want %+v", body, got, want)
			}
			checkUntouched(t, rec)
		case errors.Is(err, httpx.ErrBodyTooLarge):
			if len(body) <= maxBytes {
				t.Fatalf("ReadJSON called a body of %d bytes too large under a cap of %d", len(body), maxBytes)
			}
			if got != (payload{}) {
				t.Fatalf("ReadJSON returned %+v next to ErrBodyTooLarge, want the zero value", got)
			}
			checkProblem(t, "the response of ReadJSON", rec, http.StatusRequestEntityTooLarge, "body_too_large")
		case errors.Is(err, httpx.ErrInvalidJSON):
			if valid && len(body) <= maxBytes {
				t.Fatalf("ReadJSON rejected the body %q, which is one JSON value decoding into T", body)
			}
			if got != (payload{}) {
				t.Fatalf("ReadJSON returned %+v next to ErrInvalidJSON, want the zero value", got)
			}
			checkProblem(t, "the response of ReadJSON", rec, http.StatusBadRequest, "invalid_json")
		default:
			t.Fatalf("ReadJSON returned the error %v, want nil or one of its two sentinels", err)
		}
	})
}

// memberNames returns the names of the members of a JSON object in the order
// in which they are written.
func memberNames(t *testing.T, body []byte) []string {
	t.Helper()
	dec := jsontext.NewDecoder(bytes.NewReader(body))
	if tok, err := dec.ReadToken(); err != nil || tok.Kind() != '{' {
		t.Fatalf("the body does not begin a JSON object: %v\n%s", err, body)
	}
	var names []string
	for dec.PeekKind() != '}' {
		tok, err := dec.ReadToken()
		if err != nil {
			t.Fatalf("read a member name: %v\n%s", err, body)
		}
		names = append(names, tok.String())
		if err := dec.SkipValue(); err != nil {
			t.Fatalf("skip a member value: %v\n%s", err, body)
		}
	}
	return names
}

// AC-03-16: WriteProblem writes p as application/problem+json with the
// status p.Status, Cache-Control: no-store and X-Content-Type-Options:
// nosniff, its members in the order type, title, status, detail, instance,
// code and the last three absent when empty. It fills an empty Type with
// about:blank, an empty Title with the status text, a Status outside 100 to
// 599 with 500, and an empty Instance with the trace id of the request.
func TestWriteProblemAppliesItsDefaults(t *testing.T) {
	if names := memberNames(t, []byte(` {"a": 1, "b": {"c": [2]}, "d": "e"} `)); !slices.Equal(names, []string{"a", "b", "d"}) {
		t.Fatalf("test error: memberNames returns %q for an object with the members a, b and d", names)
	}
	tests := []struct {
		name    string
		traceID string // the trace id in the context of the request; "" for none
		in      httpx.Problem
		status  int
		want    map[string]any
		order   []string
	}{
		{
			name:   "the zero Problem",
			in:     httpx.Problem{},
			status: 500,
			want:   map[string]any{"type": "about:blank", "title": "Internal Server Error", "status": 500.0},
			order:  []string{"type", "title", "status"},
		},
		{
			name:   "every member given",
			in:     httpx.Problem{Status: 422, Title: "T", Type: "urn:x", Instance: "i", Detail: "d", Code: "c"},
			status: 422,
			want:   map[string]any{"type": "urn:x", "title": "T", "status": 422.0, "detail": "d", "instance": "i", "code": "c"},
			order:  []string{"type", "title", "status", "detail", "instance", "code"},
		},
		{
			name:    "a given instance wins over the trace id",
			traceID: "req-42",
			in:      httpx.Problem{Status: 422, Title: "T", Type: "urn:x", Instance: "i"},
			status:  422,
			want:    map[string]any{"type": "urn:x", "title": "T", "status": 422.0, "instance": "i"},
			order:   []string{"type", "title", "status", "instance"},
		},
		{
			name:    "the instance from the trace id",
			traceID: "req-42",
			in:      httpx.Problem{Status: 404, Code: "not_found", Detail: "no route matches this request"},
			status:  404,
			want: map[string]any{"type": "about:blank", "title": "Not Found", "status": 404.0,
				"detail": "no route matches this request", "instance": "urn:marigold:trace:req-42", "code": "not_found"},
			order: []string{"type", "title", "status", "detail", "instance", "code"},
		},
		{
			name:   "no instance without a trace id",
			in:     httpx.Problem{Status: 409, Code: "conflict"},
			status: 409,
			want:   map[string]any{"type": "about:blank", "title": "Conflict", "status": 409.0, "code": "conflict"},
			order:  []string{"type", "title", "status", "code"},
		},
		{
			name:   "a status of 0",
			in:     httpx.Problem{Code: "c"},
			status: 500,
			want:   map[string]any{"type": "about:blank", "title": "Internal Server Error", "status": 500.0, "code": "c"},
			order:  []string{"type", "title", "status", "code"},
		},
		{
			name:   "a status of 99",
			in:     httpx.Problem{Status: 99},
			status: 500,
			want:   map[string]any{"type": "about:blank", "title": "Internal Server Error", "status": 500.0},
			order:  []string{"type", "title", "status"},
		},
		{
			name:   "a status of 600",
			in:     httpx.Problem{Status: 600},
			status: 500,
			want:   map[string]any{"type": "about:blank", "title": "Internal Server Error", "status": 500.0},
			order:  []string{"type", "title", "status"},
		},
		{
			name:   "a negative status",
			in:     httpx.Problem{Status: -404, Detail: "d"},
			status: 500,
			want:   map[string]any{"type": "about:blank", "title": "Internal Server Error", "status": 500.0, "detail": "d"},
			order:  []string{"type", "title", "status", "detail"},
		},
		{
			name:   "a title given for a status of 0",
			in:     httpx.Problem{Title: "Mine"},
			status: 500,
			want:   map[string]any{"type": "about:blank", "title": "Mine", "status": 500.0},
			order:  []string{"type", "title", "status"},
		},
		{
			name:   "the status 503",
			in:     httpx.Problem{Status: 503, Code: "not_ready"},
			status: 503,
			want:   map[string]any{"type": "about:blank", "title": "Service Unavailable", "status": 503.0, "code": "not_ready"},
			order:  []string{"type", "title", "status", "code"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.traceID != "" {
				ctx = obs.WithTrace(ctx, tc.traceID)
			}
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/zz-path-7f3a", nil)
			rec := httptest.NewRecorder()
			rec.Header().Set("Retry-After", "7")
			rec.Header().Set("WWW-Authenticate", "Bearer")

			httpx.WriteProblem(rec, req, tc.in)

			if rec.Code != tc.status {
				t.Errorf("status %d, want %d", rec.Code, tc.status)
			}
			if got := rec.Header().Get("Content-Type"); got != problemType {
				t.Errorf("Content-Type = %q, want %q", got, problemType)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want \"no-store\"", got)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want \"nosniff\"", got)
			}
			if rec.Header().Get("Retry-After") != "7" || rec.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("WriteProblem removed a header that was set before the call: %v", rec.Header())
			}
			got := decodeObject(t, rec.Body.Bytes())
			if !maps.Equal(got, tc.want) {
				t.Errorf("the document is %s, want %v", rec.Body.Bytes(), tc.want)
			}
			if names := memberNames(t, rec.Body.Bytes()); !slices.Equal(names, tc.order) {
				t.Errorf("the members are written as %q, want the order %q", names, tc.order)
			}
			if strings.Contains(rec.Body.String(), "zz-path-7f3a") {
				t.Errorf("the document holds the path of the request: %s", rec.Body.String())
			}
		})
	}
}

// AC-03-16: the worked example of the contract: Error with 404, not_found
// and a detail on a request whose trace id is req-42 writes the document of
// the contract, and Error writes exactly what WriteProblem writes for
// Problem{Status, Code, Detail}.
func TestErrorEqualsWriteProblem(t *testing.T) {
	const example = `{"type":"about:blank","title":"Not Found","status":404,"detail":"no route matches this request","instance":"urn:marigold:trace:req-42","code":"not_found"}`
	req := httptest.NewRequestWithContext(obs.WithTrace(t.Context(), "req-42"), http.MethodGet, "/nope", nil)
	rec := httptest.NewRecorder()
	httpx.Error(rec, req, 404, "not_found", "no route matches this request")
	if rec.Code != http.StatusNotFound {
		t.Errorf("Error wrote the status %d, want 404", rec.Code)
	}
	// White space and a trailing newline are not part of the contract.
	var got, want bytes.Buffer
	for dst, src := range map[*bytes.Buffer][]byte{&got: rec.Body.Bytes(), &want: []byte(example)} {
		value := jsontext.Value(bytes.Clone(src))
		if err := value.Compact(); err != nil {
			t.Fatalf("the body of Error is not one JSON value: %v\n%s", err, src)
		}
		dst.Write(value)
	}
	if got.String() != want.String() {
		t.Errorf("Error wrote\n%s\nwant\n%s", got.String(), want.String())
	}
	decodeProblem(t, rec)

	tests := []struct {
		name    string
		traceID string
		status  int
		code    string
		detail  string
	}{
		{"404 with a trace id", "req-42", 404, "not_found", "d"},
		{"404 without a trace id", "", 404, "not_found", "d"},
		{"429 without a detail", "req-7", 429, "rate_limited", ""},
		{"500 without a code", "", 500, "", "d"},
		{"a status of 0", "req-9", 0, "internal", ""},
		{"a status of 700", "", 700, "c", "d"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.traceID != "" {
				ctx = obs.WithTrace(ctx, tc.traceID)
			}
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
			byError, byWriteProblem := httptest.NewRecorder(), httptest.NewRecorder()
			httpx.Error(byError, req, tc.status, tc.code, tc.detail)
			httpx.WriteProblem(byWriteProblem, req, httpx.Problem{Status: tc.status, Code: tc.code, Detail: tc.detail})

			if byError.Code != byWriteProblem.Code {
				t.Errorf("Error wrote the status %d and WriteProblem %d", byError.Code, byWriteProblem.Code)
			}
			if !bytes.Equal(byError.Body.Bytes(), byWriteProblem.Body.Bytes()) {
				t.Errorf("Error wrote\n%s\nand WriteProblem\n%s\nwant the same bytes", byError.Body.Bytes(), byWriteProblem.Body.Bytes())
			}
			if !maps.EqualFunc(byError.Header(), byWriteProblem.Header(), slices.Equal[[]string]) {
				t.Errorf("Error wrote the headers %v and WriteProblem %v, want the same", byError.Header(), byWriteProblem.Header())
			}
		})
	}
}

// unencodable is a value that refuses to be encoded.
type unencodable struct{ Note string }

func (unencodable) MarshalJSONTo(*jsontext.Encoder) error {
	return errors.New("refused zz-encode-7f3a")
}

// AC-03-16: WriteJSON writes the status, the content type application/json;
// charset=utf-8 and the value; null for nil; the status only for 204 and
// 304; and for a value that cannot be encoded 500 with the problem internal
// and nothing of the value.
func TestWriteJSON(t *testing.T) {
	t.Run("a value", func(t *testing.T) {
		rec := httptest.NewRecorder()
		httpx.WriteJSON(rec, http.StatusCreated, map[string]int{"n": 1})
		checkJSON(t, "WriteJSON(201, {n:1})", rec, http.StatusCreated, map[string]any{"n": 1.0})
	})

	t.Run("a struct with a name in Bangla", func(t *testing.T) {
		rec := httptest.NewRecorder()
		httpx.WriteJSON(rec, http.StatusOK, payload{Name: "অতিথি", N: 3})
		checkJSON(t, "WriteJSON(200, payload)", rec, http.StatusOK, map[string]any{"name": "অতিথি", "n": 3.0})
	})

	t.Run("nil is null", func(t *testing.T) {
		rec := httptest.NewRecorder()
		httpx.WriteJSON(rec, http.StatusOK, nil)
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "null" {
			t.Errorf("WriteJSON(200, nil) wrote %d and %q, want 200 and null", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); got != jsonType {
			t.Errorf("Content-Type = %q, want %q", got, jsonType)
		}
	})

	t.Run("headers set before are kept", func(t *testing.T) {
		rec := httptest.NewRecorder()
		rec.Header().Set("Cache-Control", "no-store")
		httpx.WriteJSON(rec, http.StatusAccepted, map[string]string{"status": "sent"})
		checkJSON(t, "WriteJSON(202)", rec, http.StatusAccepted, map[string]any{"status": "sent"})
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Error("WriteJSON removed a header that was set before the call")
		}
	})

	for _, status := range []int{http.StatusNoContent, http.StatusNotModified} {
		t.Run(http.StatusText(status)+" has no body", func(t *testing.T) {
			rec := httptest.NewRecorder()
			httpx.WriteJSON(rec, status, "x")
			if rec.Code != status {
				t.Errorf("WriteJSON(%d) wrote the status %d", status, rec.Code)
			}
			if rec.Body.Len() != 0 {
				t.Errorf("WriteJSON(%d) wrote the body %q, want none", status, rec.Body.String())
			}
			if got := rec.Header().Values("Content-Type"); len(got) != 0 {
				t.Errorf("WriteJSON(%d) set the Content-Type %q, want none", status, got)
			}
		})
	}

	t.Run("a value that cannot be encoded", func(t *testing.T) {
		for name, value := range map[string]any{
			"a channel":                 make(chan int),
			"a function":                func() {},
			"a type that refuses":       unencodable{Note: "zz-note-7f3a"},
			"a map that holds a refuse": map[string]any{"ok": 1, "bad": unencodable{Note: "zz-note-7f3a"}},
		} {
			rec := httptest.NewRecorder()
			httpx.WriteJSON(rec, http.StatusOK, value)
			checkProblem(t, "WriteJSON of "+name, rec, http.StatusInternalServerError, "internal")
			for _, forbidden := range []string{"zz-note-7f3a", "zz-encode-7f3a", `"ok"`} {
				if strings.Contains(rec.Body.String(), forbidden) {
					t.Errorf("WriteJSON of %s: the 500 holds %q, a part of the value or of the encoder's error: %s", name, forbidden, rec.Body.String())
				}
			}
		}
	})
}

// AC-03-16: WriteJSON encodes before it writes anything: a writer that
// records its calls sees the header and the body of the 500 only, never a
// part of a half-encoded value.
func TestWriteJSONEncodesBeforeItWrites(t *testing.T) {
	w := &orderedWriter{header: http.Header{}}
	httpx.WriteJSON(w, http.StatusOK, []any{"zz-first-7f3a", make(chan int)})
	if w.status != http.StatusInternalServerError {
		t.Errorf("WriteJSON of a value that fails late wrote the status %d, want 500", w.status)
	}
	if strings.Contains(w.body.String(), "zz-first-7f3a") {
		t.Errorf("WriteJSON wrote a part of a value that cannot be encoded: %q", w.body.String())
	}
	if w.headerCalls != 1 {
		t.Errorf("WriteJSON called WriteHeader %d times, want once", w.headerCalls)
	}
}

// orderedWriter is a ResponseWriter that records what it is given.
type orderedWriter struct {
	header      http.Header
	status      int
	headerCalls int
	body        bytes.Buffer
}

func (w *orderedWriter) Header() http.Header { return w.header }

func (w *orderedWriter) WriteHeader(status int) {
	w.headerCalls++
	if w.status == 0 {
		w.status = status
	}
}

func (w *orderedWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(p)
}

var _ io.Writer = (*orderedWriter)(nil)
