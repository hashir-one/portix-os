package tunnel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpsertAAAAAndRevertToTunnelCNAME(t *testing.T) {
	records := map[string]DNSRecord{
		"app.hashir.one":     {ID: "r1", Type: "CNAME", Name: "app.hashir.one", Content: "tun1.cfargotunnel.com", Proxied: true},
		"foreign.hashir.one": {ID: "r2", Type: "CNAME", Name: "foreign.hashir.one", Content: "other.example.net", Proxied: false},
		"txt.hashir.one":     {ID: "r3", Type: "TXT", Name: "txt.hashir.one", Content: "v=spf1"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET":
			name := r.URL.Query().Get("name")
			var out []DNSRecord
			if rec, ok := records[name]; ok {
				out = append(out, rec)
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": out})
		case r.Method == "POST":
			var rec DNSRecord
			_ = json.NewDecoder(r.Body).Decode(&rec)
			rec.ID = "new-" + rec.Type
			records[rec.Name] = rec
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": rec})
		case r.Method == "PUT":
			var rec DNSRecord
			_ = json.NewDecoder(r.Body).Decode(&rec)
			rec.ID = filepath.Base(r.URL.Path)
			records[rec.Name] = rec
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": rec})
		case r.Method == "DELETE":
			id := filepath.Base(r.URL.Path)
			for k, v := range records {
				if v.ID == id {
					delete(records, k)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": map[string]string{"id": id}})
		}
	}))
	defer srv.Close()

	c := NewCloudflareClient("tok", "acc", "zone", "hashir.one")
	c.baseURL = srv.URL

	// Refuses foreign CNAME & TXT
	if _, err := c.UpsertAAAARecord("foreign.hashir.one", "2409::1", true, true); err == nil {
		t.Fatalf("expected conflict error on foreign CNAME")
	}
	if _, err := c.UpsertAAAARecord("txt.hashir.one", "2409::1", true, true); err == nil {
		t.Fatalf("expected conflict error on TXT")
	}

	// Replaces tunnel CNAME with proxied AAAA
	rec, err := c.UpsertAAAARecord("app.hashir.one", "2409:40f3::1", true, true)
	if err != nil || rec.Type != "AAAA" || rec.Content != "2409:40f3::1" || !rec.Proxied {
		t.Fatalf("unexpected upsert result: %#v err=%v", rec, err)
	}

	// Refuses reverting mismatched foreign AAAA
	if _, err := c.RevertToTunnelCNAME("app.hashir.one", "tun1", "2409:9999::2"); err == nil {
		t.Fatalf("expected mismatch guard on RevertToTunnelCNAME")
	}

	// Reverts matching AAAA cleanly back to tunnel CNAME
	rev, err := c.RevertToTunnelCNAME("app.hashir.one", "tun1", "2409:40f3::1")
	if err != nil || rev.Type != "CNAME" || !strings.HasPrefix(rev.Content, "tun1.cfargotunnel.com") {
		t.Fatalf("unexpected revert result: %#v err=%v", rev, err)
	}
}
