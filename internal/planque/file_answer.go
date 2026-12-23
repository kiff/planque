package planque

import (
	"encoding/base64"
	"encoding/json"
	"net/url"

	"github.com/kiff/planque/internal/connector"
)

// withFile is a tool's answer with the file the call answered beside its text, as MCP embeds one. With none, res as it was.
func withFile(res map[string]any, f *connector.File) map[string]any {
	if f == nil {
		return res
	}
	var blocks []any
	if texts, ok := res["content"].([]map[string]string); ok {
		for _, t := range texts {
			blocks = append(blocks, t)
		}
	}
	res["content"] = append(blocks, map[string]any{"type": "resource", "resource": map[string]any{
		"uri": "attachment:" + url.PathEscape(f.Name), "mimeType": f.Type, "blob": base64.StdEncoding.EncodeToString(f.Bytes)}})
	return res
}

// fileNotKept stands in planque's own record for a file it gave: the record is there so a call is never sent twice, and
// it holds none of the file.
const fileNotKept = "[a file was given with this answer, once; planque keeps none of it. Read it again with a new call]"

// keptWithoutFile is an answer as planque records it: each file in it is words. Any other answer is as it was.
func keptWithoutFile(res any) any {
	raw, err := json.Marshal(res)
	if err != nil {
		return res
	}
	var m map[string]json.RawMessage
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &m) != nil || json.Unmarshal(m["content"], &blocks) != nil {
		return res
	}
	changed := false
	for i, b := range blocks {
		var block struct {
			Type     string `json:"type"`
			Resource struct {
				Blob string `json:"blob"`
			} `json:"resource"`
		}
		if json.Unmarshal(b, &block) == nil && block.Type == "resource" && block.Resource.Blob != "" {
			blocks[i], _ = json.Marshal(map[string]string{"type": "text", "text": fileNotKept})
			changed = true
		}
	}
	if !changed {
		return res
	}
	m["content"], _ = json.Marshal(blocks)
	return m
}
