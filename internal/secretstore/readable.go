package secretstore

import "context"

// Readable checks that reference names a secret this function can read now:
// one GetSecretValue, its value dropped unread. It's for the hourly sweep's
// drift check, so a setting that names a deleted secret shows within the
// hour rather than at the next deploy.
func Readable(api JSONAPI, reference string) func(context.Context) error {
	return func(ctx context.Context) error {
		var out struct {
			Text   string `json:"SecretString"`
			Binary []byte `json:"SecretBinary"`
		}
		err := api.Do(ctx, "GetSecretValue", map[string]string{"SecretId": reference, "VersionStage": "AWSCURRENT"}, &out)
		clear(out.Binary)
		out.Text = ""
		return err
	}
}
