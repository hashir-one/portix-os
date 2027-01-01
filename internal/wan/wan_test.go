package wan

import (
	"fmt"
	"testing"
)

func TestProbeCellularStates(t *testing.T) {
	origLook := lookPathFunc
	origGlob := globFunc
	origRead := readFileFunc
	defer func() {
		lookPathFunc = origLook
		globFunc = origGlob
		readFileFunc = origRead
	}()

	// Case 1: J5 Prime (no mmcli, no modem nodes)
	lookPathFunc = func(string) (string, error) { return "", fmt.Errorf("not found") }
	globFunc = func(string) ([]string, error) { return nil, nil }
	readFileFunc = func(p string) ([]byte, error) {
		if p == "/sys/class/net/wlan0/operstate" {
			return []byte("up\n"), nil
		}
		return nil, fmt.Errorf("missing")
	}
	st := ProbeCellular()
	if st.Supported || st.Backend != "none" || len(st.Uplinks) != 1 || st.Uplinks[0] != "wlan0" {
		t.Fatalf("unexpected unsupported state: %#v", st)
	}

	// Case 2: Future ModemManager device (mmcli + /dev/cdc-wdm0)
	lookPathFunc = func(n string) (string, error) {
		if n == "mmcli" {
			return "/usr/bin/mmcli", nil
		}
		return "", fmt.Errorf("not found")
	}
	globFunc = func(pat string) ([]string, error) {
		if pat == "/dev/cdc-wdm*" {
			return []string{"/dev/cdc-wdm0"}, nil
		}
		return nil, nil
	}
	st2 := ProbeCellular()
	if !st2.Supported || st2.Backend != "modemmanager" || len(st2.DeviceNodes) != 1 {
		t.Fatalf("unexpected supported state: %#v", st2)
	}
}

func TestValidateConfig(t *testing.T) {
	c := Config{Mode: "cellular", APN: "jionet", AuthType: "none", SIMSlot: 1, MTU: 1420}
	if err := ValidateConfig(&c); err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}
	bad := Config{Mode: "cellular", APN: "bad apn", MTU: 900}
	if err := ValidateConfig(&bad); err == nil {
		t.Fatalf("expected invalid APN to fail")
	}
	badMTU := Config{Mode: "cellular", APN: "jionet", MTU: 900}
	if err := ValidateConfig(&badMTU); err == nil {
		t.Fatalf("expected invalid MTU to fail")
	}
}
