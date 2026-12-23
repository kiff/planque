package openapi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// nestedDesc is a payment and a list in Stripe's published description's own shape: each nested field of a form, and each
// nested query parameter, says it's written as a deepObject. shipping says nothing, and labels says another way.
const nestedDesc = `{
 "openapi": "3.0.0",
 "info": {"title": "Pay API"},
 "servers": [{"url": "https://pay.example"}],
 "security": [{"key": []}],
 "components": {"securitySchemes": {"key": {"type": "http", "scheme": "bearer"}}},
 "paths": {"/v1/payments": {
  "post": {"operationId": "PostPayments", "requestBody": {"required": true, "content": {"application/x-www-form-urlencoded": {
   "encoding": {"methods": {"explode": true, "style": "deepObject"}, "expand": {"explode": true, "style": "deepObject"}, "lines": {"explode": true, "style": "deepObject"},
    "off_session": {"explode": true, "style": "deepObject"}, "labels": {"style": "form"}},
   "schema": {"type": "object", "required": ["amount"], "properties": {"amount": {"type": "integer"}, "ids[]": {"type": "string"}, "tags": {"type": "array", "items": {"type": "string"}},
    "methods": {"type": "object", "properties": {"enabled": {"type": "boolean"}, "allow_redirects": {"type": "string"}}},
    "off_session": {"anyOf": [{"type": "boolean"}, {"type": "string"}]}, "expand": {"type": "array", "items": {"type": "string"}},
    "lines": {"type": "array", "items": {"type": "object"}}, "shipping": {"type": "object"}, "labels": {"type": "object"}}}}}}},
  "get": {"operationId": "GetPayments", "parameters": [
   {"name": "created", "in": "query", "style": "deepObject", "explode": true, "schema": {"type": "object"}},
   {"name": "filter", "in": "query", "schema": {"type": "object"}}, {"name": "limit", "in": "query", "schema": {"type": "integer"}}]}
 }}
}`

type object = map[string]any

// A plumber asks for a deposit of €120. Before, planque had no way to write a field inside another in a form, so a payment
// with one fixed was refused at any amount, and never reached the app. Now it's written as the app's own description says.
func TestANestedFieldIsWrittenAsTheDescriptionSays(t *testing.T) {
	s := parse(t, nestedDesc, Auth{In: "header", Name: "Authorization", Prefix: "Bearer "})
	pay, look := op(t, s, "PostPayments"), op(t, s, "GetPayments")
	for name, c := range map[string]struct {
		op   Operation
		args object
		want string // what's sent, or
		says string // why it's refused
	}{
		"a payment's own way to be paid": {op: pay, args: object{"amount": json.Number("12000"), "methods": object{"enabled": true, "allow_redirects": "never"}},
			want: "amount=12000&methods[allow_redirects]=never&methods[enabled]=true"},
		"a list, by its places":                          {op: pay, args: object{"expand": []any{"charge", "customer"}}, want: "expand[0]=charge&expand[1]=customer"},
		"rows, each with its own fields":                 {op: pay, args: object{"lines": []any{object{"price": "p1", "tax": []any{"t1"}}, object{"price": "p2"}}}, want: "lines[0][price]=p1&lines[0][tax][0]=t1&lines[1][price]=p2"},
		"one that may be nested, and isn't":              {op: pay, args: object{"off_session": true}, want: "off_session=true"},
		"a list the description says nothing of":         {op: pay, args: object{"tags": []any{"a", "b"}}, want: "tags=a&tags=b"},
		"a name with a bracket that's listed":            {op: pay, args: object{"ids[]": "a"}, want: "ids[]=a"},
		"nothing in it":                                  {op: pay, args: object{"amount": json.Number("1"), "methods": object{"enabled": nil}}, want: "amount=1"},
		"nested, and not said how":                       {op: pay, args: object{"shipping": object{"city": "Lyon"}}, says: "shipping must be a string"},
		"nested, and said another way":                   {op: pay, args: object{"labels": object{"a": "b"}}, says: "labels must be a string"},
		"a name that would be another field's":           {op: pay, args: object{"methods": object{"x][enabled": "true"}}, says: "can't be named"},
		"a name that's empty":                            {op: pay, args: object{"methods": object{"": "true"}}, says: "can't be named"},
		"the same field, said twice":                     {op: pay, args: object{"methods": object{"enabled": true}, "methods[enabled]": "false"}, says: "methods[enabled] isn't one of its arguments"},
		"another argument's field, by a name of its own": {op: pay, args: object{"amount": json.Number("1"), "methods[enabled]": "true"}, says: "methods[enabled] isn't one of its arguments"},
		"a date to look from":                            {op: look, args: object{"created": object{"gte": json.Number("1766")}, "limit": json.Number("3")}, want: "created[gte]=1766&limit=3"},
		"a nested look the description is mum on":        {op: look, args: object{"filter": object{"a": "b"}}, says: "filter must be a string"},
	} {
		_, target, body, err := c.op.Request("https://pay.example", c.args)
		if c.says != "" {
			if !errors.Is(err, ErrArguments) || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		sent := string(body)
		if c.op.ReadOnly {
			_, sent, _ = strings.Cut(target, "?")
		}
		if sent = strings.NewReplacer("%5B", "[", "%5D", "]").Replace(sent); err != nil || sent != c.want {
			t.Errorf("%s: sent %q, %v", name, sent, err)
		}
	}
}
