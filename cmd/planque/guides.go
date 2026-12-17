package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/appconfig"
	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/connector/composio"
	"github.com/kiff/planque/internal/egress"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/planque"
	"github.com/kiff/planque/internal/secretstore"
)

// guidesFirst are the apps whose guides come first: what Explore shows and
// what people connect first. Every other app follows, alphabetically.
var guidesFirst = []string{"gmail", "googlesheets", "stripe", "github", "linkedin", "qonto",
	"googlecalendar", "googledrive", "googledocs", "outlook", "slack", "notion", "hubspot", "shopify", "calendly", "trello", "asana", "airtable"}

var guideSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// guides writes every app's generated guide part, and the app list in
// batches: `planque guides -out deploy/guides`. It reads the managed apps
// with Composio's key as the server reads it (PLANQUE_SECRET's
// composio_api_key, else PLANQUE_COMPOSIO_SECRET), each tool's read-only
// mark from KIFF's classes (signed as the server signs them, KIFF_GATEWAY), and the
// reviewed entries from -catalog. Nothing of an owner's is read.
func guides(args []string) error {
	fs := flag.NewFlagSet("guides", flag.ContinueOnError)
	out := fs.String("out", "deploy/guides", "where the guides go")
	catalog := fs.String("catalog", "deploy/catalog.json", "the reviewed catalog entries")
	appsFile := fs.String("apps", "deploy/apps.json", "the registered apps the entries may name")
	size := fs.Int("batch", 10, "apps per batch")
	date := fs.String("date", time.Now().UTC().Format(time.DateOnly), "the Checked date")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var apps []planque.GuideApp
	region := cmp.Or(os.Getenv("AWS_REGION"), "eu-west-1")
	store := &awsapi.Client{Service: "secretsmanager", Region: region, Target: "secretsmanager", JSONType: "application/x-amz-json-1.1", Creds: awsapi.FromEnv}
	if secret := guidesComposioSecret(store, os.Getenv("PLANQUE_SECRET"), os.Getenv("PLANQUE_COMPOSIO_SECRET")); secret != nil {
		p := &composio.Client{HTTP: egress.Client(30 * time.Second), Secret: secret}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		// A tool's read-only mark is KIFF's (POST /v1/classify), signed with
		// planque's KIFF-event secret (PLANQUE_SECRET's kiff_event_secret, else
		// PLANQUE_KIFF_EVENT_SECRET): unset, no managed guide is written.
		k := &kiff.Client{Gateway: cmp.Or(os.Getenv("KIFF_GATEWAY"), "https://mcp.kiff.dev"), HTTP: egress.Client(30 * time.Second),
			ClassifySecret: guidesKIFFEventSecret(store, os.Getenv("PLANQUE_SECRET"), os.Getenv("PLANQUE_KIFF_EVENT_SECRET"))}
		if k.ClassifySecret == nil {
			return errors.New("PLANQUE_SECRET and PLANQUE_KIFF_EVENT_SECRET unset: a guide's read-only marks are KIFF's classes, signed with planque's KIFF-event secret")
		}
		managed, err := planque.CollectGuideApps(ctx, p, func(ctx context.Context, tools []connector.Tool) error {
			return planque.MarkReadsWith(ctx, k, tools)
		})
		if err != nil {
			return err
		}
		apps = append(apps, managed...)
	} else {
		fmt.Fprintln(os.Stderr, "PLANQUE_SECRET and PLANQUE_COMPOSIO_SECRET unset: only the reviewed entries")
	}
	if *catalog != "" {
		raw, err := os.ReadFile(*catalog)
		if err != nil {
			return err
		}
		registered := map[string]appconfig.Application{}
		if ab, err := os.ReadFile(*appsFile); err == nil {
			if registered, err = appconfig.Decode(ab); err != nil {
				return err
			}
		}
		entries, err := planque.DecodeCatalog(raw, registered)
		if err != nil {
			return err
		}
		ids := make([]string, 0, len(entries))
		for id := range entries {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			apps = append(apps, planque.EntryGuideApp(id, entries[id]))
		}
	}
	if len(apps) == 0 {
		return errors.New("no apps read")
	}
	gen := filepath.Join(*out, "generated")
	if err := os.MkdirAll(gen, 0o755); err != nil {
		return err
	}
	for _, a := range apps {
		name := strings.ReplaceAll(strings.ToLower(a.Slug), "@", "-")
		if !guideSlug.MatchString(name) {
			return fmt.Errorf("an app's slug can't name a file: %q", a.Slug)
		}
		if err := os.WriteFile(filepath.Join(gen, name+".md"), []byte(planque.GeneratedGuide(a, *date)), 0o644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(*out, "apps.md"), []byte(planque.GuideBatches(apps, guidesFirst, *size, *date)), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "%d apps written to %s\n", len(apps), *out)
	return nil
}

// guidesComposioSecret is Composio's key as the server reads it (main.go):
// planque's one secret's composio_api_key first, else the key's own secret
// while the one secret lacks it or can't be read. Neither named, none.
func guidesComposioSecret(store secretstore.JSONAPI, one, reference string) composio.Secret {
	one, reference = strings.TrimSpace(one), strings.TrimSpace(reference)
	if one == "" && reference == "" {
		return nil
	}
	var own func(context.Context) (string, error)
	if reference != "" {
		own = secretstore.Reader(store, reference, "api_key")
	}
	read := secretstore.NewBundle(store, one).Or("composio_api_key", own)
	return func(ctx context.Context) (string, error) {
		v, err := read(ctx)
		if err != nil {
			return "", connector.ErrUnavailable
		}
		return v, nil
	}
}

// guidesKIFFEventSecret reads planque's KIFF-event secret as the server does
// (PLANQUE_SECRET's kiff_event_secret, else PLANQUE_KIFF_EVENT_SECRET's
// secret), for KIFF's classing; nil when neither is set.
func guidesKIFFEventSecret(store secretstore.JSONAPI, one, reference string) func(context.Context) (string, error) {
	one, reference = strings.TrimSpace(one), strings.TrimSpace(reference)
	if one == "" && reference == "" {
		return nil
	}
	var own func(context.Context) (string, error)
	if reference != "" {
		own = secretstore.Reader(store, reference, "secret")
	}
	return secretstore.NewBundle(store, one).Or("kiff_event_secret", own)
}
