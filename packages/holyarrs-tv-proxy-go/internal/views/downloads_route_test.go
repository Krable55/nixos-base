package views

import (
	"regexp"
	"testing"
	"time"
)

func TestDownloadsTargetIsExact(t *testing.T) {
	for path, want := range map[string]string{
		"/tv/v2/downloads?type=all":    "all",
		"/tv/v2/downloads?type=movies": "movies",
		"/tv/v2/downloads?type=shows":  "shows",
	} {
		got, ok := DownloadsTarget(path)
		if !ok || got != want {
			t.Errorf("DownloadsTarget(%q) = %q, %v; want %q", path, got, ok, want)
		}
	}
	for _, path := range []string{"/tv/v2/downloads?type=ALL", "/tv/v2/downloads?type=all&x=1",
		"/tv/v2/downloads?x=1&type=all", "/tv/v2/downloads?type=all&type=all", "/tv/v2/downloads?type=%61ll",
		"/tv/v2/downloads?", "/tv/v2/downloads?type=", "/tv/v2/downloads/?type=all", "/tv/v2/downloads?type=music",
		"/tv/v2/downloads", "/tv/v2/downloads/", "/tv/v1/downloads", "/tv/v2/downloads?type=all\n",
		"//tv/v2/downloads?type=all", "/tv/v2/downloads?type=all#x", ""} {
		if got, ok := DownloadsTarget(path); ok {
			t.Errorf("DownloadsTarget(%q) = %q, true; want refused", path, got)
		}
	}
	if DownloadsPath != "/tv/v2/downloads" {
		t.Errorf("DownloadsPath = %q", DownloadsPath)
	}
}

func TestDownloadsCachePartitions(t *testing.T) {
	if DownloadsLive != (DownloadsCache{Fresh: 5 * time.Second, Stale: 120 * time.Second, Entries: 1}) {
		t.Errorf("live = %+v", DownloadsLive)
	}
	if DownloadsSlow != (DownloadsCache{Fresh: 300 * time.Second, Stale: 24 * time.Hour, Entries: 2}) {
		t.Errorf("slow = %+v", DownloadsSlow)
	}
	if DownloadsBytes != 30*1024 {
		t.Errorf("DownloadsBytes = %d", DownloadsBytes)
	}
}

func TestDownloadIDsAreKeyedStableAndDistinct(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	ids := NewDownloadIDs(key)
	// hmac-sha256(key, "download:31"), first 16 hex digits, as downloads.Downloads.opaque.
	if got := ids(31); got != "dl-59707b0a66589a16" || !regexp.MustCompile(`^dl-[0-9a-f]{16}$`).MatchString(got) {
		t.Fatalf("ids(31) = %q", got)
	}
	if ids(31) != ids(31) || ids(31) == ids(30) {
		t.Error("ids not stable or not distinct")
	}
	key[0] = 'X' // the ids keep their own copy of the key
	if NewDownloadIDs([]byte("0123456789abcdef0123456789abcdef"))(31) != ids(31) {
		t.Error("ids follow a changed key")
	}
	if NewDownloadIDs([]byte("other"))(31) == ids(31) {
		t.Error("ids do not depend on the key")
	}
}
