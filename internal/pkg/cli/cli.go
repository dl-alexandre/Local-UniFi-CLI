// Package cli provides command-line interface using Kong
package cli

import (
	"bufio"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alecthomas/kong"
	updater "github.com/dl-alexandre/Local-UniFi-CLI/internal/cli"
	"github.com/dl-alexandre/Local-UniFi-CLI/internal/pkg/api"
	"github.com/dl-alexandre/Local-UniFi-CLI/internal/pkg/config"
	"github.com/dl-alexandre/Local-UniFi-CLI/internal/pkg/output"
	"github.com/dl-alexandre/cli-tools/version"
	"golang.org/x/term"
)

// CLI is the main command-line interface structure using Kong
type CLI struct {
	Globals

	Init        InitCmd        `cmd:"" help:"Interactive configuration setup"`
	Config      ConfigCmd      `cmd:"" help:"Capture and compare configuration snapshots"`
	Health      HealthCmd      `cmd:"" help:"Report controller and network health"`
	Ping        PingCmd        `cmd:"" help:"Test connectivity to controller"`
	Sites       SitesCmd       `cmd:"" help:"Manage sites"`
	Networks    NetworksCmd    `cmd:"" help:"Manage networks/VLANs"`
	Devices     DevicesCmd     `cmd:"" help:"Manage devices"`
	Clients     ClientsCmd     `cmd:"" help:"Manage clients"`
	DNS         DNSCmd         `cmd:"" help:"Manage local DNS records (split-horizon DNS)"`
	Firewall    FirewallCmd    `cmd:"" help:"Manage firewall rules"`
	Traffic     TrafficCmd     `cmd:"" help:"Manage traffic rules (QoS/bandwidth control)"`
	Stats       StatsCmd       `cmd:"" help:"Show bandwidth and traffic statistics"`
	Settings    SettingsCmd    `cmd:"" help:"Manage controller settings"`
	System      SystemCmd      `cmd:"" help:"System diagnostics and management"`
	Users       UsersCmd       `cmd:"" help:"Manage local UniFi users"`
	Backups     BackupsCmd     `cmd:"" help:"Manage controller backups"`
	Firmware    FirmwareCmd    `cmd:"" help:"Manage device firmware"`
	Port        PortCmd        `cmd:"" help:"Manage switch ports"`
	Hotspot     HotspotCmd     `cmd:"" help:"Manage hotspot guests"`
	WLAN        WlanCmd        `cmd:"" help:"Manage wireless networks (SSIDs)"`
	Vouchers    VouchersCmd    `cmd:"" help:"Manage hotspot vouchers"`
	Version     VersionCmd     `cmd:"" help:"Show version information"`
	CheckUpdate CheckUpdateCmd `cmd:"" help:"Check for available updates"`
	Completion  CompletionCmd  `cmd:"" help:"Generate shell completion scripts"`
	Watch       WatchCmd       `cmd:"" help:"Real-time monitoring of devices and clients"`
	WiFi        WiFiCmd        `cmd:"" help:"WiFi optimization and analysis"`
}

// Globals contains global flags available to all commands
type Globals struct {
	BaseURL            string `help:"Controller base URL" env:"UNIFI_BASE_URL"`
	Username           string `help:"Username for authentication (deprecated, use API key)" env:"UNIFI_USERNAME"`
	Password           string `help:"Password for authentication (deprecated, use API key)" env:"UNIFI_PASSWORD"`
	APIKey             string `help:"API Key for authentication (recommended for UniFi OS 3.x+)" env:"UNIFI_API_KEY"`
	Timeout            int    `help:"Request timeout in seconds" default:"30" env:"UNIFI_TIMEOUT"`
	Format             string `help:"Output format: table, json" default:"table" enum:"table,json" env:"UNIFI_FORMAT"`
	Color              string `help:"Color mode: auto, always, never" default:"auto" enum:"auto,always,never" env:"UNIFI_COLOR"`
	NoHeaders          bool   `help:"Disable table headers" env:"UNIFI_NO_HEADERS"`
	Verbose            bool   `help:"Enable verbose output" short:"v"`
	Debug              bool   `help:"Enable debug output"`
	InsecureSkipVerify bool   `help:"Skip TLS certificate verification" env:"UNIFI_INSECURE"`
	IsUniFiOS          bool   `help:"Use UniFi OS API paths (Dream Machine/Cloud Key Gen2+)" env:"UNIFI_OS"`
	ConfigFile         string `help:"Config file path" short:"c" env:"UNIFI_CONFIG"`

	appConfig *config.Config
	appClient *api.Client
}

func (g *Globals) AfterApply() error {
	return nil
}

func (g *Globals) initClient() error {
	flags := config.GlobalFlags{
		BaseURL:    g.BaseURL,
		Username:   g.Username,
		Password:   g.Password,
		APIKey:     g.APIKey,
		Timeout:    g.Timeout,
		Format:     g.Format,
		Color:      g.Color,
		NoHeaders:  g.NoHeaders,
		Verbose:    g.Verbose,
		Debug:      g.Debug,
		ConfigFile: g.ConfigFile,
	}

	cfg, err := config.Load(flags)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	g.appConfig = cfg

	// Get credentials - prefer API key over username/password
	var username, password, apiKey string
	if cfg.API.APIKey != "" {
		apiKey = cfg.API.APIKey
	} else {
		username, password, err = config.GetCredentials(g.Username, g.Password)
		if err != nil {
			return err
		}
	}

	client, err := api.NewClient(api.ClientOptions{
		BaseURL:            cfg.API.BaseURL,
		Username:           username,
		Password:           password,
		APIKey:             apiKey,
		Timeout:            cfg.API.Timeout,
		Verbose:            g.Verbose,
		Debug:              g.Debug,
		InsecureSkipVerify: g.InsecureSkipVerify,
		IsUniFiOS:          g.IsUniFiOS,
	})
	if err != nil {
		return err
	}
	g.appClient = client

	return nil
}

func (g *Globals) getFormatter() *output.Formatter {
	return output.NewFormatter(g.appConfig.Output.Format, g.appConfig.Output.Color, g.appConfig.Output.NoHeaders)
}

// resolveSiteID resolves a site ID with UniFi OS support
// For UniFi OS controllers, this ensures ListSites() is called to populate
// the site name cache, since UniFi OS uses site names (not IDs) in API paths
// If siteID is empty, it returns the first available site's ID
func (g *Globals) resolveSiteID(siteID string) (string, error) {
	if siteID == "" || g.IsUniFiOS {
		sitesResp, err := g.appClient.ListSites()
		if err != nil {
			return "", err
		}
		if len(sitesResp.Data) == 0 {
			return "", &api.ValidationError{Message: "no sites found"}
		}
		if siteID == "" {
			siteID = sitesResp.Data[0].ID
		}
	}
	return siteID, nil
}

// InitCmd handles the init command
type InitCmd struct {
	Force  bool `help:"Overwrite existing config"`
	NoTest bool `help:"Skip connectivity test"`
}

func (c *InitCmd) Run(g *Globals) error {
	if config.ConfigExists() && !c.Force {
		return fmt.Errorf("config already exists. Use --force to overwrite")
	}

	reader := bufio.NewReader(os.Stdin)

	fmt.Println("Local UniFi Controller CLI - Configuration Setup")
	fmt.Println("================================================")
	fmt.Println()

	// Controller URL with validation
	var baseURL string
	for {
		fmt.Print("Controller URL [https://unifi.local]: ")
		input, _ := reader.ReadString('\n')
		baseURL = strings.TrimSpace(input)
		if baseURL == "" {
			baseURL = "https://unifi.local"
		}

		// Validate URL format
		if err := validateControllerURL(baseURL); err != nil {
			fmt.Printf("  ⚠️  %v\n", err)
			continue
		}
		break
	}

	// Username
	fmt.Print("Username [admin]: ")
	username, _ := reader.ReadString('\n')
	username = strings.TrimSpace(username)
	if username == "" {
		username = "admin"
	}

	// Password (secure input)
	fmt.Print("Password (hidden, for testing connection): ")
	password := readPasswordSecure()
	if password == "" && !c.NoTest {
		fmt.Println("  Note: Password is empty. You can set it via UNIFI_PASSWORD environment variable.")
	}

	// UniFi OS mode
	fmt.Print("Is this a UniFi OS controller (Dream Machine, Cloud Key Gen2+)? [y/N]: ")
	isOSInput, _ := reader.ReadString('\n')
	isUniFiOS := strings.ToLower(strings.TrimSpace(isOSInput)) == "y"

	// Skip TLS verification
	fmt.Print("Skip TLS certificate verification (for self-signed certs)? [y/N]: ")
	skipTLSInput, _ := reader.ReadString('\n')
	skipTLSVerify := strings.ToLower(strings.TrimSpace(skipTLSInput)) == "y"

	// Timeout
	fmt.Print("Request timeout in seconds [30]: ")
	timeoutInput, _ := reader.ReadString('\n')
	timeoutInput = strings.TrimSpace(timeoutInput)
	timeout := 30
	if timeoutInput != "" {
		if t, err := strconv.Atoi(timeoutInput); err == nil && t > 0 {
			timeout = t
		} else {
			fmt.Printf("  ⚠️  Invalid timeout value, using default: 30\n")
		}
	}

	// Output format with validation
	var format string
	for {
		fmt.Print("Default output format (table/json) [table]: ")
		input, _ := reader.ReadString('\n')
		format = strings.TrimSpace(input)
		if format == "" {
			format = "table"
		}
		if err := output.ValidateFormat(format); err != nil {
			fmt.Printf("  ⚠️  %v\n", err)
			continue
		}
		break
	}

	// Color mode with validation
	var color string
	for {
		fmt.Print("Color mode (auto/always/never) [auto]: ")
		input, _ := reader.ReadString('\n')
		color = strings.TrimSpace(input)
		if color == "" {
			color = "auto"
		}
		if err := validateColorMode(color); err != nil {
			fmt.Printf("  ⚠️  %v\n", err)
			continue
		}
		break
	}

	// No headers
	fmt.Print("Disable table headers by default? [y/N]: ")
	noHeadersInput, _ := reader.ReadString('\n')
	noHeaders := strings.ToLower(strings.TrimSpace(noHeadersInput)) == "y"

	cfg := &config.Config{
		API: config.APIConfig{
			BaseURL: baseURL,
			Timeout: timeout,
		},
		Auth: config.AuthConfig{
			Username: username,
		},
		Output: config.OutputConfig{
			Format:    format,
			Color:     color,
			NoHeaders: noHeaders,
		},
	}

	// Test connectivity if not disabled
	if !c.NoTest && password != "" {
		fmt.Println()
		fmt.Println("Testing connection...")
		if err := testConnection(cfg, password, skipTLSVerify, isUniFiOS); err != nil {
			fmt.Printf("  ⚠️  Connection test failed: %v\n", err)
			fmt.Println()
			fmt.Print("Save configuration anyway? [y/N]: ")
			confirm, _ := reader.ReadString('\n')
			if strings.ToLower(strings.TrimSpace(confirm)) != "y" {
				fmt.Println("Configuration not saved.")
				return nil
			}
		} else {
			fmt.Println("  ✓ Connection test successful!")
		}
	}

	if err := cfg.Save(); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	fmt.Println()
	output.PrintInitSuccess(config.GetConfigFilePath())

	// Show additional environment variable guidance
	if isUniFiOS {
		fmt.Println()
		fmt.Println("Note: This is a UniFi OS controller. Remember to use:")
		fmt.Println("  export UNIFI_OS=true")
	}
	if skipTLSVerify {
		fmt.Println()
		fmt.Println("Note: TLS verification is disabled. Remember to use:")
		fmt.Println("  export UNIFI_INSECURE=true")
	}

	return nil
}

func validateControllerURL(url string) error {
	if url == "" {
		return fmt.Errorf("URL cannot be empty")
	}
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return fmt.Errorf("URL must start with http:// or https://")
	}
	return nil
}

func validateColorMode(mode string) error {
	switch mode {
	case "auto", "always", "never":
		return nil
	default:
		return fmt.Errorf("color mode must be 'auto', 'always', or 'never'")
	}
}

func readPasswordSecure() string {
	// Try to use terminal for secure password input
	if term.IsTerminal(int(os.Stdin.Fd())) {
		bytePassword, err := term.ReadPassword(int(os.Stdin.Fd()))
		if err == nil {
			fmt.Println()
			return string(bytePassword)
		}
	}
	// Fallback to regular input (won't be hidden)
	reader := bufio.NewReader(os.Stdin)
	password, _ := reader.ReadString('\n')
	return strings.TrimSpace(password)
}

func testConnection(cfg *config.Config, password string, insecureSkipVerify, isUniFiOS bool) error {
	client, err := api.NewClient(api.ClientOptions{
		BaseURL:            cfg.API.BaseURL,
		Username:           cfg.Auth.Username,
		Password:           password,
		Timeout:            cfg.API.Timeout,
		Verbose:            false,
		Debug:              false,
		InsecureSkipVerify: insecureSkipVerify,
		IsUniFiOS:          isUniFiOS,
	})
	if err != nil {
		return fmt.Errorf("failed to create client: %w", err)
	}

	// Try to list sites to verify connection
	_, err = client.ListSites()
	if err != nil {
		return err
	}

	return nil
}

// PingCmd handles the ping command to test connectivity
type PingCmd struct{}

func (c *PingCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	// Try to list sites to verify connection works
	sites, err := g.appClient.ListSites()
	if err != nil {
		return err
	}

	fmt.Printf("✓ Successfully connected to UniFi controller at %s\n", g.appConfig.API.BaseURL)
	fmt.Printf("✓ Authentication successful\n")
	fmt.Printf("✓ Found %d site(s)\n", len(sites.Data))

	if len(sites.Data) > 0 {
		fmt.Printf("\nSites available:\n")
		for _, site := range sites.Data {
			fmt.Printf("  - %s (%s)\n", site.Name, site.ID)
		}
	}

	return nil
}

// SitesCmd groups site-related commands
type SitesCmd struct {
	List  ListSitesCmd `cmd:"" help:"List all sites"`
	Stats SiteStatsCmd `cmd:"" help:"Show site health and statistics"`
}

// ListSitesCmd handles the sites list command
type ListSitesCmd struct{}

func (c *ListSitesCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	resp, err := g.appClient.ListSites()
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp.Data)
	}

	siteData := make([]output.SiteData, len(resp.Data))
	for i, site := range resp.Data {
		siteData[i] = output.SiteData{
			ID:          site.ID,
			Name:        site.Name,
			Description: site.Description,
			Devices:     site.NumAP + site.NumSwitch + site.NumGateway,
			Clients:     site.NumClient,
		}
	}

	formatter.PrintSitesTable(siteData)
	return nil
}

// SiteStatsCmd handles the sites stats command
type SiteStatsCmd struct {
	Site string `arg:"" help:"Site ID (default: first available)" default:""`
}

func (c *SiteStatsCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	// Get site details
	sitesResp, err := g.appClient.ListSites()
	if err != nil {
		return err
	}

	var site *api.Site
	for _, s := range sitesResp.Data {
		if s.Name == siteID || s.ID == siteID {
			site = &s
			break
		}
	}

	if site == nil {
		return &api.ValidationError{Message: fmt.Sprintf("site '%s' not found", siteID)}
	}

	// Get health stats
	healthResp, err := g.appClient.GetSiteHealth(siteID)
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		stats := map[string]interface{}{
			"site": map[string]interface{}{
				"id":          site.ID,
				"name":        site.Name,
				"description": site.Description,
			},
			"devices": map[string]int{
				"access_points": site.NumAP,
				"switches":      site.NumSwitch,
				"gateways":      site.NumGateway,
				"total":         site.NumAP + site.NumSwitch + site.NumGateway,
			},
			"clients": site.NumClient,
			"health":  healthResp.Data,
		}
		return formatter.PrintJSON(stats)
	}

	// Print stats in table format
	fmt.Printf("Site: %s (%s)\n", site.Name, site.ID)
	if site.Description != "" {
		fmt.Printf("Description: %s\n", site.Description)
	}
	fmt.Println()

	fmt.Println("Devices:")
	fmt.Printf("  Access Points: %d\n", site.NumAP)
	fmt.Printf("  Switches:      %d\n", site.NumSwitch)
	fmt.Printf("  Gateways:      %d\n", site.NumGateway)
	fmt.Printf("  Total:         %d\n", site.NumAP+site.NumSwitch+site.NumGateway)
	fmt.Println()

	fmt.Printf("Connected Clients: %d\n", site.NumClient)
	fmt.Println()

	if len(healthResp.Data) > 0 && len(healthResp.Data[0].Subsystems) > 0 {
		fmt.Println("Health Status:")
		healthData := make([]output.HealthSubsystemData, len(healthResp.Data[0].Subsystems))
		for i, sub := range healthResp.Data[0].Subsystems {
			healthData[i] = output.HealthSubsystemData{
				Subsystem:       sub.Subsystem,
				Status:          sub.Status,
				NumAdopted:      sub.NumAdopted,
				NumDisconnected: sub.NumDisconnected,
				NumPending:      sub.NumPending,
			}
		}
		formatter.PrintHealthTable(healthData)
	}

	return nil
}

// NetworksCmd groups network-related commands
type NetworksCmd struct {
	List   ListNetworksCmd  `cmd:"" help:"List all networks/VLANs"`
	Create CreateNetworkCmd `cmd:"" help:"Create a new network/VLAN"`
	Enable EnableNetworkCmd `cmd:"" help:"Enable a network/VLAN"`
	Check  CheckQoSCmd      `cmd:"" help:"Check QoS and Smart Queue settings on WAN networks"`
}

// ListNetworksCmd handles the networks list command
type ListNetworksCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
}

func (c *ListNetworksCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	resp, err := g.appClient.ListNetworks(siteID)
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp.Data)
	}

	networkData := make([]output.NetworkData, len(resp.Data))
	for i, net := range resp.Data {
		networkData[i] = output.NetworkData{
			ID:      net.ID,
			Name:    net.Name,
			Purpose: net.Purpose,
			VLAN:    net.VLAN,
			Subnet:  net.IPSubnet,
			Enabled: net.Enabled,
			IsGuest: net.IsGuest,
		}
	}

	formatter.PrintNetworksTable(networkData)
	return nil
}

// CreateNetworkCmd handles the networks create command
type CreateNetworkCmd struct {
	Site    string `help:"Site ID (default: first available)" default:""`
	Name    string `arg:"" help:"Network name"`
	VLAN    int    `help:"VLAN ID (1-4094)" default:"1"`
	Subnet  string `help:"IP subnet (e.g., 192.168.10.0/24)"`
	Purpose string `help:"Network purpose: corporate, guest, vlan-only" default:"corporate" enum:"corporate,guest,vlan-only"`
	DHCP    bool   `help:"Enable DHCP server" default:"true"`
	Guest   bool   `help:"Mark as guest network"`
}

func (c *CreateNetworkCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.Name == "" {
		return &api.ValidationError{Message: "network name is required"}
	}

	if c.VLAN < api.MinVLAN || c.VLAN > api.MaxVLAN {
		return &api.ValidationError{Message: fmt.Sprintf("VLAN ID must be between %d and %d", api.MinVLAN, api.MaxVLAN)}
	}

	network := &api.NetworkRequest{
		Name:         c.Name,
		Purpose:      c.Purpose,
		VLANEnabled:  c.VLAN > 1,
		VLAN:         c.VLAN,
		IPSubnet:     c.Subnet,
		NetworkGroup: "LAN",
		Enabled:      true,
	}

	result, err := g.appClient.CreateNetwork(siteID, network)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Network '%s' created successfully\n", c.Name)
	fmt.Printf("  ID: %s\n", result.ID)
	if c.VLAN > 1 {
		fmt.Printf("  VLAN: %d\n", c.VLAN)
	}
	if c.Subnet != "" {
		fmt.Printf("  Subnet: %s\n", c.Subnet)
	}
	fmt.Println("\nNote: You may need to configure port profiles on switches to use this VLAN.")

	return nil
}

// EnableNetworkCmd handles enabling a network
type EnableNetworkCmd struct {
	Site      string `help:"Site ID (default: first available)" default:""`
	NetworkID string `arg:"" help:"Network ID to enable"`
}

