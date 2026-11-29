// Package status is the shape of what every machine's unit-status answers
// (github.com/vt100io/unit, cmd/unit-status): opcom's own copy of that
// contract, version 1. Fields are only ever added; a new meaning gets a new
// Version.
package status

import "time"

// App is one app unit put on the machine: what runs, how it got there, and
// what it uses. Everything comes from files unit and systemd already keep;
// the responder needs no D-Bus and no rights beyond reading.
type App struct {
	Name           string   `json:"name"`
	Release        string   `json:"release"` // what /opt/unit/<name>/current points at
	Running        bool     `json:"running"` // the service has processes
	MemoryBytes    uint64   `json:"memory_bytes"`
	MemoryMaxBytes uint64   `json:"memory_max_bytes,omitempty"` // 0 means no limit
	Tasks          int      `json:"tasks"`
	Port           int      `json:"port,omitempty"`
	Domains        []string `json:"domains,omitempty"`
	// Deploys is the app's deploy history from unit's records, newest
	// first, at most maxDeploys.
	Deploys []Deploy `json:"deploys,omitempty"`
}

// Deploy is one line of unit's deploy log, for one app.
type Deploy struct {
	Version  string    `json:"version"`
	Previous string    `json:"previous,omitempty"`
	SHA256   string    `json:"sha256,omitempty"` // of the binary shipped: what an audit is matched by
	CI       string    `json:"ci,omitempty"`     // the CI check's state, or "skipped"
	SameAsCI bool      `json:"same_as_ci,omitempty"`
	Who      string    `json:"who"`
	From     string    `json:"from,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Result   string    `json:"result"` // live, rolled-back, failed
	Error    string    `json:"error,omitempty"`
}

// Port is where every machine's responder answers.
const Port = "7979"

// Version is the version of the Report format. The control center reads
// machines that are updated at different times, so it must know which
// shape it got.
const Version = 1

// Report is one machine's answer.
type Report struct {
	Version  int       `json:"version"`
	AskedAt  time.Time `json:"asked_at"`
	Hostname string    `json:"hostname"`
	OS       string    `json:"os"`
	Kernel   string    `json:"kernel"`
	Uptime   float64   `json:"uptime_seconds"`
	CPUs     int       `json:"cpus"`
	// CPUPercent is the share of time the CPUs were busy while the request
	// was answered, over a short window.
	CPUPercent float64    `json:"cpu_percent"`
	Load       [3]float64 `json:"load"`
	Memory     Memory     `json:"memory"`
	Disks      []Disk     `json:"disks"`
	// Apps is what unit installed. Added in version 1 without a bump: new
	// fields don't change what the old ones mean, and an older responder
	// simply doesn't send them.
	Apps []App `json:"apps"`
	// Packages is what apt did, newest first, and Reboot whether the
	// machine waits for one. Added without a bump, like Apps.
	Packages []PackageRun `json:"packages"`
	Reboot   Reboot       `json:"reboot"`
}

type Memory struct {
	TotalBytes     uint64  `json:"total_bytes"`
	AvailableBytes uint64  `json:"available_bytes"`
	UsedPercent    float64 `json:"used_percent"`
}

type Disk struct {
	Mount       string  `json:"mount"`
	FS          string  `json:"fs"`
	TotalBytes  uint64  `json:"total_bytes"`
	FreeBytes   uint64  `json:"free_bytes"`
	UsedPercent float64 `json:"used_percent"`
}

// PackageRun is one apt run from /var/log/apt/history.log: what it put on
// the machine, took off it or replaced.
type PackageRun struct {
	Started     time.Time `json:"started"`
	Command     string    `json:"command"`                // "/usr/bin/unattended-upgrade", "apt install jq"
	RequestedBy string    `json:"requested_by,omitempty"` // the user behind sudo, when apt says
	Installed   []Package `json:"installed,omitempty"`
	Upgraded    []Package `json:"upgraded,omitempty"`
	Removed     []Package `json:"removed,omitempty"`
	Error       string    `json:"error,omitempty"`
}

// Package is one package in a run. From is empty for an install, To for a
// removal.
type Package struct {
	Name string `json:"name"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// Reboot says the machine runs older code than it has installed: Debian
// writes /run/reboot-required when an upgrade needs one.
type Reboot struct {
	Required bool     `json:"required"`
	Packages []string `json:"packages,omitempty"` // the ones that asked
}
