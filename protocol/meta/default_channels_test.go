package meta

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestChannelCreationIndependentOfCredentials(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    Manifest
		want bool
	}{
		{"tool only", Manifest{Capabilities: Capabilities{Control: []string{"auth.methods"}}, Tools: []Tool{{ID: "my-tool"}}}, false},
		{"default", Manifest{DefaultChannels: []DefaultChannel{{ID: "one", Anonymous: true}}}, true},
		{"multi", Manifest{MultiChannels: true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.m.HasChannels() != tc.want {
				t.Fatalf("HasChannels()=%v, want %v", tc.m.HasChannels(), tc.want)
			}
		})
	}
}

func TestDefaultChannelWireCompatibility(t *testing.T) {
	var m Manifest
	if err := json.Unmarshal([]byte(`{"default_channels":[{"id":"legacy","free":true},{"id":"anonymous","anonymous":true}],"multi_channels":true}`), &m); err != nil {
		t.Fatal(err)
	}
	if !m.DefaultChannels[0].Free || !m.DefaultChannels[1].Anonymous || !m.MultiChannels {
		t.Fatalf("lost instance declarations: %+v", m)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "add_accounts") {
		t.Fatalf("removed field emitted: %s", data)
	}
}
