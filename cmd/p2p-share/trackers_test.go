package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeTrackersCanonicalisesAndDedupes(t *testing.T) {
	got, err := normalizeTrackers([]string{
		"http://127.0.0.1:6969",
		"http://127.0.0.1:6969/",
		"http://127.0.0.1:6969/announce",
		"https://tracker.example.com:8443",
		" https://tracker.example.com:8443/ ",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"http://127.0.0.1:6969", "https://tracker.example.com:8443"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeTrackers = %v, want %v", got, want)
	}
}

func TestNormalizeTrackersRejectsBadURL(t *testing.T) {
	for _, bad := range []string{"127.0.0.1:6969", "ftp://host", "http://", ""} {
		if _, err := normalizeTrackers([]string{"http://127.0.0.1:6969", bad}); err == nil {
			t.Errorf("normalizeTrackers accepted %q", bad)
		} else if !strings.Contains(err.Error(), "-tracker") {
			t.Errorf("error for %q does not name the flag: %v", bad, err)
		}
	}
	if got, err := normalizeTrackers(nil); err != nil || len(got) != 0 {
		t.Errorf("normalizeTrackers(nil) = %v, %v", got, err)
	}
}

func TestDedupeTrackersKeepsInvalidHints(t *testing.T) {
	got := dedupeTrackers([]string{
		"http://127.0.0.1:6969/",
		"",
		"not a url",
		"http://127.0.0.1:6969",
		"not a url",
	})
	want := []string{"http://127.0.0.1:6969", "not a url"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("dedupeTrackers = %v, want %v", got, want)
	}
}
