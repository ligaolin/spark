package terminal

import (
	"testing"
)

func TestParseSystemdUnits(t *testing.T) {
	out := "" +
		"● nginx.service loaded failed failed A high performance web server\n" +
		"  ssh.service                 loaded active running OpenBSD Secure Shell server\n" +
		"cron.service                  loaded active running Regular background program processing daemon\n" +
		"\n" +
		"not-a-unit\n" +
		"  UNIT   LOAD   ACTIVE SUB     DESCRIPTION\n"
	units := parseSystemdUnits(out)
	if len(units) != 3 {
		t.Fatalf("got %d units, want 3: %+v", len(units), units)
	}
	if units[0].Unit != "nginx.service" || units[0].Load != "loaded" || units[0].Active != "failed" || units[0].Sub != "failed" || units[0].Description != "A high performance web server" {
		t.Fatalf("unexpected first unit: %+v", units[0])
	}
	if units[1].Unit != "ssh.service" || units[1].Active != "active" || units[1].Sub != "running" {
		t.Fatalf("unexpected second unit: %+v", units[1])
	}
}

func TestParseDockerPS(t *testing.T) {
	out := "" +
		`{"ID":"abc123","Names":"/web","Image":"nginx:latest","State":"running","Status":"Up 2 hours","Ports":"0.0.0.0:80->80/tcp","CreatedAt":"2026-01-01 00:00:00 +0800 CST"}` + "\n" +
		`{"ID":"def456","Names":"db","Image":"postgres:16","State":"exited","Status":"Exited (0) 5 minutes ago","Ports":"","CreatedAt":"2026-01-01 00:00:00 +0800 CST"}` + "\n" +
		"WARNING: something\n" +
		"\n"
	cs, err := parseDockerPS(out)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(cs) != 2 {
		t.Fatalf("got %d containers, want 2", len(cs))
	}
	if cs[0].Name != "web" || cs[0].State != "running" || cs[0].Ports != "0.0.0.0:80->80/tcp" {
		t.Fatalf("unexpected first container: %+v", cs[0])
	}
	if cs[1].ID != "def456" || cs[1].Name != "db" {
		t.Fatalf("unexpected second container: %+v", cs[1])
	}
}

func TestParseDockerPSInvalid(t *testing.T) {
	if _, err := parseDockerPS("{not json}"); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestParseCrontab(t *testing.T) {
	raw := "" +
		"SHELL=/bin/bash\n" +
		"# 普通注释\n" +
		"*/5 * * * * /usr/local/bin/backup.sh --full\n" +
		"#spark-disabled 0 3 * * * /usr/bin/cleanup.sh\n" +
		"@reboot /opt/start.sh\n" +
		"MAILTO=\"\"\n" +
		"not a cron line\n"
	jobs := parseCrontab(raw)
	if len(jobs) != 3 {
		t.Fatalf("got %d jobs, want 3: %+v", len(jobs), jobs)
	}
	if jobs[0].LineNo != 3 || jobs[0].Schedule != "*/5 * * * *" || jobs[0].Command != "/usr/local/bin/backup.sh --full" || !jobs[0].Enabled {
		t.Fatalf("unexpected first job: %+v", jobs[0])
	}
	if jobs[1].LineNo != 4 || jobs[1].Enabled || jobs[1].Command != "/usr/bin/cleanup.sh" {
		t.Fatalf("unexpected second job: %+v", jobs[1])
	}
	if jobs[2].Schedule != "@reboot" || jobs[2].Command != "/opt/start.sh" || !jobs[2].Enabled {
		t.Fatalf("unexpected third job: %+v", jobs[2])
	}
}

func TestCronValidation(t *testing.T) {
	good := []string{"*/5 * * * *", "0 3 * * 1-5", "@daily", "@REBOOT", "0  0  *  *  *"}
	for _, s := range good {
		if _, err := validateCronSchedule(s); err != nil {
			t.Fatalf("valid schedule %q rejected: %v", s, err)
		}
	}
	bad := []string{"", "* * * *", "* * * * * *", "@every", "1 2 3 4 5; rm -rf /", "$(id) * * * *"}
	for _, s := range bad {
		if _, err := validateCronSchedule(s); err == nil {
			t.Fatalf("invalid schedule %q accepted", s)
		}
	}
	if _, err := validateCronCommand("echo hi"); err != nil {
		t.Fatalf("valid command rejected: %v", err)
	}
	for _, c := range []string{"", "echo a\necho b", "echo a\rb"} {
		if _, err := validateCronCommand(c); err == nil {
			t.Fatalf("invalid command %q accepted", c)
		}
	}
}

func TestOpsNameValidation(t *testing.T) {
	if _, err := validateUnitName("nginx.service"); err != nil {
		t.Fatalf("valid unit rejected: %v", err)
	}
	for _, bad := range []string{"", "nginx; rm -rf /", "nginx service", "$(id)", "a|b"} {
		if _, err := validateUnitName(bad); err == nil {
			t.Fatalf("invalid unit %q accepted", bad)
		}
	}
	if _, err := validateContainerRef("abc123def456"); err != nil {
		t.Fatalf("valid container rejected: %v", err)
	}
	for _, bad := range []string{"", "-f", "abc;id", "$(x)"} {
		if _, err := validateContainerRef(bad); err == nil {
			t.Fatalf("invalid container %q accepted", bad)
		}
	}
}
