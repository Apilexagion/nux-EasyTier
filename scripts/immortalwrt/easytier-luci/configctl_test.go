package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const sample = `instance_name = "test-router"
dhcp = true
listeners = []

[network_identity]
network_name = "example"
network_secret = "secret\"value"

[[peer]]
uri = "tcp://192.0.2.1:11010"
`

func TestReadKeepsSecretPrivate(t *testing.T) {
	c, err := parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if c.Secret != `secret"value` || !validPeer(c.Peers[0]) {
		t.Fatalf("bad parse: %#v", c)
	}
	encoded, _ := json.Marshal(c)
	if strings.Contains(string(encoded), `secret"value`) {
		t.Fatal("secret leaked to UI")
	}
}

func TestMappedListenerRoundTrip(t *testing.T) {
	c, err := parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	req := update{
		InstanceName: "router", NetworkName: "example", DHCP: true,
		Peers:          []string{"tcp://peer.example:11010"},
		CloudAddresses: []string{"tcp://et.example.com:11010", "udp://et.example.com:11010"},
	}
	updated, err := validate(req, c)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parse(render(updated))
	if err != nil || !slices.Equal(parsed.CloudAddresses, req.CloudAddresses) {
		t.Fatalf("mapped listeners did not round trip: %#v, %v", parsed, err)
	}
	encoded, _ := json.Marshal(parsed)
	if strings.Contains(string(encoded), "secret\"value") {
		t.Fatal("network secret leaked in public config state")
	}
}

func TestApplyPreservesSecretAndChecksVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(sample), 0600); err != nil {
		t.Fatal(err)
	}
	req := update{Version: digest([]byte(sample)), InstanceName: "new-router", DHCP: true, NetworkName: "example", Peers: []string{"tcp://peer.example:11010"}}
	input, _ := json.Marshal(req)
	if got := apply(path, input, func() bool { return true }); got != 0 {
		t.Fatal(got)
	}
	updated, _ := os.ReadFile(path)
	parsed, err := parse(updated)
	if err != nil || parsed.Secret != `secret"value` || parsed.Peers[0] != req.Peers[0] {
		t.Fatalf("unexpected config %q (%v)", updated, err)
	}
	if got := apply(path, input, nil); got != 11 {
		t.Fatalf("stale version accepted: %d", got)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("config permissions changed")
	}
}

func TestApplyRollsBackWhenRestartFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(sample), 0600); err != nil {
		t.Fatal(err)
	}
	req := update{Version: digest([]byte(sample)), InstanceName: "new-router", DHCP: true, NetworkName: "example", Peers: []string{"tcp://peer.example:11010"}}
	input, _ := json.Marshal(req)
	calls := 0
	if got := apply(path, input, func() bool { calls++; return calls == 2 }); got != 14 {
		t.Fatal(got)
	}
	data, _ := os.ReadFile(path)
	if string(data) != sample || calls != 2 {
		t.Fatal("rollback failed")
	}
}

func TestNodeNotesReadWriteClearAndValidate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node-notes.json")
	notes, err := readNodeNotes(path)
	if err != nil || len(notes) != 0 {
		t.Fatalf("missing notes should read as empty: %#v, %v", notes, err)
	}
	input, _ := json.Marshal(nodeNoteUpdate{PeerID: "18446744073709551615", Note: "客厅台式机"})
	if got := saveNodeNote(path, input); got != 0 {
		t.Fatalf("save note: code %d", got)
	}
	notes, err = readNodeNotes(path)
	if err != nil || notes["18446744073709551615"] != "客厅台式机" {
		t.Fatalf("note did not persist: %#v, %v", notes, err)
	}
	if got := saveNodeNote(path, input); got != 13 {
		t.Fatalf("unchanged note should be a no-op: code %d", got)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("note file is not private")
	}
	for _, req := range []nodeNoteUpdate{
		{PeerID: "01", Note: "leading zero"},
		{PeerID: "0", Note: "zero"},
		{PeerID: "not-an-id", Note: "invalid"},
		{PeerID: "1", Note: strings.Repeat("a", maxNoteRunes+1)},
		{PeerID: "1", Note: "line\nbreak"},
	} {
		bad, _ := json.Marshal(req)
		if got := saveNodeNote(path, bad); got != 10 {
			t.Fatalf("accepted invalid note %#v: code %d", req, got)
		}
	}
	clear, _ := json.Marshal(nodeNoteUpdate{PeerID: "18446744073709551615"})
	if got := saveNodeNote(path, clear); got != 0 {
		t.Fatalf("clear note: code %d", got)
	}
	notes, err = readNodeNotes(path)
	if err != nil || len(notes) != 0 {
		t.Fatalf("note did not clear: %#v, %v", notes, err)
	}
}

