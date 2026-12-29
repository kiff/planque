package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// When a vendor refuses a refresh, planque's log says what the vendor said of it, in plain words, beside the connection and
// the one whose sign-in it rests on; a connection's steps name that one too. So a sign-in's end is read from the log alone.
func TestARefusedRefreshIsLoggedWithTheVendorsWords(t *testing.T) {
	e := newEnv(t)
	var l bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&l, nil))
	g := e.connect()
	ctx := context.Background()
	tok, it, _ := e.s.openToken(ctx, g)
	tok.Expiry = time.Now().Add(-time.Second)
	_ = e.s.storeToken(ctx, g, tok, &it.Ver)
	e.vendor.SignOut()
	if _, err := e.kiff.Call(ctx, "k_taf", "list_charges", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	var found map[string]any
	for _, line := range strings.Split(l.String(), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["msg"] == "refresh refused" {
			found = m
		}
	}
	if found == nil || found["grant"] != g.ID || found["why"] != "The refresh token […] is no longer valid" {
		t.Fatalf("the refused refresh's line: %v", found)
	}
	if tok.Refresh != "" && strings.Contains(l.String(), tok.Refresh) {
		t.Fatal("the refused token stands in the log")
	}
}

// A connection's step line names the connection whose sign-in it reuses.
func TestAStepNamesTheSignInItRestsOn(t *testing.T) {
	e := newEnv(t)
	var l bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&l, nil))
	g := &Grant{ID: "grt_reuses", Tenant: tenant, Status: StatusPending, TokenOf: "grt_signed_in", Request: Request{Server: "https://vendor.example/mcp"}}
	e.s.logStage(context.Background(), g)
	var m map[string]any
	if json.Unmarshal(bytes.TrimSpace(l.Bytes()), &m) != nil || m["msg"] != "grant step" || m["uses"] != "grt_signed_in" {
		t.Fatalf("the step line: %s", l.String())
	}
}
