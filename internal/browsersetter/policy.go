package browsersetter

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// The deploy's read-back of the roles around the pool (deploy/browsersetter/aws.sh, plan and up): the setter's role
// holds exactly its five grants and no other ECS action; planque's role holds no ECS action on the worker (only the
// pay task's RunTask, which deploy/pay grants); the worker's task role, if it has one, holds no ECS action at all.
// docs/browser-scale-out.md, section 2: "The deploy's plan reads back the setter's, planque's and the worker's
// policies and refuses any other ECS action."

// Pool names the resources the setter's grants are bound to.
type Pool struct {
	Region, Account, Cluster, Service, Table string
	// Function is the setter's own function name: its logs are its log group's only.
	Function string
	// Pay is the pay task's name, its definition family and cluster (deploy/pay): planque's one ECS grant.
	Pay string
}

func (p Pool) payTaskDefsARN() string {
	return fmt.Sprintf("arn:aws:ecs:%s:%s:task-definition/%s:*", p.Region, p.Account, p.Pay)
}
func (p Pool) payClusterARN() string {
	return fmt.Sprintf("arn:aws:ecs:%s:%s:cluster/%s", p.Region, p.Account, p.Pay)
}

func (p Pool) logsARN() string {
	return fmt.Sprintf("arn:aws:logs:%s:%s:log-group:/aws/lambda/%s:*", p.Region, p.Account, p.Function)
}

func (p Pool) clusterARN() string {
	return fmt.Sprintf("arn:aws:ecs:%s:%s:cluster/%s", p.Region, p.Account, p.Cluster)
}
func (p Pool) serviceARN() string {
	return fmt.Sprintf("arn:aws:ecs:%s:%s:service/%s/%s", p.Region, p.Account, p.Cluster, p.Service)
}
func (p Pool) tasksARN() string {
	return fmt.Sprintf("arn:aws:ecs:%s:%s:task/%s/*", p.Region, p.Account, p.Cluster)
}
func (p Pool) tableARN() string {
	return fmt.Sprintf("arn:aws:dynamodb:%s:%s:table/%s", p.Region, p.Account, p.Table)
}

type statement struct {
	Effect    string
	Action    any
	NotAction any
	Resource  any
	Condition map[string]map[string]any
}

type document struct {
	Statement any
}

func strs(v any) []string {
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// statements reads a policy document: one statement or a list.
func statements(doc []byte) ([]statement, error) {
	var d document
	if err := json.Unmarshal(doc, &d); err != nil {
		return nil, fmt.Errorf("a policy that isn't JSON: %w", err)
	}
	raw, _ := json.Marshal(d.Statement)
	var list []statement
	if err := json.Unmarshal(raw, &list); err != nil {
		var one statement
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, fmt.Errorf("a policy with no statement list")
		}
		list = []statement{one}
	}
	return list, nil
}

// touchesECS reports whether an allowed action could be an ECS one: any action whose service part, read as IAM
// reads it (* any run of characters, ? one), can be "ecs" (ecs:…, ?cs:…, *s:…, *:…, ec?:…, *), or any NotAction
// (which allows everything it doesn't name).
func touchesECS(s statement) bool {
	if s.NotAction != nil {
		return true
	}
	for _, a := range strs(s.Action) {
		if isECS(a) {
			return true
		}
	}
	return false
}

// isECS reports whether action a can name an ECS action.
func isECS(a string) bool {
	service, _, ok := strings.Cut(strings.ToLower(a), ":")
	if !ok {
		// "*" alone is every action; anything else with no service names none.
		return strings.Contains(service, "*")
	}
	return globMatch(service, "ecs")
}

// globMatch is IAM's wildcard match of pattern against s: * any run of characters, ? exactly one.
func globMatch(pattern, s string) bool {
	if pattern == "" {
		return s == ""
	}
	switch pattern[0] {
	case '*':
		for i := 0; i <= len(s); i++ {
			if globMatch(pattern[1:], s[i:]) {
				return true
			}
		}
		return false
	case '?':
		return s != "" && globMatch(pattern[1:], s[1:])
	}
	return s != "" && pattern[0] == s[0] && globMatch(pattern[1:], s[1:])
}

