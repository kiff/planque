package browserworker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// TestMain starts the tests once the machine opens a page as fast as it will. A machine that has just started can be busy for
// a minute or two, and a browser then takes many times longer: whichever test came first ran out of its own time, for nothing
// it tests.
func TestMain(m *testing.M) {
	if _, err := chromePath(""); err == nil {
		waitForTheBrowser()
	}
	os.Exit(m.Run())
}

// waitForTheBrowser opens a page in a new browser until three in a row take no longer than usual. It gives up after three
// minutes, or at once when no browser opens at all: the tests then say what's wrong.
func waitForTheBrowser() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<title>Ready</title>") }))
	defer srv.Close()
	const usual = 4 * time.Second
	began := time.Now()
	for quick := 0; quick < 3 && time.Since(began) < 3*time.Minute; {
		at := time.Now()
		err := openOnce(srv.URL)
		took := time.Since(at)
		switch {
		case took >= usual:
			quick = 0
		case err != nil:
			fmt.Printf("no browser opened a page: %v\n", err)
			return
		default:
			quick++
		}
	}
	fmt.Printf("the browser was ready after %s\n", time.Since(began).Round(time.Second))
}

func openOnce(u string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	w := &Local{Options: Options{AllowLocal: true, NavigateWait: time.Minute}}
	sess, err := w.Start(ctx, browser.Start{Grant: "grt_test"})
	if err != nil {
		return err
	}
	defer sess.Close(ctx)
	_, err = sess.Open(ctx, u)
	return err
}
