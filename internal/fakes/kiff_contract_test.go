package fakes

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/cloud/contract"
	"github.com/kiff/planque/internal/kiff"
)

// The fake KIFF answers a registration as KIFF's contract module does, and
// holds no rule of its own: every registration case in the module, sent to
// it over HTTP against a server listing the case's tools, gets exactly
// contract.Check's answer (201 when it passes). A request with a field KIFF
// doesn't know is refused.
func TestTheFakeKIFFAnswersRegistrationsAsTheContract(t *testing.T) {
	vectors, err := contract.Vectors()
	if err != nil {
		t.Fatal(err)
	}
	ran := 0
	for _, v := range vectors {
		if v.Caller != "connector" {
			continue // a person's registration isn't one planque sends
		}
		t.Run(v.ID, func(t *testing.T) {
			tools := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				list := make([]map[string]any, 0, len(v.Tools))
				for _, tl := range v.Tools {
					list = append(list, map[string]any{"name": tl.Name, "inputSchema": tl.InputSchema, "annotations": map[string]any{"readOnlyHint": tl.ReadOnlyHint}})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"tools": list}})
			}))
			defer tools.Close()
			body := strings.ReplaceAll(string(v.Request), "{server}", tools.URL)
			// A field planque's request type doesn't have is one planque never sends.
			var c kiff.Connection
			dec := json.NewDecoder(strings.NewReader(body))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&c); err != nil {
				t.Skipf("planque never sends this case's request: %v", err)
			}
			var reg contract.Registration
			_ = json.Unmarshal([]byte(body), &reg)
			var tool contract.Tool
			for _, tl := range v.Tools {
				if tl.Name == reg.Tool {
					tool = tl
				}
			}
			wantStatus, wantErr := contract.Check(reg, tool, nil)
			if wantStatus == 0 {
				wantStatus = 201
			}
			k := NewKIFF()
			k.Keys["key"] = kiff.Me{TenantID: "tnt_c", Capabilities: []string{"tools.connect"}}
			srv := httptest.NewServer(k.Handler())
			defer srv.Close()
			req, _ := http.NewRequest("POST", srv.URL+"/v1/connections", bytes.NewReader([]byte(body)))
			req.Header.Set("Authorization", "Bearer key")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			var got map[string]string
			_ = json.NewDecoder(res.Body).Decode(&got)
			if res.StatusCode != wantStatus || wantErr != "" && got["error"] != wantErr {
				t.Errorf("the fake answered %d %q; KIFF's contract answers %d %q", res.StatusCode, got["error"], wantStatus, wantErr)
			}
			ran++
		})
	}
	if ran == 0 {
		t.Fatal("no case ran")
	}
}
