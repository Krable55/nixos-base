package contract

import (
	"encoding/json"
	"reflect"
	"testing"
)

type wire struct {
	SchemaVersion int `json:"schema_version"`
	Error         struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		Retryable *bool  `json:"retryable"`
	} `json:"error"`
}

func decode(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("body is not JSON: %v: %s", err, body)
	}
	return v
}

func TestGeneralErrorTable(t *testing.T) {
	want := map[int][3]any{
		400: {"bad_request", "The request is not allowed.", false},
		403: {"forbidden", "The request is not allowed.", false},
		404: {"not_found", "Not found.", false},
		405: {"method_not_allowed", "Only GET is allowed.", false},
		416: {"bad_range", "The range is not allowed.", false},
		429: {"rate_limited", "The preview limit is reached.", true},
		500: {"internal", "The proxy failed.", false},
		502: {"bad_gateway", "The video is not available.", true},
		503: {"upstream_unavailable", "Titles are temporarily unavailable.", true},
	}
	for status, w := range want {
		body, ok := General.Body(status)
		if !ok {
			t.Fatalf("General has no %d", status)
		}
		got := decode(t, body)
		exp := map[string]any{
			"schema_version": float64(1),
			"error":          map[string]any{"code": w[0], "message": w[1], "retryable": w[2]},
		}
		if !reflect.DeepEqual(got, exp) {
			t.Errorf("General %d = %s, want %v", status, body, exp)
		}
	}
	if _, ok := General.Body(418); ok {
		t.Errorf("unknown status must not have a body")
	}
}

func TestSearchAndTitleReword429Only(t *testing.T) {
	cases := []struct {
		table Table
		say   string
	}{{Search, "Too many searches. Try again shortly."}, {Title, "Too many titles. Try again shortly."}}
	for _, c := range cases {
		var w wire
		body, _ := c.table.Body(429)
		if err := json.Unmarshal(body, &w); err != nil || w.Error.Message != c.say || w.Error.Code != "rate_limited" ||
			w.Error.Retryable == nil || !*w.Error.Retryable {
			t.Errorf("429 = %s", body)
		}
		for status := range General {
			if status == 429 {
				continue
			}
			a, _ := General.Body(status)
			b, _ := c.table.Body(status)
			if string(a) != string(b) {
				t.Errorf("status %d differs from General: %s vs %s", status, a, b)
			}
		}
	}
}

func TestPreviewErrorTable(t *testing.T) {
	cases := map[int][3]any{
		404: {"not_found", "No preview is available.", false},
		503: {"unavailable", "The preview cannot be resolved.", true},
	}
	for status, w := range cases {
		body, ok := Preview.Body(status)
		exp := map[string]any{
			"schema_version": float64(1),
			"error":          map[string]any{"code": w[0], "message": w[1], "retryable": w[2]},
		}
		if !ok || !reflect.DeepEqual(decode(t, body), exp) {
			t.Errorf("Preview %d = %s", status, body)
		}
	}
	if len(Preview) != 2 {
		t.Errorf("Preview must hold exactly 404 and 503, has %d", len(Preview))
	}
}

// library.v2's eight codes, byte for byte as contract/library.v2.json gives them.
func TestLibraryErrorTable(t *testing.T) {
	want := map[int]string{
		400: `{"code":"bad_request","message":"The request is not allowed.","retryable":false}`,
		403: `{"code":"not_allowed","message":"The media server refused the request.","retryable":false}`,
		404: `{"code":"not_found","message":"Not found.","retryable":false}`,
		405: `{"code":"method_not_allowed","message":"Only GET is allowed.","retryable":false}`,
		410: `{"code":"gone","message":"This title is no longer in the library.","retryable":false}`,
		429: `{"code":"rate_limited","message":"Too many titles. Try again shortly.","retryable":true}`,
		500: `{"code":"internal","message":"The proxy failed.","retryable":false}`,
		503: `{"code":"upstream_unavailable","message":"The library is temporarily unavailable.","retryable":true}`,
	}
	for status, w := range want {
		if body, ok := Library.Body(status); !ok || string(body) != `{"schema_version":1,"error":`+w+`}` {
			t.Errorf("Library %d = %s, want %s", status, body, w)
		}
	}
	if len(Library) != len(want) {
		t.Errorf("Library holds %d statuses, want exactly %d", len(Library), len(want))
	}
	if _, ok := General.Body(410); ok || General[403].Code != "forbidden" {
		t.Errorf("General changed: 410 present %v, 403 %+v", ok, General[403])
	}
}

func TestErrorBodyHasRetryableEvenWhenFalse(t *testing.T) {
	body, _ := General.Body(404)
	if string(body) != `{"schema_version":1,"error":{"code":"not_found","message":"Not found.","retryable":false}}` {
		t.Errorf("body = %s", body)
	}
}