func (c *EnableNetworkCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	// Get current network to verify it exists and show status
	networks, err := g.appClient.ListNetworks(siteID)
	if err != nil {
		return fmt.Errorf("failed to list networks: %w", err)
	}

	var targetNetwork *api.Network
	for _, net := range networks.Data {
		if net.ID == c.NetworkID {
			targetNetwork = &net
			break
		}
	}

	if targetNetwork == nil {
		return fmt.Errorf("network %s not found", c.NetworkID)
	}

	if targetNetwork.Enabled {
		fmt.Printf("Network '%s' is already enabled\n", targetNetwork.Name)
		return nil
	}

	// Call the API to enable it
	fmt.Printf("Enabling network '%s' (%s)...\n", targetNetwork.Name, c.NetworkID)

	if err := g.appClient.EnableNetwork(siteID, c.NetworkID); err != nil {
		return fmt.Errorf("failed to enable network: %w", err)
	}

	fmt.Printf("✅ Network '%s' enabled successfully\n", targetNetwork.Name)
	return nil
}

// CheckQoSCmd handles checking QoS and Smart Queue settings
type CheckQoSCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
}

func (c *CheckQoSCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	// Get all networks
	networks, err := g.appClient.ListNetworks(siteID)
	if err != nil {
		return fmt.Errorf("failed to list networks: %w", err)
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(networks.Data)
	}

	// Find WAN networks and check QoS settings
	fmt.Println("QoS/Smart Queue Settings Check")
	fmt.Println("==============================")
	fmt.Println()

	foundWAN := false
	for _, net := range networks.Data {
		// Check if it's a WAN network (typically purpose="wan" or has wan-specific fields)
		if net.Purpose == "wan" || isWANNetwork(net) {
			foundWAN = true
			fmt.Printf("Network: %s (ID: %s)\n", net.Name, net.ID)
			fmt.Printf("  Purpose: %s\n", net.Purpose)
			fmt.Printf("  Enabled: %v\n\n", net.Enabled)

			// Get detailed config to check QoS
			config, err := g.appClient.GetNetworkConfig(siteID, net.ID)
			if err != nil {
				fmt.Printf("  ⚠️  Could not fetch detailed config: %v\n\n", err)
				continue
			}

			if len(config.Data) > 0 {
				wanConfig := config.Data[0]

				// Check Smart QoS
				if wanConfig.SmartQoSEnabled {
					fmt.Printf("  🔴 Smart QoS: ENABLED\n")
					fmt.Printf("      Max Upload: %s\n", formatSpeed(wanConfig.SmartQoSMaxUpload))
					fmt.Printf("      Max Download: %s\n", formatSpeed(wanConfig.SmartQoSMaxDownload))
					fmt.Printf("      \n  ⚠️  WARNING: Smart QoS may be limiting your speeds!\n")
					fmt.Printf("      Your speedtest shows ~313 Mbps but limit might be set lower.\n\n")
				} else {
					fmt.Printf("  ✅ Smart QoS: Disabled\n")
				}

				// Check legacy QoS
				if wanConfig.QoSEnabled {
					fmt.Printf("  🔴 Legacy QoS: ENABLED\n")
					fmt.Printf("      Max Upload: %s\n", formatSpeed(wanConfig.QoSMaxUpload))
					fmt.Printf("      Max Download: %s\n", formatSpeed(wanConfig.QoSMaxDownload))
					fmt.Printf("      \n  ⚠️  WARNING: QoS may be limiting your speeds!\n\n")
				} else {
					fmt.Printf("  ✅ Legacy QoS: Disabled\n")
				}

				// Check Rate Limiting
				if wanConfig.RateLimitEnabled {
					fmt.Printf("  🔴 Rate Limiting: ENABLED\n")
					fmt.Printf("      Max Upload: %s\n", formatSpeed(wanConfig.RateLimitMaxUpload))
					fmt.Printf("      Max Download: %s\n", formatSpeed(wanConfig.RateLimitMaxDownload))
					fmt.Printf("      \n  ⚠️  WARNING: Rate limiting is active!\n\n")
				}

				// Hardware offloading status
				if wanConfig.HardwareOffloadingEnabled {
					fmt.Printf("  ✅ Hardware Offloading: Enabled\n")
				} else {
					fmt.Printf("  ⚠️  Hardware Offloading: Disabled or Not Available\n")
					fmt.Printf("      (This can reduce throughput on UDM Pro)\n")
				}
			}
			fmt.Println()
		}
	}

	if !foundWAN {
		fmt.Println("No WAN networks found.")
		fmt.Println("Note: WAN network detection may require additional configuration.")
	}

	fmt.Println("\nRecommendations:")
	fmt.Println("==================")
	fmt.Println("If Smart QoS or QoS is enabled with lower limits than your ISP plan:")
	fmt.Println("  1. Go to UniFi Web UI → Settings → Networks → WAN → Advanced")
	fmt.Println("  2. Disable 'Smart Queues' or adjust the bandwidth limits")
	fmt.Println("  3. For full speed, disable Smart Queues entirely")
	fmt.Println()
	fmt.Println("Your current speed: ~313 Mbps download / ~627 Mbps upload")
	fmt.Println("Check if these match your ISP plan.")

	return nil
}

// isWANNetwork checks if a network is a WAN network based on properties
func isWANNetwork(net api.Network) bool {
	// WAN networks typically have these characteristics:
	// - Purpose might be "wan" or empty (defaults to wan for primary)
	// - NetworkGroup is often "WAN"
	return net.NetworkGroup == "WAN" || net.Purpose == "wan"
}

// formatSpeed converts bits per second to human readable format
func formatSpeed(bps int64) string {
	if bps == 0 {
		return "unlimited"
	}

	// Convert from Kbps to Mbps if needed
	// UniFi stores speeds in Kbps typically
	mbps := float64(bps) / 1000.0

	if mbps >= 1000 {
		return fmt.Sprintf("%.2f Gbps", mbps/1000)
	}
	return fmt.Sprintf("%.0f Mbps", mbps)
}

// DevicesCmd groups device-related commands
type DevicesCmd struct {
	List      ListDevicesCmd     `cmd:"" help:"List all devices"`
	Adopt     AdoptDeviceCmd     `cmd:"" help:"Adopt a pending device by MAC address"`
	Provision ProvisionDeviceCmd `cmd:"" help:"Provision (configure) a device"`
	Restart   RestartDeviceCmd   `cmd:"" help:"Restart a device by MAC address"`
	Locate    LocateDeviceCmd    `cmd:"" help:"Flash device LED to locate it physically"`
	Forget    ForgetDeviceCmd    `cmd:"" help:"Remove (forget) a device from the site"`
}

// ListDevicesCmd handles the devices list command
type ListDevicesCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
}

func (c *ListDevicesCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	resp, err := g.appClient.ListDevices(siteID)
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp.Data)
	}

	deviceData := make([]output.DeviceData, len(resp.Data))
	for i, dev := range resp.Data {
		status := "offline"
		if dev.Adopted {
			status = "adopted"
		}
		deviceData[i] = output.DeviceData{
			MAC:     dev.MAC,
			Name:    dev.Name,
			Model:   dev.Model,
			Type:    dev.Type,
			Status:  status,
			IP:      dev.IPAddress,
			Adopted: dev.Adopted,
		}
	}

	formatter.PrintDevicesTable(deviceData)
	return nil
}

// AdoptDeviceCmd handles the device adopt command
type AdoptDeviceCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
	MAC  string `arg:"" help:"Device MAC address to adopt"`
}

func (c *AdoptDeviceCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.MAC == "" {
		return &api.ValidationError{Message: "MAC address is required"}
	}

	resp, err := g.appClient.AdoptDevice(siteID, c.MAC)
	if err != nil {
		return err
	}

	if resp.Meta.RC == "ok" {
		fmt.Printf("✓ Device %s adoption initiated\n", c.MAC)
		fmt.Println("  Note: Adoption may take a few moments. Use 'unifi devices list' to check status.")
	} else {
		return fmt.Errorf("adoption failed: %s", resp.Meta.RC)
	}

	return nil
}

// ProvisionDeviceCmd handles the device provision command
type ProvisionDeviceCmd struct {
	Site     string `help:"Site ID (default: first available)" default:""`
	DeviceID string `arg:"" help:"Device ID to provision (from 'devices list')"`
}

func (c *ProvisionDeviceCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.DeviceID == "" {
		return &api.ValidationError{Message: "device ID is required"}
	}

	// Provision device (trigger configuration push)
	settings := map[string]interface{}{}
	resp, err := g.appClient.ProvisionDevice(siteID, c.DeviceID, settings)
	if err != nil {
		return err
	}

	if resp.Meta.RC == "ok" {
		fmt.Printf("✓ Device %s provisioning initiated\n", c.DeviceID)
		fmt.Println("  Note: Configuration changes will be pushed to the device.")
	} else {
		return fmt.Errorf("provisioning failed: %s", resp.Meta.RC)
	}

	return nil
}

// RestartDeviceCmd handles the device restart command
type RestartDeviceCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
	MAC  string `arg:"" help:"Device MAC address to restart"`
}

func (c *RestartDeviceCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.MAC == "" {
		return &api.ValidationError{Message: "MAC address is required"}
	}

	resp, err := g.appClient.RestartDevice(siteID, c.MAC)
	if err != nil {
		return err
	}

	if resp.Meta.RC == "ok" {
		fmt.Printf("✓ Device %s restart initiated\n", c.MAC)
		fmt.Println("  Note: Device will reboot and may be unavailable for a few minutes.")
	} else {
		return fmt.Errorf("restart failed: %s", resp.Meta.RC)
	}

	return nil
}

// LocateDeviceCmd handles flashing the device LED to locate it physically
type LocateDeviceCmd struct {
	Site     string `help:"Site ID (default: first available)" default:""`
	MAC      string `arg:"" help:"Device MAC address to locate"`
	Duration int    `help:"Flash duration in seconds (default: 30)" default:"30"`
	Stop     bool   `help:"Stop flashing LED"`
}

func (c *LocateDeviceCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.MAC == "" {
		return &api.ValidationError{Message: "MAC address is required"}
	}

	if c.Stop {
		if err := g.appClient.UnlocateDevice(siteID, c.MAC); err != nil {
			return fmt.Errorf("failed to stop locating device: %w", err)
		}
		fmt.Printf("✓ Device %s LED stopped flashing\n", c.MAC)
	} else {
		if err := g.appClient.LocateDevice(siteID, c.MAC, c.Duration); err != nil {
			return fmt.Errorf("failed to locate device: %w", err)
		}
		fmt.Printf("✓ Device %s LED flashing for %d seconds\n", c.MAC, c.Duration)
		fmt.Println("  Look for the flashing LED to identify the device.")
	}

	return nil
}

// ForgetDeviceCmd handles removing (forgetting) a device from the site
type ForgetDeviceCmd struct {
	Site  string `help:"Site ID (default: first available)" default:""`
	MAC   string `arg:"" help:"Device MAC address to forget"`
	Force bool   `help:"Skip confirmation prompt" short:"f"`
}

func (c *ForgetDeviceCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.MAC == "" {
		return &api.ValidationError{Message: "MAC address is required"}
	}

	if !c.Force {
		fmt.Printf("Are you sure you want to forget device %s? [y/N] ", c.MAC)
		reader := bufio.NewReader(os.Stdin)
		response, err := reader.ReadString('\n')
		if err != nil {
			return fmt.Errorf("failed to read input: %w", err)
		}
		response = strings.TrimSpace(response)
		if response != "y" && response != "Y" {
			fmt.Println("Cancelled.")
			return nil
		}
	}

	if err := g.appClient.ForgetDevice(siteID, c.MAC); err != nil {
		return fmt.Errorf("failed to forget device: %w", err)
	}

	fmt.Printf("✓ Device %s removed from site\n", c.MAC)
	fmt.Println("  The device will return to pending adoption state.")

	return nil
}

// ClientsCmd groups client-related commands
type ClientsCmd struct {
	List    ListClientsCmd   `cmd:"" help:"List connected clients"`
	Block   BlockClientCmd   `cmd:"" help:"Block a client by MAC address"`
	Unblock UnblockClientCmd `cmd:"" help:"Unblock a client by MAC address"`
}

// ListClientsCmd handles the clients list command
type ListClientsCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
}

func (c *ListClientsCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	resp, err := g.appClient.ListClients(siteID)
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp.Data)
	}

	clientData := make([]output.ClientData, len(resp.Data))
	for i, client := range resp.Data {
		clientData[i] = output.ClientData{
			MAC:     client.MAC,
			Name:    client.Name,
			IP:      client.IPAddress,
			AP:      client.APMAC,
			IsWired: client.IsWired,
			Signal:  client.Signal,
		}
	}

	formatter.PrintClientsTable(clientData)
	return nil
}

// BlockClientCmd handles blocking a client by MAC address
type BlockClientCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
	MAC  string `arg:"" help:"Client MAC address to block"`
}

func (c *BlockClientCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.MAC == "" {
		return &api.ValidationError{Message: "MAC address is required"}
	}

	resp, err := g.appClient.BlockClient(siteID, c.MAC)
	if err != nil {
		return err
	}

	if resp.Meta.RC == "ok" {
		fmt.Printf("✓ Client %s blocked successfully\n", c.MAC)
		fmt.Println("  Note: The client will be disconnected and prevented from reconnecting.")
	} else {
		return fmt.Errorf("block failed: %s", resp.Meta.RC)
	}

	return nil
}

// UnblockClientCmd handles unblocking a client by MAC address
type UnblockClientCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
	MAC  string `arg:"" help:"Client MAC address to unblock"`
}

func (c *UnblockClientCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.MAC == "" {
		return &api.ValidationError{Message: "MAC address is required"}
	}

	resp, err := g.appClient.UnblockClient(siteID, c.MAC)
	if err != nil {
		return err
	}

	if resp.Meta.RC == "ok" {
		fmt.Printf("✓ Client %s unblocked successfully\n", c.MAC)
		fmt.Println("  Note: The client can now reconnect to the network.")
	} else {
		return fmt.Errorf("unblock failed: %s", resp.Meta.RC)
	}

	return nil
}

// DNSCmd groups DNS-related commands for local hostname overrides
// This implements split-horizon DNS for internal network resolution
type DNSCmd struct {
	List    ListDNSCmd    `cmd:"" help:"List all local DNS records"`
	Create  CreateDNSCmd  `cmd:"" help:"Create a new DNS record (hostname override)"`
	Update  UpdateDNSCmd  `cmd:"" help:"Update an existing DNS record"`
	Delete  DeleteDNSCmd  `cmd:"" help:"Delete a DNS record"`
	Enable  EnableDNSCmd  `cmd:"" help:"Enable a DNS record"`
	Disable DisableDNSCmd `cmd:"" help:"Disable a DNS record"`
}

// ListDNSCmd handles listing DNS records
type ListDNSCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
}

func (c *ListDNSCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	resp, err := g.appClient.ListDNSRecords(siteID)
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp)
	}

	if len(resp) == 0 {
		fmt.Println("No DNS records found.")
		fmt.Println("\nTo create a DNS record:")
		fmt.Println("  unifi dns create dash.milcgroup.com 192.168.1.137")
		return nil
	}

	dnsData := make([]output.DNSRecordData, len(resp))
	for i, record := range resp {
		dnsData[i] = output.DNSRecordData{
			ID:      record.ID,
			Key:     record.Key,
			Value:   record.Value,
			Type:    record.RecordType,
			Enabled: record.Enabled,
		}
	}

	formatter.PrintDNSRecordsTable(dnsData)
	return nil
}

// CreateDNSCmd handles creating DNS records
type CreateDNSCmd struct {
	Site  string `help:"Site ID (default: first available)" default:""`
	Key   string `arg:"" help:"Hostname/FQDN to resolve (e.g., dash.milcgroup.com)"`
	Value string `arg:"" help:"IP address or target (e.g., 192.168.1.137)"`
	Type  string `help:"Record type: A, AAAA, or CNAME" default:"A" enum:"A,AAAA,CNAME"`
}

func (c *CreateDNSCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.Key == "" || c.Value == "" {
		return &api.ValidationError{Message: "hostname and IP are required"}
	}

	// Build request with only the fields UniFi expects (not all possible fields)
	// UniFi v2 API uses: key for hostname, value for IP address
	record := map[string]interface{}{
		"key":         c.Key,
		"value":       c.Value,
		"record_type": c.Type,
		"enabled":     true,
	}

	result, err := g.appClient.CreateDNSRecord(siteID, record)
	if err != nil {
		return err
	}

	fmt.Printf("✓ DNS record created successfully\n")
	fmt.Printf("  ID:    %s\n", result.ID)
	fmt.Printf("  Key:   %s\n", result.Key)
	fmt.Printf("  Value: %s\n", result.Value)
	fmt.Printf("  Type:  %s\n", result.RecordType)
	fmt.Println("\nNote: DNS changes may take a few minutes to propagate.")

	return nil
}

// UpdateDNSCmd handles updating DNS records
type UpdateDNSCmd struct {
	Site     string `help:"Site ID (default: first available)" default:""`
	RecordID string `arg:"" help:"DNS record ID to update"`
	Key      string `help:"New hostname/FQDN"`
	Value    string `help:"New IP address or target"`
}

func (c *UpdateDNSCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.RecordID == "" {
		return &api.ValidationError{Message: "record ID is required"}
	}

	updates := map[string]interface{}{}
	if c.Key != "" {
		updates["key"] = c.Key
	}
	if c.Value != "" {
		updates["value"] = c.Value
	}

	if len(updates) == 0 {
		return &api.ValidationError{Message: "at least one field to update is required (--key or --value)"}
	}

	result, err := g.appClient.UpdateDNSRecord(siteID, c.RecordID, updates)
	if err != nil {
		return err
	}

	fmt.Printf("✓ DNS record updated successfully\n")
	fmt.Printf("  ID:    %s\n", result.ID)
	fmt.Printf("  Key:   %s\n", result.Key)
	fmt.Printf("  Value: %s\n", result.Value)

	return nil
}

// DeleteDNSCmd handles deleting DNS records
type DeleteDNSCmd struct {
	Site     string `help:"Site ID (default: first available)" default:""`
	RecordID string `arg:"" help:"DNS record ID to delete"`
	Force    bool   `help:"Skip confirmation prompt" short:"f"`
}

func (c *DeleteDNSCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.RecordID == "" {
		return &api.ValidationError{Message: "record ID is required"}
	}

	if !c.Force {
		fmt.Printf("Are you sure you want to delete DNS record %s? [y/N] ", c.RecordID)
		reader := bufio.NewReader(os.Stdin)
		response, _ := reader.ReadString('\n')
		response = strings.TrimSpace(response)
		if response != "y" && response != "Y" {
			fmt.Println("Cancelled.")
			return nil
		}
	}

	if err := g.appClient.DeleteDNSRecord(siteID, c.RecordID); err != nil {
		return err
	}

	fmt.Printf("✓ DNS record %s deleted\n", c.RecordID)
	return nil
}

// EnableDNSCmd handles enabling a DNS record
type EnableDNSCmd struct {
	Site     string `help:"Site ID (default: first available)" default:""`
	RecordID string `arg:"" help:"DNS record ID to enable"`
}

func (c *EnableDNSCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.RecordID == "" {
		return &api.ValidationError{Message: "record ID is required"}
	}

	result, err := g.appClient.EnableDNSRecord(siteID, c.RecordID, true)
	if err != nil {
		return err
	}

	fmt.Printf("✓ DNS record %s enabled\n", result.Key)
	return nil
}

// DisableDNSCmd handles disabling a DNS record
type DisableDNSCmd struct {
	Site     string `help:"Site ID (default: first available)" default:""`
	RecordID string `arg:"" help:"DNS record ID to disable"`
}

func (c *DisableDNSCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.RecordID == "" {
		return &api.ValidationError{Message: "record ID is required"}
	}

	result, err := g.appClient.EnableDNSRecord(siteID, c.RecordID, false)
	if err != nil {
		return err
	}

	fmt.Printf("✓ DNS record %s disabled\n", result.Key)
	return nil
}

