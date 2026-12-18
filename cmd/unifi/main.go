package main

import (
	"os"
	"time"

	updater "github.com/dl-alexandre/Local-UniFi-CLI/internal/cli"
	fleetcmd "github.com/dl-alexandre/Local-UniFi-CLI/internal/fleetcmd"
	"github.com/dl-alexandre/Local-UniFi-CLI/internal/pkg/cli"
	"github.com/dl-alexandre/cli-tools/cache"
	cliver "github.com/dl-alexandre/cli-tools/version"
)

var (
	version   = "dev"
	gitCommit = "unknown"
	buildTime = "unknown"
)

func main() {
	(fleetcmd.Config{
		Name: "unifi", Version: version, Repository: "dl-alexandre/Local-UniFi-CLI",
		Model:       func() any { return &cli.CLI{} },
		Credentials: [][]string{{"UNIFI_BASE_URL", "UNIFI_API_KEY"}, {"UNIFI_BASE_URL", "UNIFI_USERNAME", "UNIFI_PASSWORD"}},
	}).Start()

	cliver.BinaryName = "unifi"

	cacheInstance := cache.New(cache.DefaultDir("unifi"), 24*time.Hour)

	updater.AutoUpdateCheck(cacheInstance)

	exitCode, err := cli.Run(os.Args[1:], version, gitCommit, buildTime)
	if err != nil {
		fleetcmd.Report(err, fleetcmd.MachineOutput(os.Args[1:], true))
	}
	os.Exit(exitCode)
}
