package kv

import "testing"

func TestParse(t *testing.T) {
	in := "authkey=DEADBEEF\ncfgversion=abc123\nuse_aes_gcm=true\n# a comment\n\nmgmt_url=http://u:8080/inform\nnoequalshere\n  spaced = value \n"
	got := Parse(in)
	want := map[string]string{
		"authkey":     "DEADBEEF",
		"cfgversion":  "abc123",
		"use_aes_gcm": "true",
		"mgmt_url":    "http://u:8080/inform",
		"spaced":      "value",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d keys, want %d: %v", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("key %q: got %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["noequalshere"]; ok {
		t.Error("line without '=' should be skipped")
	}
}

func TestParseEmpty(t *testing.T) {
	if len(Parse("")) != 0 {
		t.Error("empty text should yield no keys")
	}
}

// A value containing '=' keeps everything after the first '=' (split on first only).
func TestParseValueWithEquals(t *testing.T) {
	got := Parse("x=a=b=c")
	if got["x"] != "a=b=c" {
		t.Errorf("got %q, want %q", got["x"], "a=b=c")
	}
}