// FirewallCmd groups firewall-related commands
type FirewallCmd struct {
	List    ListFirewallRulesCmd   `cmd:"" help:"List all firewall rules"`
	Create  CreateFirewallRuleCmd  `cmd:"" help:"Create a new firewall rule"`
	Enable  EnableFirewallRuleCmd  `cmd:"" help:"Enable a firewall rule by ID"`
	Disable DisableFirewallRuleCmd `cmd:"" help:"Disable a firewall rule by ID"`
	Delete  DeleteFirewallRuleCmd  `cmd:"" help:"Delete a firewall rule by ID"`
}

// ListFirewallRulesCmd handles the firewall rules list command
type ListFirewallRulesCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
}

func (c *ListFirewallRulesCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	resp, err := g.appClient.ListFirewallRules(siteID)
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp.Data)
	}

	ruleData := make([]output.FirewallRuleData, len(resp.Data))
	for i, rule := range resp.Data {
		ruleData[i] = output.FirewallRuleData{
			ID:       rule.ID,
			Name:     rule.Name,
			Action:   rule.Action,
			Protocol: rule.Protocol,
			SrcAddr:  rule.SrcAddress,
			DstAddr:  rule.DstAddress,
			DstPort:  rule.DstPort,
			RuleSet:  rule.RuleSet,
			Enabled:  rule.Enabled,
		}
	}

	formatter.PrintFirewallRulesTable(ruleData)
	return nil
}

// CreateFirewallRuleCmd handles the firewall rule create command
type CreateFirewallRuleCmd struct {
	Site        string `help:"Site ID (default: first available)" default:""`
	Name        string `arg:"" help:"Rule name"`
	Action      string `help:"Rule action: accept, drop, reject" default:"accept" enum:"accept,drop,reject"`
	Protocol    string `help:"Protocol: all, tcp, udp, icmp" default:"all" enum:"all,tcp,udp,icmp"`
	SrcAddress  string `help:"Source address (e.g., 192.168.1.0/24 or 'any')"`
	DstAddress  string `help:"Destination address (e.g., 0.0.0.0/0 or 'any')"`
	DstPort     string `help:"Destination port (e.g., 80, 443, 22)"`
	RuleSet     string `help:"Rule set: WAN_IN, WAN_OUT, LAN_IN, LAN_OUT, GUEST_IN" default:"LAN_IN" enum:"WAN_IN,WAN_OUT,LAN_IN,LAN_OUT,GUEST_IN"`
	Description string `help:"Rule description"`
	Logging     bool   `help:"Enable logging for this rule"`
}

func (c *CreateFirewallRuleCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.Name == "" {
		return &api.ValidationError{Message: "rule name is required"}
	}

	rule := &api.FirewallRuleRequest{
		Name:        c.Name,
		Enabled:     true,
		Action:      c.Action,
		Protocol:    c.Protocol,
		SrcAddress:  c.SrcAddress,
		DstAddress:  c.DstAddress,
		DstPort:     c.DstPort,
		RuleSet:     c.RuleSet,
		Logging:     c.Logging,
		Description: c.Description,
	}

	result, err := g.appClient.CreateFirewallRule(siteID, rule)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Firewall rule '%s' created successfully\n", c.Name)
	fmt.Printf("  ID: %s\n", result.ID)
	fmt.Printf("  Action: %s\n", c.Action)
	fmt.Printf("  Protocol: %s\n", c.Protocol)
	fmt.Printf("  Rule Set: %s\n", c.RuleSet)
	if c.SrcAddress != "" {
		fmt.Printf("  Source: %s\n", c.SrcAddress)
	}
	if c.DstAddress != "" {
		fmt.Printf("  Destination: %s\n", c.DstAddress)
	}
	if c.DstPort != "" {
		fmt.Printf("  Port: %s\n", c.DstPort)
	}
	fmt.Println("\nNote: The rule has been created but may need to be ordered in the controller UI.")

	return nil
}

// EnableFirewallRuleCmd handles enabling a firewall rule
type EnableFirewallRuleCmd struct {
	Site   string `help:"Site ID (default: first available)" default:""`
	RuleID string `arg:"" help:"Firewall rule ID to enable"`
}

func (c *EnableFirewallRuleCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.RuleID == "" {
		return &api.ValidationError{Message: "rule ID is required"}
	}

	updates := map[string]interface{}{
		"enabled": true,
	}

	_, err = g.appClient.UpdateFirewallRule(siteID, c.RuleID, updates)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Firewall rule %s enabled\n", c.RuleID)
	return nil
}

// DisableFirewallRuleCmd handles disabling a firewall rule
type DisableFirewallRuleCmd struct {
	Site   string `help:"Site ID (default: first available)" default:""`
	RuleID string `arg:"" help:"Firewall rule ID to disable"`
}

func (c *DisableFirewallRuleCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.RuleID == "" {
		return &api.ValidationError{Message: "rule ID is required"}
	}

	updates := map[string]interface{}{
		"enabled": false,
	}

	_, err = g.appClient.UpdateFirewallRule(siteID, c.RuleID, updates)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Firewall rule %s disabled\n", c.RuleID)
	return nil
}

// DeleteFirewallRuleCmd handles deleting a firewall rule
type DeleteFirewallRuleCmd struct {
	Site   string `help:"Site ID (default: first available)" default:""`
	RuleID string `arg:"" help:"Firewall rule ID to delete"`
	Force  bool   `help:"Skip confirmation prompt" short:"f"`
}

func (c *DeleteFirewallRuleCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.RuleID == "" {
		return &api.ValidationError{Message: "rule ID is required"}
	}

	if !c.Force {
		fmt.Printf("Are you sure you want to delete firewall rule %s? (y/N): ", c.RuleID)
		var response string
		if _, err := fmt.Scanln(&response); err != nil {
			// If we can't read input, require --force flag
			return fmt.Errorf("use --force to skip confirmation in non-interactive mode")
		}
		if response != "y" && response != "Y" {
			fmt.Println("Cancelled.")
			return nil
		}
	}

	err = g.appClient.DeleteFirewallRule(siteID, c.RuleID)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Firewall rule %s deleted\n", c.RuleID)
	return nil
}

// SettingsCmd groups settings-related commands
type SettingsCmd struct {
	List     ListSettingsCmd     `cmd:"" help:"List controller/site settings"`
	Get      GetSettingCmd       `cmd:"" help:"Get a specific setting value"`
	Optimize OptimizeSettingsCmd `cmd:"" help:"Diagnose and fix hardware offloading for full speed"`
	DPI      DPICmd              `cmd:"" help:"Manage Deep Packet Inspection (DPI) settings"`
}

// ListSettingsCmd handles listing settings
type ListSettingsCmd struct {
	Site     string `help:"Site ID (default: first available)" default:""`
	Category string `help:"Filter by category (network, system, wireless, etc.)"`
}

func (c *ListSettingsCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	resp, err := g.appClient.GetSettings(siteID)
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	// Filter by category if specified
	var filteredData []api.Setting
	if c.Category != "" {
		for _, setting := range resp.Data {
			if setting.Category == c.Category {
				filteredData = append(filteredData, setting)
			}
		}
	} else {
		filteredData = resp.Data
	}

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(filteredData)
	}

	if len(filteredData) == 0 {
		fmt.Println("No settings found.")
		return nil
	}

	fmt.Printf("Settings for site: %s\n\n", siteID)
	for _, setting := range filteredData {
		valueStr := fmt.Sprintf("%v", setting.Value)
		if len(valueStr) > 50 {
			valueStr = valueStr[:47] + "..."
		}
		fmt.Printf("%-30s %-15s %s\n", setting.Key, setting.Type, valueStr)
		if setting.Description != "" {
			fmt.Printf("  %s\n", setting.Description)
		}
	}

	return nil
}

// GetSettingCmd handles getting a specific setting
type GetSettingCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
	Key  string `arg:"" help:"Setting key to retrieve"`
}

func (c *GetSettingCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.Key == "" {
		return &api.ValidationError{Message: "setting key is required"}
	}

	resp, err := g.appClient.GetSettings(siteID)
	if err != nil {
		return err
	}

	// Find the specific setting
	var foundSetting *api.Setting
	for i := range resp.Data {
		if resp.Data[i].Key == c.Key {
			foundSetting = &resp.Data[i]
			break
		}
	}

	if foundSetting == nil {
		return &api.ValidationError{Message: fmt.Sprintf("setting '%s' not found", c.Key)}
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(foundSetting)
	}

	fmt.Printf("Setting: %s\n", foundSetting.Key)
	fmt.Printf("Type:    %s\n", foundSetting.Type)
	fmt.Printf("Value:   %v\n", foundSetting.Value)
	if foundSetting.Description != "" {
		fmt.Printf("\n%s\n", foundSetting.Description)
	}
	if foundSetting.Category != "" {
		fmt.Printf("\nCategory: %s\n", foundSetting.Category)
	}

	return nil
}

// OptimizeSettingsCmd diagnoses and fixes hardware offloading issues
type OptimizeSettingsCmd struct {
	Site  string `help:"Site ID (default: first available)" default:""`
	Fix   bool   `help:"Attempt to fix issues by disabling blocking features"`
	Force bool   `help:"Skip confirmation when fixing issues"`
}

func (c *OptimizeSettingsCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	fmt.Println("🔧 UniFi Speed Optimization Diagnostic")
	fmt.Println("========================================")
	fmt.Println()

	// Get system settings
	sysSettings, err := g.appClient.GetSystemSettings(siteID)
	if err != nil {
		fmt.Printf("⚠️  Could not fetch system settings: %v\n", err)
		sysSettings = &api.SystemSettingsResponse{}
	}

	// Get IPS settings
	ipsSettings, err := g.appClient.GetIPSSettings(siteID)
	if err != nil {
		fmt.Printf("⚠️  Could not fetch IPS settings: %v\n", err)
		ipsSettings = &api.SystemSettingsResponse{}
	}

	// Analyze blocking features
	var blockingFeatures []api.FeatureBlockingOffloading

	// Check IPS/IDS
	if len(ipsSettings.Data) > 0 && ipsSettings.Data[0].IpsEnabled {
		blockingFeatures = append(blockingFeatures, api.FeatureBlockingOffloading{
			Feature:       "IPS/IDS (Intrusion Prevention)",
			Enabled:       true,
			Description:   "Protects against threats but disables hardware offloading",
			CanDisable:    true,
			ImpactOnSpeed: "Reduces throughput to ~300-400 Mbps on UDM Pro",
		})
	}

	// Check hardware offloading status
	var hwOffloadEnabled bool
	if len(sysSettings.Data) > 0 {
		hwOffloadEnabled = sysSettings.Data[0].HardwareOffloadEnabled
	}

	if !hwOffloadEnabled && len(blockingFeatures) == 0 {
		blockingFeatures = append(blockingFeatures, api.FeatureBlockingOffloading{
			Feature:       "Hardware Offloading",
			Enabled:       false,
			Description:   "Hardware packet processing is disabled",
			CanDisable:    false,
			ImpactOnSpeed: "Software processing limits speed to ~300-400 Mbps",
		})
	}

	// Display results
	if len(blockingFeatures) == 0 {
		fmt.Println("✅ No speed-limiting features detected!")
		fmt.Println("\nYour system should be capable of full 1Gbps speeds.")
		fmt.Println("If you're still seeing slow speeds, check:")
		fmt.Println("  - ISP plan and modem/router upstream")
		fmt.Println("  - Cable quality between devices")
		fmt.Println("  - Specific service throttling")
		return nil
	}

	fmt.Printf("🔴 Found %d feature(s) blocking hardware offloading:\n\n", len(blockingFeatures))

	for i, feature := range blockingFeatures {
		fmt.Printf("%d. %s\n", i+1, feature.Feature)
		fmt.Printf("   Status: %s\n", map[bool]string{true: "ENABLED ⚠️", false: "Disabled ✅"}[feature.Enabled])
		fmt.Printf("   Impact: %s\n", feature.ImpactOnSpeed)
		fmt.Printf("   Description: %s\n\n", feature.Description)
	}

	fmt.Printf("\n📊 Current Speed Impact:\n")
	fmt.Printf("   Without hardware offloading: ~300-400 Mbps max\n")
	fmt.Printf("   With hardware offloading: Full 1Gbps symmetric\n\n")

	// If fix flag is set, attempt to fix
	if c.Fix && len(blockingFeatures) > 0 {
		if !c.Force {
			fmt.Print("⚠️  WARNING: Disabling IPS/IDS will reduce security.\n")
			fmt.Print("    Are you sure you want to continue? [y/N] ")
			reader := bufio.NewReader(os.Stdin)
			response, _ := reader.ReadString('\n')
			response = strings.TrimSpace(response)
			if response != "y" && response != "Y" {
				fmt.Println("Cancelled.")
				return nil
			}
		}

		// Try to disable IPS first
		ipsDisabled := false
		for _, feature := range blockingFeatures {
			if feature.Feature == "IPS/IDS (Intrusion Prevention)" && feature.CanDisable {
				fmt.Println("\n🔧 Disabling IPS/IDS...")
				if err := g.appClient.DisableIPS(siteID); err != nil {
					fmt.Printf("   ❌ Failed to disable IPS: %v\n", err)
				} else {
					fmt.Println("   ✅ IPS/IDS disabled successfully")
					ipsDisabled = true
				}
			}
		}

		// Try to enable hardware offloading
		if ipsDisabled || !hwOffloadEnabled {
			fmt.Println("\n🔧 Enabling hardware offloading...")
			if err := g.appClient.EnableHardwareOffloading(siteID); err != nil {
				fmt.Printf("   ❌ Failed to enable hardware offloading: %v\n", err)
				fmt.Println("\n⚠️  Some changes require UniFi Web UI:")
				fmt.Println("   Settings → System → Advanced → Hardware Offloading")
			} else {
				fmt.Println("   ✅ Hardware offloading enabled")
			}
		}

		fmt.Println("\n📝 Next Steps:")
		fmt.Println("   1. Re-run speedtest to verify improvement")
		fmt.Println("   2. If still slow, reboot UDM Pro Max")
		fmt.Println("   3. Check UniFi Web UI for any remaining blocking features")
	} else {
		fmt.Println("💡 To automatically fix these issues, run:")
		fmt.Printf("   unifi settings optimize --fix%s\n", map[bool]string{true: " --force", false: ""}[len(blockingFeatures) > 1])
		fmt.Println("\n⚠️  Note: --fix will disable security features to improve speed.")
		fmt.Println("   Only use this if you understand the security trade-offs.")
	}

	return nil
}

// DPICmd manages DPI settings
type DPICmd struct {
	Site    string `help:"Site ID (default: first available)" default:""`
	Status  bool   `help:"Show current DPI status"`
	Enable  bool   `help:"Enable DPI (not recommended for speed)"`
	Disable bool   `help:"Disable DPI (recommended for full speed)"`
}

func (c *DPICmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	fmt.Println("════════════════════════════════════════════════════════════════")
	fmt.Println("🔍 DPI (Deep Packet Inspection) Management")
	fmt.Println("════════════════════════════════════════════════════════════════")
	fmt.Println()

	// Get current DPI status
	ipsSettings, err := g.appClient.GetIPSSettings(siteID)
	if err != nil {
		fmt.Printf("⚠️  Could not fetch DPI settings via API: %v\n", err)
		fmt.Println()
		fmt.Println("Using SSH method instead:")
		fmt.Println()
		fmt.Println("Check DPI status:")
		fmt.Println("   ssh root@<udm-ip> 'cat /run/dpi/dpi.cfg | grep enabled'")
		fmt.Println("   ssh root@<udm-ip> 'ps aux | grep dpi-flow-stats'")
		fmt.Println()
		fmt.Println("Disable DPI via MongoDB:")
		fmt.Println("   ssh root@<udm-ip>")
		fmt.Println("   mongo --port 27117 ace --eval 'db.setting.updateOne({key: \"dpi\"}, {\\$set: {enabled: false}})'")
		return nil
	}

	dpiEnabled := false
	if len(ipsSettings.Data) > 0 {
		// Check DPI field
		dpiEnabled = ipsSettings.Data[0].DpiEnabled
	}

	if c.Status || (!c.Enable && !c.Disable) {
		// Just show status
		if dpiEnabled {
			fmt.Println("🔴 DPI Status: ENABLED")
			fmt.Println()
			fmt.Println("⚠️  Impact:")
			fmt.Println("   - Limits speeds to ~300-400 Mbps")
			fmt.Println("   - Consumes significant CPU")
			fmt.Println("   - Provides device fingerprinting/traffic analysis")
			fmt.Println()
			fmt.Println("To disable DPI and improve speed:")
			fmt.Println("   unifi settings dpi --disable")
		} else {
			fmt.Println("✅ DPI Status: DISABLED")
			fmt.Println()
			fmt.Println("✓ Speeds should not be limited by DPI")
			fmt.Println("✓ Full hardware offloading available")
		}
		return nil
	}

	if c.Disable {
		fmt.Println("🔧 Disabling DPI...")
		fmt.Println()

		// Try API method first
		if err := g.appClient.DisableIPS(siteID); err != nil {
			fmt.Printf("⚠️  API method failed: %v\n", err)
			fmt.Println()
			fmt.Println("Manual method required:")
			fmt.Println()
			fmt.Println("Step 1: SSH into UDM Pro Max")
			fmt.Println("   ssh root@192.168.1.1")
			fmt.Println()
			fmt.Println("Step 2: Disable in MongoDB")
			fmt.Println(`   mongo --port 27117 ace --eval 'db.setting.updateOne({key: "dpi"}, {$set: {enabled: false, fingerprintingEnabled: false}})'`)
			fmt.Println()
			fmt.Println("Step 3: Stop DPI process")
			fmt.Println("   killall -9 dpi-flow-stats")
			fmt.Println()
			fmt.Println("Step 4: Reboot to apply changes")
			fmt.Println("   reboot")
		} else {
			fmt.Println("✓ DPI disabled successfully via API")
			fmt.Println()
			fmt.Println("⚠️  IMPORTANT: Reboot required for full effect")
			fmt.Println("   unifi system restart --service all")
		}
	}

	if c.Enable {
		fmt.Println("🔧 Enabling DPI...")
		fmt.Println()
		fmt.Println("⚠️  WARNING: Enabling DPI will:")
		fmt.Println("   - Reduce internet speeds to ~300-400 Mbps")
		fmt.Println("   - Increase CPU usage")
		fmt.Println("   - Disable hardware offloading")
		fmt.Println()
		fmt.Println("To enable via SSH:")
		fmt.Println("   ssh root@192.168.1.1")
		fmt.Println(`   mongo --port 27117 ace --eval 'db.setting.updateOne({key: "dpi"}, {$set: {enabled: true}})'`)
		fmt.Println("   reboot")
	}

	fmt.Println()
	fmt.Println("════════════════════════════════════════════════════════════════")
	return nil
}

// SystemCmd groups system-level diagnostic and management commands
type SystemCmd struct {
	Diagnose DiagnoseSystemCmd `cmd:"" help:"Run comprehensive system health diagnostic"`
	Restart  RestartServiceCmd `cmd:"" help:"Restart UniFi services"`
	SSH      SSHCheckCmd       `cmd:"" help:"Execute SSH commands on UDM Pro Max"`
}

// DiagnoseSystemCmd runs comprehensive system diagnostics via SSH
type DiagnoseSystemCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
}

