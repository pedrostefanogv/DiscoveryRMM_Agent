package native

import "testing"

func TestParseAptUpgradable(t *testing.T) {
	sample := `WARNING: apt does not have a stable CLI interface. Use with caution in scripts.

Listing... Done
openssl/noble-updates,noble-security 3.0.13-0ubuntu3.4 amd64 [upgradable from: 3.0.13-0ubuntu3.1]
curl/noble-updates 8.5.0-2ubuntu10.4 amd64 [upgradable from: 8.5.0-2ubuntu10.1]
`
	updates := parseAptUpgradable(sample)
	if len(updates) != 2 {
		t.Fatalf("got %d updates, want 2: %+v", len(updates), updates)
	}
	if updates[0].Name != "openssl" ||
		updates[0].AvailableVersion != "3.0.13-0ubuntu3.4" ||
		updates[0].CurrentVersion != "3.0.13-0ubuntu3.1" ||
		updates[0].Repository != "noble-updates,noble-security" ||
		updates[0].Source != "apt" {
		t.Fatalf("unexpected first update: %+v", updates[0])
	}
	if updates[1].Name != "curl" || updates[1].CurrentVersion != "8.5.0-2ubuntu10.1" {
		t.Fatalf("unexpected second update: %+v", updates[1])
	}
}

func TestParseDnfCheckUpdate(t *testing.T) {
	sample := `Last metadata expiration check: 0:12:34 ago on Mon 01 Jan 2026.

openssl.x86_64           1:3.0.7-27.el9_4       baseos
kernel.x86_64            5.14.0-427.37.1.el9_4  baseos
Obsoleting Packages
foo.x86_64               2.0-1.el9              appstream
    bar.x86_64           1.0-1.el9              baseos
`
	updates := parseDnfCheckUpdate(sample)
	if len(updates) != 2 {
		t.Fatalf("got %d updates, want 2: %+v", len(updates), updates)
	}
	if updates[0].Name != "openssl.x86_64" ||
		updates[0].AvailableVersion != "1:3.0.7-27.el9_4" ||
		updates[0].Repository != "baseos" ||
		updates[0].Source != "dnf" {
		t.Fatalf("unexpected first update: %+v", updates[0])
	}
	if updates[1].Name != "kernel.x86_64" || updates[1].AvailableVersion != "5.14.0-427.37.1.el9_4" {
		t.Fatalf("unexpected second update: %+v", updates[1])
	}
}

func TestParseYumCheckUpdate(t *testing.T) {
	sample := `Loaded plugins: fastestmirror
Loading mirror speeds from cached hostfile

bash.x86_64    4.2.46-35.el7_9    updates
`
	updates := parseYumCheckUpdate(sample)
	if len(updates) != 1 {
		t.Fatalf("got %d updates, want 1: %+v", len(updates), updates)
	}
	if updates[0].Name != "bash.x86_64" || updates[0].Source != "yum" || updates[0].Repository != "updates" {
		t.Fatalf("unexpected yum update: %+v", updates[0])
	}
}

func TestParseZypperListUpdates(t *testing.T) {
	sample := `Loading repository data...
Reading installed packages...

S | Repository  | Name    | Current Version | Available Version | Arch
--+-------------+---------+-----------------+-------------------+-------
v | repo-update | openssl | 3.1.4-1.1       | 3.1.4-2.1         | x86_64
v | repo-update | curl    | 8.6.0-1.1       | 8.7.0-1.1         | x86_64
`
	updates := parseZypperListUpdates(sample)
	if len(updates) != 2 {
		t.Fatalf("got %d updates, want 2: %+v", len(updates), updates)
	}
	if updates[0].Name != "openssl" || updates[0].CurrentVersion != "3.1.4-1.1" || updates[0].AvailableVersion != "3.1.4-2.1" || updates[0].Source != "zypper" {
		t.Fatalf("unexpected first zypper update: %+v", updates[0])
	}
}
