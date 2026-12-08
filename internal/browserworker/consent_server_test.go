package browserworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// wallWorker starts sessions whose every step meets a consent banner.
type wallWorker struct{ wall string }

func (w wallWorker) Start(context.Context, browser.Start) (browser.Session, error) {
	return &wallSession{wall: w.wall}, nil
}

type wallSession struct {
	browser.Session
	wall string
}

func (s *wallSession) Do(context.Context, browser.Step) (browser.Page, error) {
	return browser.Page{}, browser.StepRefusal(browser.CodeConsentWall, s.wall)
}

func (s *wallSession) Close(context.Context) ([]byte, error) { return nil, nil }

// The worker's answer to a step that met a consent banner is a 409 carrying
// both the code and the banner's name, masked: planque says the name to the
// taf inside the page-words fence, so the worker must send it.
func TestTheWorkersConsentWallAnswerCarriesTheBannersName(t *testing.T) {
	sum := sha256.Sum256([]byte("worker-key"))
	srv := &Server{Local: wallWorker{wall: "Cookies for card 4111 1111 1111 1111"}, KeySHA256: hex.EncodeToString(sum[:]), Idle: time.Minute}
	api := httptest.NewServer(srv.Handler())
	defer api.Close()
	defer srv.Shutdown(context.Background())
	post := func(path, body string) (int, map[string]any) {
		req, _ := http.NewRequest(http.MethodPost, api.URL+path, strings.NewReader(body))
		req.Header.Set(browser.KeyHeader, "worker-key")
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	st, started := post("/sessions", `{"grant":"grt_x"}`)
	id, _ := started["session"].(string)
	if st != http.StatusCreated || id == "" {
		t.Fatalf("start: %d %v", st, started)
	}
	st, out := post("/sessions/"+id+"/step", `{"step":{"click":"c1"}}`)
	if st != http.StatusConflict || out["error"] != browser.CodeConsentWall {
		t.Fatalf("the step: %d %v", st, out)
	}
	wall, _ := out["wall"].(string)
	if !strings.HasPrefix(wall, "Cookies for card") || strings.Contains(wall, "4111") {
		t.Fatalf("the answer's banner name is %q", wall)
	}
}