// CheckSetterRole refuses the setter's role policies unless every allowed action is one of its grants, each bound
// as the setter needs it and no wider.
func CheckSetterRole(p Pool, docs ...[]byte) error {
	want := map[string]func(statement) error{
		"ecs:updateservice": func(s statement) error {
			return only(s, p.serviceARN())
		},
		"ecs:updatetaskprotection": func(s statement) error { return only(s, p.tasksARN()) },
		"ecs:describetasks":        func(s statement) error { return only(s, p.tasksARN()) },
		"ecs:listtasks": func(s statement) error {
			if err := only(s, "*"); err != nil {
				return err
			}
			if c := strs(s.Condition["ArnEquals"]["ecs:cluster"]); len(c) != 1 || c[0] != p.clusterARN() {
				return fmt.Errorf("ecs:ListTasks isn't bound to the worker's cluster (ArnEquals ecs:cluster)")
			}
			return nil
		},
		"dynamodb:getitem": func(s statement) error {
			if err := only(s, p.tableARN()); err != nil {
				return err
			}
			if k := strs(s.Condition["ForAllValues:StringEquals"]["dynamodb:LeadingKeys"]); len(k) != 1 || k[0] != "BROWSERPOOL" {
				return fmt.Errorf("dynamodb:GetItem isn't bound to the pool's key (ForAllValues:StringEquals dynamodb:LeadingKeys BROWSERPOOL)")
			}
			return nil
		},
		"logs:createloggroup":  func(s statement) error { return only(s, p.logsARN()) },
		"logs:createlogstream": func(s statement) error { return only(s, p.logsARN()) },
		"logs:putlogevents":    func(s statement) error { return only(s, p.logsARN()) },
	}
	for _, doc := range docs {
		list, err := statements(doc)
		if err != nil {
			return err
		}
		for _, s := range list {
			if s.Effect != "Allow" {
				continue
			}
			if s.NotAction != nil {
				return fmt.Errorf("the setter's role allows a NotAction")
			}
			for _, a := range strs(s.Action) {
				check, ok := want[strings.ToLower(a)]
				if !ok {
					return fmt.Errorf("the setter's role allows %s, which isn't one of its grants", a)
				}
				if err := check(s); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// only refuses a statement whose resources aren't exactly r.
func only(s statement, r string) error {
	if got := strs(s.Resource); !slices.Equal(got, []string{r}) {
		return fmt.Errorf("%v is granted on %v, not only %s", strs(s.Action), got, r)
	}
	return nil
}

// CheckPlanqueRole refuses planque's role policies if any allows an ECS action other than the pay task's RunTask,
// and that only on the pay task's own definition family in the pay cluster: planque never calls ECS on the worker,
// it may only invoke the setter, and a RunTask wider than the pay task's could start the worker's task outside its
// service, where neither the clamp nor the alarm sees it.
func CheckPlanqueRole(p Pool, docs ...[]byte) error {
	for _, doc := range docs {
		list, err := statements(doc)
		if err != nil {
			return err
		}
		for _, s := range list {
			if s.Effect != "Allow" || !touchesECS(s) {
				continue
			}
			for _, a := range strs(s.Action) {
				// The pay task's RunTask, named exactly; anything else that can
				// be an ECS action, a wildcard included, is refused.
				if a == "ecs:RunTask" {
					if err := only(s, p.payTaskDefsARN()); err != nil {
						return fmt.Errorf("planque's ecs:RunTask: %w", err)
					}
					if c := strs(s.Condition["ArnEquals"]["ecs:cluster"]); len(c) != 1 || c[0] != p.payClusterARN() {
						return fmt.Errorf("planque's ecs:RunTask isn't bound to the pay cluster (ArnEquals ecs:cluster)")
					}
					continue
				}
				if isECS(a) {
					return fmt.Errorf("planque's role allows %s: it may only invoke the setter", a)
				}
			}
			if s.NotAction != nil {
				return fmt.Errorf("planque's role allows a NotAction, which covers ECS")
			}
		}
	}
	return nil
}

// CheckWorkerRole refuses the worker's task role policies if any allows an ECS action: anything its role can do is
// reachable from a page, and task protection set off could stop another account's session.
func CheckWorkerRole(docs ...[]byte) error {
	for _, doc := range docs {
		list, err := statements(doc)
		if err != nil {
			return err
		}
		for _, s := range list {
			if s.Effect == "Allow" && touchesECS(s) {
				return fmt.Errorf("the worker's task role allows %v: it may hold no ECS action", strs(s.Action))
			}
		}
	}
	return nil
}