func TestRejectInvalidInputs(t *testing.T) {
	c, _ := parse([]byte(sample))
	for _, u := range []string{"wg://host:1", "tcp://host:0", "udp://host:65536", "tcp://host:123/q", "udp://x:y@host:2"} {
		if validPeer(u) {
			t.Fatal(u)
		}
	}
	if !validPeer("udp://[2001:db8::1]:11010") {
		t.Fatal("valid IPv6")
	}
	if _, err := validate(update{InstanceName: "router", NetworkName: "net", IPv4: "10.1.2.3/24", Peers: c.Peers}, c); err != nil {
		t.Fatal(err)
	}
	for _, req := range []update{
		{InstanceName: "bad\nname", NetworkName: "x", Peers: []string{"tcp://peer:12"}},
		{InstanceName: "router", NetworkName: "x", Peers: []string{"http://peer:12"}},
		{InstanceName: "router", NetworkName: "x", IPv4: "2001:db8::1/64", Peers: []string{"tcp://peer:12"}},
		{InstanceName: "router", NetworkName: "x", Peers: []string{"tcp://peer:12"}, CloudAddresses: []string{"http://et.example.com:11010"}},
	} {
		if _, err := validate(req, c); err == nil {
			t.Fatalf("accepted invalid: %#v", req)
		}
	}
}

func TestStandaloneListenerConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(sample), 0600); err != nil {
		t.Fatal(err)
	}
	req := update{
		Version: digest([]byte(sample)), InstanceName: "router",
		NetworkName: "example", IPv4: "192.0.2.1/24",
		Listeners: []string{"tcp://0.0.0.0:11010", "udp://0.0.0.0:11010"},
	}
	input, _ := json.Marshal(req)
	restarts := 0
	if got := apply(path, input, func() bool { restarts++; return true }); got != 0 {
		t.Fatal(got)
	}
	data, _ := os.ReadFile(path)
	c, err := parse(data)
	if err != nil || c.DHCP || c.IPv4 != req.IPv4 || len(c.Peers) != 0 || !slices.Equal(c.Listeners, req.Listeners) {
		t.Fatalf("standalone configuration did not round trip: %#v, %v", c, err)
	}
	req.Version = digest(data)
	req.Listeners = []string{"tcp://[::]:11011"}
	input, _ = json.Marshal(req)
	if got := apply(path, input, func() bool { restarts++; return true }); got != 0 || restarts != 2 {
		t.Fatalf("listener-only change was not applied: code=%d restarts=%d", got, restarts)
	}
	data, _ = os.ReadFile(path)
	c, err = parse(data)
	if err != nil || !slices.Equal(c.Listeners, req.Listeners) {
		t.Fatalf("changed listener lost: %#v, %v", c, err)
	}
	// A cached page that omits listeners must preserve the active listeners.
	req.Version, req.Listeners = digest(data), nil
	input, _ = json.Marshal(req)
	if got := apply(path, input, func() bool { t.Fatal("unchanged configuration restarted"); return false }); got != 13 {
		t.Fatalf("omitted listeners were changed: %d", got)
	}
}

func TestRejectInvalidListeners(t *testing.T) {
	c, _ := parse([]byte(sample))
	for _, listeners := range [][]string{
		{},
		{"tcp://example.com:11010"},
		{"tcp://0.0.0.0:0"},
		{"udp://[ff02::1]:11010"},
		{"tcp://0.0.0.0:11010", "tcp://0.0.0.0:11010"},
		{"tcp://0.0.0.0:11010/path"},
		{"wg://0.0.0.0:11010"},
	} {
		req := update{InstanceName: "router", NetworkName: "example", DHCP: true, Listeners: listeners}
		if _, err := validate(req, c); err == nil {
			t.Fatalf("accepted invalid standalone listeners: %v", listeners)
		}
	}
}
