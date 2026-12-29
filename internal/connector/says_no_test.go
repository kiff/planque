package connector

import "testing"

// An app's own status and error code are read where its error says them, in JSON, and never guessed from its words.
func TestAnAppsNoIsReadFromItsError(t *testing.T) {
	const key = "k_of_a_person"
	for in, want := range map[string]struct {
		status int
		code   string
	}{
		`{"error":{"code":"ErrorAccessDenied","message":"Access is denied. Check credentials and try again."}}`: {0, "ErrorAccessDenied"},
		`"{\"error\":{\"code\":\"ErrorAccessDenied\",\"message\":\"no\"}}"`:                                     {0, "ErrorAccessDenied"},
		`{"error":{"code":400,"message":"Precondition check failed.","status":"FAILED_PRECONDITION"}}`:          {400, "FAILED_PRECONDITION"},
		`{"error":{"type":"invalid_request_error","code":"resource_missing","param":"customer"}}`:               {0, "resource_missing"},
		`{"ok":false,"error":"channel_not_found"}`:                                                              {0, "channel_not_found"},
		`{"errors":[{"status":404,"code":"NOT_FOUND"}]}`:                                                        {404, "NOT_FOUND"},
		`{"status_code":403,"http_error":"Forbidden"}`:                                                          {403, ""},
		// Not an error's: a record's status, a sentence, a number that's no status, and what isn't JSON.
		`{"status":"open","type":"invoice","message":"no"}`: {0, ""},
		`{"error":"No event of Ana's on the 9th"}`:          {0, ""},
		`{"error":{"code":-32602}}`:                         {0, ""},
		`{"error":{"code":200}}`:                            {0, ""},
		`Bad request: 400`:                                  {0, ""},
		``:                                                  {0, ""},
		// Never a key, the person's or one of a key's shape.
		`{"error":{"code":"` + key + `"}}`:                  {0, ""},
		`{"error":{"code":"sk_test_abcdef0123456789abcd"}}`: {0, ""},
	} {
		if status, code := SaysNo([]byte(in), key); status != want.status || code != want.code {
			t.Errorf("%s: %d %q", in, status, code)
		}
	}
}
