package browser

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// Why a site refused a taf's browser, shared with the owner's Chrome: kiff/tafs
// vectors/page-refused.json, vendored byte for byte. The extension reads the
// same file, so a page one browser calls refused and the other doesn't fails
// one of the two suites.
const (
	refusedVectorPath = "testdata/page-refused.json"
	// refusedVectorSHA256 is the vendored file's hash: a copy edited here, not
	// taken again from kiff/tafs, fails.
	refusedVectorSHA256 = "6187281c8a25ec814b32e53945320d0d2dba05b3df98334993bc4021f0eef44d"
)

// refusedVectorCase is one page of the vector, as its browser saw it.
type refusedVectorCase struct {
	Name string `json:"name"`
	Page struct {
		Status int      `json:"status"`
		Loads  []string `json:"loads"`
		Empty  bool     `json:"empty"`
	} `json:"page"`
	Expect struct {
		Refused string `json:"refused"`
	} `json:"expect"`
}

type refusedVector struct {
	Hosts struct {
		Captcha  []string `json:"captcha"`
		BotCheck []string `json:"bot_check"`
	} `json:"hosts"`
	Paths   []struct{ Host, Path, Why string } `json:"paths"`
	Passive []struct{ Host, Path string }      `json:"passive_paths"`
	Cases   []refusedVectorCase                `json:"cases"`
}

func readRefusedVector(t *testing.T) refusedVector {
	t.Helper()
	raw, err := os.ReadFile(refusedVectorPath)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != refusedVectorSHA256 {
		t.Fatalf("%s isn't the vendored copy (sha256 %x): take it again from kiff/tafs and update the hash", refusedVectorPath, sum)
	}
	var v refusedVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Cases) == 0 {
		t.Fatal("no cases")
	}
	return v
}

// planque's challenge lists are the vector's, entry for entry, so a host or
// path one browser knows the other knows too.
func TestTheChallengeListsAreTheVectors(t *testing.T) {
	v := readRefusedVector(t)
	if !slices.Equal(captchaHosts, v.Hosts.Captcha) || !slices.Equal(botCheckHosts, v.Hosts.BotCheck) {
		t.Errorf("challenge hosts differ from the vector:\ncaptcha %v\n   want %v\nbot_check %v\n     want %v", captchaHosts, v.Hosts.Captcha, botCheckHosts, v.Hosts.BotCheck)
	}
	if len(challengePaths) != len(v.Paths) {
		t.Fatalf("%d challenge paths, the vector has %d", len(challengePaths), len(v.Paths))
	}
	for i, p := range v.Paths {
		if c := challengePaths[i]; c.host != p.Host || c.path != p.Path || c.why != p.Why {
			t.Errorf("challenge path %d: %+v, the vector's %+v", i, c, p)
		}
	}
	if len(passivePaths) != len(v.Passive) {
		t.Fatalf("%d passive paths, the vector has %d", len(passivePaths), len(v.Passive))
	}
	for i, p := range v.Passive {
		if c := passivePaths[i]; c.host != p.Host || c.path != p.Path {
			t.Errorf("passive path %d: %+v, the vector's %+v", i, c, p)
		}
	}
}

// Each page of the vector is refused as it says: the first challenge host,
// then the first challenge path, then a denied status, then an empty 2xx.
func TestARefusalIsReadAsTheVectorSays(t *testing.T) {
	for _, c := range readRefusedVector(t).Cases {
		if got := RefusedOf(c.Page.Status, c.Page.Loads, c.Page.Empty); got != c.Expect.Refused {
			t.Errorf("%s: %q, want %q", c.Name, got, c.Expect.Refused)
		}
	}
}
