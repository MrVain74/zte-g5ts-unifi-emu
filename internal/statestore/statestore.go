// Package statestore persists the agent's adoption state (authkey, cfgversion, …) to a
// JSON file so a restart stays adopted instead of falling back to the default key.
//
// The file holds the authkey, which is a secret, so it is written with mode 0600 and
// updated atomically (write temp in the same directory, then rename).
package statestore

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Snapshot is the on-disk shape. It is deliberately a plain struct independent of the
// agent package (no import cycle); the agent converts to/from its own State.
type Snapshot struct {
	Authkey    string `json:"authkey"`
	CfgVersion string `json:"cfgversion"`
	UseAESGCM  bool   `json:"use_aes_gcm"`
	InformURL  string `json:"inform_url"`
	MgmtCfg    string `json:"mgmt_cfg,omitempty"`
	SystemCfg  string `json:"system_cfg,omitempty"`
}

// Save writes snap to path atomically with mode 0600.
func Save(path string, snap Snapshot) error {
	b, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".g5ts-state-*.tmp")
	if err != nil {
		return fmt.Errorf("statestore: create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("statestore: rename: %w", err)
	}
	return nil
}

// Load reads path. found is false (and err nil) when the file does not exist yet.
func Load(path string) (snap Snapshot, found bool, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Snapshot{}, false, nil
		}
		return Snapshot{}, false, err
	}
	if err := json.Unmarshal(b, &snap); err != nil {
		return Snapshot{}, false, fmt.Errorf("statestore: parse %s: %w", path, err)
	}
	return snap, true, nil
}
