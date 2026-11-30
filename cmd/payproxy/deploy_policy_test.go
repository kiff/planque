package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// The deploy's endpoint check answers what it should: the policy up sets,
// as AWS may hand it back, is the same; AWS's default full-access policy,
// another account's, one with a statement or key more, or none at all
// differs. So check never says the endpoints are bound when they aren't,
// and up never leaves the default in place.
func TestPayDeployComparesEndpointPoliciesAsPolicies(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/pay/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	fn := regexp.MustCompile(`(?ms)^endpoint_policy\(\) \{.*?^\}`).FindString(s)
	same := regexp.MustCompile(`(?ms)^POLICY_SAME='(.*?)'$`).FindStringSubmatch(s)
	if fn == "" || same == nil {
		t.Fatal("endpoint_policy or POLICY_SAME missing from the deploy")
	}
	const account = "111122223333"
	out, err := exec.Command("bash", "-c", fn+"\nACCOUNT="+account+"; endpoint_policy ecr.api").Output()
	if err != nil {
		t.Fatalf("endpoint_policy: %v", err)
	}
	want := strings.TrimSpace(string(out))
	var policy map[string]any
	if err := json.Unmarshal([]byte(want), &policy); err != nil {
		t.Fatalf("endpoint_policy isn't JSON: %v\n%s", err, want)
	}
	// What AWS may hand back: re-spaced, statements reversed, "*" as
	// {"AWS": "*"}, lone values as lists, each statement with a Sid.
	var reshaped map[string]any
	_ = json.Unmarshal([]byte(want), &reshaped)
	st := reshaped["Statement"].([]any)
	st[0], st[1] = st[1], st[0]
	for _, x := range st {
		m := x.(map[string]any)
		m["Principal"] = map[string]any{"AWS": "*"}
		m["Action"] = []any{m["Action"]}
		m["Sid"] = "s"
		for _, kv := range m["Condition"].(map[string]any) {
			for k, v := range kv.(map[string]any) {
				kv.(map[string]any)[k] = []any{v}
			}
		}
	}
	shaped, _ := json.MarshalIndent(reshaped, "", "    ")
	extra := strings.Replace(want, `]}`, `,{"Effect":"Allow","Principal":"*","Action":"logs:*","Resource":"*"}]}`, 1)
	cases := []struct {
		name, have string
		same       bool
	}{
		{"as sent", want, true},
		{"as AWS may hand it back", string(shaped), true},
		{"AWS's default", `{"Version":"2008-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"*","Resource":"*"}]}`, false},
		{"another account", strings.ReplaceAll(want, account, "999988887777"), false},
		{"resource account dropped", strings.Replace(want, `,"aws:ResourceAccount":"`+account+`"`, "", 1), false},
		{"a statement more", extra, false},
		{"a key more", strings.Replace(want, `"Effect":"Allow",`, `"Effect":"Allow","NotAction":"x",`, 1), false},
		{"empty", "", false},
		{"none", "None", false},
	}
	for _, c := range cases {
		if c.have == want && c.name != "as sent" {
			t.Fatalf("%s: the case didn't change the policy", c.name)
		}
		cmd := exec.Command("python3", "-c", same[1], want)
		cmd.Stdin = strings.NewReader(c.have)
		err := cmd.Run()
		if _, exit := err.(*exec.ExitError); err != nil && !exit {
			t.Fatalf("python3: %v", err)
		}
		if got := err == nil; got != c.same {
			t.Errorf("%s: same = %v, want %v", c.name, got, c.same)
		}
	}
}
