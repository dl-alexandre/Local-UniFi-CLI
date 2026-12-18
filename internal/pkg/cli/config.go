package cli

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/dl-alexandre/Local-UniFi-CLI/internal/pkg/api"
	"github.com/dl-alexandre/Local-UniFi-CLI/internal/pkg/snapshot"
)

// ConfigCmd groups configuration snapshot operations.
type ConfigCmd struct {
	Snapshot ConfigSnapshotCmd `cmd:"" help:"Save a secret-free configuration snapshot"`
	Diff     ConfigDiffCmd     `cmd:"" help:"Compare two saved snapshots offline"`
}

type ConfigSnapshotCmd struct {
	Site   string `help:"Site ID or name (default: first available)" default:""`
	Output string `short:"o" help:"Snapshot output path (written with mode 0600)" required:""`
}

func (c *ConfigSnapshotCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	sitesResp, err := g.appClient.ListSites()
	if err != nil {
		return err
	}
	if len(sitesResp.Data) == 0 {
		return &api.ValidationError{Message: "no sites found"}
	}
	selected := sitesResp.Data[0]
	if c.Site != "" {
		found := false
		for _, site := range sitesResp.Data {
			if site.ID == c.Site || site.Name == c.Site {
				selected = site
				found = true
				break
			}
		}
		if !found {
			return &api.ValidationError{Message: fmt.Sprintf("site %q not found", c.Site)}
		}
	}

	networks, err := g.appClient.ListNetworks(selected.ID)
	if err != nil {
		return fmt.Errorf("list networks: %w", err)
	}
	wlans, err := g.appClient.ListWLANs(selected.ID)
	if err != nil {
		return fmt.Errorf("list wireless LANs: %w", err)
	}
	rules, err := g.appClient.ListFirewallRules(selected.ID)
	if err != nil {
		return fmt.Errorf("list firewall rules: %w", err)
	}

	snapshotData := makeLocalSnapshot(selected, networks.Data, wlans.Data, rules.Data)
	if err := snapshot.Write(c.Output, snapshotData); err != nil {
		return err
	}
	fmt.Printf("Configuration snapshot saved to %s (%d networks, %d wireless LANs, %d firewall rules)\n",
		c.Output, len(snapshotData.Configuration.Networks), len(snapshotData.Configuration.WLANs), len(snapshotData.Configuration.FirewallRules))
	return nil
}

func makeLocalSnapshot(site api.Site, networks []api.Network, wlans []api.WLAN, rules []api.FirewallRule) snapshot.Snapshot {
	snapshotData := snapshot.New("local-controller", site.ID, site.Name)
	for _, network := range networks {
		snapshotData.Configuration.Networks = append(snapshotData.Configuration.Networks, snapshot.Network{
			ID: network.ID, Name: network.Name, Purpose: network.Purpose,
			VLANEnabled: network.VLANEnabled, VLAN: network.VLAN, IPSubnet: network.IPSubnet,
			NetworkGroup: network.NetworkGroup, DHCPEnabled: network.DHCPDEnabled,
			DHCPStart: network.DHCPDStart, DHCPStop: network.DHCPDStop,
			DomainName: network.DomainName, Enabled: network.Enabled, IsGuest: network.IsGuest,
		})
	}
	for _, wlan := range wlans {
		// The snapshot model has no passphrase field; API credentials and WLAN secrets
		// are never serialized from the controller response.
		snapshotData.Configuration.WLANs = append(snapshotData.Configuration.WLANs, snapshot.WLAN{
			ID: wlan.ID, Name: wlan.Name, Enabled: wlan.Enabled, Security: wlan.Security,
			UserGroupID: wlan.UserGroupID, VLAN: wlan.VLAN, IsGuest: wlan.IsGuest,
			Band: wlan.Band, HideSSID: wlan.HideSSID,
		})
	}
	for _, rule := range rules {
		snapshotData.Configuration.FirewallRules = append(snapshotData.Configuration.FirewallRules, snapshot.FirewallRule{
			ID: rule.ID, Name: rule.Name, Enabled: rule.Enabled, Action: rule.Action,
			Protocol: rule.Protocol, SrcFirewallGroupIDs: rule.SrcFirewallGroupIDs,
			DstFirewallGroupIDs: rule.DstFirewallGroupIDs, SrcAddress: rule.SrcAddress,
			DstAddress: rule.DstAddress, SrcPort: rule.SrcPort, DstPort: rule.DstPort,
			RuleIndex: rule.RuleIndex, RuleSet: rule.RuleSet, Logging: rule.Logging,
			Description: rule.Description,
		})
	}
	sort.Slice(snapshotData.Configuration.Networks, func(i, j int) bool {
		return snapshotData.Configuration.Networks[i].ID < snapshotData.Configuration.Networks[j].ID
	})
	sort.Slice(snapshotData.Configuration.WLANs, func(i, j int) bool {
		return snapshotData.Configuration.WLANs[i].ID < snapshotData.Configuration.WLANs[j].ID
	})
	sort.Slice(snapshotData.Configuration.FirewallRules, func(i, j int) bool {
		return snapshotData.Configuration.FirewallRules[i].ID < snapshotData.Configuration.FirewallRules[j].ID
	})

	return snapshotData
}

type ConfigDiffCmd struct {
	Before string `arg:"" help:"Earlier snapshot file"`
	After  string `arg:"" help:"Later snapshot file"`
}

// Run reads local files only and intentionally does not initialize an API client.
func (c *ConfigDiffCmd) Run(g *Globals) error {
	before, err := snapshot.Read(c.Before)
	if err != nil {
		return err
	}
	after, err := snapshot.Read(c.After)
	if err != nil {
		return err
	}
	changes, err := snapshot.Diff(before, after)
	if err != nil {
		return err
	}
	if g.Format == "json" {
		data, err := json.MarshalIndent(changes, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	}
	if len(changes) == 0 {
		fmt.Println("No configuration changes.")
		return nil
	}
	fmt.Printf("Configuration changes for %s (%d)\n", after.Site.Name, len(changes))
	for _, change := range changes {
		label := change.ID
		if change.Name != "" {
			label = fmt.Sprintf("%s (%s)", change.Name, change.ID)
		}
		if len(change.Fields) > 0 {
			fmt.Printf("%-8s %-14s %-40s fields: %v\n", change.Action, change.Collection, label, change.Fields)
		} else {
			fmt.Printf("%-8s %-14s %s\n", change.Action, change.Collection, label)
		}
	}
	return nil
}
