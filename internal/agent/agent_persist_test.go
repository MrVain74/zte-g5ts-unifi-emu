package agent

import (
	"os"
	"path/filepath"
	"testing"
)

// TestStatePersistedAndRestored: a full adoption writes the authkey to disk, and a fresh
// agent pointed at the same file comes up already adopted (no re-adoption needed).
func TestStatePersistedAndRestored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")

	a1 := newTestAgent(&fakeController{t: t, deviceMAC: "02:00:00:00:00:01"})
	a1.StatePath = path
	for i := 0; i < 4; i++ {
		if err := a1.InformOnce(); err != nil {
			t.Fatal(err)
		}
	}
	if a1.Status != StatusConnected || a1.State.Authkey != testAuthkey {
		t.Fatalf("adoption did not complete: status=%s key=%q", a1.Status, a1.State.Authkey)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("state file not written: %v", err)
	}

	// Fresh agent, same file, no network needed to recover the key.
	a2 := newTestAgent(&fakeController{t: t, deviceMAC: "02:00:00:00:00:01"})
	a2.StatePath = path
	if err := a2.LoadState(); err != nil {
		t.Fatal(err)
	}
	if a2.State.Authkey != testAuthkey {
		t.Errorf("restored authkey = %q, want %q", a2.State.Authkey, testAuthkey)
	}
	if a2.State.CfgVersion != "cafe0001" {
		t.Errorf("restored cfgversion = %q, want cafe0001", a2.State.CfgVersion)
	}
	if a2.Status != StatusAdopting {
		t.Errorf("status after restore = %q, want adopting", a2.Status)
	}
	// A restored agent reports default=false right away (it believes it is adopted).
	p, _ := a2.BuildPayload("http://unifi:8080/inform")
	if p["default"] != false {
		t.Error("restored agent must report default=false")
	}
}

// TestResetClearsPersistedState: losing adoption (404 x3 while adopted) must also clear the
// persisted key, so a later restart does not resurrect a dead key.
func TestResetClearsPersistedState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")

	a := newTestAgent(&fakeController{t: t, deviceMAC: "02:00:00:00:00:01", forceStatus: 404})
	a.StatePath = path
	a.State.Authkey = testAuthkey
	a.State.CfgVersion = "cafe0001"
	a.saveState()

	for i := 0; i < 3; i++ {
		if err := a.InformOnce(); err != nil {
			t.Fatal(err)
		}
	}
	if a.State.Authkey != "" {
		t.Fatalf("authkey should be cleared, got %q", a.State.Authkey)
	}

	a2 := newTestAgent(&fakeController{t: t, deviceMAC: "02:00:00:00:00:01"})
	a2.StatePath = path
	if err := a2.LoadState(); err != nil {
		t.Fatal(err)
	}
	if a2.State.Authkey != "" {
		t.Errorf("persisted authkey not cleared after reset: %q", a2.State.Authkey)
	}
	if a2.Status == StatusAdopting {
		t.Error("a reset-and-reloaded agent must not come up adopting")
	}
}

// TestNoPersistenceWhenPathEmpty: with no StatePath, save/load are harmless no-ops.
func TestNoPersistenceWhenPathEmpty(t *testing.T) {
	a := newTestAgent(&fakeController{t: t, deviceMAC: "02:00:00:00:00:01"})
	if err := a.LoadState(); err != nil {
		t.Fatalf("LoadState with empty path should be nil, got %v", err)
	}
	a.State.Authkey = testAuthkey
	a.saveState() // must not panic or write anywhere
}
