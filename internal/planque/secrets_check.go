package planque

import (
	"context"
	"log/slog"
	"slices"
)

// checkSecrets is the hourly sweep's read-only check of the secrets planque's
// settings name (Server.Secrets): each one that can't be read now is logged
// as an alert by its setting's name, never its value. A deleted secret a
// setting still names shows here within the hour, instead of stopping the
// next deploy (deploy/aws.sh). It changes nothing, and answers how many
// it logged.
func (s *Server) checkSecrets(ctx context.Context) int {
	names := make([]string, 0, len(s.Secrets))
	for name := range s.Secrets {
		names = append(names, name)
	}
	slices.Sort(names)
	alerts := 0
	for _, name := range names {
		if err := s.Secrets[name](ctx); err != nil {
			s.log().ErrorContext(ctx, "secret alert: a setting names a secret that can't be read", slog.String("setting", name))
			alerts++
		}
	}
	return alerts
}