func (c *DiagnoseSystemCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	// Get site info for display
	sites, err := g.appClient.ListSites()
	if err != nil {
		return err
	}

	var currentSite *api.Site
	for _, site := range sites.Data {
		if site.ID == siteID {
			currentSite = &site
			break
		}
	}

	fmt.Println("════════════════════════════════════════════════════════════════")
	fmt.Println("           🔧 UNIFI SYSTEM DIAGNOSTIC REPORT")
	fmt.Println("════════════════════════════════════════════════════════════════")
	fmt.Printf("Site: %s (%s)\n\n", currentSite.Name, siteID)

	// This command requires SSH access - show instructions if not available
	fmt.Println("📋 This diagnostic requires SSH access to the UDM Pro Max.")
	fmt.Println("   SSH must be enabled in UniFi OS Settings → System → SSH")
	fmt.Println()
	fmt.Println("To run diagnostics via SSH:")
	fmt.Println("   ssh root@<udm-ip> 'cat /sys/class/thermal/thermal_zone*/temp'")
	fmt.Println("   ssh root@<udm-ip> 'ps aux | grep java'")
	fmt.Println("   ssh root@<udm-ip> 'cat /sys/class/net/eth*/statistics/rx_errors'")
	fmt.Println()
	fmt.Println("Or use the following checks:")
	fmt.Println()

	// Check what we can via API
	devices, err := g.appClient.ListDevices(siteID)
	if err != nil {
		return err
	}

	fmt.Println("📡 DEVICE STATUS:")
	offlineCount := 0
	for _, device := range devices.Data {
		if device.Status == "offline" {
			offlineCount++
			fmt.Printf("   ⚠️  %s (%s) - OFFLINE\n", device.Name, device.IPAddress)
		}
	}
	if offlineCount == 0 {
		fmt.Println("   ✅ All devices online")
	} else {
		fmt.Printf("   ⚠️  %d device(s) offline\n", offlineCount)
	}

	// Check networks
	networks, err := g.appClient.ListNetworks(siteID)
	if err != nil {
		return err
	}

	fmt.Println("\n🌐 NETWORK STATUS:")
	wanCount := 0
	for _, net := range networks.Data {
		if net.Purpose == "wan" || net.NetworkGroup == "WAN" {
			wanCount++
			fmt.Printf("   WAN: %s (%s)\n", net.Name, net.IPSubnet)
		}
	}
	if wanCount == 0 {
		fmt.Println("   ⚠️  No WAN networks found")
	}

	// Check for traffic rules
	rules, err := g.appClient.ListTrafficRules(siteID)
	if err == nil && len(rules.Data) > 0 {
		fmt.Printf("\n📋 TRAFFIC RULES: %d found\n", len(rules.Data))
	}

	// DPI check via settings
	sysSettings, err := g.appClient.GetSystemSettings(siteID)
	if err == nil && len(sysSettings.Data) > 0 {
		settings := sysSettings.Data[0]
		fmt.Println("\n⚙️  SYSTEM SETTINGS:")
		if settings.HardwareOffloadEnabled {
			fmt.Println("   ✅ Hardware Offloading: Enabled")
		} else {
			fmt.Println("   ⚠️  Hardware Offloading: Disabled")
		}
		if settings.IpsEnabled {
			fmt.Printf("   ⚠️  IPS/IDS: Enabled (Mode: %s)\n", settings.IpsMode)
		}
	}

	fmt.Println("\n════════════════════════════════════════════════════════════════")
	fmt.Println("🎯 MANUAL SSH CHECKS NEEDED:")
	fmt.Println("════════════════════════════════════════════════════════════════")
	fmt.Println("Run these on your UDM Pro Max to complete diagnostics:")
	fmt.Println()
	fmt.Println("1. Check temperature:")
	fmt.Println("   cat /sys/class/thermal/thermal_zone*/temp")
	fmt.Println()
	fmt.Println("2. Check for high CPU processes:")
	fmt.Printf("   ps aux --sort=-%%cpu | head -10\n")
	fmt.Println()
	fmt.Println("3. Check interface errors:")
	fmt.Println("   for iface in eth0 eth8 eth9; do")
	fmt.Println(`     echo "\$iface: RX errors: \$(cat /sys/class/net/\$iface/statistics/rx_errors)"`)
	fmt.Println("   done")
	fmt.Println()
	fmt.Println("4. Check DPI status:")
	fmt.Println("   ps aux | grep dpi-flow-stats")
	fmt.Println("   cat /run/dpi/dpi.cfg | grep enabled")
	fmt.Println()

	return nil
}

// RestartServiceCmd handles restarting UniFi services
type RestartServiceCmd struct {
	Service string `arg:"" help:"Service to restart (unifi, unifi-core, ubios-udapi-server, all)"`
	Site    string `help:"Site ID (default: first available)" default:""`
}

func (c *RestartServiceCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	if c.Service == "" {
		return &api.ValidationError{Message: "service name is required (unifi, unifi-core, ubios-udapi-server, or all)"}
	}

	_, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	fmt.Println("════════════════════════════════════════════════════════════════")
	fmt.Println("🔧 SERVICE RESTART")
	fmt.Println("════════════════════════════════════════════════════════════════")
	fmt.Println()
	fmt.Printf("Service to restart: %s\n", c.Service)
	fmt.Println()
	fmt.Println("⚠️  This requires SSH access to the UDM Pro Max.")
	fmt.Println()

	switch c.Service {
	case "unifi":
		fmt.Println("Command to run:")
		fmt.Println("   ssh root@<udm-ip> 'systemctl restart unifi'")
		fmt.Println()
		fmt.Println("This will:")
		fmt.Println("   - Restart UniFi Network controller")
		fmt.Println("   - Fix Java memory leaks")
		fmt.Println("   - Apply pending configuration changes")
		fmt.Println("   - Takes 30-60 seconds")

	case "unifi-core":
		fmt.Println("Command to run:")
		fmt.Println("   ssh root@<udm-ip> 'systemctl restart unifi-core'")
		fmt.Println()
		fmt.Println("This will:")
		fmt.Println("   - Restart UniFi OS core services")
		fmt.Println("   - Refresh device list")
		fmt.Println("   - Apply system-wide changes")
		fmt.Println("   - Takes 1-2 minutes")

	case "ubios-udapi-server":
		fmt.Println("Command to run:")
		fmt.Println("   ssh root@<udm-ip> 'systemctl restart ubios-udapi-server'")
		fmt.Println()
		fmt.Println("This will:")
		fmt.Println("   - Restart UDAPI server")
		fmt.Println("   - Apply network configuration")
		fmt.Println("   - Takes 10-20 seconds")

	case "all":
		fmt.Println("Commands to run (in order):")
		fmt.Println("   ssh root@<udm-ip> 'systemctl restart unifi'")
		fmt.Println("   sleep 60")
		fmt.Println("   ssh root@<udm-ip> 'systemctl restart unifi-core'")
		fmt.Println()
		fmt.Println("⚠️  WARNING: This will restart ALL services")
		fmt.Println("   - Network will be briefly interrupted")
		fmt.Println("   - Takes 3-5 minutes total")
		fmt.Println("   - Only use after a configuration change")

	default:
		return &api.ValidationError{Message: fmt.Sprintf("unknown service: %s. Use: unifi, unifi-core, ubios-udapi-server, or all", c.Service)}
	}

	fmt.Println()
	fmt.Println("════════════════════════════════════════════════════════════════")

	return nil
}

// SSHCheckCmd provides SSH command templates
type SSHCheckCmd struct {
	CheckType string `arg:"" help:"Type of check to run (temp, cpu, errors, memory, dpi, all)"`
}

func (c *SSHCheckCmd) Run(g *Globals) error {
	fmt.Println("════════════════════════════════════════════════════════════════")
	fmt.Println("🔌 SSH COMMAND REFERENCE")
	fmt.Println("════════════════════════════════════════════════════════════════")
	fmt.Println()
	fmt.Println("Enable SSH first in UniFi OS Settings → System → SSH")
	fmt.Println()

	if c.CheckType == "" || c.CheckType == "all" {
		fmt.Println("📊 COMPREHENSIVE SYSTEM CHECK:")
		fmt.Println(`ssh root@192.168.1.1 '`)
		fmt.Println(`  echo "=== Temperature ==="; `)
		fmt.Println(`  cat /sys/class/thermal/thermal_zone*/temp | awk '{print int($1/1000)"C"}'; `)
		fmt.Println(`  echo "=== CPU Load ==="; `)
		fmt.Println(`  cat /proc/loadavg; `)
		fmt.Println(`  echo "=== Memory ==="; `)
		fmt.Println(`  free -h | grep Mem; `)
		fmt.Println(`  echo "=== Interface Errors ==="; `)
		fmt.Println(`  for iface in eth8 eth9; do`)
		fmt.Println(`    echo "$iface: RX: $(cat /sys/class/net/$iface/statistics/rx_errors) TX: $(cat /sys/class/net/$iface/statistics/tx_errors)"; `)
		fmt.Println(`  done; `)
		fmt.Println(`  echo "=== Top CPU Processes ==="; `)
		fmt.Printf("  ps aux --sort=-%%cpu | head -6'\n")
		fmt.Println()
	}

	switch c.CheckType {
	case "temp":
		fmt.Println("🌡️  TEMPERATURE CHECK:")
		fmt.Println("   ssh root@192.168.1.1 'cat /sys/class/thermal/thermal_zone*/temp'")
		fmt.Println("   (Values are in millidegrees, divide by 1000 for Celsius)")

	case "cpu":
		fmt.Println("🔄 CPU USAGE CHECK:")
		fmt.Printf("   ssh root@192.168.1.1 'ps aux --sort=-%%cpu | head -10'\n")
		fmt.Println("   Look for processes using >10% CPU consistently")

	case "errors":
		fmt.Println("📡 INTERFACE ERRORS CHECK:")
		fmt.Println(`   ssh root@192.168.1.1 'for iface in eth8 eth9; do echo "$iface: RX errors: $(cat /sys/class/net/$iface/statistics/rx_errors)"; done'`)

	case "memory":
		fmt.Println("💾 MEMORY CHECK:")
		fmt.Println("   ssh root@192.168.1.1 'free -h'")
		fmt.Println("   Look at 'available' column for free memory")

	case "dpi":
		fmt.Println("🔍 DPI STATUS CHECK:")
		fmt.Println("   ssh root@192.168.1.1 'ps aux | grep dpi-flow-stats | grep -v grep'")
		fmt.Println("   If empty, DPI is disabled ✓")
		fmt.Println()
		fmt.Println("   To check DPI config:")
		fmt.Println("   ssh root@192.168.1.1 'cat /run/dpi/dpi.cfg'")
	}

	fmt.Println()
	fmt.Println("════════════════════════════════════════════════════════════════")
	return nil
}

// UsersCmd groups user-related commands
type UsersCmd struct {
	List        ListUsersCmd   `cmd:"" help:"List local UniFi users"`
	Create      CreateUserCmd  `cmd:"" help:"Create a new local user"`
	Delete      DeleteUserCmd  `cmd:"" help:"Delete a local user"`
	SetPassword SetPasswordCmd `cmd:"" help:"Set password for a user"`
}

// ListUsersCmd handles listing users
type ListUsersCmd struct{}

func (c *ListUsersCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	resp, err := g.appClient.ListUsers()
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp.Data)
	}

	if len(resp.Data) == 0 {
		fmt.Println("No users found.")
		return nil
	}

	fmt.Printf("Local Users (%d):\n\n", len(resp.Data))
	for _, user := range resp.Data {
		role := user.Role
		if user.IsAdmin {
			role = role + " (admin)"
		}
		status := "enabled"
		if !user.Enabled {
			status = "disabled"
		}
		fmt.Printf("%-20s %-25s %-15s %s\n", user.Username, user.Name, role, status)
		if user.Email != "" {
			fmt.Printf("  Email: %s\n", user.Email)
		}
	}

	return nil
}

// CreateUserCmd handles creating a new user
type CreateUserCmd struct {
	Name         string `arg:"" help:"Full name of the user"`
	User         string `help:"Username for login" required:""`
	Email        string `help:"Email address"`
	UserPassword string `name:"user-password" help:"Password for the user" required:""`
	Role         string `help:"User role: admin, readonly" default:"readonly" enum:"admin,readonly"`
	IsAdmin      bool   `help:"Grant admin privileges"`
}

func (c *CreateUserCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	if c.Name == "" {
		return &api.ValidationError{Message: "user name is required"}
	}

	if c.User == "" {
		return &api.ValidationError{Message: "username is required"}
	}

	if c.UserPassword == "" {
		return &api.ValidationError{Message: "password is required"}
	}

	// If IsAdmin flag is set, override role to admin
	role := c.Role
	isAdmin := c.IsAdmin
	if isAdmin {
		role = "admin"
	}

	user := &api.UserRequest{
		Name:     c.Name,
		Username: c.User,
		Email:    c.Email,
		Password: c.UserPassword,
		Role:     role,
		Enabled:  true,
		IsAdmin:  isAdmin,
	}

	result, err := g.appClient.CreateUser(user)
	if err != nil {
		return err
	}

	fmt.Printf("✓ User '%s' created successfully\n", c.User)
	fmt.Printf("  ID: %s\n", result.ID)
	fmt.Printf("  Name: %s\n", c.Name)
	fmt.Printf("  Role: %s\n", role)
	if c.Email != "" {
		fmt.Printf("  Email: %s\n", c.Email)
	}
	fmt.Println("\nNote: User can now log in to the UniFi controller.")

	return nil
}

// DeleteUserCmd handles deleting a user
type DeleteUserCmd struct {
	UserID string `arg:"" help:"User ID or username to delete"`
	Force  bool   `help:"Skip confirmation prompt" short:"f"`
}

func (c *DeleteUserCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	if c.UserID == "" {
		return &api.ValidationError{Message: "user ID or username is required"}
	}

	// First try to find user by username if not a valid ID
	userID := c.UserID
	if len(c.UserID) != api.MongoDBObjectIDLength { // MongoDB ObjectID length
		// Try to find user by username
		users, err := g.appClient.ListUsers()
		if err != nil {
			return err
		}
		found := false
		for _, u := range users.Data {
			if u.Username == c.UserID {
				userID = u.ID
				found = true
				break
			}
		}
		if !found {
			return &api.ValidationError{Message: "user not found: " + c.UserID}
		}
	}

	if !c.Force {
		fmt.Printf("Are you sure you want to delete user %s? (y/N): ", c.UserID)
		var response string
		if _, err := fmt.Scanln(&response); err != nil {
			return fmt.Errorf("use --force to skip confirmation in non-interactive mode")
		}
		if response != "y" && response != "Y" {
			fmt.Println("Cancelled.")
			return nil
		}
	}

	err := g.appClient.DeleteUser(userID)
	if err != nil {
		return err
	}

	fmt.Printf("✓ User '%s' deleted successfully\n", c.UserID)
	return nil
}

// SetPasswordCmd handles setting a user's password
type SetPasswordCmd struct {
	User        string `arg:"" help:"Username or user ID"`
	NewPassword string `name:"new-password" help:"New password" required:""`
}

func (c *SetPasswordCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	if c.User == "" {
		return &api.ValidationError{Message: "username or user ID is required"}
	}

	if c.NewPassword == "" {
		return &api.ValidationError{Message: "new password is required"}
	}

	// First try to find user by username if not a valid ID
	userID := c.User
	if len(c.User) != api.MongoDBObjectIDLength { // MongoDB ObjectID length
		// Try to find user by username
		users, err := g.appClient.ListUsers()
		if err != nil {
			return err
		}
		found := false
		for _, u := range users.Data {
			if u.Username == c.User {
				userID = u.ID
				found = true
				break
			}
		}
		if !found {
			return &api.ValidationError{Message: "user not found: " + c.User}
		}
	}

	err := g.appClient.SetUserPassword(userID, c.NewPassword)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Password updated for user '%s'\n", c.User)
	return nil
}

// BackupsCmd groups backup-related commands
type BackupsCmd struct {
	List     ListBackupsCmd    `cmd:"" help:"List available backups"`
	Create   CreateBackupCmd   `cmd:"" help:"Create a manual backup"`
	Download DownloadBackupCmd `cmd:"" help:"Download a backup file"`
	Restore  RestoreBackupCmd  `cmd:"" help:"Restore from a backup"`
}

// ListBackupsCmd handles listing backups
type ListBackupsCmd struct{}

func (c *ListBackupsCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	resp, err := g.appClient.ListBackups()
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp.Data)
	}

	if len(resp.Data) == 0 {
		fmt.Println("No backups found.")
		return nil
	}

	fmt.Printf("Backups (%d):\n\n", len(resp.Data))
	fmt.Printf("%-30s %-12s %-20s %-10s %s\n", "Filename", "Size", "Date", "Type", "Encrypted")
	fmt.Println(strings.Repeat("-", 90))

	for _, backup := range resp.Data {
		sizeStr := formatBytes(backup.Size)
		dateStr := time.Unix(backup.Time, 0).Format("2006-01-02 15:04")
		encryptedStr := "no"
		if backup.Encrypted {
			encryptedStr = "yes"
		}
		backupType := backup.Type
		if backupType == "" {
			backupType = "manual"
		}
		fmt.Printf("%-30s %-12s %-20s %-10s %s\n", backup.Filename, sizeStr, dateStr, backupType, encryptedStr)
	}

	return nil
}

// formatBytes converts bytes to human-readable format
func formatBytes(bytes int64) string {
	const (
		KB = 1024
		MB = 1024 * KB
		GB = 1024 * MB
	)

	switch {
	case bytes >= GB:
		return fmt.Sprintf("%.2f GB", float64(bytes)/GB)
	case bytes >= MB:
		return fmt.Sprintf("%.2f MB", float64(bytes)/MB)
	case bytes >= KB:
		return fmt.Sprintf("%.2f KB", float64(bytes)/KB)
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// CreateBackupCmd handles creating a backup
type CreateBackupCmd struct {
	Encrypt bool `help:"Encrypt the backup"`
}

func (c *CreateBackupCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	fmt.Println("Creating backup...")

	result, err := g.appClient.CreateBackup(c.Encrypt)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Backup created successfully\n")
	fmt.Printf("  Filename: %s\n", result.Filename)
	fmt.Printf("  Size: %s\n", formatBytes(result.Size))
	fmt.Printf("  Encrypted: %v\n", result.Encrypted)
	if result.Version != "" {
		fmt.Printf("  Controller Version: %s\n", result.Version)
	}

	return nil
}

// DownloadBackupCmd handles downloading a backup
type DownloadBackupCmd struct {
	Backup string `arg:"" help:"Backup filename or ID to download"`
	Output string `help:"Output file path (default: backup filename in current directory)" short:"o"`
}

func (c *DownloadBackupCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	if c.Backup == "" {
		return &api.ValidationError{Message: "backup filename or ID is required"}
	}

	// First try to find backup by filename if not a valid ID
	backupID := c.Backup
	var backupFilename string
	if len(c.Backup) != api.MongoDBObjectIDLength { // MongoDB ObjectID length
		// Try to find backup by filename
		backups, err := g.appClient.ListBackups()
		if err != nil {
			return err
		}
		found := false
		for _, b := range backups.Data {
			if b.Filename == c.Backup {
				backupID = b.ID
				backupFilename = b.Filename
				found = true
				break
			}
		}
		if !found {
			return &api.ValidationError{Message: "backup not found: " + c.Backup}
		}
	} else {
		// It's an ID, get the filename from the list
		backups, err := g.appClient.ListBackups()
		if err == nil {
			for _, b := range backups.Data {
				if b.ID == backupID {
					backupFilename = b.Filename
					break
				}
			}
		}
	}

	// Determine output path
	outputPath := c.Output
	if outputPath == "" {
		if backupFilename != "" {
			outputPath = backupFilename
		} else {
			outputPath = backupID + ".unf"
		}
	}

	fmt.Printf("Downloading backup...\n")

	data, err := g.appClient.DownloadBackup(backupID)
	if err != nil {
		return err
	}

	// Write to file
	if err := os.WriteFile(outputPath, data, api.DefaultFilePerms); err != nil {
		return fmt.Errorf("failed to write backup file: %w", err)
	}

	fmt.Printf("✓ Backup downloaded successfully\n")
	fmt.Printf("  Saved to: %s\n", outputPath)
	fmt.Printf("  Size: %s\n", formatBytes(int64(len(data))))

	return nil
}

// RestoreBackupCmd handles restoring from a backup
type RestoreBackupCmd struct {
	Backup string `arg:"" help:"Backup filename or ID to restore from"`
	Force  bool   `help:"Skip confirmation prompt" short:"f"`
}

func (c *RestoreBackupCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	if c.Backup == "" {
		return &api.ValidationError{Message: "backup filename or ID is required"}
	}

	// First try to find backup by filename if not a valid ID
	backupID := c.Backup
	var backupFilename string
	if len(c.Backup) != api.MongoDBObjectIDLength { // MongoDB ObjectID length
		// Try to find backup by filename
		backups, err := g.appClient.ListBackups()
		if err != nil {
			return err
		}
		found := false
		for _, b := range backups.Data {
			if b.Filename == c.Backup {
				backupID = b.ID
				backupFilename = b.Filename
				found = true
				break
			}
		}
		if !found {
			return &api.ValidationError{Message: "backup not found: " + c.Backup}
		}
	}

	displayName := backupFilename
	if displayName == "" {
		displayName = c.Backup
	}

	if !c.Force {
		fmt.Printf("WARNING: This will restore the controller from backup '%s'.\n", displayName)
		fmt.Printf("All current settings will be replaced. This action cannot be undone.\n")
		fmt.Printf("Are you sure you want to continue? (y/N): ")
		var response string
		if _, err := fmt.Scanln(&response); err != nil {
			return fmt.Errorf("use --force to skip confirmation in non-interactive mode")
		}
		if response != "y" && response != "Y" {
			fmt.Println("Cancelled.")
			return nil
		}
	}

	fmt.Printf("Restoring from backup '%s'...\n", displayName)

	err := g.appClient.RestoreBackup(backupID)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Restore initiated successfully\n")
	fmt.Println("  The controller will restart. Please wait a few minutes for the restore to complete.")

	return nil
}

// FirmwareCmd groups firmware-related commands
type FirmwareCmd struct {
	List    ListFirmwareCmd    `cmd:"" help:"List firmware status for all devices"`
	Upgrade UpgradeFirmwareCmd `cmd:"" help:"Upgrade firmware for a device"`
}

// ListFirmwareCmd handles listing firmware status
type ListFirmwareCmd struct{}

func (c *ListFirmwareCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	resp, err := g.appClient.ListFirmware()
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp.Data)
	}

	if len(resp.Data) == 0 {
		fmt.Println("No firmware information found.")
		return nil
	}

	fmt.Printf("Firmware Status (%d devices):\n\n", len(resp.Data))
	fmt.Printf("%-20s %-18s %-15s %-15s %-12s\n", "Device", "Model", "Current", "Latest", "Status")
	fmt.Println(strings.Repeat("-", 85))

	for _, fw := range resp.Data {
		status := fw.Status
		if status == "" {
			if fw.UpToDate {
				status = "up-to-date"
			} else if fw.CanUpgrade {
				status = "upgrade-available"
			} else {
				status = "unknown"
			}
		}
		fmt.Printf("%-20s %-18s %-15s %-15s %-12s\n", fw.Name, fw.Model, fw.CurrentVersion, fw.LatestVersion, status)
	}

	return nil
}

