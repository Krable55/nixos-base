package views

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// Values the Python tests say must never reach the TV, whatever the row.
var dlSentinels = []string{"SENTINEL", "sentinel", "/data/", "5e471e1e0c0ffee0", "qbittorrent", "sabnzbd", "tracker.",
	"magnet:", "hak_", "api/v1", "192.168.", "10.0.0."}

var dlPrivateKeys = []string{"name", "path", "hash", "tracker", "downloader", "downloader_kind", "downloader_id",
	"source_name", "source_id", "requested_by", "category", "live_key", "refused_why", "import_folder", "title_id",
	"episodes", "slot_state", "client_item", "outside", "clear_waiting", "text", "state", "phase"}

func dlKeys(v any, into map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			into[k] = true
			dlKeys(e, into)
		}
	case []any:
		for _, e := range v {
			dlKeys(e, into)
		}
	}
}

func TestDownloadsPrivacyMixed(t *testing.T) {
	for _, kind := range []string{"all", "movies", "shows"} {
		_, body, err := BuildDownloads(kind, dlParts(t, "mixed"))
		if err != nil {
			t.Fatal(err)
		}
		text := string(body)
		for _, s := range dlSentinels {
			if strings.Contains(text, s) {
				t.Errorf("%s: %q reaches the TV", kind, s)
			}
		}
		var v any
		_ = json.Unmarshal(body, &v)
		keys := map[string]bool{}
		dlKeys(v, keys)
		for _, k := range dlPrivateKeys {
			if keys[k] {
				t.Errorf("%s: key %q reaches the TV", kind, k)
			}
		}
		bare := regexp.MustCompile(`"dl-[0-9a-f]{16}"`).ReplaceAllString(text, `"dl-"`)
		for n := 4018; n < 4032; n++ { // as the Python test; 4000 is inside "size":1400000000
			if strings.Contains(bare, fmt.Sprint(n)) {
				t.Errorf("%s: HolyArrs title id %d reaches the TV", kind, n)
			}
		}
		if strings.Contains(text, `"id":2`) || strings.Contains(text, `"id":3`) {
			t.Errorf("%s: a raw download id reaches the TV", kind)
		}
	}
}

