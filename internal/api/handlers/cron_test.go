package handlers

import (
	"strings"
	"testing"
)

func TestCronValidationAndCrontabMerge(t *testing.T) {
	if err := validateCronExpr("0 3 * * *"); err != nil {
		t.Fatalf("expected valid cron expr, got %v", err)
	}
	if err := validateCronExpr("*/15 * * *"); err == nil {
		t.Fatal("expected error for 4-field cron expr")
	}
	if err := validateCronExpr("0 3 * * *;id"); err == nil {
		t.Fatal("expected error for injected semicolon")
	}
	if err := validateCronJob("http_get", "https://example.com/hook?a=1"); err != nil {
		t.Fatalf("expected valid http_get, got %v", err)
	}
	if err := validateCronJob("http_get", "https://example.com/$(id)"); err == nil {
		t.Fatal("expected error for command substitution in URL")
	}
	if err := validateCronJob("shell", "echo a\necho b"); err == nil {
		t.Fatal("expected error for multiline shell command")
	}

	existing := "# system header\n*/15\t*\t*\t*\t*\trun-parts /etc/periodic/15min\n\n# BEGIN PORTIX CRON\n# old\n0 1 * * *\told\n# END PORTIX CRON\n"
	jobs := []CronJob{
		{ID: 7, Name: "Nightly backup", JobType: "backup_db", Schedule: "0 2 * * *", Enabled: true},
		{ID: 8, Name: "Paused task", JobType: "shell", Schedule: "0 4 * * *", Command: "echo skip", Enabled: false},
	}
	merged := mergeCrontabBlock(existing, jobs)
	if !strings.Contains(merged, "run-parts /etc/periodic/15min") {
		t.Fatalf("lost Alpine periodic line:\n%s", merged)
	}
	if strings.Contains(merged, "# old") {
		t.Fatalf("old Portix block not replaced:\n%s", merged)
	}
	if !strings.Contains(merged, "/usr/local/bin/portixos-backup --label cron") {
		t.Fatalf("missing enabled backup job:\n%s", merged)
	}
	if strings.Contains(merged, "echo skip") {
		t.Fatalf("disabled job should not be written:\n%s", merged)
	}
}