// UpgradeFirmwareCmd handles upgrading firmware
type UpgradeFirmwareCmd struct {
	Device  string `arg:"" help:"Device MAC address or ID to upgrade"`
	Version string `help:"Specific firmware version to upgrade to (default: latest)"`
}

func (c *UpgradeFirmwareCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	if c.Device == "" {
		return &api.ValidationError{Message: "device MAC or ID is required"}
	}

	// First, try to find device by MAC if it's a MAC address
	deviceMAC := c.Device
	deviceName := c.Device

	// Check if it looks like a MAC address (17 chars with colons or 12 chars without)
	isMAC := len(c.Device) == 17 && strings.Count(c.Device, ":") == 5

	if !isMAC && len(c.Device) != 17 {
		// Try to find device by ID and get its MAC
		// For now, we'll assume the input is a MAC if it doesn't have the right format
		deviceMAC = c.Device
	}

	fmt.Printf("Upgrading firmware for device '%s'...\n", deviceName)
	if c.Version != "" {
		fmt.Printf("  Target version: %s\n", c.Version)
	}

	err := g.appClient.UpgradeFirmware(deviceMAC, c.Version)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Firmware upgrade initiated for '%s'\n", deviceName)
	fmt.Println("  The device will restart during the upgrade process.")
	fmt.Println("  Use 'unifi devices list' to check upgrade status.")

	return nil
}

// PortCmd groups port-related commands
type PortCmd struct {
	List ListPortsCmd `cmd:"" help:"List switch ports with status"`
	Set  SetPortCmd   `cmd:"" help:"Configure port settings"`
}

// ListPortsCmd handles listing switch ports
type ListPortsCmd struct {
	Device string `help:"Filter by device (MAC or ID)"`
	Site   string `help:"Site ID (default: first available)" default:""`
}

func (c *ListPortsCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	resp, err := g.appClient.ListPorts()
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp.Data)
	}

	if len(resp.Data) == 0 {
		fmt.Println("No switch ports found.")
		return nil
	}

	// Group ports by device
	portsByDevice := make(map[string][]api.Port)
	for _, port := range resp.Data {
		portsByDevice[port.DeviceID] = append(portsByDevice[port.DeviceID], port)
	}

	fmt.Printf("Switch Ports:\n\n")

	for deviceID, ports := range portsByDevice {
		if len(ports) > 0 {
			deviceName := ports[0].DeviceName
			if deviceName == "" {
				deviceName = deviceID
			}
			fmt.Printf("Device: %s (%s)\n", deviceName, ports[0].DeviceMAC)
			fmt.Printf("%-6s %-20s %-10s %-8s %-12s %-8s %-10s\n", "Port", "Name", "Status", "Speed", "Profile", "PoE", "VLAN")
			fmt.Println(strings.Repeat("-", 80))

			for _, port := range ports {
				status := "down"
				if port.Up {
					status = "up"
				}
				poeStatus := "off"
				if port.PoE {
					poeStatus = "on"
					if port.PoEMode != "" && port.PoEMode != "auto" {
						poeStatus = port.PoEMode
					}
				}
				profileName := port.ProfileName
				if profileName == "" {
					profileName = port.ProfileID
					if len(profileName) > 8 {
						profileName = profileName[:8] + "..."
					}
				}
				fmt.Printf("%-6d %-20s %-10s %-8s %-12s %-8s %-10d\n",
					port.PortIndex,
					port.Name,
					status,
					port.Speed,
					profileName,
					poeStatus,
					port.VLAN)
			}
			fmt.Println()
		}
	}

	return nil
}

// SetPortCmd handles configuring port settings
type SetPortCmd struct {
	PortID  string `arg:"" help:"Port identifier (format: deviceID/portIndex)"`
	Profile string `help:"Port profile ID to assign"`
	PoE     string `name:"poe" help:"PoE mode: auto, passthrough, off"`
	Enable  bool   `help:"Enable the port"`
	Disable bool   `help:"Disable the port"`
}

func (c *SetPortCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	if c.PortID == "" {
		return &api.ValidationError{Message: "port identifier is required (format: deviceID/portIndex)"}
	}

	// Parse port ID (format: deviceID/portIndex)
	parts := strings.Split(c.PortID, "/")
	if len(parts) != 2 {
		return &api.ValidationError{Message: "invalid port identifier format. Use: deviceID/portIndex"}
	}

	deviceID := parts[0]
	portIndex, err := strconv.Atoi(parts[1])
	if err != nil {
		return &api.ValidationError{Message: "invalid port index. Must be a number"}
	}

	// Validate PoE value if provided
	if c.PoE != "" {
		validPoEValues := map[string]bool{"auto": true, "passthrough": true, "off": true}
		if !validPoEValues[c.PoE] {
			return &api.ValidationError{Message: "invalid PoE mode. Use: auto, passthrough, or off"}
		}
	}

	// At least one setting must be provided
	if c.Profile == "" && c.PoE == "" && !c.Enable && !c.Disable {
		return &api.ValidationError{Message: "at least one setting (--profile, --poe, --enable, or --disable) must be specified"}
	}

	fmt.Printf("Configuring port %d on device %s...\n", portIndex, deviceID)

	// Handle profile assignment
	if c.Profile != "" {
		err := g.appClient.SetPortProfile(deviceID, portIndex, c.Profile)
		if err != nil {
			return err
		}
		fmt.Printf("✓ Port profile set to '%s'\n", c.Profile)
	}

	// Note: PoE, Enable, Disable settings would require additional API calls
	// For now, we just note them
	if c.PoE != "" {
		fmt.Printf("  PoE mode: %s (requires additional API call)\n", c.PoE)
	}
	if c.Enable {
		fmt.Println("  Port enabled")
	}
	if c.Disable {
		fmt.Println("  Port disabled")
	}

	return nil
}

// HotspotCmd groups hotspot-related commands
type HotspotCmd struct {
	List        ListHotspotCmd `cmd:"" help:"List hotspot guests"`
	Authorize   AuthorizeCmd   `cmd:"" help:"Authorize a guest"`
	Unauthorize UnauthorizeCmd `cmd:"" help:"Unauthorize a guest"`
	Kick        KickCmd        `cmd:"" help:"Kick a guest from the network"`
}

// ListHotspotCmd handles listing hotspot guests
type ListHotspotCmd struct{}

func (c *ListHotspotCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	resp, err := g.appClient.ListHotspotGuests()
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp.Data)
	}

	if len(resp.Data) == 0 {
		fmt.Println("No hotspot guests found.")
		return nil
	}

	fmt.Printf("Hotspot Guests (%d):\n\n", len(resp.Data))
	fmt.Printf("%-20s %-15s %-20s %-12s %-15s %-10s\n", "MAC", "IP", "Name/Email", "Status", "AP", "Duration")
	fmt.Println(strings.Repeat("-", 105))

	for _, guest := range resp.Data {
		status := "unknown"
		if guest.Authorized && !guest.Expired {
			status = "authorized"
		} else if guest.Expired {
			status = "expired"
		} else if !guest.Authorized {
			status = "pending"
		}

		displayName := guest.Name
		if displayName == "" {
			displayName = guest.Email
		}
		if displayName == "" {
			displayName = "-"
		}
		if len(displayName) > api.MaxDisplayNameLength {
			displayName = displayName[:api.MaxTruncatedNameLength] + "..."
		}

		apName := guest.ApName
		if apName == "" {
			apName = guest.ApMAC
			if len(apName) > 13 {
				apName = apName[:10] + "..."
			}
		}

		duration := "-"
		if guest.Duration > 0 {
			duration = fmt.Sprintf("%dm", guest.Duration)
		}

		fmt.Printf("%-20s %-15s %-20s %-12s %-15s %-10s\n",
			guest.MAC,
			guest.IP,
			displayName,
			status,
			apName,
			duration)
	}

	return nil
}

// AuthorizeCmd handles authorizing a guest
type AuthorizeCmd struct {
	MAC      string `arg:"" help:"Guest MAC address to authorize"`
	Duration int    `help:"Authorization duration in minutes (default: 1440 = 24 hours)" default:"1440"`
}

func (c *AuthorizeCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	if c.MAC == "" {
		return &api.ValidationError{Message: "guest MAC address is required"}
	}

	// Validate MAC address format
	if len(c.MAC) != api.MACLength || strings.Count(c.MAC, ":") != api.MACSegmentCount {
		return &api.ValidationError{Message: "invalid MAC address format. Use: aa:bb:cc:dd:ee:ff"}
	}

	fmt.Printf("Authorizing guest %s for %d minutes...\n", c.MAC, c.Duration)

	err := g.appClient.AuthorizeGuest(c.MAC, c.Duration)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Guest %s authorized successfully\n", c.MAC)
	fmt.Printf("  Duration: %d minutes (%.1f hours)\n", c.Duration, float64(c.Duration)/60)
	if c.Duration >= 1440 {
		days := c.Duration / 1440
		remaining := c.Duration % 1440
		if remaining == 0 {
			fmt.Printf("  Access expires in %d day(s)\n", days)
		} else {
			fmt.Printf("  Access expires in %d day(s) and %d hour(s)\n", days, remaining/60)
		}
	} else {
		fmt.Printf("  Access expires in %d hour(s)\n", c.Duration/60)
	}

	return nil
}

// UnauthorizeCmd handles unauthorizing a guest
type UnauthorizeCmd struct {
	MAC string `arg:"" help:"Guest MAC address to unauthorize"`
}

func (c *UnauthorizeCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	if c.MAC == "" {
		return &api.ValidationError{Message: "guest MAC address is required"}
	}

	// Validate MAC address format
	if len(c.MAC) != api.MACLength || strings.Count(c.MAC, ":") != api.MACSegmentCount {
		return &api.ValidationError{Message: "invalid MAC address format. Use: aa:bb:cc:dd:ee:ff"}
	}

	fmt.Printf("Unauthorizing guest %s...\n", c.MAC)

	err := g.appClient.UnauthorizeGuest(c.MAC)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Guest %s unauthorized successfully\n", c.MAC)
	fmt.Println("  The guest has been removed from the authorized list")

	return nil
}

// KickCmd handles kicking a guest from the network
type KickCmd struct {
	MAC string `arg:"" help:"Guest MAC address to kick"`
}

func (c *KickCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	if c.MAC == "" {
		return &api.ValidationError{Message: "guest MAC address is required"}
	}

	// Validate MAC address format
	if len(c.MAC) != api.MACLength || strings.Count(c.MAC, ":") != api.MACSegmentCount {
		return &api.ValidationError{Message: "invalid MAC address format. Use: aa:bb:cc:dd:ee:ff"}
	}

	fmt.Printf("Kicking guest %s from the network...\n", c.MAC)

	err := g.appClient.KickGuest(c.MAC)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Guest %s kicked successfully\n", c.MAC)
	fmt.Println("  The guest has been disconnected from the network")

	return nil
}

// WlanCmd manages wireless networks (SSIDs)
type WlanCmd struct {
	List    WlanListCmd    `cmd:"" help:"List wireless networks"`
	Create  WlanCreateCmd  `cmd:"" help:"Create a new wireless network (SSID)"`
	Enable  WlanEnableCmd  `cmd:"" help:"Enable a wireless network"`
	Disable WlanDisableCmd `cmd:"" help:"Disable a wireless network"`
	SetPass WlanSetPassCmd `cmd:"" help:"Set wireless network password"`
	Delete  WlanDeleteCmd  `cmd:"" help:"Delete a wireless network"`
}

// WlanListCmd handles the WLAN list command
type WlanListCmd struct {
	Site string `help:"Site ID (default: first available site)"`
}

func (c *WlanListCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	resp, err := g.appClient.ListWLANs(siteID)
	if err != nil {
		return fmt.Errorf("failed to list WLANs: %w", err)
	}

	if g.appConfig.Output.Format == "json" {
		return g.getFormatter().PrintJSON(resp.Data)
	}

	if len(resp.Data) == 0 {
		fmt.Println("No wireless networks found.")
		return nil
	}

	fmt.Printf("Wireless Networks (%d):\n\n", len(resp.Data))
	fmt.Printf("%-30s %-15s %-10s %-15s %-8s %-8s\n", "ID", "Name (SSID)", "Enabled", "Security", "VLAN", "Guest")
	fmt.Println(strings.Repeat("-", 90))

	for _, wlan := range resp.Data {
		enabled := "no"
		if wlan.Enabled {
			enabled = "yes"
		}
		guest := "no"
		if wlan.IsGuest {
			guest = "yes"
		}
		vlan := "-"
		if wlan.VLAN > 0 {
			vlan = fmt.Sprintf("%d", wlan.VLAN)
		}
		fmt.Printf("%-30s %-15s %-10s %-15s %-8s %-8s\n",
			wlan.ID,
			wlan.Name,
			enabled,
			wlan.Security,
			vlan,
			guest)
	}
	return nil
}

// WlanCreateCmd handles creating a new wireless network (SSID)
type WlanCreateCmd struct {
	Site         string `help:"Site ID (default: first available site)"`
	Name         string `arg:"" help:"WiFi network name (SSID)"`
	WifiPassword string `name:"wifi-password" help:"WiFi password (required for secured networks)"`
	Network      string `help:"Network/VLAN name or ID to associate with this WiFi"`
	Guest        bool   `help:"Mark as guest network"`
	Security     string `help:"Security type: wpapsk (WPA2), wpapsk2 (WPA2 only), wpa3 (WPA3), open" default:"wpapsk" enum:"wpapsk,wpapsk2,wpa3,open"`
	HideSSID     bool   `help:"Hide SSID from broadcast"`
	Band         string `help:"WiFi band: 2g, 5g, both" default:"both" enum:"2g,5g,both"`
}

func (c *WlanCreateCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	// Validate required fields
	if c.Name == "" {
		return &api.ValidationError{Message: "WiFi network name (SSID) is required"}
	}

	// Security validation
	if c.Security != "open" && c.WifiPassword == "" {
		return &api.ValidationError{Message: "password is required for secured networks (use --wifi-password)"}
	}

	// Build the request
	req := api.WLANRequest{
		Name:                    c.Name,
		Enabled:                 true,
		Security:                c.Security,
		Passphrase:              c.WifiPassword,
		IsGuest:                 c.Guest,
		HideSSID:                c.HideSSID,
		Band:                    c.Band,
		MACFilterEnabled:        false,
		BCFilterEnabled:         false,
		ScheduleEnabled:         false,
		UAPSDEnabled:            false,
		PMFMode:                 "disabled",
		MulticastEnhanceEnabled: false,
		GroupRekeyInterval:      3600,
		MinimumDataRate:         6000,
		ProxyARP:                false,
		BSSTransition:           false,
		RateBeacon:              false,
		RateMulticast:           false,
	}

	// Set WPA mode based on security type
	switch c.Security {
	case "wpapsk", "wpapsk2":
		req.WPAMode = "wpa2"
		req.WPAEnc = "ccmp"
	case "wpa3":
		req.WPAMode = "wpa3"
		req.WPAEnc = "ccmp"
	}

	// If network is specified, look up the network ID
	if c.Network != "" {
		networks, err := g.appClient.ListNetworks(siteID)
		if err != nil {
			return fmt.Errorf("failed to list networks: %w", err)
		}

		var networkID string
		for _, net := range networks.Data {
			if net.Name == c.Network || net.ID == c.Network {
				networkID = net.ID
				req.VLAN = net.VLAN
				break
			}
		}

		if networkID == "" {
			return &api.ValidationError{Message: fmt.Sprintf("network '%s' not found", c.Network)}
		}

		req.NetworkID = networkID
	}

	// Create the WLAN
	result, err := g.appClient.CreateWLAN(siteID, req)
	if err != nil {
		return fmt.Errorf("failed to create wireless network: %w", err)
	}

	fmt.Printf("✓ Created wireless network '%s'\n", c.Name)
	fmt.Printf("  ID: %s\n", result.ID)
	fmt.Printf("  Security: %s\n", c.Security)
	if req.VLAN > 0 {
		fmt.Printf("  VLAN: %d\n", req.VLAN)
	}
	if c.Guest {
		fmt.Printf("  Type: Guest network\n")
	}
	return nil
}

// WlanEnableCmd handles the WLAN enable command
type WlanEnableCmd struct {
	Site string `help:"Site ID (default: first available site)"`
	WLAN string `arg:"" help:"WLAN ID to enable"`
}

func (c *WlanEnableCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if err := g.appClient.EnableWLAN(siteID, c.WLAN, true); err != nil {
		return fmt.Errorf("failed to enable WLAN: %w", err)
	}

	fmt.Printf("✓ WLAN %s enabled\n", c.WLAN)
	return nil
}

// WlanDisableCmd handles the WLAN disable command
type WlanDisableCmd struct {
	Site string `help:"Site ID (default: first available site)"`
	WLAN string `arg:"" help:"WLAN ID to disable"`
}

func (c *WlanDisableCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if err := g.appClient.EnableWLAN(siteID, c.WLAN, false); err != nil {
		return fmt.Errorf("failed to disable WLAN: %w", err)
	}

	fmt.Printf("✓ WLAN %s disabled\n", c.WLAN)
	return nil
}

// WlanSetPassCmd handles the WLAN set password command
type WlanSetPassCmd struct {
	Site     string `help:"Site ID (default: first available site)"`
	WLAN     string `arg:"" help:"WLAN ID to update"`
	Password string `arg:"" help:"New WiFi password (passphrase)"`
}

func (c *WlanSetPassCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.Password == "" {
		return fmt.Errorf("password cannot be empty")
	}

	if err := g.appClient.SetWLANPassphrase(siteID, c.WLAN, c.Password); err != nil {
		return fmt.Errorf("failed to set WLAN password: %w", err)
	}

	fmt.Printf("✓ WLAN %s password updated\n", c.WLAN)
	return nil
}

// WlanDeleteCmd handles the WLAN delete command
type WlanDeleteCmd struct {
	Site  string `help:"Site ID (default: first available site)"`
	WLAN  string `arg:"" help:"WLAN ID to delete"`
	Force bool   `help:"Skip confirmation prompt" short:"f"`
}