// Every field a row can carry, filled with each payload in turn. Fields the TV never gets pass
// nothing at all. The three free-text fields it does get (title, covers, version) go through the
// shared private-text filter: URLs, addresses and credential-shaped tokens are dropped whole.
func TestDownloadsPrivacyPayloadMatrix(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	payloads := []string{"/data/torrents/SECRETPATH/x.mkv", "http://192.168.1.5:8080/api",
		"https://tracker.example/announce?passkey=abcdef0123456789abcd", "magnet:?xt=urn:btih:5e471e1e0c0ffee000000000000000000000000",
		"hak_SECRETZz9_-Zz9_-Zz9_-Zz9_-Zz9_-Zz9_-Zz9_-", "Heat.1995.2160p.UHD.BluRay.x265-SECRETGRP", "10.0.0.9",
		"C:\\Users\\secret\\x.mkv", "user:secret@host.example", "apikey=0123456789abcdef0123456789abcdef",
		"SECRET reason from the Downloader", "token sk_0123456789abcdefghij0123456789"}
	hidden := []string{"name", "path", "hash", "tracker", "downloader", "downloader_kind", "category", "requested_by",
		"source_name", "live_key", "refused_why", "import_folder", "label", "text", "state", "client_hint", "finished_at",
		"updated_at", "slot_state", "episodes", "protocol"}
	shown := []string{"title", "covers", "version"}
	// What the shared filter must drop from a shown field: URLs, addresses, credential-shaped text.
	filtered := map[string]bool{"http://192.168.1.5:8080/api": true, "10.0.0.9": true, "user:secret@host.example": true,
		"https://tracker.example/announce?passkey=abcdef0123456789abcd": true,
		"hak_SECRETZz9_-Zz9_-Zz9_-Zz9_-Zz9_-Zz9_-Zz9_-":                 true, "apikey=0123456789abcdef0123456789abcdef": true}
	run := func(field, payload, phase string) string {
		row := map[string]any{"id": json.Number("7"), "kind": "show", "phase": phase, "title": "Heat",
			"title_id": json.Number("4007"), "covers": "S01E01", "version": "1080p", field: payload}
		view := parseDownloadView(ids, map[string]any{"downloads": []any{row}})
		_, body, err := BuildDownloads("all", map[string]Part{downloadsViewName: {Fetched: dlNow, Value: view}})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	cells := 0
	for _, payload := range payloads {
		for _, phase := range []string{"downloading", "done", "stalled", "failed"} {
			for _, field := range hidden {
				body := run(field, payload, phase)
				for _, s := range []string{"SECRET", "secret", "192.168", "10.0.0.9", "passkey", "5e471e1e0c0ffee0", "hak_",
					"apikey", "/data/", "C:\\", "@host", "4007", "sk_0123"} {
					if strings.Contains(body, s) {
						t.Errorf("%q in hidden field %s (%s) leaks %q", payload, field, phase, s)
					}
				}
				cells++
			}
			for _, field := range shown {
				body := run(field, payload, phase)
				if filtered[payload] && strings.Contains(body, payload[:6]) {
					t.Errorf("%q in %s (%s) passes the private-text filter: %s", payload, field, phase, body)
				}
				if strings.Contains(body, "4007") {
					t.Errorf("the title id leaks with %q in %s", payload, field)
				}
				cells++
			}
		}
	}
	t.Logf("%d cells: hidden fields pass nothing; shown fields drop URLs, addresses and credentials", cells)
}

// Known gap, kept for parity with downloads.py (report gap 1): the shared filter does not treat a
// filesystem path, a Windows path, a magnet link's infohash or a release-shaped name as private, so in
// title, covers and version such text reaches the TV as Python sends it. This test pins that: if the
// shared filter is tightened, it fails and the gap can be closed.
func TestDownloadsPrivacyKnownPassThrough(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	for _, payload := range []string{"/data/torrents/x.mkv", "C:\\Users\\x.mkv",
		"magnet:?xt=urn:btih:5e471e1e0c0ffee000000000000000000000000", "Heat.1995.2160p.UHD.BluRay.x265-GRP"} {
		row := map[string]any{"id": json.Number("7"), "kind": "movie", "phase": "waiting", "title": payload}
		view := parseDownloadView(ids, map[string]any{"downloads": []any{row}})
		if len(view.Rows) != 1 || view.Rows[0].Item.Title != payload {
			t.Errorf("%q: the pass-through changed (%+v): update report gap 1", payload, view.Rows)
		}
	}
}

// The response types hold only allowlisted public fields.
func TestDownloadsResponseFieldsAreAllowlisted(t *testing.T) {
	allowed := map[string]bool{"schema_version": true, "generated_at": true, "source": true, "type": true,
		"active_count": true, "free_bytes": true, "groups": true, "id": true, "heading": true, "count": true,
		"items": true, "kind": true, "title": true, "stage": true, "label": true, "progress": true, "year": true,
		"covers": true, "version": true, "note": true, "size": true, "speed": true, "eta": true, "finished_at": true,
		"poster": true,
		// downloads.v2 write-rollout extensions, set only when writes are on.
		"attention_count": true, "actions": true,
		// G-05: the row's title as kind:tmdb, set only when writes are on and the title maps.
		"to": true}
	for _, typ := range []reflect.Type{reflect.TypeOf(DownloadsResponse{}), reflect.TypeOf(DownloadsGroup{}),
		reflect.TypeOf(DownloadItem{})} {
		for i := range typ.NumField() {
			tag := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
			if !allowed[tag] {
				t.Errorf("%s.%s is sent as %q, which is not allowlisted", typ.Name(), typ.Field(i).Name, tag)
			}
		}
	}
}
