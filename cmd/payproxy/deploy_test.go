package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The pay deploy keeps its bounds: nothing deleted, the tasks with no public
// address and no route out, the task's group out to the proxy and the
// endpoints only, the firewall failing closed with everything else
// NXDOMAIN, the proxy's group out on 443 only, and the task killed at 300 s.
func TestPayDeployKeepsItsBounds(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/pay/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if m := regexp.MustCompile(`\b(delete-|deregister-|--force\b|terminate-|disassociate-)\S*`).FindString(s); m != "" {
		t.Errorf("the pay deploy removes something: %s", m)
	}
	fn := func(name string) string {
		v := regexp.MustCompile(`(?ms)^` + name + `\(\) \{.*?^\}`).FindString(s)
		if v == "" {
			t.Fatalf("function %s missing", name)
		}
		return v
	}
	groups := fn("groups")
	taskOut := regexp.MustCompile(`(?s)authorize-security-group-egress --group-id "\$SG_T".*?>/dev/null`).FindString(groups)
	if taskOut == "" || strings.Contains(taskOut, "0.0.0.0/0") || !strings.Contains(taskOut, "GroupId=$SG_X") || !strings.Contains(taskOut, "GroupId=$SG_E") {
		t.Errorf("the task's way out: %s", taskOut)
	}
	if strings.Contains(groups, `authorize-security-group-ingress --group-id "$SG_T"`) {
		t.Error("the task takes connections")
	}
	proxyOut := regexp.MustCompile(`(?s)authorize-security-group-egress --group-id "\$SG_X".*?>/dev/null`).FindString(groups)
	if !strings.Contains(proxyOut, "FromPort=443,ToPort=443") || strings.Count(proxyOut, "IpProtocol") != 1 {
		t.Errorf("the proxy's way out: %s", proxyOut)
	}
	network := fn("network")
	if regexp.MustCompile(`create-route --route-table-id "\$RT_PRIV"`).MatchString(network) {
		t.Error("the tasks' subnet has a route out")
	}
	fw := fn("firewall")
	for _, want := range []string{"--firewall-fail-open DISABLED", "--action BLOCK --block-response NXDOMAIN", "--domains '*'", "--action ALLOW"} {
		if !strings.Contains(fw, want) {
			t.Errorf("the firewall lacks %s", want)
		}
	}
	if !strings.Contains(fn("check"), "assignPublicIp=DISABLED") {
		t.Error("the check's task gets a public address")
	}
	if !strings.Contains(fn("task"), `"PAY_PROXY":proxy,"HTTPS_PROXY":"http://"+proxy`) {
		t.Error("the pay task isn't sent through the proxy")
	}
	// A role that may Invoke planque directly could hand it any event,
	// any caller in it: Invoke holds only through the function URL.
	roles := fn("roles")
	if n := strings.Count(roles, `lambda:InvokeFunction\"`); n != 2 || strings.Count(roles, `lambda:InvokedViaFunctionUrl\":\"true\"`) != n {
		t.Errorf("Invoke without the function URL condition (%d grants)", n)
	}
	if !strings.Contains(fn("payurl"), "get-policy --function-name \"$FN\" --qualifier pay") {
		t.Error("the deploy doesn't check the pay alias has no resource policy")
	}
	img, err := os.ReadFile("../../deploy/pay/Dockerfile.task")
	if err != nil || !strings.Contains(string(img), `"/usr/bin/timeout", "-s", "KILL", "300"`) {
		t.Errorf("the task image's hard lifetime: %v", err)
	}
}
