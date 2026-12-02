package contracttest

import (
	"encoding/json"
	"testing"
)

type promoted struct {
	Note *string `json:"note,omitempty"`
}

type sample struct {
	promoted
	Tags   []string         `json:"tags,omitempty"`
	Labels map[string]bool  `json:"labels,omitempty"`
	Raw    json.RawMessage  `json:"raw,omitempty"`
	Next   *struct{ N int } `json:"next,omitempty"`
}

func TestFullSendsEveryKey(t *testing.T) {
	raw, err := json.Marshal(Full[sample]())
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"note":"x","tags":["x"],"labels":{"x":true},"raw":{},"next":{"N":1}}`
	if string(raw) != want {
		t.Errorf("Full[sample] = %s, want %s", raw, want)
	}
}
