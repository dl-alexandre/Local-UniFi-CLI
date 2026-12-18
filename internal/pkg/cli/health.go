package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/dl-alexandre/Local-UniFi-CLI/internal/pkg/api"
)

type HealthCmd struct {
	Report HealthReportCmd `cmd:"" help:"Create a site health report"`
}

type HealthReportCmd struct {
	Site string `arg:"" help:"Site ID or name (default: first available)" default:""`
}

type controllerHealthReport struct {
	GeneratedAt time.Time                `json:"generated_at"`
	Site        controllerHealthSite     `json:"site"`
	Status      string                   `json:"status"`
	Summary     controllerHealthSummary  `json:"summary"`
	Subsystems  []controllerSubsystem    `json:"subsystems"`
	Devices     []controllerDeviceHealth `json:"devices"`
}

type controllerHealthSite struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type controllerHealthSummary struct {
	TotalDevices     int `json:"total_devices"`
	OnlineDevices    int `json:"online_devices"`
	OfflineDevices   int `json:"offline_devices"`
	PendingDevices   int `json:"pending_devices"`
	UnknownDevices   int `json:"unknown_devices"`
	ConnectedClients int `json:"connected_clients"`
}

type controllerSubsystem struct {
	Name         string `json:"name"`
	Status       string `json:"status"`
	Adopted      int    `json:"adopted"`
	Disconnected int    `json:"disconnected"`
	Pending      int    `json:"pending"`
}

// The report uses a small device projection and never emits MAC or IP addresses.
type controllerDeviceHealth struct {
	Name   string `json:"name,omitempty"`
	Model  string `json:"model,omitempty"`
	Type   string `json:"type,omitempty"`
	Status string `json:"status"`
}

func (c *HealthReportCmd) Run(g *Globals) error {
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

	health, err := g.appClient.GetSiteHealth(selected.ID)
	if err != nil {
		return fmt.Errorf("get site health: %w", err)
	}
	devices, err := g.appClient.ListDevices(selected.ID)
	if err != nil {
		return fmt.Errorf("list devices: %w", err)
	}

	report := controllerHealthReport{
		GeneratedAt: time.Now().UTC(),
		Site:        controllerHealthSite{ID: selected.ID, Name: selected.Name},
		Status:      "healthy",
		Summary: controllerHealthSummary{
			TotalDevices:     len(devices.Data),
			ConnectedClients: selected.NumClient,
		},
		Subsystems: make([]controllerSubsystem, 0),
		Devices:    make([]controllerDeviceHealth, 0, len(devices.Data)),
	}
	for _, entry := range health.Data {
		for _, subsystem := range entry.Subsystems {
			report.Subsystems = append(report.Subsystems, controllerSubsystem{
				Name: subsystem.Subsystem, Status: subsystem.Status,
				Adopted: subsystem.NumAdopted, Disconnected: subsystem.NumDisconnected,
				Pending: subsystem.NumPending,
			})
			if !healthySubsystemStatus(subsystem.Status) || subsystem.NumDisconnected > 0 {
				report.Status = "degraded"
			}
		}
	}
	for _, device := range devices.Data {
		status := strings.ToLower(strings.TrimSpace(device.Status))
		switch status {
		case "online", "connected", "adopted", "ok", "healthy":
			report.Summary.OnlineDevices++
		case "pending", "adopting":
			report.Summary.PendingDevices++
		case "offline", "disconnected", "unreachable":
			report.Summary.OfflineDevices++
			report.Status = "degraded"
		default:
			report.Summary.UnknownDevices++
		}
		report.Devices = append(report.Devices, controllerDeviceHealth{
			Name: device.Name, Model: device.Model, Type: device.Type, Status: device.Status,
		})
	}

	if g.Format == "json" {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	}
	printControllerHealthReport(report)
	return nil
}

func healthySubsystemStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ok", "healthy", "online", "connected":
		return true
	default:
		return false
	}
}

func printControllerHealthReport(report controllerHealthReport) {
	fmt.Printf("Site health: %s (%s) — %s\n", report.Site.Name, report.Site.ID, report.Status)
	fmt.Printf("Devices: %d total, %d online, %d offline, %d pending, %d unknown\n",
		report.Summary.TotalDevices, report.Summary.OnlineDevices, report.Summary.OfflineDevices,
		report.Summary.PendingDevices, report.Summary.UnknownDevices)
	fmt.Printf("Connected clients: %d\n", report.Summary.ConnectedClients)
	if len(report.Subsystems) > 0 {
		fmt.Println("Subsystems:")
		for _, subsystem := range report.Subsystems {
			fmt.Printf("  %-12s %-12s adopted=%d disconnected=%d pending=%d\n",
				subsystem.Name, subsystem.Status, subsystem.Adopted, subsystem.Disconnected, subsystem.Pending)
		}
	}
	if report.Summary.OfflineDevices > 0 {
		fmt.Println("Offline devices:")
		for _, device := range report.Devices {
			if strings.EqualFold(device.Status, "offline") || strings.EqualFold(device.Status, "disconnected") || strings.EqualFold(device.Status, "unreachable") {
				fmt.Printf("  %s %s %s\n", device.Name, device.Type, device.Model)
			}
		}
	}
}
