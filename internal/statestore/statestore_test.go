package statestore

import (
	"os"
	"path/filepath"
	"testing"
)

func sample() Snapshot {
	return Snapshot{
		Authkey: "0123456789abcdef0123456789abcdef", CfgVersion: "cafe0001",
		UseAESGCM: true, InformURL: "http://192.168.1.1:8080/inform",
		MgmtCfg: "authkey=0123456789abcdef0123456789abcdef\ncfgversion=cafe0001", SystemCfg: "x=y",
	}
}

func TestSaveThenLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := Save(path, sample()); err != nil {
		t.Fatal(err)
	}
	got, found, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("found = false after save")
	}
	if got != sample() {
		t.Errorf("round-trip mismatch:\n got %+v\nwant %+v", got, sample())
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, found, err := Load(filepath.Join(t.TempDir(), "does-not-exist.json"))
	if err != nil {
		t.Fatalf("missing file should not error, got %v", err)
	}
	if found {
		t.Error("found should be false for a missing file")
	}
}

func TestSaveOverwritesAtomically(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := Save(path, sample()); err != nil {
		t.Fatal(err)
	}
	second := sample()
	second.Authkey = "ffffffffffffffffffffffffffffffff"
	if err := Save(path, second); err != nil {
		t.Fatal(err)
	}
	got, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Authkey != second.Authkey {
		t.Errorf("second save did not win: %q", got.Authkey)
	}
	// no leftover temp files in the dir
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Errorf("leftover temp file: %s", e.Name())
		}
	}
}

func TestSaveUsesMode0600(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := Save(path, sample()); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("perm = %o, want 600 (authkey is a secret)", perm)
	}
}

func TestLoadCorruptJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(path); err == nil {
		t.Error("corrupt JSON should return an error")
	}
}
