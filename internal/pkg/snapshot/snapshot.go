// Package snapshot contains the versioned, secret-free configuration snapshot format.
package snapshot

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
)

const SchemaVersion = 1

// Snapshot stores configuration fields selected by the CLI. It deliberately does not
// include controller responses or unfiltered raw API objects.
type Snapshot struct {
	SchemaVersion int           `json:"schema_version"`
	Source        string        `json:"source"`
	CapturedAt    time.Time     `json:"captured_at"`
	Site          Site          `json:"site"`
	Configuration Configuration `json:"configuration"`
}

type Site struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type Configuration struct {
	Networks      []Network      `json:"networks"`
	WLANs         []WLAN         `json:"wireless_lans"`
	FirewallRules []FirewallRule `json:"firewall_rules"`
}

type Network struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Purpose      string `json:"purpose,omitempty"`
	VLANEnabled  bool   `json:"vlan_enabled"`
	VLAN         int    `json:"vlan,omitempty"`
	IPSubnet     string `json:"ip_subnet,omitempty"`
	NetworkGroup string `json:"network_group,omitempty"`
	DHCPEnabled  bool   `json:"dhcp_enabled"`
	DHCPStart    string `json:"dhcp_start,omitempty"`
	DHCPStop     string `json:"dhcp_stop,omitempty"`
	DomainName   string `json:"domain_name,omitempty"`
	Enabled      bool   `json:"enabled"`
	IsGuest      bool   `json:"is_guest,omitempty"`
}

// WLAN intentionally has no passphrase or password field.
type WLAN struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Enabled     bool   `json:"enabled"`
	Security    string `json:"security,omitempty"`
	UserGroupID string `json:"user_group_id,omitempty"`
	VLAN        int    `json:"vlan,omitempty"`
	IsGuest     bool   `json:"is_guest,omitempty"`
	Band        string `json:"band,omitempty"`
	HideSSID    bool   `json:"hide_ssid,omitempty"`
}

type FirewallRule struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Enabled             bool     `json:"enabled"`
	Action              string   `json:"action,omitempty"`
	Protocol            string   `json:"protocol,omitempty"`
	SrcFirewallGroupIDs []string `json:"source_firewall_group_ids,omitempty"`
	DstFirewallGroupIDs []string `json:"destination_firewall_group_ids,omitempty"`
	SrcAddress          string   `json:"source_address,omitempty"`
	DstAddress          string   `json:"destination_address,omitempty"`
	SrcPort             string   `json:"source_port,omitempty"`
	DstPort             string   `json:"destination_port,omitempty"`
	RuleIndex           int      `json:"rule_index,omitempty"`
	RuleSet             string   `json:"rule_set,omitempty"`
	Logging             bool     `json:"logging"`
	Description         string   `json:"description,omitempty"`
}

type Change struct {
	Collection string   `json:"collection"`
	ID         string   `json:"id"`
	Name       string   `json:"name,omitempty"`
	Action     string   `json:"action"`
	Fields     []string `json:"fields,omitempty"`
}

func New(source, siteID, siteName string) Snapshot {
	return Snapshot{
		SchemaVersion: SchemaVersion,
		Source:        source,
		CapturedAt:    time.Now().UTC(),
		Site:          Site{ID: siteID, Name: siteName},
		Configuration: Configuration{
			Networks:      []Network{},
			WLANs:         []WLAN{},
			FirewallRules: []FirewallRule{},
		},
	}
}

func Marshal(s Snapshot) ([]byte, error) {
	if err := validate(s); err != nil {
		return nil, err
	}
	return json.MarshalIndent(s, "", "  ")
}

// Write atomically replaces path with a private (0600) snapshot file.
func Write(path string, s Snapshot) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("snapshot output path is required")
	}
	data, err := Marshal(s)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".snapshot-*.tmp")
	if err != nil {
		return fmt.Errorf("create snapshot file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set snapshot file permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write snapshot: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync snapshot: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close snapshot: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("save snapshot: %w", err)
	}
	return nil
}

