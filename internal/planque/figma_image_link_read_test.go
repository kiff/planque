package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Figma's render read answers URLs to the rendered images, good for 30
// days, and its image-fills read answers download URLs good for up to 14
// days. Neither needs a Figma sign-in to open. Both are marked read-only and
// named as reads, and the `images` map that carries the links names no link:
// on an account without KIFF's mark, neither is sent as a read.
func TestAFigmaImageLinkReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	schemas := []json.RawMessage{
		nil,
		json.RawMessage(`{"type":"object","properties":{"data":{"type":"object"}}}`),
		json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"err":{"type":"string"},"images":{"type":"object","additionalProperties":{"type":"string"}},"meta":{"type":"object"}}}}}`),
	}
	const ten = "ten_floor"
	for _, slug := range []string{
		"FIGMA_RENDER_IMAGES_OF_FILE_NODES",
		"FIGMA_GET_IMAGE_FILLS",
	} {
		for i, o := range schemas {
			tool := connector.Tool{Toolkit: "figma", Slug: slug, ReadOnly: true, Output: o}
			if tool.Reads() {
				t.Errorf("%s (schema %d): counted a read, so it would run with no ask", slug, i)
			}
		}
	}
}
