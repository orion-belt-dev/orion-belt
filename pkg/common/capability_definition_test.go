package common

import (
	"errors"
	"strings"
	"testing"
)

func validDefinition() CapabilityDefinition {
	return CapabilityDefinition{
		Name: "  Restart   payment service ",
		CapabilitySpec: CapabilitySpec{
			Targets: []CapabilityTarget{{
				MachineTags: map[string]string{" app ": " payments "},
				AccessType:  " SSH ",
				RemoteUsers: []string{"deploy", " deploy ", ""},
				Commands:    []string{"systemctl restart payments", ""},
			}},
			Relationships: []string{"tag", "GRANT", "tag"},
		},
	}
}

func TestCapabilityDefinitionValidate(t *testing.T) {
	d := validDefinition()
	if err := d.Validate(nil); err != nil {
		t.Fatalf("Validate = %v", err)
	}
	tg := d.Targets[0]
	if d.Name != "Restart payment service" || tg.AccessType != "ssh" || tg.MachineTags["app"] != "payments" ||
		len(tg.RemoteUsers) != 1 || len(tg.Commands) != 1 {
		t.Fatalf("not normalized: %+v", d)
	}
	if strings.Join(d.Relationships, ",") != "grant,tag" {
		t.Fatalf("relationships = %v", d.Relationships)
	}

	tunnel := CapabilityDefinition{Name: "Desktop", CapabilitySpec: CapabilitySpec{
		Targets: []CapabilityTarget{{MachineID: "m1", AccessType: AccessTypeRDP}},
	}}
	if err := tunnel.Validate(nil); err != nil {
		t.Fatalf("rdp target refused: %v", err)
	}

	bad := map[string]func(*CapabilityDefinition){
		"no name":         func(d *CapabilityDefinition) { d.Name = "  " },
		"long name":       func(d *CapabilityDefinition) { d.Name = strings.Repeat("n", MaxCapabilityNameLength+1) },
		"control in name": func(d *CapabilityDefinition) { d.Name = "a\x07b" },
		"long desc":       func(d *CapabilityDefinition) { d.Description = strings.Repeat("d", MaxCapabilityDescriptionLength+1) },
		"no targets":      func(d *CapabilityDefinition) { d.Targets = nil },
		"too many targets": func(d *CapabilityDefinition) {
			d.Targets = make([]CapabilityTarget, MaxCapabilityTargets+1)
		},
		"no selector":    func(d *CapabilityDefinition) { d.Targets[0].MachineTags = nil },
		"both selectors": func(d *CapabilityDefinition) { d.Targets[0].MachineID = "m1" },
		"bad tag key":    func(d *CapabilityDefinition) { d.Targets[0].MachineTags = map[string]string{"bad key": "x"} },
		"long tag value": func(d *CapabilityDefinition) {
			d.Targets[0].MachineTags = map[string]string{"k": strings.Repeat("v", 257)}
		},
		"no access type":  func(d *CapabilityDefinition) { d.Targets[0].AccessType = "" },
		"bad access type": func(d *CapabilityDefinition) { d.Targets[0].AccessType = "telnet" },
		"rdp with login": func(d *CapabilityDefinition) {
			d.Targets[0].AccessType = AccessTypeVNC
		},
		"spaced login": func(d *CapabilityDefinition) { d.Targets[0].RemoteUsers = []string{"a b"} },
		"long command": func(d *CapabilityDefinition) {
			d.Targets[0].Commands = []string{strings.Repeat("c", MaxCapabilityCommandLength+1)}
		},
		"control in cmd": func(d *CapabilityDefinition) { d.Targets[0].Commands = []string{"ls\x1b[2J"} },
		"unknown rel":    func(d *CapabilityDefinition) { d.Relationships = []string{"friend"} },
		"too many tags": func(d *CapabilityDefinition) {
			d.Targets[0].MachineTags = map[string]string{}
			for i := range MaxCapabilityTagSelectors + 1 {
				d.Targets[0].MachineTags[strings.Repeat("k", i+1)] = "v"
			}
		},
		"too many logins": func(d *CapabilityDefinition) {
			d.Targets[0].RemoteUsers = nil
			for i := range MaxCapabilityRemoteUsers + 1 {
				d.Targets[0].RemoteUsers = append(d.Targets[0].RemoteUsers, strings.Repeat("u", i+1))
			}
		},
		"too many commands": func(d *CapabilityDefinition) {
			d.Targets[0].Commands = nil
			for i := range MaxCapabilityCommands + 1 {
				d.Targets[0].Commands = append(d.Targets[0].Commands, strings.Repeat("c", i+1))
			}
		},
	}
	for name, mutate := range bad {
		d := validDefinition()
		mutate(&d)
		if err := d.Validate(nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	d = validDefinition()
	boom := errors.New("needs scopes")
	if err := d.Validate(func(string, []string) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("target validator not applied: %v", err)
	}
}
