package planque

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"testing"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/seal"
	"github.com/kiff/planque/internal/stepkey"
)

// sendShotAct sends an act that takes a picture and answers a function that
// posts that step's signed image, as the Chrome would once it's done.
func sendShotAct(t *testing.T, c *chromeRig, id string) func() int {
	t.Helper()
	ctx := context.Background()
	if err := c.s.sendChromeStep(ctx, tenant, chromeStep{Shots: true, ID: id, ChromeID: c.r.chrome, Run: "run_" + id, Grant: "grt_x", Sites: []string{"shop.example"}, Op: "act"}); err != nil {
		t.Fatal(err)
	}
	return func() int {
		img := webp(640, 10<<10)
		sum := sha256.Sum256(img)
		sig, _ := stepkey.SignBody(ctx, c.r.ext, labelScreenshot, map[string]string{"chrome_id": c.r.chrome, "step": id, "sha256": hex.EncodeToString(sum[:])})
		st, _ := c.do("POST", "/v1/extension/steps/"+id+"/screenshot", map[string]any{"chrome_id": c.r.chrome,
			"image": base64.RawURLEncoding.EncodeToString(img), "sig": sig}, nil, "")
		return st
	}
}

func managerDevice(c *chromeRig) *fakes.Phone {
	m := c.device("dev_manager")
	d := c.kiff.Devices["dev_manager"]
	d.Subject = "a_manager"
	d.Capabilities = append(d.Capabilities, capAccountSettings)
	c.kiff.Devices["dev_manager"] = d
	return m
}

// An act sent while pictures were kept, whose image arrives after its pairer
// turned them off, keeps nothing: the choice is read again as the image comes.
// Category: privacy
// Attack: a picture in flight outlives the off that deleted the others
// Refused: the image posted after the pairer's off
func TestAPictureInFlightIsNotKeptAfterItsPairersOff(t *testing.T) {
	c := newChromeRig(t)
	c.s.ChromeScreenshots = true
	c.r.connect(t, "c1")
	post := sendShotAct(t, c, "stp_inflight")
	if st, _ := c.do("PUT", "/v1/accounts/"+tenant+"/chromes/"+c.r.chrome+"/pictures", map[string]any{"keep": false}, c.phone, ""); st != 200 {
		t.Fatalf("the pairer's off: %d", st)
	}
	if st := post(); st != http.StatusNotFound {
		t.Fatalf("the image after the off: %d, want 404", st)
	}
	if shotKept(t, c.s.KV, "stp_inflight") {
		t.Fatal("a picture in flight was kept after its pairer's off")
	}
}

// The same for a manager's off of every Chrome's pictures.
// Category: privacy
// Attack: a picture in flight outlives a manager's off
// Refused: the image posted after the manager's off
func TestAPictureInFlightIsNotKeptAfterAManagersOff(t *testing.T) {
	c := newChromeRig(t)
	c.s.ChromeScreenshots = true
	c.r.connect(t, "c1")
	post := sendShotAct(t, c, "stp_inflight")
	if st, _ := c.do("PUT", "/v1/accounts/"+tenant+"/chromes/pictures", map[string]any{"off": true}, managerDevice(c), ""); st != 200 {
		t.Fatalf("a manager's off: %d", st)
	}
	if st := post(); st != http.StatusNotFound {
		t.Fatalf("the image after the off: %d, want 404", st)
	}
	if shotKept(t, c.s.KV, "stp_inflight") {
		t.Fatal("a picture in flight was kept after a manager's off")
	}
}

// offWhileSealing turns the pairer's pictures off while the image is being
// sealed: the off's delete runs between the first read and the store.
type offWhileSealing struct {
	seal.Sealer
	off func()
}

func (o offWhileSealing) Seal(ctx context.Context, p []byte, b map[string]string) ([]byte, error) {
	o.off()
	return o.Sealer.Seal(ctx, p, b)
}

// An off that lands while the image is sealed, after the first read of the
// choice, still keeps nothing: the choice is read again once it's stored.
// Category: privacy
// Attack: an off's delete runs before the image it didn't see is stored
// Refused: the image stored after the off's delete
func TestAnOffDuringTheStoreTakesThePictureBack(t *testing.T) {
	c := newChromeRig(t)
	c.s.ChromeScreenshots = true
	c.r.connect(t, "c1")
	post := sendShotAct(t, c, "stp_race")
	c.s.Sealer = offWhileSealing{Sealer: c.s.Sealer, off: func() {
		if st, _ := c.do("PUT", "/v1/accounts/"+tenant+"/chromes/"+c.r.chrome+"/pictures", map[string]any{"keep": false}, c.phone, ""); st != 200 {
			t.Errorf("the pairer's off: %d", st)
		}
	}}
	if st := post(); st != http.StatusNotFound {
		t.Fatalf("the image stored after the off: %d, want 404", st)
	}
	if shotKept(t, c.s.KV, "stp_race") {
		t.Fatal("a picture stored as its pairer turned pictures off was kept")
	}
}