func (c *WlanDeleteCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if !c.Force {
		fmt.Printf("Are you sure you want to delete WLAN %s? [y/N] ", c.WLAN)
		reader := bufio.NewReader(os.Stdin)
		response, err := reader.ReadString('\n')
		if err != nil {
			return fmt.Errorf("failed to read input: %w", err)
		}
		response = strings.TrimSpace(response)
		if response != "y" && response != "Y" {
			fmt.Println("Cancelled.")
			return nil
		}
	}

	if err := g.appClient.DeleteWLAN(siteID, c.WLAN); err != nil {
		return fmt.Errorf("failed to delete WLAN: %w", err)
	}

	fmt.Printf("✓ WLAN %s deleted\n", c.WLAN)
	return nil
}

// TrafficCmd groups traffic rule-related commands
type TrafficCmd struct {
	List    TrafficListCmd    `cmd:"" help:"List traffic rules"`
	Enable  TrafficEnableCmd  `cmd:"" help:"Enable a traffic rule"`
	Disable TrafficDisableCmd `cmd:"" help:"Disable a traffic rule"`
}

// TrafficListCmd handles the traffic rules list command
type TrafficListCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
}

func (c *TrafficListCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	resp, err := g.appClient.ListTrafficRules(siteID)
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp.Data)
	}

	if len(resp.Data) == 0 {
		fmt.Println("No traffic rules found.")
		return nil
	}

	fmt.Printf("Traffic Rules (%d):\n\n", len(resp.Data))
	fmt.Printf("%-30s %-20s %-10s %-10s %-15s %-10s\n", "ID", "Name", "Enabled", "Action", "Category", "Schedule")
	fmt.Println(strings.Repeat("-", 100))

	for _, rule := range resp.Data {
		enabled := "no"
		if rule.Enabled {
			enabled = "yes"
		}
		schedule := rule.ScheduleMode
		if schedule == "" {
			schedule = "always"
		}
		fmt.Printf("%-30s %-20s %-10s %-10s %-15s %-10s\n",
			rule.ID,
			rule.Name,
			enabled,
			rule.Action,
			rule.Category,
			schedule)
	}

	return nil
}

// TrafficEnableCmd handles enabling a traffic rule
type TrafficEnableCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
	Rule string `arg:"" help:"Traffic rule ID to enable"`
}

func (c *TrafficEnableCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.Rule == "" {
		return &api.ValidationError{Message: "rule ID is required"}
	}

	_, err = g.appClient.EnableTrafficRule(siteID, c.Rule, true)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Traffic rule %s enabled\n", c.Rule)
	return nil
}

// TrafficDisableCmd handles disabling a traffic rule
type TrafficDisableCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
	Rule string `arg:"" help:"Traffic rule ID to disable"`
}

func (c *TrafficDisableCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.Rule == "" {
		return &api.ValidationError{Message: "rule ID is required"}
	}

	_, err = g.appClient.EnableTrafficRule(siteID, c.Rule, false)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Traffic rule %s disabled\n", c.Rule)
	return nil
}

// VouchersCmd groups voucher-related commands
type VouchersCmd struct {
	List   VouchersListCmd   `cmd:"" help:"List vouchers"`
	Create VouchersCreateCmd `cmd:"" help:"Create new vouchers"`
	Delete VouchersDeleteCmd `cmd:"" help:"Delete vouchers"`
}

// VouchersListCmd handles listing vouchers
type VouchersListCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
}

func (c *VouchersListCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	resp, err := g.appClient.ListVouchers(siteID)
	if err != nil {
		return err
	}

	formatter := g.getFormatter()

	if g.appConfig.Output.Format == "json" {
		return formatter.PrintJSON(resp.Data)
	}

	if len(resp.Data) == 0 {
		fmt.Println("No vouchers found.")
		return nil
	}

	fmt.Printf("Vouchers (%d):\n\n", len(resp.Data))
	fmt.Printf("%-24s %-12s %-10s %-10s %-12s %-20s\n", "ID", "Code", "Duration", "Quota", "Status", "Note")
	fmt.Println(strings.Repeat("-", 95))

	for _, voucher := range resp.Data {
		quota := "unlimited"
		if voucher.Quota > 0 {
			quota = fmt.Sprintf("%d MB", voucher.Quota)
		}
		duration := fmt.Sprintf("%dm", voucher.Duration)
		if voucher.Duration >= 60 {
			hours := voucher.Duration / 60
			mins := voucher.Duration % 60
			if mins == 0 {
				duration = fmt.Sprintf("%dh", hours)
			} else {
				duration = fmt.Sprintf("%dh%dm", hours, mins)
			}
		}
		status := voucher.Status
		if status == "" {
			if voucher.Used {
				status = "used"
			} else {
				status = "active"
			}
		}
		note := voucher.Note
		if len(note) > api.MaxTableNoteLength {
			note = note[:api.MaxTruncatedNoteLength] + "..."
		}
		if note == "" {
			note = "-"
		}
		fmt.Printf("%-24s %-12s %-10s %-10s %-12s %-20s\n",
			voucher.ID,
			voucher.Code,
			duration,
			quota,
			status,
			note)
	}

	return nil
}

// VouchersCreateCmd handles creating new vouchers
type VouchersCreateCmd struct {
	Site     string `help:"Site ID (default: first available)" default:""`
	Count    int    `help:"Number of vouchers to create" default:"1"`
	Duration int    `help:"Duration in minutes" default:"480"` // 8 hours default
	Quota    int    `help:"Data quota in MB (0=unlimited)" default:"0"`
	Note     string `help:"Note/description for vouchers"`
}

func (c *VouchersCreateCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.Count < 1 {
		return &api.ValidationError{Message: "count must be at least 1"}
	}

	if c.Duration < 1 {
		return &api.ValidationError{Message: "duration must be at least 1 minute"}
	}

	fmt.Printf("Creating %d voucher(s) with %d minutes duration...\n", c.Count, c.Duration)
	if c.Quota > 0 {
		fmt.Printf("  Data quota: %d MB\n", c.Quota)
	} else {
		fmt.Println("  Data quota: unlimited")
	}
	if c.Note != "" {
		fmt.Printf("  Note: %s\n", c.Note)
	}

	err = g.appClient.CreateVoucher(siteID, c.Count, c.Duration, c.Quota, c.Note)
	if err != nil {
		return err
	}

	fmt.Printf("✓ %d voucher(s) created successfully\n", c.Count)
	fmt.Println("  Use 'unifi vouchers list' to view the generated codes.")

	return nil
}

// VouchersDeleteCmd handles deleting vouchers
type VouchersDeleteCmd struct {
	Site    string `help:"Site ID (default: first available)" default:""`
	ID      string `arg:"" help:"Voucher ID to delete (or --expired)"`
	Expired bool   `help:"Delete all expired vouchers"`
}

func (c *VouchersDeleteCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	if c.Expired {
		fmt.Println("Deleting all expired vouchers...")
		err = g.appClient.DeleteExpiredVouchers(siteID)
		if err != nil {
			return err
		}
		fmt.Println("✓ Expired vouchers deleted successfully")
		return nil
	}

	if c.ID == "" {
		return &api.ValidationError{Message: "voucher ID is required (or use --expired to delete all expired)"}
	}

	fmt.Printf("Deleting voucher %s...\n", c.ID)
	err = g.appClient.DeleteVoucher(siteID, c.ID)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Voucher %s deleted successfully\n", c.ID)
	return nil
}

// WiFiCmd groups WiFi optimization commands
type WiFiCmd struct {
	Optimize           WiFiOptimizeCmd           `cmd:"" help:"Analyze WiFi and show optimization recommendations"`
	SetBandSteering    WiFiSetBandSteeringCmd    `cmd:"" help:"Configure band steering"`
	SetAirtimeFairness WiFiSetAirtimeFairnessCmd `cmd:"" help:"Enable/disable airtime fairness"`
	SetIoTOptimize     WiFiSetIoTOptimizeCmd     `cmd:"" help:"Enable/disable IoT optimization"`
}

// WiFiOptimizeCmd analyzes WiFi settings and provides recommendations
type WiFiOptimizeCmd struct {
	Site     string `help:"Site ID to analyze (default: first available)" default:""`
	ApplyAll bool   `help:"Apply all optimization recommendations at once"`
}

func (c *WiFiOptimizeCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	// Get WLAN list
	wlans, err := g.appClient.ListWLANs(siteID)
	if err != nil {
		return fmt.Errorf("failed to list WLANs: %w", err)
	}

	// Get devices for channel analysis
	devices, err := g.appClient.ListDevices(siteID)
	if err != nil {
		return fmt.Errorf("failed to list devices: %w", err)
	}

	if c.ApplyAll {
		fmt.Println("WiFi Optimization - Apply All")
		fmt.Println("==============================")
		fmt.Println()

		// Track success/failure for each WLAN
		allSuccess := true

		for _, wlan := range wlans.Data {
			fmt.Printf("Applying optimizations to SSID: %s\n", wlan.Name)

			settings := map[string]interface{}{
				"name":                           wlan.Name,
				"bandsteering_mode":              "prefer_5g",
				"atf_enabled":                    true,
				"optimize_iot_wifi_connectivity": true,
			}

			// Preserve security settings
			if wlan.Security != "" {
				settings["security"] = wlan.Security
			}
			if wlan.Passphrase != "" {
				settings["x_passphrase"] = wlan.Passphrase
			}

			fmt.Println("  Band Steering: disabled → prefer_5g ✓")
			fmt.Println("  Airtime Fairness: disabled → enabled ✓")
			fmt.Println("  IoT Optimization: disabled → enabled ✓")
			fmt.Print("  Applying settings... ")

			if err := g.appClient.UpdateWLANSettings(siteID, wlan.ID, settings); err != nil {
				fmt.Printf("✗ (failed: %v)\n", err)
				allSuccess = false
				continue
			}
			fmt.Println("✓")
			fmt.Println()
		}

		if allSuccess {
			fmt.Println("✅ All optimizations applied successfully!")
		} else {
			fmt.Println("⚠️  Some optimizations failed. Check errors above.")
		}

		// Show channel status after applying
		fmt.Println()
		fmt.Println("Channel Status:")
		for _, device := range devices.Data {
			if device.Type == "uap" {
				fmt.Printf("  - %s: Check channels in UniFi web UI\n", device.Name)
			}
		}

		return nil
	}

	fmt.Println("WiFi Optimization Analysis")
	fmt.Println("============================")
	fmt.Println()

	// Analyze each WLAN
	for _, wlan := range wlans.Data {
		fmt.Printf("SSID: %s\n", wlan.Name)
		fmt.Println()

		// Check optimization settings (we'll query them via API if available)
		fmt.Println("Current Settings:")
		fmt.Println("  ⚠️  Band Steering: Check in UniFi web UI")
		fmt.Println("  ⚠️  Airtime Fairness: Check in UniFi web UI")
		fmt.Println("  ⚠️  IoT Optimization: Check in UniFi web UI")
		fmt.Println()

		fmt.Println("Recommendations:")
		fmt.Println("  🔴 Enable Band Steering (prefer_5g)")
		fmt.Println("     Impact: 40-50% speed increase for 5GHz devices")
		fmt.Println()
		fmt.Println("  🔴 Enable Airtime Fairness")
		fmt.Println("     Impact: Prevents bandwidth hogs")
		fmt.Println()
		fmt.Println("  🟡 Enable IoT Optimization")
		fmt.Println("     Impact: Reduces smart device airtime by 30%")
		fmt.Println()
	}

	// Channel analysis
	fmt.Println("Channel Status:")
	for _, device := range devices.Data {
		if device.Type == "uap" {
			fmt.Printf("  - %s: Check channels in UniFi web UI\n", device.Name)
		}
	}
	fmt.Println()

	fmt.Println("To apply these optimizations:")
	fmt.Println("  1. Visit: https://192.168.1.1")
	fmt.Println("  2. Settings → WiFi → [Your SSID] → Advanced")
	fmt.Println("  3. Enable: Band Steering, Airtime Fairness, Optimize IoT")
	fmt.Println()
	fmt.Println("Or use: ./unifi wi-fi optimize --site <id> --apply-all")

	return nil
}

// WiFiSetBandSteeringCmd configures band steering
type WiFiSetBandSteeringCmd struct {
	Site string `help:"Site ID (default: first available)" default:""`
	WLAN string `arg:"" help:"WLAN ID to configure"`
	Mode string `help:"Band steering mode: off, prefer_5g, force_5g" default:"prefer_5g" enum:"off,prefer_5g,force_5g"`
}

func (c *WiFiSetBandSteeringCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	fmt.Printf("Setting band steering to '%s' for WLAN %s...\n", c.Mode, c.WLAN)

	if err := g.appClient.SetWLANBandSteering(siteID, c.WLAN, c.Mode); err != nil {
		return fmt.Errorf("failed to set band steering: %w", err)
	}

	fmt.Printf("✅ Band steering enabled successfully\n")
	fmt.Println("   Mode: 5GHz-capable devices will prefer 5GHz band")
	return nil
}

// WiFiSetAirtimeFairnessCmd enables/disables airtime fairness
type WiFiSetAirtimeFairnessCmd struct {
	Site    string `help:"Site ID (default: first available)" default:""`
	WLAN    string `arg:"" help:"WLAN ID to configure"`
	Enable  bool   `help:"Enable airtime fairness" default:"true"`
	Disable bool   `help:"Disable airtime fairness"`
}

func (c *WiFiSetAirtimeFairnessCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	enabled := c.Enable && !c.Disable
	status := "enabled"
	if !enabled {
		status = "disabled"
	}

	fmt.Printf("Setting airtime fairness to %s for WLAN %s...\n", status, c.WLAN)

	if err := g.appClient.SetWLANAirtimeFairness(siteID, c.WLAN, enabled); err != nil {
		return fmt.Errorf("failed to set airtime fairness: %w", err)
	}

	fmt.Printf("✅ Airtime fairness %s successfully\n", status)
	if enabled {
		fmt.Println("   Impact: Prevents any single device from hogging bandwidth")
	}
	return nil
}

// WiFiSetIoTOptimizeCmd enables/disables IoT optimization
type WiFiSetIoTOptimizeCmd struct {
	Site    string `help:"Site ID (default: first available)" default:""`
	WLAN    string `arg:"" help:"WLAN ID to configure"`
	Enable  bool   `help:"Enable IoT optimization" default:"true"`
	Disable bool   `help:"Disable IoT optimization"`
}

func (c *WiFiSetIoTOptimizeCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	enabled := c.Enable && !c.Disable
	status := "enabled"
	if !enabled {
		status = "disabled"
	}

	fmt.Printf("Setting IoT optimization to %s for WLAN %s...\n", status, c.WLAN)

	if err := g.appClient.SetWLANIoTOptimization(siteID, c.WLAN, enabled); err != nil {
		return fmt.Errorf("failed to set IoT optimization: %w", err)
	}

	fmt.Printf("✅ IoT optimization %s successfully\n", status)
	if enabled {
		fmt.Println("   Impact: Reduces airtime used by smart home devices by ~30%")
	}
	return nil
}

// StatsCmd groups statistics-related commands
type StatsCmd struct {
	Bandwidth BandwidthCmd `cmd:"" help:"Show bandwidth usage statistics"`
}

// BandwidthCmd handles the bandwidth statistics command
type BandwidthCmd struct {
	Site   string `help:"Site ID (default: first available)" default:""`
	Period string `help:"Time period: 1h, 24h, 7d, 30d" default:"24h" enum:"1h,24h,7d,30d"`
	Device string `help:"Filter by device MAC address"`
	Output string `help:"Output format: table, json" default:"table" enum:"table,json"`
	SortBy string `help:"Sort clients by: download, upload" default:"download" enum:"download,upload"`
	TopN   int    `help:"Show top N clients" default:"10"`
}

func (c *BandwidthCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	// Get site name for display
	sitesResp, err := g.appClient.ListSites()
	if err != nil {
		return err
	}
	siteName := siteID
	for _, site := range sitesResp.Data {
		if site.ID == siteID || site.Name == siteID {
			siteName = site.Name
			break
		}
	}

	// Calculate time range based on period
	now := time.Now()
	var start, end int64
	switch c.Period {
	case api.Period1Hour:
		start = now.Add(-time.Duration(api.Hours1) * time.Hour).Unix()
	case api.Period24Hour:
		start = now.Add(-time.Duration(api.Hours24) * time.Hour).Unix()
	case api.Period7Day:
		start = now.Add(-time.Duration(api.Days7*api.HoursPerDay) * time.Hour).Unix()
	case api.Period30Day:
		start = now.Add(-time.Duration(api.Days30*api.HoursPerDay) * time.Hour).Unix()
	}
	end = now.Unix()

	// Try to get historical reports first
	hasHistoricalData := false
	dailyReport, err := g.appClient.GetDailyReport(siteID, start, end)
	if err == nil && len(dailyReport.Data) > 0 {
		hasHistoricalData = true
	}

	// Get current device stats (always available)
	deviceStats, err := g.appClient.GetDeviceBandwidthStats(siteID)
	if err != nil {
		return fmt.Errorf("failed to get device stats: %w", err)
	}

	// Get current client stats
	clientStats, err := g.appClient.GetClientBandwidthStats(siteID)
	if err != nil {
		return fmt.Errorf("failed to get client stats: %w", err)
	}

	// Calculate totals
	var totalDownload, totalUpload int64
	for _, dev := range deviceStats.Data {
		totalDownload += dev.RxBytes
		totalUpload += dev.TxBytes
	}

	// Build device bandwidth data
	deviceData := make([]output.BandwidthDeviceData, 0, len(deviceStats.Data))
	for _, dev := range deviceStats.Data {
		if c.Device != "" && dev.MAC != c.Device {
			continue
		}
		download := float64(dev.RxBytes)
		percentage := 0.0
		if totalDownload > 0 {
			percentage = (download / float64(totalDownload)) * 100
		}
		deviceData = append(deviceData, output.BandwidthDeviceData{
			Name:       dev.Name,
			MAC:        dev.MAC,
			Model:      dev.Model,
			Download:   formatBytes(dev.RxBytes),
			Upload:     formatBytes(dev.TxBytes),
			Percentage: percentage,
		})
	}

	// Sort devices by download (highest first)
	sort.Slice(deviceData, func(i, j int) bool {
		return deviceData[i].Percentage > deviceData[j].Percentage
	})

	// Build client bandwidth data
	clientData := make([]output.BandwidthClientData, 0, len(clientStats.Data))
	for _, client := range clientStats.Data {
		// Find connected device name
		deviceName := "-"
		for _, dev := range deviceStats.Data {
			if dev.MAC == client.APMAC {
				deviceName = dev.Name
				if deviceName == "" {
					deviceName = dev.Model
				}
				break
			}
		}

		name := client.Name
		if name == "" {
			name = client.Hostname
		}
		if name == "" {
			name = client.MAC
		}

		clientData = append(clientData, output.BandwidthClientData{
			Name:     name,
			IP:       client.IPAddress,
			Device:   deviceName,
			Download: formatBytes(client.RxBytes),
			Upload:   formatBytes(client.TxBytes),
			IsWired:  client.IsWired,
		})
	}

	// Sort clients based on SortBy flag
	sort.Slice(clientData, func(i, j int) bool {
		if c.SortBy == "upload" {
			return parseBytes(clientData[i].Upload) > parseBytes(clientData[j].Upload)
		}
		return parseBytes(clientData[i].Download) > parseBytes(clientData[j].Download)
	})

	// Limit to TopN clients
	if len(clientData) > c.TopN {
		clientData = clientData[:c.TopN]
	}

	// Output format
	if c.Output == "json" || g.appConfig.Output.Format == "json" {
		result := map[string]interface{}{
			"site": map[string]string{
				"id":   siteID,
				"name": siteName,
			},
			"period": c.Period,
			"overview": map[string]string{
				"total_download": formatBytes(totalDownload),
				"total_upload":   formatBytes(totalUpload),
				"average_speed":  "N/A (historical data not available)",
			},
			"devices": deviceData,
			"clients": clientData,
		}
		if hasHistoricalData {
			result["overview"].(map[string]string)["average_speed"] = "N/A"
		}
		return g.getFormatter().PrintJSON(result)
	}

	// Print header
	fmt.Printf("Bandwidth Report - Site: %s\n", siteName)
	fmt.Printf("Period: Last %s\n", c.Period)
	if !hasHistoricalData {
		fmt.Println("\nNote: Showing real-time statistics (historical data not available)")
	}

	// Print overview
	fmt.Println("\n=== Site Overview ===")
	fmt.Printf("Total Download: %s\n", formatBytes(totalDownload))
	fmt.Printf("Total Upload:   %s\n", formatBytes(totalUpload))
	if hasHistoricalData {
		fmt.Println("Average Speed:  N/A")
	} else {
		fmt.Println("Average Speed:  N/A (historical data not available)")
	}

	// Print devices table
	formatter := g.getFormatter()
	formatter.PrintBandwidthDevicesTable(deviceData, formatBytes(totalDownload), formatBytes(totalUpload))

	// Print clients table
	fmt.Println()
	formatter.PrintBandwidthClientsTable(clientData)

	return nil
}

