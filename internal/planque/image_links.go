package planque

import (
	"encoding/json"
	"strings"
)

// imageLinkKeys are the fields Google's Docs and Slides answers put a
// picture's 30-minute link in: Docs' ImageProperties.contentUri and Slides'
// Image.contentUrl (and a picture fill's). Google's references say of both:
// "This URI is tagged with the account of the requester. Anyone with the URI
// effectively accesses the image as the original requester." Matched by name
// without case, and in the snake case a connection provider may answer with.
var imageLinkKeys = map[string]bool{"contenturi": true, "contenturl": true, "content_uri": true, "content_url": true}

// imageLinkReads are the structured Docs and Slides reads whose answers carry
// those links, by app and tool. Their job is the document's text and
// structure, so they stay reads: the links are taken out of the answer before
// it reaches the taf, or is kept, for every Card.
var imageLinkReads = map[string]map[string]bool{
	"googledocs": {"GOOGLEDOCS_GET_DOCUMENT_BY_ID": true},
	"googledrive": {
		"GOOGLEDRIVE_GET_DOCUMENT":     true,
		"GOOGLEDRIVE_GET_PRESENTATION": true,
	},
	"googlesuper": {
		"GOOGLESUPER_GET_DOCUMENT":            true,
		"GOOGLESUPER_GET_DOCUMENT_BY_ID":      true,
		"GOOGLESUPER_GET_PRESENTATION":        true,
		"GOOGLESUPER_PRESENTATIONS_GET":       true,
		"GOOGLESUPER_PRESENTATIONS_PAGES_GET": true,
	},
}

// stripsImageLinks says a tool's answer has its pictures' links taken out.
func stripsImageLinks(toolkit, slug string) bool {
	return imageLinkReads[strings.ToLower(toolkit)][strings.ToUpper(slug)]
}

// withoutImageLinks is a tool's answer with every picture link taken out, at
// any depth: in objects, in arrays, and in a string that itself holds JSON (a
// provider may answer the vendor's body as text). Another tool's answer is
// returned as it came. ok is false when the answer can't be read as JSON: it
// then isn't passed on, since a link in it couldn't be taken out.
func withoutImageLinks(toolkit, slug string, data json.RawMessage) (json.RawMessage, bool) {
	if !stripsImageLinks(toolkit, slug) {
		return data, true
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, false
	}
	out, err := json.Marshal(stripImageLinks(v))
	if err != nil {
		return nil, false
	}
	return out, true
}

func stripImageLinks(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if imageLinkKeys[strings.ToLower(k)] {
				delete(x, k)
				continue
			}
			x[k] = stripImageLinks(e)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = stripImageLinks(e)
		}
		return x
	case string:
		// A body answered as text: read it as JSON, and write it back without the links.
		t := strings.TrimSpace(x)
		if !strings.HasPrefix(t, "{") && !strings.HasPrefix(t, "[") {
			return x
		}
		var inner any
		if json.Unmarshal([]byte(t), &inner) != nil {
			return x
		}
		b, err := json.Marshal(stripImageLinks(inner))
		if err != nil {
			return x
		}
		return string(b)
	}
	return v
}
