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
	// A task holding another account's keys could write out through a VPC
	// endpoint left at its default full-access policy: each one is made
	// and kept on a policy for this account's callers on this account's
	// resources, and check won't run the task without it.
	pol := fn("endpoint_policy")
	if strings.Count(pol, `aws:PrincipalAccount\":\"$ACCOUNT\"`) != 2 || strings.Count(pol, `aws:ResourceAccount\":\"$ACCOUNT\"`) != 1 ||
		strings.Contains(pol, "Deny") || !strings.Contains(pol, "ecr:GetAuthorizationToken") {
		t.Errorf("the endpoints' policy: %s", pol)
	}
	eps := fn("endpoints")
	if strings.Count(eps, `--policy-document "$(endpoint_policy "$e")"`) != 2 ||
		!regexp.MustCompile(`create-vpc-endpoint [^\n]*--vpc-endpoint-type Interface [^\n]*\\\n[^\n]*--policy-document "\$\(endpoint_policy "\$e"\)"`).MatchString(eps) ||
		!regexp.MustCompile(`modify-vpc-endpoint [^\n]*--policy-document "\$\(endpoint_policy "\$e"\)"`).MatchString(eps) {
		t.Errorf("an interface endpoint made or kept without its policy: %s", eps)
	}
	if !strings.Contains(fn("check"), `endpoint_bound "$id" "$e" || {`) {
		t.Error("check runs the task without the endpoints' policies")
	}
	if !strings.Contains(fn("payurl"), "get-policy --function-name \"$FN\" --qualifier pay") {
		t.Error("the deploy doesn't check the pay alias has no resource policy")
	}
	img, err := os.ReadFile("../../deploy/pay/Dockerfile.task")
	if err != nil || !strings.Contains(string(img), `"/usr/bin/timeout", "-s", "KILL", "300"`) {
		t.Errorf("the task image's hard lifetime: %v", err)
	}
}