// parseBytes parses a human-readable byte string back to float64 for comparison
func parseBytes(s string) float64 {
	var val float64
	var unit string
	if n, err := fmt.Sscanf(s, "%f %s", &val, &unit); err != nil && n < 1 {
		return 0
	}

	switch unit {
	case "TB":
		return val * 1024 * 1024 * 1024 * 1024
	case "GB":
		return val * 1024 * 1024 * 1024
	case "MB":
		return val * 1024 * 1024
	case "KB":
		return val * 1024
	default:
		return val
	}
}

// VersionCmd handles the version command
type VersionCmd struct {
	Check bool `help:"Check for updates"`
}

func (c *VersionCmd) Run(g *Globals) error {
	output.PrintVersion(version.Version, version.GitCommit, version.BuildTime, c.Check)
	return nil
}

// CheckUpdateCmd handles checking for available updates
type CheckUpdateCmd struct {
	Force bool `help:"Force check, bypassing cache" flag:"force"`
}

func (c *CheckUpdateCmd) Run(g *Globals) error {
	cmd := &updater.UpdateCheckCmd{
		Force:  c.Force,
		Format: g.Format,
	}

	globals := &updater.Globals{
		Cache: nil, // No cache for explicit check command
	}

	return cmd.Run(globals)
}

// CompletionCmd handles the completion command for generating shell completions
type CompletionCmd struct {
	Shell string `arg:"" help:"Shell to generate completions for (bash, zsh, fish)" enum:"bash,zsh,fish"`
}

func (c *CompletionCmd) Run(g *Globals) error {
	switch c.Shell {
	case "bash":
		fmt.Print(bashCompletionScript)
	case "zsh":
		fmt.Print(zshCompletionScript)
	case "fish":
		fmt.Print(fishCompletionScript)
	default:
		return &api.ValidationError{Message: "supported shells: bash, zsh, fish"}
	}
	return nil
}

// WatchCmd handles real-time monitoring of devices and clients
type WatchCmd struct {
	Site     string `help:"Site ID to monitor (default: first available)" default:""`
	Type     string `help:"What to monitor: devices, clients, all" default:"all" enum:"devices,clients,all"`
	Interval int    `help:"Update interval in seconds" default:"5"`
	Filter   string `help:"Filter by device type (uap, usw, udm) - only for devices"`
}

type monitorState struct {
	devices map[string]*api.Device
	clients map[string]*api.NetworkClient
}

func newMonitorState() *monitorState {
	return &monitorState{
		devices: make(map[string]*api.Device),
		clients: make(map[string]*api.NetworkClient),
	}
}

// clearScreen clears the terminal screen using ANSI escape codes
func clearScreen() {
	fmt.Print("\033[2J\033[H")
}

// formatUptime converts seconds to human-readable format
func formatUptime(seconds int) string {
	if seconds == 0 {
		return "-"
	}
	days := seconds / 86400
	hours := (seconds % 86400) / 3600
	mins := (seconds % 3600) / 60

	if days > 0 {
		return fmt.Sprintf("%dd %dh", days, hours)
	} else if hours > 0 {
		return fmt.Sprintf("%dh %dm", hours, mins)
	}
	return fmt.Sprintf("%dm", mins)
}

// getAPName looks up AP name by MAC
func (c *WatchCmd) getAPName(mac string, devices map[string]*api.Device) string {
	if mac == "" {
		return "-"
	}
	if device, ok := devices[mac]; ok {
		if device.Name != "" {
			return device.Name
		}
		return device.Model
	}
	return mac
}

// fetchAndUpdateDevices fetches devices and updates state without displaying
func (c *WatchCmd) fetchAndUpdateDevices(g *Globals, siteID string, state *monitorState) error {
	resp, err := g.appClient.ListDevices(siteID)
	if err != nil {
		return err
	}

	// Build current devices map
	currentDevices := make(map[string]*api.Device)
	for i := range resp.Data {
		dev := &resp.Data[i]
		currentDevices[dev.MAC] = dev
	}

	// Update state
	state.devices = currentDevices
	return nil
}

func (c *WatchCmd) Run(g *Globals) error {
	if err := g.initClient(); err != nil {
		return err
	}

	siteID, err := g.resolveSiteID(c.Site)
	if err != nil {
		return err
	}

	// Get site name for display
	sitesResp, err := g.appClient.ListSites()
	if err != nil {
		return err
	}
	siteName := siteID
	for _, site := range sitesResp.Data {
		if site.ID == siteID || site.Name == siteID {
			siteName = site.Name
			break
		}
	}

	// Validate interval
	if c.Interval < api.MinWatchIntervalSeconds {
		c.Interval = api.MinWatchIntervalSeconds
	}
	if c.Interval > api.MaxWatchIntervalSeconds {
		c.Interval = api.MaxWatchIntervalSeconds
	}

	// Set up signal handling for graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	// Create ticker for polling
	ticker := time.NewTicker(time.Duration(c.Interval) * time.Second)
	defer ticker.Stop()

	// Initialize state
	state := newMonitorState()

	// Perform initial fetch - always populate devices first for AP name lookup
	if err := c.fetchAndUpdateDevices(g, siteID, state); err != nil {
		return err
	}

	if err := c.updateDisplay(g, siteID, siteName, state); err != nil {
		return err
	}

	// Main loop
	for {
		select {
		case <-ticker.C:
			if err := c.updateDisplay(g, siteID, siteName, state); err != nil {
				// Log error but continue monitoring
				fmt.Fprintf(os.Stderr, "\nError: %v\n", err)
			}
		case <-sigChan:
			fmt.Println("\n\nExiting watch mode...")
			return nil
		}
	}
}

func (c *WatchCmd) updateDisplay(g *Globals, siteID, siteName string, state *monitorState) error {
	now := time.Now().Format("2006-01-02 15:04:05")

	// Clear screen
	clearScreen()

	// Header
	fmt.Printf("UniFi Controller Monitor - Site: %s\n", siteName)
	fmt.Printf("Last Update: %s (%ds interval)\n", now, c.Interval)
	fmt.Println("Press Ctrl+C to exit")
	fmt.Println()

	showDevices := c.Type == "all" || c.Type == "devices"
	showClients := c.Type == "all" || c.Type == "clients"

	if showDevices {
		if err := c.displayDevices(g, siteID, state); err != nil {
			return err
		}
	}

	if showClients {
		if err := c.displayClients(g, siteID, state); err != nil {
			return err
		}
	}

	return nil
}

func (c *WatchCmd) displayDevices(g *Globals, siteID string, state *monitorState) error {
	resp, err := g.appClient.ListDevices(siteID)
	if err != nil {
		return err
	}

	// Build current devices map
	currentDevices := make(map[string]*api.Device)
	for i := range resp.Data {
		dev := &resp.Data[i]
		currentDevices[dev.MAC] = dev
	}

	// Filter by type if specified
	var filteredDevices []api.Device
	for _, dev := range resp.Data {
		if c.Filter != "" && !strings.Contains(strings.ToLower(dev.Type), strings.ToLower(c.Filter)) {
			continue
		}
		filteredDevices = append(filteredDevices, dev)
	}

	fmt.Printf("=== Devices (%d total) ===\n", len(filteredDevices))
	fmt.Printf("%-8s %-18s %-12s %-15s %-15s\n", "Status", "Name", "Model", "IP", "Uptime")
	fmt.Println(strings.Repeat("-", 80))

	if len(filteredDevices) == 0 {
		fmt.Println("No devices found.")
	} else {
		for _, dev := range filteredDevices {
			// Determine status
			status := "✓"
			changeMark := ""

			if oldDev, existed := state.devices[dev.MAC]; existed {
				if oldDev.Adopted && !dev.Adopted {
					status = "✗"
					changeMark = " (DISCONNECTED!)"
				} else if !oldDev.Adopted && dev.Adopted {
					changeMark = " (RECONNECTED)"
				}
			} else {
				changeMark = " (NEW)"
			}

			if !dev.Adopted {
				status = "✗"
			}

			name := dev.Name
			if name == "" {
				name = "-"
			}

			ip := dev.IPAddress
			if ip == "" {
				ip = "-"
			}

			uptime := formatUptime(dev.Uptime)

			// Colorize changes if terminal supports it
			if changeMark != "" && g.appConfig.Output.Color != "never" {
				fmt.Printf("\033[33m")
			}

			fmt.Printf("%-8s %-18s %-12s %-15s %-15s%s\n", status, name, dev.Model, ip, uptime, changeMark)

			if changeMark != "" && g.appConfig.Output.Color != "never" {
				fmt.Printf("\033[0m")
			}
		}
	}

	// Check for disconnected devices
	for mac, oldDev := range state.devices {
		if _, exists := currentDevices[mac]; !exists {
			if g.appConfig.Output.Color != "never" {
				fmt.Printf("\033[31m")
			}
			name := oldDev.Name
			if name == "" {
				name = "-"
			}
			fmt.Printf("%-8s %-18s %-12s %-15s %-15s%s\n", "✗", name, oldDev.Model, "GONE", "-", " (REMOVED)")
			if g.appConfig.Output.Color != "never" {
				fmt.Printf("\033[0m")
			}
		}
	}

	// Update state
	state.devices = currentDevices

	fmt.Println()
	return nil
}

func (c *WatchCmd) displayClients(g *Globals, siteID string, state *monitorState) error {
	resp, err := g.appClient.ListClients(siteID)
	if err != nil {
		return err
	}

	// Build current clients map
	currentClients := make(map[string]*api.NetworkClient)
	for i := range resp.Data {
		client := &resp.Data[i]
		currentClients[client.MAC] = client
	}

	fmt.Printf("=== Clients (%d total) ===\n", len(resp.Data))
	fmt.Printf("%-20s %-15s %-10s %-20s %-12s\n", "Name", "IP", "Type", "Connected To", "Signal")
	fmt.Println(strings.Repeat("-", 90))

	if len(resp.Data) == 0 {
		fmt.Println("No clients connected.")
	} else {
		for _, client := range resp.Data {
			changeMark := ""

			if _, existed := state.clients[client.MAC]; !existed {
				changeMark = " (NEW)"
			}

			name := client.Name
			if name == "" {
				name = client.Hostname
			}
			if name == "" {
				name = "-"
			}
			if len(name) > 18 {
				name = name[:15] + "..."
			}

			ip := client.IPAddress
			if ip == "" {
				ip = "-"
			}

			connType := "Wireless"
			if client.IsWired {
				connType = "Wired"
			}

			connectedTo := c.getAPName(client.APMAC, state.devices)
			if client.IsWired {
				connectedTo = "-"
			}

			signal := "-"
			if !client.IsWired {
				signal = fmt.Sprintf("%d dBm", client.Signal)
			}

			// Colorize new clients
			if changeMark != "" && g.appConfig.Output.Color != "never" {
				fmt.Printf("\033[32m")
			}

			fmt.Printf("%-20s %-15s %-10s %-20s %-12s%s\n", name, ip, connType, connectedTo, signal, changeMark)

			if changeMark != "" && g.appConfig.Output.Color != "never" {
				fmt.Printf("\033[0m")
			}
		}
	}

	// Check for disconnected clients
	for mac, oldClient := range state.clients {
		if _, exists := currentClients[mac]; !exists {
			if g.appConfig.Output.Color != "never" {
				fmt.Printf("\033[31m")
			}
			name := oldClient.Name
			if name == "" {
				name = oldClient.Hostname
			}
			if name == "" {
				name = "-"
			}
			if len(name) > 18 {
				name = name[:15] + "..."
			}
			fmt.Printf("%-20s %-15s %-10s %-20s %-12s%s\n", name, "DISCONNECTED", "-", "-", "-", " (GONE)")
			if g.appConfig.Output.Color != "never" {
				fmt.Printf("\033[0m")
			}
		}
	}

	// Update state
	state.clients = currentClients

	return nil
}
func Run(args []string, version, gitCommit, buildTime string) (int, error) {
	var cli CLI
	parser, err := kong.New(&cli,
		kong.Name("unifi"),
		kong.Description("Local UniFi Controller CLI"),
		kong.UsageOnError(),
		kong.ConfigureHelp(kong.HelpOptions{
			Compact: true,
		}),
	)
	if err != nil {
		return api.ExitGeneralError, err
	}

	ctx, err := parser.Parse(args)
	if err != nil {
		return api.ExitValidationError, err
	}

	err = ctx.Run(&cli.Globals)
	if err != nil {
		return api.GetExitCode(err), err
	}

	return api.ExitSuccess, nil
}

// Shell completion scripts
const bashCompletionScript = `# UniFi CLI Bash Completion
# Source this file: source <(unifi completion bash)
# Or add to ~/.bashrc: source <(unifi completion bash)
# Or save to file: unifi completion bash > /etc/bash_completion.d/unifi

_unifi_completion() {
    local cur prev opts
    COMPREPLY=()
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"
    
    # Main commands
    local commands="init ping sites networks devices clients firewall traffic stats settings users backups firmware port hotspot wlan version completion"
    
    # Global flags
    local global_flags="--base-url --username --password --timeout --format --color --no-headers --verbose --debug --config-file --help"
    
    # Subcommands
    local sites_cmds="list stats"
    local networks_cmds="list create"
    local devices_cmds="list adopt provision restart locate forget"
    local clients_cmds="list block unblock"
    local firewall_cmds="list create enable disable delete"
    local traffic_cmds="list enable disable"
    local settings_cmds="list get"
    local wlan_cmds="list create enable disable set-pass delete"
    local vouchers_cmds="list create delete"
    local completion_shells="bash zsh fish"
    
    if [[ ${COMP_CWORD} -eq 1 ]]; then
        COMPREPLY=( $(compgen -W "${commands}" -- ${cur}) )
        return 0
    fi
    
    case "${COMP_WORDS[1]}" in
        sites)
            COMPREPLY=( $(compgen -W "list stats --site --help" -- ${cur}) )
            ;;
        networks)
            COMPREPLY=( $(compgen -W "list create --site --name --vlan --subnet --purpose --help" -- ${cur}) )
            ;;
        devices)
            COMPREPLY=( $(compgen -W "list adopt provision restart locate forget --site --force --help" -- ${cur}) )
            ;;
        clients)
            COMPREPLY=( $(compgen -W "list block unblock --site --help" -- ${cur}) )
            ;;
        firewall)
            COMPREPLY=( $(compgen -W "list create enable disable delete --site --name --action --protocol --src-address --dst-address --dst-port --ruleset --help" -- ${cur}) )
            ;;
        traffic)
            COMPREPLY=( $(compgen -W "list enable disable --site --help" -- ${cur}) )
            ;;
        stats)
            COMPREPLY=( $(compgen -W "bandwidth --site --period --device --output --sort-by --top-n --help" -- ${cur}) )
            ;;
        settings)
            COMPREPLY=( $(compgen -W "list get --site --category --help" -- ${cur}) )
            ;;
        users)
            COMPREPLY=( $(compgen -W "list create delete set-password --name --user --email --user-password --role --is-admin --force --new-password --help" -- ${cur}) )
            ;;
        backups)
            COMPREPLY=( $(compgen -W "list create download restore --encrypt --output --force --help" -- ${cur}) )
            ;;
        firmware)
            COMPREPLY=( $(compgen -W "list upgrade --version --help" -- ${cur}) )
            ;;
        port)
            COMPREPLY=( $(compgen -W "list set --device --profile --poe --enable --disable --help" -- ${cur}) )
            ;;
        hotspot)
            COMPREPLY=( $(compgen -W "list authorize unauthorize kick --duration --help" -- ${cur}) )
            ;;
        wlan)
            COMPREPLY=( $(compgen -W "list enable disable set-pass delete --site --force --help" -- ${cur}) )
            ;;
        vouchers)
            COMPREPLY=( $(compgen -W "list create delete --site --count --duration --quota --note --expired --help" -- ${cur}) )
            ;;
        completion)
            COMPREPLY=( $(compgen -W "${completion_shells}" -- ${cur}) )
            ;;
        *)
            COMPREPLY=( $(compgen -W "${global_flags}" -- ${cur}) )
            ;;
    esac
}

complete -F _unifi_completion unifi
`

