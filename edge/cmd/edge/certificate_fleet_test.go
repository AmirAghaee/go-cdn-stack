package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEdgeIdentityPersistsAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	first, err := loadEdgeIdentity(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("identity file mode = %o", info.Mode().Perm())
	}
	restarted, err := loadEdgeIdentity(dir, "")
	if err != nil || restarted != first {
		t.Fatalf("edge identity changed: %v", err)
	}
	another, err := loadEdgeIdentity(t.TempDir(), "")
	if err != nil || another.ID == first.ID || another.Credential == first.Credential {
		t.Fatalf("new edge reused an existing identity: %v", err)
	}
	if _, err := loadEdgeIdentity(dir, "different"); err == nil {
		t.Fatal("accepted a different ID for the same volume")
	}
}
