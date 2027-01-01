package dbmanager

import (
	"reflect"
	"testing"
)

func TestIsValidHost(t *testing.T) {
	valid := []string{"localhost", "127.0.0.1", "172.17.%", "%", "10.0.0.0/8", "db.hashir.one", "%.hashir.one", "::1"}
	for _, h := range valid {
		if !isValidHost(h) {
			t.Errorf("expected valid host %q", h)
		}
	}
	invalid := []string{"", "bad host", "bad'host", "host;DROP", "a\\b"}
	for _, h := range invalid {
		if isValidHost(h) {
			t.Errorf("expected invalid host %q", h)
		}
	}
}

func TestParseGrantLine(t *testing.T) {
	if _, ok := parseGrantLine("GRANT USAGE ON *.* TO `wp-user`@`localhost`"); ok {
		t.Fatalf("expected USAGE grant to be ignored")
	}
	g, ok := parseGrantLine("GRANT ALL PRIVILEGES ON `wp-db`.* TO `wp-user`@`localhost`")
	if !ok {
		t.Fatalf("expected ALL PRIVILEGES grant parsed")
	}
	if g.Database != "wp-db" || !reflect.DeepEqual(g.Privileges, []string{"ALL PRIVILEGES"}) {
		t.Fatalf("unexpected grant: %+v", g)
	}
	g2, ok := parseGrantLine("GRANT SELECT, INSERT, UPDATE ON `hxdb`.* TO 'dev'@'172.17.%'")
	if !ok {
		t.Fatalf("expected SELECT/INSERT/UPDATE grant parsed")
	}
	if g2.Database != "hxdb" || !reflect.DeepEqual(g2.Privileges, []string{"SELECT", "INSERT", "UPDATE"}) {
		t.Fatalf("unexpected grant2: %+v", g2)
	}
}

func TestNormalizePrivileges(t *testing.T) {
	p, err := normalizePrivileges([]string{"select", "INSERT", "select"})
	if err != nil || !reflect.DeepEqual(p, []string{"SELECT", "INSERT"}) {
		t.Fatalf("got (%v, %v)", p, err)
	}
	p2, err := normalizePrivileges([]string{"all"})
	if err != nil || !reflect.DeepEqual(p2, []string{"ALL PRIVILEGES"}) {
		t.Fatalf("got (%v, %v)", p2, err)
	}
	if _, err := normalizePrivileges([]string{"SUPER"}); err == nil {
		t.Fatalf("expected SUPER privilege to be rejected")
	}
}
