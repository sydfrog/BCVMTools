// Package model holds the inventory snapshot that the collector produces and the rule engines consume.
package model

import "time"

// Snapshot is everything the analyzer needs to know about one vCenter or ESXi host at one point in time.
// Findings are never stored in it: they are computed on demand so that a newer advisory database can be
// applied to an old scan.
type Snapshot struct {
	ID          string    `json:"id"`
	Source      string    `json:"source"` // address that was scanned
	CollectedAt time.Time `json:"collectedAt"`
	DurationMs  int64     `json:"durationMs"`
	Demo        bool      `json:"demo,omitempty"`

	VCenter  *VCenter  `json:"vcenter,omitempty"` // nil when a standalone ESXi host was scanned
	Hosts    []Host    `json:"hosts"`
	VMs      []VM      `json:"vms"`
	Clusters []Cluster `json:"clusters"`
	Warnings []string  `json:"warnings,omitempty"`
}

// VCenter describes the vCenter Server that was scanned.
type VCenter struct {
	Name     string `json:"name"`
	FullName string `json:"fullName"`
	Version  string `json:"version"` // e.g. 8.0.3
	Build    int    `json:"build"`
	UUID     string `json:"uuid,omitempty"`
}

// Cluster is a compute cluster.
type Cluster struct {
	Name  string `json:"name"`
	Hosts int    `json:"hosts"`
	HA    bool   `json:"ha"`
	DRS   bool   `json:"drs"`
	EVC   string `json:"evc,omitempty"`
}

// Host is one ESXi host.
type Host struct {
	Name        string `json:"name"`
	Cluster     string `json:"cluster,omitempty"`
	Version     string `json:"version"` // e.g. 8.0.3
	Build       int    `json:"build"`
	FullName    string `json:"fullName"`
	Vendor      string `json:"vendor,omitempty"`
	Model       string `json:"model,omitempty"`
	CPU         string `json:"cpu,omitempty"`
	Cores       int    `json:"cores,omitempty"`
	MemoryGB    int    `json:"memoryGB,omitempty"`
	BIOS        string `json:"bios,omitempty"`
	Connection  string `json:"connection"`
	Power       string `json:"power"`
	Maintenance bool   `json:"maintenance"`
	Lockdown    string `json:"lockdown,omitempty"` // lockdownDisabled | lockdownNormal | lockdownStrict
	VMCount     int    `json:"vmCount"`

	Advanced    map[string]string `json:"advanced,omitempty"` // whitelisted advanced options only
	Services    []Service         `json:"services,omitempty"`
	Firewall    Firewall          `json:"firewall"`
	NTP         []string          `json:"ntp,omitempty"`
	VSwitches   []VSwitch         `json:"vswitches,omitempty"`
	CertExpiry  *time.Time        `json:"certExpiry,omitempty"`
	CertSubject string            `json:"certSubject,omitempty"`
}

// Service is an ESXi service such as TSM-SSH.
type Service struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Running bool   `json:"running"`
	Policy  string `json:"policy"` // on | off | automatic
}

// Firewall summarises the host firewall.
type Firewall struct {
	DefaultIncomingBlocked bool      `json:"defaultIncomingBlocked"`
	DefaultOutgoingBlocked bool      `json:"defaultOutgoingBlocked"`
	OpenRulesets           []Ruleset `json:"openRulesets,omitempty"` // enabled rulesets
}

// Ruleset is an enabled firewall ruleset.
type Ruleset struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	AllIP bool   `json:"allIp"` // reachable from any address
}

// VSwitch is a standard switch with its security policy.
type VSwitch struct {
	Name        string         `json:"name"`
	Promiscuous bool           `json:"promiscuous"`
	MacChanges  bool           `json:"macChanges"`
	ForgedTx    bool           `json:"forgedTransmits"`
	PortGroups  []PortGroupSec `json:"portGroups,omitempty"`
}

// PortGroupSec holds port group security overrides (only those explicitly set).
type PortGroupSec struct {
	Name        string `json:"name"`
	Promiscuous *bool  `json:"promiscuous,omitempty"`
	MacChanges  *bool  `json:"macChanges,omitempty"`
	ForgedTx    *bool  `json:"forgedTransmits,omitempty"`
}

// VM is one virtual machine.
type VM struct {
	Name        string `json:"name"`
	Host        string `json:"host,omitempty"`
	Power       string `json:"power"`
	HWVersion   int    `json:"hwVersion"`
	GuestOS     string `json:"guestOS,omitempty"`
	GuestFamily string `json:"guestFamily,omitempty"` // windowsGuest | linuxGuest | ...
	Template    bool   `json:"template,omitempty"`
	Firmware    string `json:"firmware,omitempty"`
	SecureBoot  bool   `json:"secureBoot"`
	VTPM        bool   `json:"vtpm"`
	Encrypted   bool   `json:"encrypted"`

	ToolsStatus  string `json:"toolsStatus,omitempty"` // guestToolsCurrent, guestToolsNeedUpgrade, ...
	ToolsRunning string `json:"toolsRunning,omitempty"`
	ToolsVersion string `json:"toolsVersion,omitempty"` // decoded, e.g. 12.5.1 ("" when not reported)

	SnapshotCount  int        `json:"snapshotCount"`
	OldestSnapshot *time.Time `json:"oldestSnapshot,omitempty"`

	Floppy      bool `json:"floppy,omitempty"`
	ConnectedCD bool `json:"connectedCD,omitempty"`
	USB         bool `json:"usb,omitempty"`
	Serial      bool `json:"serial,omitempty"`
	Parallel    bool `json:"parallel,omitempty"`

	ExtraConfig map[string]string `json:"extraConfig,omitempty"` // whitelisted keys only
}

// HostAdvancedKeys are the only ESXi advanced options kept in a snapshot.
var HostAdvancedKeys = []string{
	"UserVars.ESXiShellInteractiveTimeOut", "UserVars.ESXiShellTimeOut", "UserVars.DcuiTimeOut",
	"UserVars.HostClientSessionTimeout", "UserVars.SuppressShellWarning",
	"Config.HostAgent.plugins.solo.enableMob", "Config.HostAgent.log.level",
	"Security.AccountLockFailures", "Security.AccountUnlockTime", "Security.PasswordHistory",
	"Net.BlockGuestBPDU", "Net.DVFilterBindIpAddress", "Mem.ShareForceSalting",
	"Syslog.global.logHost", "VMkernel.Boot.execInstalledOnly",
}

// VMExtraConfigKeys are the only VM advanced settings kept in a snapshot.
var VMExtraConfigKeys = []string{
	"isolation.tools.copy.disable", "isolation.tools.paste.disable", "isolation.tools.dnd.disable",
	"isolation.tools.diskShrink.disable", "isolation.tools.diskWiper.disable",
	"isolation.device.connectable.disable", "isolation.tools.setGUIOptions.enable",
	"RemoteDisplay.maxConnections", "tools.guestlib.enableHostInfo", "tools.setinfo.sizeLimit",
	"mks.enable3d",
}
