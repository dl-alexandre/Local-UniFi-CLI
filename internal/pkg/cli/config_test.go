package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/dl-alexandre/Local-UniFi-CLI/internal/pkg/api"
	"github.com/dl-alexandre/Local-UniFi-CLI/internal/pkg/snapshot"
)

func TestMakeLocalSnapshotExcludesWLANPassphrase(t *testing.T) {
	snapshotData := makeLocalSnapshot(
		api.Site{ID: "site-1", Name: "Office"},
		nil,
		[]api.WLAN{{ID: "wlan-1", Name: "Staff", Passphrase: "do-not-save-this"}},
		nil,
	)
	data, err := snapshot.Marshal(snapshotData)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "do-not-save-this") || strings.Contains(string(data), "passphrase") {
		t.Fatalf("snapshot contains WLAN secret data: %s", data)
	}
}

func TestConfigDiffRunsWithoutControllerConfig(t *testing.T) {
	t.Setenv("UNIFI_BASE_URL", "")
	t.Setenv("UNIFI_USERNAME", "")
	t.Setenv("UNIFI_PASSWORD", "")
	t.Setenv("UNIFI_API_KEY", "")

	before := snapshot.New("local-controller", "site-1", "Office")
	after := snapshot.New("local-controller", "site-1", "Office")
	after.Configuration.Networks = []snapshot.Network{{ID: "network-1", Name: "Staff"}}
	beforePath := t.TempDir() + "/before.json"
	afterPath := t.TempDir() + "/after.json"
	if err := snapshot.Write(beforePath, before); err != nil {
		t.Fatal(err)
	}
	if err := snapshot.Write(afterPath, after); err != nil {
		t.Fatal(err)
	}
	code, err := Run([]string{"config", "diff", beforePath, afterPath}, "test", "commit", "build")
	if err != nil || code != api.ExitSuccess {
		t.Fatalf("Run(config diff) = (%d, %v), want success", code, err)
	}
}

func TestConfigSnapshotOutputIsValidJSON(t *testing.T) {
	s := makeLocalSnapshot(api.Site{ID: "site-1"}, nil, nil, nil)
	data, err := snapshot.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/snapshot.json"
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := snapshot.Read(path); err != nil {
		t.Fatalf("snapshot could not be read back: %v", err)
	}
}
