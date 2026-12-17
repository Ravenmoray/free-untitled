package commands

import (
	"reflect"
	"testing"
	"time"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

func TestIfconfigWords(t *testing.T) {
	for _, c := range []struct {
		in     string
		cfg    ipv4Config
		others []string
	}{
		{"DHCP", ipv4Config{Method: "dhcp"}, nil},
		{"WPA SYNCDHCP", ipv4Config{Method: "dhcp"}, []string{"WPA"}},
		{"inet 192.168.1.10 netmask 255.255.255.0", ipv4Config{Method: "manual", Address: "192.168.1.10/24"}, nil},
		{"inet 10.0.0.5 netmask 0xff000000 broadcast 10.255.255.255 mtu 9000",
			ipv4Config{Method: "manual", Address: "10.0.0.5/8"}, []string{"mtu", "9000"}},
		{"NOAUTO WPA DHCP", ipv4Config{Method: "dhcp"}, []string{"NOAUTO", "WPA"}},
		{"up", ipv4Config{Method: "none"}, []string{"up"}},
	} {
		cfg, others, _, _ := splitIfconfig(c.in)
		if cfg != c.cfg || !reflect.DeepEqual(others, c.others) {
			t.Errorf("%q: got %+v %q, want %+v %q", c.in, cfg, others, c.cfg, c.others)
		}
	}
	cfg, others, dhcp, _ := splitIfconfig("WPA SYNCDHCP")
	if got := joinIfconfig(cfg, others, dhcp, nil); got != "WPA SYNCDHCP" {
		t.Errorf("DHCP word not kept: %q", got)
	}
	if got := joinIfconfig(ipv4Config{Method: "manual", Address: "10.0.0.5/8"}, []string{"mtu", "9000"}, "", nil); got != "inet 10.0.0.5/8 mtu 9000" {
		t.Errorf("manual: %q", got)
	}

	// The IPv6 part of ifconfig_DEFAULT="DHCP inet6 accept_rtadv".
	cfg, others, dhcp, inet6 := splitIfconfig("DHCP inet6 accept_rtadv")
	if cfg.Method != "dhcp" || others != nil || !reflect.DeepEqual(inet6, []string{"inet6", "accept_rtadv"}) {
		t.Errorf("IPv6 part: %+v %q %q", cfg, others, inet6)
	}
	if got := joinIfconfig(cfg, others, dhcp, inet6); got != "DHCP inet6 accept_rtadv" {
		t.Errorf("DHCP with IPv6: %q", got)
	}
	if got := joinIfconfig(ipv4Config{Method: "manual", Address: "10.0.0.5/8"}, others, "", inet6); got != "inet 10.0.0.5/8" {
		t.Errorf("manual drops the IPv6 part: %q", got)
	}
}

func TestUpdateName(t *testing.T) {
	day := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	envs := []system.BootEnv{{Name: "default"}}
	if got := updateName(envs, day); got != "update-2026-12-17" {
		t.Fatalf("first: %s", got)
	}
	envs = append(envs, system.BootEnv{Name: "update-2026-12-17"}, system.BootEnv{Name: "update-2026-12-17-2"})
	if got := updateName(envs, day); got != "update-2026-12-17-3" {
		t.Fatalf("third: %s", got)
	}
}
