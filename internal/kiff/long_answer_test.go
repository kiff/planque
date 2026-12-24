package kiff

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// An account with many apps has a list of connected tools longer than a megabyte: every name is read, since one that's
// missed is a name planque would give twice. An answer past what is read says so, and never answers with a part of itself.
func TestALongListOfToolsIsReadWholeOrSaidTooLong(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer srv.Close()
	c := &Client{Gateway: srv.URL}
	list := func(tools, schema int) {
		type tool struct {
			Name   string `json:"name"`
			Schema string `json:"schema"`
		}
		all := make([]tool, tools)
		for i := range all {
			all[i] = tool{Name: "t" + strings.Repeat("x", i%7), Schema: strings.Repeat("s", schema)}
		}
		all[tools-1].Name = "the_last"
		body, _ = json.Marshal(map[string]any{"connections": all})
	}
	list(1500, 2000) // about 3 MB
	names, err := c.Connections(context.Background(), "k")
	if err != nil || len(names) != 1500 || names[1499] != "the_last" {
		t.Fatalf("%d names, %v", len(names), err)
	}
	list(10, 1<<20) // past what is read
	if names, err := c.Connections(context.Background(), "k"); !errors.Is(err, ErrAnswerTooLong) || names != nil {
		t.Errorf("%d names, %v", len(names), err)
	}
}

// A change KIFF took, whose reply breaks off, went through: said as failed, it would be made a second time. An answer that is
// read, broken off, is no answer.
func TestAReplyThatBreaksOffDoesntUndoWhatKIFFTook(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "500")
		w.Write([]byte(`{"connections":[{"name":"a"}]}`))
	}))
	defer srv.Close()
	c := &Client{Gateway: srv.URL}
	if err := c.Connect(context.Background(), "k", Connection{}); err != nil {
		t.Errorf("a tool KIFF connected is said to have failed: %v", err)
	}
	if names, err := c.Connections(context.Background(), "k"); err == nil {
		t.Errorf("half an answer was read as the whole: %v", names)
	}
}