func Read(path string) (Snapshot, error) {
	file, err := os.Open(path)
	if err != nil {
		return Snapshot{}, fmt.Errorf("open snapshot: %w", err)
	}
	defer func() { _ = file.Close() }()

	decoder := json.NewDecoder(io.LimitReader(file, 32<<20))
	var s Snapshot
	if err := decoder.Decode(&s); err != nil {
		return Snapshot{}, fmt.Errorf("read snapshot: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return Snapshot{}, fmt.Errorf("snapshot contains trailing JSON data")
		}
		return Snapshot{}, fmt.Errorf("read snapshot: %w", err)
	}
	if err := validate(s); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

func Diff(before, after Snapshot) ([]Change, error) {
	if err := validate(before); err != nil {
		return nil, fmt.Errorf("before snapshot: %w", err)
	}
	if err := validate(after); err != nil {
		return nil, fmt.Errorf("after snapshot: %w", err)
	}
	if before.Source != after.Source || before.Site.ID != after.Site.ID {
		return nil, fmt.Errorf("snapshots must come from the same source and site")
	}

	changes := make([]Change, 0)
	for _, diff := range []func() ([]Change, error){
		func() ([]Change, error) {
			return diffItems("networks", before.Configuration.Networks, after.Configuration.Networks)
		},
		func() ([]Change, error) {
			return diffItems("wireless_lans", before.Configuration.WLANs, after.Configuration.WLANs)
		},
		func() ([]Change, error) {
			return diffItems("firewall_rules", before.Configuration.FirewallRules, after.Configuration.FirewallRules)
		},
	} {
		section, err := diff()
		if err != nil {
			return nil, err
		}
		changes = append(changes, section...)
	}
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].Collection != changes[j].Collection {
			return changes[i].Collection < changes[j].Collection
		}
		if changes[i].ID != changes[j].ID {
			return changes[i].ID < changes[j].ID
		}
		return changes[i].Action < changes[j].Action
	})
	return changes, nil
}

func diffItems[T any](collection string, before, after []T) ([]Change, error) {
	oldItems, err := indexItems(before)
	if err != nil {
		return nil, fmt.Errorf("%s in before snapshot: %w", collection, err)
	}
	newItems, err := indexItems(after)
	if err != nil {
		return nil, fmt.Errorf("%s in after snapshot: %w", collection, err)
	}
	keys := make(map[string]struct{}, len(oldItems)+len(newItems))
	for id := range oldItems {
		keys[id] = struct{}{}
	}
	for id := range newItems {
		keys[id] = struct{}{}
	}
	ids := make([]string, 0, len(keys))
	for id := range keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	changes := make([]Change, 0)
	for _, id := range ids {
		oldItem, hadBefore := oldItems[id]
		newItem, hasAfter := newItems[id]
		switch {
		case !hadBefore:
			changes = append(changes, Change{Collection: collection, ID: id, Name: itemName(newItem), Action: "added"})
		case !hasAfter:
			changes = append(changes, Change{Collection: collection, ID: id, Name: itemName(oldItem), Action: "removed"})
		default:
			fields := changedFields(oldItem, newItem)
			if len(fields) > 0 {
				changes = append(changes, Change{Collection: collection, ID: id, Name: itemName(newItem), Action: "modified", Fields: fields})
			}
		}
	}
	return changes, nil
}

type object map[string]any

func indexItems[T any](items []T) (map[string]object, error) {
	indexed := make(map[string]object, len(items))
	for _, item := range items {
		data, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		var fields object
		if err := json.Unmarshal(data, &fields); err != nil {
			return nil, err
		}
		id, _ := fields["id"].(string)
		if id == "" {
			return nil, fmt.Errorf("item has no id")
		}
		if _, duplicate := indexed[id]; duplicate {
			return nil, fmt.Errorf("duplicate item id %q", id)
		}
		indexed[id] = fields
	}
	return indexed, nil
}

func itemName(fields object) string {
	name, _ := fields["name"].(string)
	return name
}

func changedFields(before, after object) []string {
	keys := make(map[string]struct{}, len(before)+len(after))
	for key := range before {
		keys[key] = struct{}{}
	}
	for key := range after {
		keys[key] = struct{}{}
	}
	changed := make([]string, 0)
	for key := range keys {
		if !reflect.DeepEqual(before[key], after[key]) {
			changed = append(changed, key)
		}
	}
	sort.Strings(changed)
	return changed
}

func validate(s Snapshot) error {
	if s.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported snapshot schema version %d", s.SchemaVersion)
	}
	if strings.TrimSpace(s.Source) == "" {
		return fmt.Errorf("snapshot source is required")
	}
	if strings.TrimSpace(s.Site.ID) == "" {
		return fmt.Errorf("snapshot site ID is required")
	}
	return nil
}
