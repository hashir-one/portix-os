package validate

import "testing"

func TestSubdomainLabel(t *testing.T) {
	valid := []string{"blog", "api", "a", "my-app-1", "api.v2"}
	for _, s := range valid {
		if err := SubdomainLabel(s); err != nil {
			t.Errorf("expected valid subdomain %q, got error: %v", s, err)
		}
	}
	invalid := []string{"", " ", "-bad", "bad-", "a..b", ".blog", "blog.", "localhost", "my site", "a;b"}
	for _, s := range invalid {
		if err := SubdomainLabel(s); err == nil {
			t.Errorf("expected invalid subdomain %q to fail", s)
		}
	}
}

func TestNormalizeAndCheckZone(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		zone      string
		allowApex bool
		want      string
		wantErr   bool
	}{
		{"bare prefix", "blog", "hashir.one", false, "blog.hashir.one", false},
		{"uppercase trimmed", "  API.V2.HASHIR.ONE.  ", "HASHIR.ONE.", false, "api.v2.hashir.one", false},
		{"ambiguous dotted prefix rejected", "api.v2", "hashir.one", false, "", true},
		{"full matching fqdn", "ssh.hashir.one", "hashir.one", false, "ssh.hashir.one", false},
		{"foreign domain rejected", "evil.other.com", "hashir.one", false, "", true},
		{"suffix spoof rejected", "fakehashir.one", "hashir.one", false, "", true},
		{"apex disallowed", "@", "hashir.one", false, "", true},
		{"apex zone disallowed", "hashir.one", "hashir.one", false, "", true},
		{"apex allowed", "@", "hashir.one", true, "hashir.one", false},
		{"injection rejected", "blog;rm", "hashir.one", false, "", true},
		{"empty rejected", "", "hashir.one", false, "", true},
		{"no zone full domain", "demo.example.com", "", false, "demo.example.com", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeAndCheckZone(tc.input, tc.zone, tc.allowApex)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q (zone=%q), got %q", tc.input, tc.zone, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSSHPublicKey(t *testing.T) {
	good := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleValidKeyPayloadBytes1234567890 user@host"
	if err := SSHPublicKey(good); err != nil {
		t.Fatalf("expected valid key, got %v", err)
	}
	bads := []string{
		"",
		"not-a-key AAAA12345678901234567890 user",
		good + "\nssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIInjectedKeyPayloadBytes1234567890 evil",
		`command="/bin/sh" ` + good,
	}
	for _, b := range bads {
		if err := SSHPublicKey(b); err == nil {
			t.Errorf("expected invalid key %q to fail", b)
		}
	}
}
