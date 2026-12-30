package netos

import "strings"

// LookupVendor returns a concise offline hardware vendor name from a MAC prefix (supports :, -, and Cisco dot notation).
func LookupVendor(mac string) string {
	var hex strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(mac)) {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'F') {
			hex.WriteRune(r)
			if hex.Len() == 6 {
				break
			}
		}
	}
	if hex.Len() < 6 {
		return "Unknown"
	}
	h := hex.String()
	p := h[0:2] + ":" + h[2:4] + ":" + h[4:6]
	switch p {
	case "00:1C:B3", "3C:07:54", "A4:83:E7", "F0:18:98":
		return "Apple"
	case "88:32:9B", "BC:14:85", "E4:7C:F9", "50:32:75":
		return "Samsung"
	case "44:12:99", "00:1A:80", "AC:9B:0A":
		return "Sony"
	case "9C:2E:A1", "64:CC:2E", "7C:1D:D9", "28:6C:07":
		return "Xiaomi"
	case "00:1B:44", "3C:97:0E", "B4:2E:99", "D8:BB:C1":
		return "Intel"
	case "F8:B1:56", "D4:BE:D9", "18:66:DA":
		return "Dell"
	case "24:6F:28", "30:AE:A4", "A4:CF:12", "EC:FA:BC":
		return "Espressif"
	case "B8:27:EB", "DC:A6:32", "E4:5F:01":
		return "Raspberry Pi"
	case "50:C7:BF", "C0:25:E9", "E8:48:B8":
		return "TP-Link"
	case "00:1E:64", "00:26:B6", "70:1A:04":
		return "Toshiba"
	case "00:0C:29", "00:50:56":
		return "VMware"
	default:
		return "Network Device"
	}
}