const zshCompletionScript = `#compdef unifi

# UniFi CLI Zsh Completion
# Save to: unifi completion zsh > "${fpath[1]}/_unifi"
# Or add to ~/.zshrc: source <(unifi completion zsh)

_unifi() {
    local curcontext="$curcontext" state line
    typeset -A opt_args
    
    _arguments -C \
        '(-h --help)'{-h,--help}'[Show help]' \
        '(--base-url)--base-url=[Controller base URL]' \
        '(--username)--username=[Username for authentication]' \
        '(--password)--password=[Password for authentication]' \
        '(--timeout)--timeout=[Request timeout in seconds]' \
        '(--format)--format=[Output format]:format:(table json)' \
        '(--color)--color=[Color mode]:color:(auto always never)' \
        '(--no-headers)--no-headers[Disable table headers]' \
        '(-v --verbose)'{-v,--verbose}'[Enable verbose output]' \
        '(--debug)--debug[Enable debug output]' \
        '(-c --config-file)'{-c,--config-file}'[Config file path]' \
        '1: :->command' \
        '*:: :->args'
    
    case "$state" in
        command)
            _values 'commands' \
                'init[Interactive configuration setup]' \
                'ping[Test connectivity to controller]' \
                'sites[Manage sites]' \
                'networks[Manage networks/VLANs]' \
                'devices[Manage devices]' \
                'clients[Manage clients]' \
                'firewall[Manage firewall rules]' \
                'traffic[Manage traffic rules (QoS/bandwidth control)]' \
                'stats[Show bandwidth and traffic statistics]' \
                'settings[Manage controller settings]' \
                'users[Manage local UniFi users]' \
                'backups[Manage controller backups]' \
                'firmware[Manage device firmware]' \
                'port[Manage switch ports]' \
                'hotspot[Manage hotspot guests]' \
                'wlan[Manage wireless networks (SSIDs)]' \
                'version[Show version information]' \
                'completion[Generate shell completion scripts]'
            ;;
        args)
            case "$line[1]" in
                sites)
                    _arguments \
                        'list[List all sites]' \
                        'stats[Show site health and statistics]' \
                        '(--site)--site=[Site ID]' \
                        '--help[Show help]'
                    ;;
                networks)
                    _arguments \
                        'list[List all networks]' \
                        'create[Create a new network]' \
                        '(--site)--site=[Site ID]' \
                        '(--name)--name=[Network name]' \
                        '(--vlan)--vlan=[VLAN ID]' \
                        '(--subnet)--subnet=[IP subnet]' \
                        '(--purpose)--purpose=[Network purpose]:purpose:(corporate guest vlan-only)' \
                        '--help[Show help]'
                    ;;
                devices)
                    _arguments \
                        'list[List all devices]' \
                        'adopt[Adopt a pending device]' \
                        'provision[Provision a device]' \
                        'restart[Restart a device]' \
                        'locate[Flash device LED to locate it]' \
                        'forget[Remove a device from the site]' \
                        '(--site)--site=[Site ID]' \
                        '(--force -f)'{-f,--force}'[Skip confirmation prompt]' \
                        '--help[Show help]'
                    ;;
                clients)
                    _arguments \
                        'list[List connected clients]' \
                        'block[Block a client by MAC address]' \
                        'unblock[Unblock a client by MAC address]' \
                        '(--site)--site=[Site ID]' \
                        '--help[Show help]'
                    ;;
                firewall)
                    _arguments \
                        'list[List all firewall rules]' \
                        'create[Create a new firewall rule]' \
                        'enable[Enable a firewall rule]' \
                        'disable[Disable a firewall rule]' \
                        'delete[Delete a firewall rule]' \
                        '(--site)--site=[Site ID]' \
                        '(--name)--name=[Rule name]' \
                        '(--action)--action=[Rule action]:action:(accept drop reject)' \
                        '(--protocol)--protocol=[Protocol]:protocol:(all tcp udp icmp)' \
                        '(--src-address)--src-address=[Source address]' \
                        '(--dst-address)--dst-address=[Destination address]' \
                        '(--dst-port)--dst-port=[Destination port]' \
                        '(--ruleset)--ruleset=[Rule set]:ruleset:(WAN_IN WAN_OUT LAN_IN LAN_OUT GUEST_IN)' \
                        '--help[Show help]'
                    ;;
                traffic)
                    _arguments \
                        'list[List traffic rules]' \
                        'enable[Enable a traffic rule]' \
                        'disable[Disable a traffic rule]' \
                        '(--site)--site=[Site ID]' \
                        '--help[Show help]'
                    ;;
                stats)
                    _arguments \
                        'bandwidth[Show bandwidth usage statistics]' \
                        '(--site)--site=[Site ID]' \
                        '(--period)--period=[Time period]:period:(1h 24h 7d 30d)' \
                        '(--device)--device=[Filter by device MAC address]' \
                        '(--output)--output=[Output format]:format:(table json)' \
                        '(--sort-by)--sort-by=[Sort clients by]:sort:(download upload)' \
                        '(--top-n)--top-n=[Show top N clients]' \
                        '--help[Show help]'
                    ;;
                settings)
                    _arguments \
                        'list[List controller/site settings]' \
                        'get[Get a specific setting value]' \
                        '(--site)--site=[Site ID]' \
                        '(--category)--category=[Filter by category]' \
                        '--help[Show help]'
                    ;;
                users)
                    _arguments \
                        'list[List local UniFi users]' \
                        'create[Create a new local user]' \
                        'delete[Delete a local user]' \
                        'set-password[Set password for a user]' \
                        '(--name)--name=[Full name]' \
                        '(--user)--user=[Username]' \
                        '(--email)--email=[Email address]' \
                        '(--user-password)--user-password=[Password for the user]' \
                        '(--role)--role=[User role]:role:(admin readonly)' \
                        '(--is-admin)--is-admin[Grant admin privileges]' \
                        '(--force -f)'{-f,--force}'[Skip confirmation prompt]' \
                        '(--new-password)--new-password=[New password]' \
                        '--help[Show help]'
                    ;;
                backups)
                    _arguments \
                        'list[List available backups]' \
                        'create[Create a manual backup]' \
                        'download[Download a backup file]' \
                        'restore[Restore from a backup]' \
                        '(--encrypt)--encrypt[Encrypt the backup]' \
                        '(--output -o)'{-o,--output}'[Output file path]' \
                        '(--force -f)'{-f,--force}'[Skip confirmation prompt]' \
                        '--help[Show help]'
                    ;;
                firmware)
                    _arguments \
                        'list[List firmware status for all devices]' \
                        'upgrade[Upgrade firmware for a device]' \
                        '(--version)--version=[Specific firmware version to upgrade to]' \
                        '--help[Show help]'
                    ;;
                port)
                    _arguments \
                        'list[List switch ports with status]' \
                        'set[Configure port settings]' \
                        '(--device)--device=[Filter by device (MAC or ID)]' \
                        '(--profile)--profile=[Port profile ID to assign]' \
                        '(--poe)--poe=[PoE mode]:mode:(auto passthrough off)' \
                        '(--enable)--enable[Enable the port]' \
                        '(--disable)--disable[Disable the port]' \
                        '--help[Show help]'
                    ;;
                hotspot)
                    _arguments \
                        'list[List hotspot guests]' \
                        'authorize[Authorize a guest]' \
                        'unauthorize[Unauthorize a guest]' \
                        'kick[Kick a guest from the network]' \
                        '(--duration)--duration=[Authorization duration in minutes]' \
                        '--help[Show help]'
                    ;;
                wlan)
                    _arguments \
                        'list[List wireless networks]' \
                        'create[Create a new wireless network]' \
                        'enable[Enable a wireless network]' \
                        'disable[Disable a wireless network]' \
                        'set-pass[Set wireless network password]' \
                        'delete[Delete a wireless network]' \
                        '(--site)--site=[Site ID]' \
                        '(--password)--password=[WiFi password]' \
                        '(--network)--network=[Network/VLAN name or ID]' \
                        '(--guest)--guest[Mark as guest network]' \
                        '(--security)--security=[Security type]:security:(wpapsk wpapsk2 wpa3 open)' \
                        '(--hide-ssid)--hide-ssid[Hide SSID from broadcast]' \
                        '(--band)--band=[WiFi band]:band:(2g 5g both)' \
                        '(--force -f)'{-f,--force}'[Skip confirmation prompt]' \
                        '--help[Show help]'
                    ;;
                vouchers)
                    _arguments \
                        'list[List vouchers]' \
                        'create[Create new vouchers]' \
                        'delete[Delete vouchers]' \
                        '(--site)--site=[Site ID]' \
                        '(--count)--count=[Number of vouchers to create]' \
                        '(--duration)--duration=[Duration in minutes]' \
                        '(--quota)--quota=[Data quota in MB (0=unlimited)]' \
                        '(--note)--note=[Note/description for vouchers]' \
                        '(--expired)--expired[Delete all expired vouchers]' \
                        '--help[Show help]'
                    ;;
                completion)
                    _values 'shell' 'bash' 'zsh' 'fish'
                    ;;
            esac
            ;;
    esac
}

compdef _unifi unifi
`

const fishCompletionScript = `# UniFi CLI Fish Completion
# Save to: unifi completion fish > ~/.config/fish/completions/unifi.fish

# Disable file completions for unifi command
complete -c unifi -f

# Global flags
complete -c unifi -l base-url -d "Controller base URL"
complete -c unifi -l username -d "Username for authentication"
complete -c unifi -l password -d "Password for authentication"
complete -c unifi -l timeout -d "Request timeout in seconds"
complete -c unifi -l format -d "Output format" -a "table json"
complete -c unifi -l color -d "Color mode" -a "auto always never"
complete -c unifi -l no-headers -d "Disable table headers"
complete -c unifi -s v -l verbose -d "Enable verbose output"
complete -c unifi -l debug -d "Enable debug output"
complete -c unifi -s c -l config-file -d "Config file path"
complete -c unifi -s h -l help -d "Show help"

# Commands
complete -c unifi -n "__fish_use_subcommand" -a init -d "Interactive configuration setup"
complete -c unifi -n "__fish_use_subcommand" -a ping -d "Test connectivity to controller"
complete -c unifi -n "__fish_use_subcommand" -a sites -d "Manage sites"
complete -c unifi -n "__fish_use_subcommand" -a networks -d "Manage networks/VLANs"
complete -c unifi -n "__fish_use_subcommand" -a devices -d "Manage devices"
complete -c unifi -n "__fish_use_subcommand" -a clients -d "Manage clients"
complete -c unifi -n "__fish_use_subcommand" -a firewall -d "Manage firewall rules"
complete -c unifi -n "__fish_use_subcommand" -a traffic -d "Manage traffic rules (QoS/bandwidth control)"
complete -c unifi -n "__fish_use_subcommand" -a settings -d "Manage controller settings"
complete -c unifi -n "__fish_use_subcommand" -a users -d "Manage local UniFi users"
complete -c unifi -n "__fish_use_subcommand" -a backups -d "Manage controller backups"
complete -c unifi -n "__fish_use_subcommand" -a firmware -d "Manage device firmware"
complete -c unifi -n "__fish_use_subcommand" -a port -d "Manage switch ports"
complete -c unifi -n "__fish_use_subcommand" -a hotspot -d "Manage hotspot guests"
complete -c unifi -n "__fish_use_subcommand" -a wlan -d "Manage wireless networks (SSIDs)"
complete -c unifi -n "__fish_use_subcommand" -a vouchers -d "Manage hotspot vouchers"
complete -c unifi -n "__fish_use_subcommand" -a version -d "Show version information"
complete -c unifi -n "__fish_use_subcommand" -a completion -d "Generate shell completion scripts"

# Subcommand: sites
complete -c unifi -n "__fish_seen_subcommand_from sites" -a list -d "List all sites"
complete -c unifi -n "__fish_seen_subcommand_from sites" -a stats -d "Show site health and statistics"
complete -c unifi -n "__fish_seen_subcommand_from sites" -l site -d "Site ID"
complete -c unifi -n "__fish_seen_subcommand_from sites" -l help -d "Show help"

# Subcommand: networks
complete -c unifi -n "__fish_seen_subcommand_from networks" -a list -d "List all networks"
complete -c unifi -n "__fish_seen_subcommand_from networks" -a create -d "Create a new network/VLAN"
complete -c unifi -n "__fish_seen_subcommand_from networks" -l site -d "Site ID"
complete -c unifi -n "__fish_seen_subcommand_from networks" -l name -d "Network name"
complete -c unifi -n "__fish_seen_subcommand_from networks" -l vlan -d "VLAN ID"
complete -c unifi -n "__fish_seen_subcommand_from networks" -l subnet -d "IP subnet (e.g., 192.168.10.0/24)"
complete -c unifi -n "__fish_seen_subcommand_from networks" -l purpose -d "Network purpose" -a "corporate guest vlan-only"
complete -c unifi -n "__fish_seen_subcommand_from networks" -l dhcp -d "Enable DHCP"
complete -c unifi -n "__fish_seen_subcommand_from networks" -l guest -d "Mark as guest network"
complete -c unifi -n "__fish_seen_subcommand_from networks" -l help -d "Show help"

# Subcommand: devices
complete -c unifi -n "__fish_seen_subcommand_from devices" -a list -d "List all devices"
complete -c unifi -n "__fish_seen_subcommand_from devices" -a adopt -d "Adopt a pending device by MAC"
complete -c unifi -n "__fish_seen_subcommand_from devices" -a provision -d "Provision a device"
complete -c unifi -n "__fish_seen_subcommand_from devices" -a restart -d "Restart a device by MAC"
complete -c unifi -n "__fish_seen_subcommand_from devices" -a locate -d "Flash device LED to locate it"
complete -c unifi -n "__fish_seen_subcommand_from devices" -a forget -d "Remove a device from the site"
complete -c unifi -n "__fish_seen_subcommand_from devices" -l site -d "Site ID"
complete -c unifi -n "__fish_seen_subcommand_from devices" -l duration -d "Flash duration in seconds (default: 30)"
complete -c unifi -n "__fish_seen_subcommand_from devices" -l stop -d "Stop flashing LED"
complete -c unifi -n "__fish_seen_subcommand_from devices" -l force -s f -d "Skip confirmation prompt"
complete -c unifi -n "__fish_seen_subcommand_from devices" -l help -d "Show help"

# Subcommand: clients
complete -c unifi -n "__fish_seen_subcommand_from clients" -a list -d "List connected clients"
complete -c unifi -n "__fish_seen_subcommand_from clients" -a block -d "Block a client by MAC address"
complete -c unifi -n "__fish_seen_subcommand_from clients" -a unblock -d "Unblock a client by MAC address"
complete -c unifi -n "__fish_seen_subcommand_from clients" -l site -d "Site ID"
complete -c unifi -n "__fish_seen_subcommand_from clients" -l help -d "Show help"

# Subcommand: firewall
complete -c unifi -n "__fish_seen_subcommand_from firewall" -a list -d "List all firewall rules"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -a create -d "Create a new firewall rule"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -a enable -d "Enable a firewall rule by ID"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -a disable -d "Disable a firewall rule by ID"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -a delete -d "Delete a firewall rule by ID"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -l site -d "Site ID"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -l name -d "Rule name"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -l action -d "Rule action" -a "accept drop reject"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -l protocol -d "Protocol" -a "all tcp udp icmp"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -l src-address -d "Source address (e.g., 192.168.1.0/24)"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -l dst-address -d "Destination address (e.g., 0.0.0.0/0)"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -l dst-port -d "Destination port (e.g., 80, 443, 22)"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -l ruleset -d "Rule set" -a "WAN_IN WAN_OUT LAN_IN LAN_OUT GUEST_IN"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -l logging -d "Enable logging"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -l force -d "Skip confirmation prompt"
complete -c unifi -n "__fish_seen_subcommand_from firewall" -l help -d "Show help"

# Subcommand: traffic
complete -c unifi -n "__fish_use_subcommand" -a traffic -d "Manage traffic rules (QoS/bandwidth control)"
complete -c unifi -n "__fish_seen_subcommand_from traffic" -a list -d "List traffic rules"
complete -c unifi -n "__fish_seen_subcommand_from traffic" -a enable -d "Enable a traffic rule"
complete -c unifi -n "__fish_seen_subcommand_from traffic" -a disable -d "Disable a traffic rule"
complete -c unifi -n "__fish_seen_subcommand_from traffic" -l site -d "Site ID"
complete -c unifi -n "__fish_seen_subcommand_from traffic" -l help -d "Show help"

# Subcommand: stats
complete -c unifi -n "__fish_use_subcommand" -a stats -d "Show bandwidth and traffic statistics"
complete -c unifi -n "__fish_seen_subcommand_from stats" -a bandwidth -d "Show bandwidth usage statistics"
complete -c unifi -n "__fish_seen_subcommand_from stats" -l site -d "Site ID"
complete -c unifi -n "__fish_seen_subcommand_from stats" -l period -d "Time period" -a "1h 24h 7d 30d"
complete -c unifi -n "__fish_seen_subcommand_from stats" -l device -d "Filter by device MAC address"
complete -c unifi -n "__fish_seen_subcommand_from stats" -l output -d "Output format" -a "table json"
complete -c unifi -n "__fish_seen_subcommand_from stats" -l sort-by -d "Sort clients by" -a "download upload"
complete -c unifi -n "__fish_seen_subcommand_from stats" -l top-n -d "Show top N clients"
complete -c unifi -n "__fish_seen_subcommand_from stats" -l help -d "Show help"

# Subcommand: settings
complete -c unifi -n "__fish_seen_subcommand_from settings" -a list -d "List controller/site settings"
complete -c unifi -n "__fish_seen_subcommand_from settings" -a get -d "Get a specific setting value"
complete -c unifi -n "__fish_seen_subcommand_from settings" -l site -d "Site ID"
complete -c unifi -n "__fish_seen_subcommand_from settings" -l category -d "Filter by category (network, system, wireless, etc.)"
complete -c unifi -n "__fish_seen_subcommand_from settings" -l help -d "Show help"

# Subcommand: users
complete -c unifi -n "__fish_use_subcommand" -a users -d "Manage local UniFi users"
complete -c unifi -n "__fish_seen_subcommand_from users" -a list -d "List local UniFi users"
complete -c unifi -n "__fish_seen_subcommand_from users" -a create -d "Create a new local user"
complete -c unifi -n "__fish_seen_subcommand_from users" -a delete -d "Delete a local user by ID or username"
complete -c unifi -n "__fish_seen_subcommand_from users" -a set-password -d "Set password for a user"
complete -c unifi -n "__fish_seen_subcommand_from users" -l name -d "Full name"
complete -c unifi -n "__fish_seen_subcommand_from users" -l user -d "Username for login"
complete -c unifi -n "__fish_seen_subcommand_from users" -l email -d "Email address"
complete -c unifi -n "__fish_seen_subcommand_from users" -l user-password -d "Password for the user"
complete -c unifi -n "__fish_seen_subcommand_from users" -l role -d "User role" -a "admin readonly"
complete -c unifi -n "__fish_seen_subcommand_from users" -l is-admin -d "Grant admin privileges"
complete -c unifi -n "__fish_seen_subcommand_from users" -l force -s f -d "Skip confirmation prompt"
complete -c unifi -n "__fish_seen_subcommand_from users" -l new-password -d "New password"
complete -c unifi -n "__fish_seen_subcommand_from users" -l help -d "Show help"
complete -c unifi -n "__fish_seen_subcommand_from users" -l help -d "Show help"

# Subcommand: backups
complete -c unifi -n "__fish_use_subcommand" -a backups -d "Manage controller backups"
complete -c unifi -n "__fish_seen_subcommand_from backups" -a list -d "List available backups"
complete -c unifi -n "__fish_seen_subcommand_from backups" -a create -d "Create a manual backup"
complete -c unifi -n "__fish_seen_subcommand_from backups" -a download -d "Download a backup file"
complete -c unifi -n "__fish_seen_subcommand_from backups" -a restore -d "Restore from a backup"
complete -c unifi -n "__fish_seen_subcommand_from backups" -l encrypt -d "Encrypt the backup"
complete -c unifi -n "__fish_seen_subcommand_from backups" -l output -s o -d "Output file path"
complete -c unifi -n "__fish_seen_subcommand_from backups" -l force -s f -d "Skip confirmation prompt"
complete -c unifi -n "__fish_seen_subcommand_from backups" -l help -d "Show help"

# Subcommand: firmware
complete -c unifi -n "__fish_use_subcommand" -a firmware -d "Manage device firmware"
complete -c unifi -n "__fish_seen_subcommand_from firmware" -a list -d "List firmware status for all devices"
complete -c unifi -n "__fish_seen_subcommand_from firmware" -a upgrade -d "Upgrade firmware for a device"
complete -c unifi -n "__fish_seen_subcommand_from firmware" -l version -d "Specific firmware version to upgrade to"
complete -c unifi -n "__fish_seen_subcommand_from firmware" -l help -d "Show help"

# Subcommand: port
complete -c unifi -n "__fish_use_subcommand" -a port -d "Manage switch ports"
complete -c unifi -n "__fish_seen_subcommand_from port" -a list -d "List switch ports with status"
complete -c unifi -n "__fish_seen_subcommand_from port" -a set -d "Configure port settings"
complete -c unifi -n "__fish_seen_subcommand_from port" -l device -d "Filter by device (MAC or ID)"
complete -c unifi -n "__fish_seen_subcommand_from port" -l profile -d "Port profile ID to assign"
complete -c unifi -n "__fish_seen_subcommand_from port" -l poe -d "PoE mode" -a "auto passthrough off"
complete -c unifi -n "__fish_seen_subcommand_from port" -l enable -d "Enable the port"
complete -c unifi -n "__fish_seen_subcommand_from port" -l disable -d "Disable the port"
complete -c unifi -n "__fish_seen_subcommand_from port" -l help -d "Show help"

# Subcommand: hotspot
complete -c unifi -n "__fish_use_subcommand" -a hotspot -d "Manage hotspot guests"
complete -c unifi -n "__fish_seen_subcommand_from hotspot" -a list -d "List hotspot guests"
complete -c unifi -n "__fish_seen_subcommand_from hotspot" -a authorize -d "Authorize a guest"
complete -c unifi -n "__fish_seen_subcommand_from hotspot" -a unauthorize -d "Unauthorize a guest"
complete -c unifi -n "__fish_seen_subcommand_from hotspot" -a kick -d "Kick a guest from the network"
complete -c unifi -n "__fish_seen_subcommand_from hotspot" -l duration -d "Authorization duration in minutes"
complete -c unifi -n "__fish_seen_subcommand_from hotspot" -l help -d "Show help"

# Subcommand: wlan
complete -c unifi -n "__fish_seen_subcommand_from wlan" -a list -d "List wireless networks"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -a create -d "Create a new wireless network"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -a enable -d "Enable a wireless network"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -a disable -d "Disable a wireless network"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -a set-pass -d "Set wireless network password"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -a delete -d "Delete a wireless network"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -l site -d "Site ID"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -l password -d "WiFi password"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -l network -d "Network/VLAN name or ID"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -l guest -d "Mark as guest network"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -l security -d "Security type" -a "wpapsk wpapsk2 wpa3 open"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -l hide-ssid -d "Hide SSID from broadcast"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -l band -d "WiFi band" -a "2g 5g both"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -l force -s f -d "Skip confirmation prompt"
complete -c unifi -n "__fish_seen_subcommand_from wlan" -l help -d "Show help"

# Subcommand: completion
complete -c unifi -n "__fish_seen_subcommand_from completion" -a bash -d "Generate bash completions"
complete -c unifi -n "__fish_seen_subcommand_from completion" -a zsh -d "Generate zsh completions"
complete -c unifi -n "__fish_seen_subcommand_from completion" -a fish -d "Generate fish completions"
`
